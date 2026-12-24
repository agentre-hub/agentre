package chat_svc_test

import (
	"context"
	"errors"
	"testing"
	"time"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// awaitingRunner 是还列得出「此刻在等哪些答复」的 drivenRunner。
type awaitingRunner struct {
	*drivenRunner
	awaited []string
}

func (r *awaitingRunner) PendingWaiters(context.Context, int64) agentruntime.WaiterSnapshot {
	var snap agentruntime.WaiterSnapshot
	for _, id := range r.awaited {
		snap.ToolPermissions = append(snap.ToolPermissions, agentruntime.PendingToolPermission{RequestID: id})
	}
	return snap
}

// requestStates 把一条回复里每张审批 / 提问卡写成 requestID → 状态。
func requestStates(blocks []chat_svc.ChatBlock) map[string]string {
	state := func(done, expired bool) string {
		switch {
		case expired:
			return "expired"
		case done:
			return "answered"
		}
		return "open"
	}
	out := map[string]string{}
	for _, b := range blocks {
		if p := b.ToolPermission; p != nil {
			out[p.RequestID] = state(p.Resolved, p.Expired)
		}
		if a := b.AskUserQuestion; a != nil {
			out[a.RequestID] = state(a.Answered || a.Skipped, a.Expired)
		}
	}
	return out
}

// liveRequestStates 是在看的界面由实时帧得到的同一份状态。
func (rig *leftoverRig) liveRequestStates() map[string]string {
	var blocks []chat_svc.ChatBlock
	for _, kind := range []chat_svc.ChatStreamEventKind{chat_svc.StreamToolPermissionRequest, chat_svc.StreamAskUserQuestion} {
		for _, ev := range rig.streamEvents(kind) {
			blocks = append(blocks, chat_svc.ChatBlock{ToolPermission: ev.ToolPermission, AskUserQuestion: ev.AskUserQuestion})
		}
	}
	return requestStates(blocks)
}

// Given 一条命令在等审批,When 引擎撤回那次请求、接着往下跑,
// Then 卡片当即作废(实时与落库),会话不再算在等用户。
func TestSend_AWithdrawnApprovalExpiresWhileTheTurnGoesOn(t *testing.T) {
	runner := &drivenRunner{events: make(chan agentruntime.Event, 8)}
	rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, runner)
	resp, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
	require.NoError(t, err)
	runner.events <- agentruntime.ToolPermissionRequest{RequestID: "perm-1", ToolName: "Bash", Input: []byte(`{"command":"sleep 60"}`)}
	require.Eventually(t, func() bool { return rig.sessionStatus() == "waiting" }, 5*time.Second, 5*time.Millisecond)

	runner.events <- agentruntime.ToolPermissionResolved{RequestID: "perm-1", Expired: true}
	require.Eventually(t, func() bool { return rig.sessionStatus() == "running" }, 5*time.Second, 5*time.Millisecond)
	runner.events <- agentruntime.TextDelta{Text: "on it"}
	close(runner.events)
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

	assert.Equal(t, map[string]string{"perm-1": "expired"}, rig.liveRequestStates())
	assert.Contains(t, rig.lastBlock("tool_permission"), `"expired":true`)
}

// Given 工具审批、计划审批、提问都没人答,When 这一轮不管怎么结束,
// Then 三张卡都作废,不留按钮;正常结束而引擎还在等的(后台子代理的审批)照样能答。
func TestSend_UnansweredRequestsExpireWithTheirTurn(t *testing.T) {
	expired := map[string]string{"bash": "expired", "plan": "expired", "ask": "expired"}
	for name, tc := range map[string]struct {
		stop   bool
		result agentruntime.RunResult
		want   map[string]string
		end    chat_svc.ChatStreamEventKind
	}{
		"停止":        {stop: true, want: expired, end: chat_svc.StreamAborted},
		"停止当前步骤并发送": {result: agentruntime.RunResult{Preempted: true}, want: expired, end: chat_svc.StreamDone},
		"出错":        {result: agentruntime.RunResult{StopErr: errors.New("process exited")}, want: expired, end: chat_svc.StreamError},
		"正常结束":      {want: map[string]string{"bash": "open", "plan": "expired", "ask": "expired"}, end: chat_svc.StreamDone},
	} {
		t.Run(name, func(t *testing.T) {
			runner := &awaitingRunner{
				drivenRunner: &drivenRunner{events: make(chan agentruntime.Event, 8), result: &tc.result},
				awaited:      []string{"bash"},
			}
			rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, runner)
			resp, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
			require.NoError(t, err)
			runner.events <- agentruntime.ToolPermissionRequest{RequestID: "bash", ToolName: "Bash"}
			runner.events <- agentruntime.ToolPermissionRequest{RequestID: "plan", ToolName: "ExitPlanMode"}
			runner.events <- agentruntime.UserAskRequest{RequestID: "ask"}
			if tc.stop {
				_, err := rig.svc.Stop(rig.ctx, &chat_svc.StopRequest{SessionID: 100})
				require.NoError(t, err)
			}
			close(runner.events)
			chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

			ends := rig.streamEvents(tc.end)
			require.Len(t, ends, 1)
			assert.Equal(t, tc.want, requestStates(ends[0].Message.Blocks))
			assert.Equal(t, tc.want, rig.liveRequestStates())
			assert.NotEqual(t, "waiting", rig.sessionStatus())
		})
	}
}

// 引擎自己开的一轮同一条规则。
func TestAutonomousTurn_UnansweredRequestsExpireWithIt(t *testing.T) {
	rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, newQueueRunner())
	events := make(chan agentruntime.Event, 2)
	events <- agentruntime.ToolPermissionRequest{RequestID: "bash", ToolName: "Bash"}
	events <- agentruntime.UserAskRequest{RequestID: "ask"}
	close(events)
	chat_svc.DriveAutonomousTurnForTest(rig.ctx, rig.svc, 100, rig.be, agentruntime.AutonomousTurn{
		Events: events, Result: &agentruntime.RunResult{StopErr: agentruntime.ErrAborted}, Trigger: "background_task",
	})
	want := map[string]string{"bash": "expired", "ask": "expired"}
	ends := rig.streamEvents(chat_svc.StreamAborted)
	require.Len(t, ends, 1)
	assert.Equal(t, want, requestStates(ends[0].Message.Blocks))
	assert.Equal(t, want, rig.liveRequestStates())
}

// Given 转录里留着没决定过的审批卡,When 重新打开会话,Then 只有引擎还在等的那张能点。
func TestLoadSession_ToolPermissionExpiresUnlessTheEngineStillWaits(t *testing.T) {
	m := setupChatTest(t)
	ctx := context.Background()
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, &awaitingRunner{awaited: []string{"live"}}))

	msg := &chat_entity.Message{ID: 101, SessionID: 50, Role: "assistant", Seq: 2}
	require.NoError(t, msg.SetBlocks([]cagoblocks.ContentBlock{
		&blocks.ToolPermissionBlock{RequestID: "gone", ToolName: "Bash"},
		&blocks.ToolPermissionBlock{RequestID: "plan", ToolName: "ExitPlanMode"},
		&blocks.ToolPermissionBlock{RequestID: "live", ToolName: "Bash"},
	}))
	m.session.EXPECT().Find(ctx, int64(50)).Return(&chat_entity.Session{ID: 50, AgentID: 7, AgentStatus: "idle", Status: consts.ACTIVE}, nil)
	m.agent.EXPECT().Find(ctx, int64(7)).Return(&agent_entity.Agent{ID: 7, EngineProfileID: 12, Status: consts.ACTIVE}, nil).AnyTimes()
	m.engine.EXPECT().Find(ctx, int64(12)).Return(&engine_profile_entity.EngineProfile{
		ID: 12, Type: string(engine_profile_entity.TypeClaudeCode), Status: consts.ACTIVE,
	}, nil).AnyTimes()
	m.message.EXPECT().ListMeta(ctx, int64(50)).Return([]*chat_entity.Message{{ID: 101, SessionID: 50, Role: "assistant", Seq: 2}}, nil)
	m.message.EXPECT().FillBlocks(ctx, gomock.Any()).DoAndReturn(fillAskMessage(msg))

	resp, err := m.svc.LoadSession(ctx, &chat_svc.LoadSessionRequest{SessionID: 50})
	require.NoError(t, err)
	got := resp.Messages[0].Blocks
	assert.Equal(t, map[string]string{"gone": "expired", "plan": "expired", "live": "open"}, requestStates(got))
	assert.True(t, got[0].Canonical.ToolPermission.Expired && got[0].Canonical.ToolPermission.Resolved)
	assert.True(t, got[1].Canonical.PlanApprove.Expired && got[1].Canonical.PlanApprove.Resolved)
	assert.False(t, got[2].Canonical.ToolPermission.Resolved)
}
