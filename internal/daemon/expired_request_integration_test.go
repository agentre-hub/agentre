package daemon

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// awaitingPacedRunner 是还列得出「此刻在等哪些答复」的 pacedRunner:后台子代理的审批一直在等。
type awaitingPacedRunner struct{ *pacedRunner }

func (awaitingPacedRunner) PendingWaiters(context.Context, int64) agentruntime.WaiterSnapshot {
	return agentruntime.WaiterSnapshot{ToolPermissions: []agentruntime.PendingToolPermission{{RequestID: "background"}}}
}

// Given agentred 上的审批与提问还没人答,When 引擎撤回它、或这一轮结束,
// Then agentred 自己的转录、发给对端的实时帧与持久帧都说它作废了;正常结束而引擎还在等的那条不动。
func TestIntegration_UnansweredRequestsExpire(t *testing.T) {
	bash := agentruntime.ToolPermissionResolved{RequestID: "bash", Expired: true}
	ask := agentruntime.UserAskResolved{RequestID: "ask", Expired: true}
	background := agentruntime.ToolPermissionResolved{RequestID: "background", Expired: true}
	for name, tc := range map[string]struct {
		stop, preempted, withdrawn bool
		want                       []agentruntime.Event
	}{
		"引擎撤回":      {withdrawn: true, want: []agentruntime.Event{bash, ask}},
		"停止":        {stop: true, want: []agentruntime.Event{bash, ask, background}},
		"停止当前步骤并发送": {preempted: true, want: []agentruntime.Event{bash, ask, background}},
		"正常结束":      {want: []agentruntime.Event{bash, ask}},
	} {
		t.Run(name, func(t *testing.T) {
			rig := bootRemoteRig(t, nil)
			rt := awaitingPacedRunner{newPacedRunner()}
			rt.result.Preempted = tc.preempted
			t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, rt))
			events, _ := rig.startRun(t, 814)
			rt.events <- agentruntime.ToolPermissionRequest{RequestID: "bash", ToolName: "Bash", Input: []byte(`{}`)}
			rt.events <- agentruntime.UserAskRequest{RequestID: "ask", Questions: []agentruntime.AskQuestion{{Question: "Which?"}}}
			rt.events <- agentruntime.ToolPermissionRequest{RequestID: "background", ToolName: "Bash", Input: []byte(`{}`)}
			if tc.withdrawn {
				rt.events <- bash
				rt.events <- ask
			}
			if tc.stop {
				_, err := rig.runner.Abort(t.Context(), 814, 0)
				require.NoError(t, err)
			}
			close(rt.events)

			var durable []agentruntime.Event
			for _, ev := range drainRuntimeEvents(t, events, 5*time.Second) {
				switch resolved := ev.(type) {
				case agentruntime.ToolPermissionResolved:
					durable = append(durable, resolved)
				case agentruntime.UserAskResolved:
					resolved.Answers = nil
					durable = append(durable, resolved)
				}
			}
			assert.ElementsMatch(t, tc.want, durable)
			messages := daemonMessages(t, rig.d, convID(814))
			require.Len(t, messages, 2)
			assert.Equal(t, len(tc.want), strings.Count(messages[1].BlocksJSON, `"expired":true`))
			assert.Equal(t, bash, awaitPreviewOfType[agentruntime.ToolPermissionResolved](t, rig.previews))
			assert.Equal(t, ask, awaitPreviewOfType[agentruntime.UserAskResolved](t, rig.previews))
		})
	}
}
