package handlers_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/enginesnapshot"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	agentrewire "github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// Given 对端起一轮并报了 conversation_id，When agentred 组 RunRequest，
// Then runner 收到的请求携带这条对话身份（而不是按对端隔离后的 rid）。
func TestRuntime_Run_GivenConversationID_WhenExecuting_ThenRunRequestCarriesItForSessionMarker(t *testing.T) {
	rt := &fullRT{}
	ctx, notif, h := setupRuntimeTestWithCLIOverlay(t, rt, func(string) (string, bool) { return "", false })
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(91)})
	require.NoError(t, err)
	_ = notif.waitFrames(t, 1)
	rt.mu.Lock()
	runReqs := append([]runCall(nil), rt.runReqs...)
	rt.mu.Unlock()
	require.Len(t, runReqs, 1)
	assert.Equal(t, convID(91), runReqs[0].req.ConversationID)
}

// Given 对端发来带 conversation_id 的 goal 请求，When agentred 组 GoalRequest，
// Then runtime 收到的请求携带这条对话身份（codex goal 路径据此给 CLI 注入会话标记）。
func TestRuntime_SetGoal_GivenConversationID_WhenExecuting_ThenGoalRequestCarriesIt(t *testing.T) {
	rt := &fullRT{}
	ctx, _, _, _, h := setupRuntimeTest(t, rt)
	objective := "ship"

	_, err := h.SetGoal(ctx, &agentrewire.RuntimeGoalRequest{
		ConversationId: convID(92),
		AgentId:        7,
		EngineProfile: engineProfileProto(t, engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypeCodex),
			},
		}),
		Objective: &objective,
	})
	require.NoError(t, err)
	require.Len(t, rt.setGoalCalls, 1)
	assert.Equal(t, convID(92), rt.setGoalCalls[0].req.ConversationID)
}

// Given 桌面/控制台发来不同后端与 ui_enabled 取值的 RuntimeRunRequest，
// When agentred 组装 agentruntime.RunRequest，
// Then 显式 ui_enabled 优先，未显式传时按引擎快照成员的 ui_enabled（缺失默认 true），
// 非 Claude Code / Codex / Pi 后端一律为 false。
func TestRuntime_Run_GivenUIEnabledOrSnapshotMember_ThenResolvesMarkerPerBackend(t *testing.T) {
	t.Run("explicit ui_enabled overrides snapshot for claudecode", func(t *testing.T) {
		rt := &fullRT{}
		ctx, notif, h := setupRuntimeTestWithCLIOverlay(t, rt, func(string) (string, bool) { return "", false })
		be := engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypeClaudeCode)},
		}
		off := false
		_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
			EngineProfile:  engineProfileProto(t, be),
			ConversationId: convID(101),
			UiEnabled:      &off,
		})
		require.NoError(t, err)
		_ = notif.waitFrames(t, 1)
		rt.mu.Lock()
		got := rt.runReqs[0].req.UIEnabled
		rt.mu.Unlock()
		assert.False(t, got)
	})

	t.Run("console run falls back to snapshot member ui_enabled and defaults to true when missing", func(t *testing.T) {
		rt := &fullRT{}
		members := map[string]bool{
			"agent-off": false,
			"agent-on":  true,
		}
		ctx, notif, _, _, h := setupRuntimeTestWithMembers(t, rt, nil, func(syncID string) (enginesnapshot.Member, bool) {
			enabled, ok := members[syncID]
			if !ok {
				return enginesnapshot.Member{}, false
			}
			return enginesnapshot.Member{UIEnabled: enabled}, true
		})
		be := engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypeCodex)},
		}

		for i, tc := range []struct {
			agentSyncID string
			want        bool
		}{
			{"agent-off", false},
			{"agent-on", true},
			{"agent-missing", true},
		} {
			_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
				EngineProfile:  engineProfileProto(t, be),
				ConversationId: convID(int64(110 + i)),
				AgentSyncId:    tc.agentSyncID,
			})
			require.NoError(t, err)
			_ = notif.waitFrames(t, i+1)
			rt.mu.Lock()
			got := rt.runReqs[i].req.UIEnabled
			rt.mu.Unlock()
			assert.Equal(t, tc.want, got, tc.agentSyncID)
		}
	})

	t.Run("unsupported backend never enables UI marker even when request sets ui_enabled=true", func(t *testing.T) {
		rt := &fullRT{}
		ctx, notif, h := setupRuntimeTestWithCLIOverlay(t, rt, func(string) (string, bool) { return "", false })
		be := engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypeACP)},
		}
		on := true
		_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
			EngineProfile:  engineProfileProto(t, be),
			ConversationId: convID(120),
			UiEnabled:      &on,
		})
		require.NoError(t, err)
		_ = notif.waitFrames(t, 1)
		rt.mu.Lock()
		got := rt.runReqs[0].req.UIEnabled
		rt.mu.Unlock()
		assert.False(t, got)
	})
}
