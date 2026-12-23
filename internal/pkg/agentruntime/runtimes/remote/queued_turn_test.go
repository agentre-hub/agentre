package remote

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
)

// Given agentred 上的引擎为排队消息开了一轮，When 它开始、结束，
// Then 桌面端认得出这一轮此刻开着，收尾时拿得到它的分叉锚点。后台任务的一轮不算。
func TestQueuedTurn_OpenUntilDoneAndCarriesItsAnchor(t *testing.T) {
	conn := restartConn([]wire.SessionSummary{idleSummary(rigSessionID, 3, nil)}, nil)
	rt, _, _ := newRestartRuntime(t, conn, 3)
	turns := rt.AutonomousTurns(rigSessionID)
	cid := convOf(rigSessionID)
	assert.False(t, rt.QueuedTurnOpen(rigSessionID))

	conn.deliver(t, wire.NotifyAutonomousTurnStarted, wire.AutonomousTurnStartedFrame{ConversationID: cid, Trigger: "background_task"})
	assert.False(t, rt.QueuedTurnOpen(rigSessionID))
	conn.deliver(t, wire.NotifyAutonomousTurnDone, wire.RunResultDoneFrame{ConversationID: cid})
	<-turns

	conn.deliver(t, wire.NotifyAutonomousTurnStarted, wire.AutonomousTurnStartedFrame{
		ConversationID: cid, Trigger: "queued_message", Queued: []agentruntime.ConsumedSteer{{QueuedID: "q", Text: "A"}},
	})
	assert.True(t, rt.QueuedTurnOpen(rigSessionID))
	conn.deliver(t, wire.NotifyAutonomousTurnDone, wire.RunResultDoneFrame{ConversationID: cid, UserAnchor: "anchor"})
	assert.False(t, rt.QueuedTurnOpen(rigSessionID))
	turn := <-turns
	for range turn.Events {
	}
	assert.Equal(t, "anchor", turn.Result.UserAnchor)
}

func TestSessionInTurn_AsksTheDaemon(t *testing.T) {
	running := idleSummary(rigSessionID, 3, nil)
	running.LifecycleState = wire.SessionLifecycleRunning
	for want, summary := range map[bool]wire.SessionSummary{true: running, false: idleSummary(rigSessionID, 3, nil)} {
		rt, _, _ := newRestartRuntime(t, restartConn([]wire.SessionSummary{summary}, nil), 3)
		got, err := rt.SessionInTurn(context.Background(), rigSessionID)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}

	conn := restartConn(nil, nil)
	conn.onCall = func(string, any, any) error { return errors.New("connection lost") }
	rt, _, _ := newRestartRuntime(t, conn, 3)
	_, err := rt.SessionInTurn(context.Background(), rigSessionID)
	assert.Error(t, err)
}
