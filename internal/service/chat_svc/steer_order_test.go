package chat_svc_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// startingRunner 的一轮还在起步：第一条消息要等引擎接下这一轮才有去处。
type startingRunner struct {
	*queueRunner
	asked chan string
	began chan struct{}
}

func (r *startingRunner) Steer(ctx context.Context, sid int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	r.asked <- req.Text
	if req.Text == "BANANA" {
		<-r.began
	}
	return r.queueRunner.Steer(ctx, sid, req)
}

// Given 一轮还在起步，第一条消息正等着引擎接下它，When 后面又发来两条，
// Then 引擎按发出的先后收到它们，下一轮里也是这个先后：后到的不会趁前一条等着时越过它。
func TestEnqueue_MessagesReachTheEngineInTheOrderTheyWereSent(t *testing.T) {
	runner := &startingRunner{queueRunner: newQueueRunner(), asked: make(chan string, 3), began: make(chan struct{})}
	rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, runner)
	resp, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
	require.NoError(t, err)
	runner.waitTurn(t)

	accepted := make(chan error, 3)
	for _, text := range []string{"BANANA", "CHERRY", "DATE"} {
		go func() {
			_, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: text})
			accepted <- err
		}()
		time.Sleep(50 * time.Millisecond) // 用户一条接一条地发
	}
	close(runner.began)
	for range 3 {
		require.NoError(t, <-accepted)
	}
	assert.Equal(t, []string{"BANANA", "CHERRY", "DATE"}, []string{<-runner.asked, <-runner.asked, <-runner.asked})

	runner.finish <- turnEnd{}
	runner.waitTurn(t)
	runner.finish <- turnEnd{}
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
	assert.Equal(t, "BANANA\n\nCHERRY\n\nDATE", runner.requests()[1].UserText)
}
