package chat_svc_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// resultOf 找出一条回复里 toolUseID 的结果块。
func resultOf(msg *chat_svc.ChatMessage, toolUseID string) *chat_svc.ChatBlock {
	for i := range msg.Blocks {
		if b := &msg.Blocks[i]; b.Type == "tool_result" && b.ToolCallID == toolUseID {
			return b
		}
	}
	return nil
}

// Given 一个命令还在跑，When 这一轮被停止、或为马上发出排着的消息而停下，
// Then 它立即得到「已中止」的结果：在看的界面、落库的转录都不再停在运行中。正常结束的不动：
// Codex 的命令可以比发起它的一轮活得久。
func TestSend_OpenToolCallsAreSettledWhenTheTurnIsCutShort(t *testing.T) {
	for name, tc := range map[string]struct {
		stop, preempted, settled bool
		end                      chat_svc.ChatStreamEventKind
	}{
		"停止":        {stop: true, settled: true, end: chat_svc.StreamAborted},
		"停止当前步骤并发送": {preempted: true, settled: true, end: chat_svc.StreamDone},
		"正常结束":      {end: chat_svc.StreamDone},
	} {
		t.Run(name, func(t *testing.T) {
			runner := &drivenRunner{events: make(chan agentruntime.Event, 4), result: &agentruntime.RunResult{Preempted: tc.preempted}}
			rig := newLeftoverRig(t, engine_profile_entity.TypeCodex, runner)
			resp, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
			require.NoError(t, err)
			runner.events <- agentruntime.ToolCall{ID: "tu-1", Name: "Bash", Input: []byte(`{"command":"sleep 60"}`)}
			if tc.stop {
				_, err := rig.svc.Stop(rig.ctx, &chat_svc.StopRequest{SessionID: 100})
				require.NoError(t, err)
			}
			close(runner.events)
			chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

			ends := rig.streamEvents(tc.end)
			require.Len(t, ends, 1)
			result := resultOf(ends[0].Message, "tu-1")
			live := rig.streamEvents(chat_svc.StreamToolResult)
			if !tc.settled {
				assert.Nil(t, result)
				assert.Empty(t, live)
				assert.Empty(t, rig.lastBlock("tool_result"))
				return
			}
			require.NotNil(t, result)
			assert.True(t, result.IsError)
			assert.Equal(t, "Operation aborted", result.Text)
			require.Len(t, live, 1)
			assert.Equal(t, "tu-1", live[0].ToolCallID)
			assert.True(t, live[0].IsError)
			assert.Contains(t, rig.lastBlock("tool_result"), "Operation aborted")
			assert.Empty(t, ends[0].Message.ErrorText)
		})
	}
}

// 引擎自己开的一轮被截断时同一条规则。
func TestAutonomousTurn_OpenToolCallsAreSettledWhenCutShort(t *testing.T) {
	for name, tc := range map[string]struct {
		result agentruntime.RunResult
		end    chat_svc.ChatStreamEventKind
	}{
		"停止":        {agentruntime.RunResult{StopErr: agentruntime.ErrAborted}, chat_svc.StreamAborted},
		"停止当前步骤并发送": {agentruntime.RunResult{Preempted: true}, chat_svc.StreamDone},
	} {
		t.Run(name, func(t *testing.T) {
			rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, newQueueRunner())
			events := make(chan agentruntime.Event, 1)
			events <- agentruntime.ToolCall{ID: "tu-1", Name: "Bash"}
			close(events)
			chat_svc.DriveAutonomousTurnForTest(rig.ctx, rig.svc, 100, rig.be, agentruntime.AutonomousTurn{
				Events: events, Result: &tc.result, Trigger: "background_task",
			})
			ends := rig.streamEvents(tc.end)
			require.Len(t, ends, 1)
			require.NotNil(t, resultOf(ends[0].Message, "tu-1"))
			assert.Len(t, rig.streamEvents(chat_svc.StreamToolResult), 1)
		})
	}
}
