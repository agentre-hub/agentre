package handlers_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// codexModeMeta 是「档位随每一轮带过去」的 runtime 报的档位:有档位,没有当场切换。
var codexModeMeta = capability.PermissionModeMeta{
	AllowedModes: []string{"default", "plan"}, DefaultMode: "default", LaunchDefaultMode: "default",
}

// turnModeRT 不实现 PermissionModeSetter,形状与 codex runtime 一致。
type turnModeRT struct {
	meta capability.PermissionModeMeta
	live chan agentruntime.Event
	reqs chan agentruntime.RunRequest
}

func (r *turnModeRT) Capabilities() capability.Capabilities {
	return capability.Capabilities{PermissionModeMeta: r.meta}
}

func (r *turnModeRT) Run(_ context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.reqs <- req
	return r.live, &agentruntime.RunResult{}, nil
}

func setupTurnMode(t *testing.T, meta capability.PermissionModeMeta) (*turnModeRT, *handlers.RuntimeHandlers) {
	t.Helper()
	rt := &turnModeRT{meta: meta, live: make(chan agentruntime.Event), reqs: make(chan agentruntime.RunRequest, 1)}
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: newRecordingOutbound().notifierFor, Sessions: sess, SessionQuery: sess,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
	})
	t.Cleanup(func() { close(rt.live) }) // 先收掉这一轮,再由上面那只检查有没有轮次残留
	return rt, h
}

func codexRunRequest(t *testing.T) *agentrewire.RuntimeRunRequest {
	t.Helper()
	be := engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypeCodex)}}
	return &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), ConversationId: convID(71)}
}

// Given 一条 Codex 会话(档位随每一轮带过去,runtime 没有当场切换),
// When 调用方把它切到一个合法档位,
// Then 成功:没有要当场下发的东西,下一轮会带上。回「不支持」会让桌面端以为没切成、挡住发送。
// 这个 runtime 没有的档位照旧拒绝。
func TestRuntime_SetPermissionMode_GivenTheModeTravelsWithEachTurn_ThenOnlyItsOwnModesAreAccepted(t *testing.T) {
	ctx := context.Background()
	_, h := setupTurnMode(t, codexModeMeta)
	_, err := h.Run(ctx, codexRunRequest(t))
	require.NoError(t, err)

	set := func(mode string) error {
		_, err := h.SetPermissionMode(ctx, &agentrewire.RuntimeSetPermissionModeRequest{ConversationId: convID(71), Mode: mode})
		return err
	}

	assert.NoError(t, set("plan"))
	assert.NoError(t, set("default"))
	assert.ErrorIs(t, set("bypassPermissions"), agentruntime.ErrUnsupported)
}

// 没有档位的 runtime 照旧回「不支持」。
func TestRuntime_SetPermissionMode_GivenARuntimeWithoutModes_ThenUnsupported(t *testing.T) {
	ctx := context.Background()
	_, h := setupTurnMode(t, capability.PermissionModeMeta{})
	_, err := h.Run(ctx, codexRunRequest(t))
	require.NoError(t, err)

	_, err = h.SetPermissionMode(ctx, &agentrewire.RuntimeSetPermissionModeRequest{ConversationId: convID(71), Mode: "plan"})
	assert.ErrorIs(t, err, agentruntime.ErrUnsupported)
}

// Given 网页控制台每一轮只带 permissionMode,
// When 它在 Codex 会话上选了 Plan 发一轮,
// Then 这一轮按 Plan 跑;桌面端显式带的 collaborationMode 优先;不是 Codex 档位的不当作档位传。
func TestRuntime_Run_GivenACodexTurn_ThenItsPermissionModeBecomesTheCollaborationMode(t *testing.T) {
	for _, tc := range []struct{ name, permission, collaboration, want string }{
		{"网页选了 Plan", "plan", "", "plan"},
		{"网页选回 Default", "default", "", "default"},
		{"显式的 collaborationMode 优先", "default", "plan", "plan"},
		{"没带档位", "", "", ""},
		{"不是它的档位", "acceptEdits", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt, h := setupTurnMode(t, codexModeMeta)
			req := codexRunRequest(t)
			req.PermissionMode, req.CollaborationMode = tc.permission, tc.collaboration

			_, err := h.Run(context.Background(), req)

			require.NoError(t, err)
			assert.Equal(t, tc.want, (<-rt.reqs).CollaborationMode)
		})
	}
}
