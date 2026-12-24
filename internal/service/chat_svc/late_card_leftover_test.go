package chat_svc_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// cardQueueRunner 是带「轮外卡片更新」的 queueRunner(codex)。
type cardQueueRunner struct {
	*queueRunner
	updates chan agentruntime.SubagentCardUpdate
	once    sync.Once
}

func (r *cardQueueRunner) SubagentCardUpdates(int64) <-chan agentruntime.SubagentCardUpdate {
	var out <-chan agentruntime.SubagentCardUpdate
	r.once.Do(func() { out = r.updates })
	return out
}

// Given 一轮派出了子代理,收尾后接着跑排队的消息
// When 子代理的结果在上一轮收尾之前就到了,而下一轮还在跑
// Then 卡片不等下一轮跑完就更新,下一轮照常拿到那条消息
func TestLateCard_IsWrittenWhileTheHeldMessageRuns(t *testing.T) {
	for name, end := range map[string]turnEnd{
		"上一轮正常结束":    {},
		"上一轮被立即发送停下": {preempted: true},
	} {
		t.Run(name, func(t *testing.T) {
			runner := &cardQueueRunner{queueRunner: newQueueRunner(), updates: make(chan agentruntime.SubagentCardUpdate, 1)}
			rig := newLeftoverRig(t, engine_profile_entity.TypeCodex, runner)
			card := transcriptblocks.SubagentStateBlock{
				ParentToolCallID: "T", TaskID: "t-1", Kind: agentruntime.SubagentKindLocalAgent, Status: "running",
			}
			data, err := json.Marshal([]map[string]any{{"type": card.Type(), "data": card}})
			require.NoError(t, err)
			rig.message.EXPECT().FindAssistantBySubagentTaskID(gomock.Any(), int64(100), "t-1").Return(nil, nil).AnyTimes()
			rig.message.EXPECT().ResumeSubagentByTaskID(gomock.Any(), int64(100), "t-1", "running").Return("", nil).AnyTimes()
			rig.frameSeq.EXPECT().Load(gomock.Any(), int64(100)).Return(nil, nil).AnyTimes()
			rig.message.EXPECT().Find(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
			looked := make(chan struct{}, 8)
			rig.message.EXPECT().FindAssistantBySubagentToolCallID(gomock.Any(), int64(100), "T").DoAndReturn(
				func(context.Context, int64, string) (*chat_entity.Message, error) {
					looked <- struct{}{}
					return &chat_entity.Message{ID: 2002, SessionID: 100, Role: "assistant", BlocksJSON: string(data)}, nil
				}).AnyTimes()
			patched := make(chan string, 4)
			rig.message.EXPECT().PatchSubagentState(gomock.Any(), int64(100), "T", gomock.Any()).DoAndReturn(
				func(_ context.Context, _ int64, _ string, mutate func(*transcriptblocks.SubagentStateBlock) bool) (bool, error) {
					if mutate(&card) {
						patched <- card.Status
					}
					return true, nil
				}).AnyTimes()

			resp, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
			require.NoError(t, err)
			runner.waitTurn(t)
			_, err = rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "接着做", Mode: afterMode})
			require.NoError(t, err)

			info := agentruntime.SubagentInfo{TaskID: "t-1", Kind: agentruntime.SubagentKindLocalAgent, Status: "completed", Summary: "late"}
			runner.updates <- agentruntime.SubagentCardUpdate{ToolCallID: "T", Events: []agentruntime.Event{
				agentruntime.SubagentDone{ToolCallID: "T", Info: info},
			}}
			<-looked
			select {
			case <-patched:
				t.Fatal("上一轮还没收尾就写回了")
			case <-time.After(50 * time.Millisecond):
			}

			running := info
			running.Status, running.Summary = "running", ""
			end.events = []agentruntime.Event{
				agentruntime.ToolCall{ID: "T", Name: "Agent", Input: json.RawMessage(`{"subagent_type":"review"}`)},
				agentruntime.SubagentStarted{ToolCallID: "T", Info: running},
				agentruntime.ToolResult{ToolCallID: "T", Content: "started"},
			}
			runner.finish <- end
			runner.waitTurn(t)
			select {
			case status := <-patched:
				assert.Equal(t, "completed", status)
			case <-time.After(5 * time.Second):
				t.Error("下一轮还在跑,卡片没有更新")
			}
			runner.finish <- turnEnd{}
			chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
			close(runner.updates)
			chat_svc.WaitForCardUpdatesForTest(rig.svc)

			reqs := runner.requests()
			require.Len(t, reqs, 2)
			assert.Equal(t, "接着做", reqs[1].UserText)
			assert.Equal(t, []string{"user", "assistant", "user", "assistant"}, rig.roles())
		})
	}
}
