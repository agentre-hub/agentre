package remote

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
)

// 位置只由执行侧判断：Given 执行侧给出了目录，Then 原样交付；Given 没有给出（它也判断
// 不了），Then 桌面端不从命令文本、入参或 worktree 工具的正文里猜，原样交付空值。
func TestRemoteRuntime_ToolEventCwdIsExactlyWhatTheExecutorReported(t *testing.T) {
	for _, tc := range []struct {
		name    string
		backend engine_profile_entity.BackendType
		call    agentruntime.ToolCall
		result  agentruntime.ToolResult
	}{
		{"reported cwd", engine_profile_entity.TypeBuiltin,
			agentruntime.ToolCall{ID: "a", Name: "bash", Input: json.RawMessage(`{"command":"cd /x"}`), Cwd: "/w"},
			agentruntime.ToolResult{ToolCallID: "a", Content: "ok", Cwd: "/x"}},
		{"shell command text", engine_profile_entity.TypeBuiltin,
			agentruntime.ToolCall{ID: "b", Name: "bash", Input: json.RawMessage(`{"command":"cd /x && ls"}`)},
			agentruntime.ToolResult{ToolCallID: "b", Content: "ok"}},
		{"codex command cwd", engine_profile_entity.TypeCodex,
			agentruntime.ToolCall{ID: "c", Name: "command_execution", Input: json.RawMessage(`{"command":"ls","cwd":"/x"}`)},
			agentruntime.ToolResult{ToolCallID: "c", Content: "ok"}},
		{"worktree result text", engine_profile_entity.TypeClaudeCode,
			agentruntime.ToolCall{ID: "d", Name: agentruntime.ToolEnterWorktree, Input: json.RawMessage(`{}`)},
			agentruntime.ToolResult{ToolCallID: "d", Content: "Created worktree at “/w/wt” on branch “b”."}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []agentruntime.ToolCall
			var results []agentruntime.ToolResult
			for _, ev := range deliverToolEvents(t, tc.backend, tc.call, tc.result) {
				switch e := ev.(type) {
				case agentruntime.ToolCall:
					calls = append(calls, e)
				case agentruntime.ToolResult:
					results = append(results, e)
				}
			}
			require.Len(t, calls, 1)
			require.Len(t, results, 1)
			assert.Equal(t, tc.call.Cwd, calls[0].Cwd)
			assert.JSONEq(t, string(tc.call.Input), string(calls[0].Input))
			assert.Equal(t, tc.result.Cwd, results[0].Cwd)
			assert.Equal(t, tc.result.Meta, results[0].Meta)
		})
	}
}

// deliverToolEvents 起一轮远端会话（cwd = /w），投递 evs，收齐交给消费方的事件。
func deliverToolEvents(t *testing.T, backend engine_profile_entity.BackendType, evs ...agentruntime.Event) []agentruntime.Event {
	t.Helper()
	_, cli, capture, rt := setupRemote(t)
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			rp := params.(wire.RunParams)
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID}
			return nil
		}).AnyTimes()
	events, _, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(backend),
				ID:   1,
				Name: "x",
			},
		},
		SessionID: 42,
		UserText:  "go",
		Cwd:       "/w",
	})
	require.NoError(t, err)
	for _, ev := range evs {
		capture.deliver(t, wire.NotifyEvent, wire.EventFrame{ConversationID: convOf(42), Event: ev})
	}
	capture.deliver(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{ConversationID: convOf(42)})
	var got []agentruntime.Event
	timeout := time.After(2 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return got
			}
			got = append(got, ev)
		case <-timeout:
			t.Fatal("events never closed")
		}
	}
}
