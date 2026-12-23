package daemon

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// Given agentred 上一个命令还在跑，When 这一轮被停止、或为马上发出排着的消息而停下，
// Then agentred 替它写下「已中止」的结果：自己的转录、发给对端的实时帧与持久帧都有。正常结束的不动。
func TestIntegration_OpenToolCallsAreSettledWhenTheTurnIsCutShort(t *testing.T) {
	aborted := agentruntime.ToolResult{ToolCallID: "tu-1", Content: "Operation aborted", IsError: true}
	for name, tc := range map[string]struct {
		stop, preempted bool
		want            []agentruntime.ToolResult
	}{
		"停止":        {stop: true, want: []agentruntime.ToolResult{aborted}},
		"停止当前步骤并发送": {preempted: true, want: []agentruntime.ToolResult{aborted}},
		"正常结束":      {},
	} {
		t.Run(name, func(t *testing.T) {
			rig := bootRemoteRig(t, nil)
			rt := newPacedRunner()
			rt.result.Preempted = tc.preempted
			t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, rt))
			events, _ := rig.startRun(t, 813)
			rt.events <- agentruntime.ToolCall{ID: "tu-1", Name: "Bash", Input: []byte(`{"command":"sleep 60"}`)}
			rt.events <- agentruntime.ToolCall{ID: "tu-agent", Name: "Agent", Input: []byte(`{"run_in_background":false}`)}
			rt.events <- agentruntime.SubagentStarted{ToolCallID: "tu-agent", Info: agentruntime.SubagentInfo{Kind: "local_agent", Status: "running"}}
			if tc.stop {
				_, err := rig.runner.Abort(t.Context(), 813, 0)
				require.NoError(t, err)
			}
			close(rt.events)

			var durable []agentruntime.ToolResult
			for _, ev := range drainRuntimeEvents(t, events, 5*time.Second) {
				if result, ok := ev.(agentruntime.ToolResult); ok {
					durable = append(durable, result)
				}
			}
			assert.Equal(t, tc.want, durable)
			messages := daemonMessages(t, rig.d, convID(813))
			require.Len(t, messages, 2)
			assert.Equal(t, len(tc.want) > 0, strings.Contains(messages[1].BlocksJSON, "Operation aborted"))
			assert.Equal(t, len(tc.want) > 0, strings.Contains(messages[1].BlocksJSON, `"status":"canceled"`), "前台子代理随这一轮停下")
			if len(tc.want) > 0 {
				assert.Equal(t, aborted, awaitPreviewOfType[agentruntime.ToolResult](t, rig.previews))
			}
		})
	}
}
