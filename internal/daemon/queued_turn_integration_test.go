package daemon

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
)

// queuedTurnRunner 自己管插话：收下之后由用例决定什么时候为它们另开一轮。
type queuedTurnRunner struct {
	first chan agentruntime.Event
	turns chan agentruntime.AutonomousTurn

	mu    sync.Mutex
	inbox []agentruntime.ConsumedSteer
}

func (*queuedTurnRunner) Capabilities() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{capability.CapImageInput: true}}
}

func (r *queuedTurnRunner) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	return r.first, &agentruntime.RunResult{}, nil
}

func (r *queuedTurnRunner) AutonomousTurns(int64) <-chan agentruntime.AutonomousTurn { return r.turns }

func (r *queuedTurnRunner) Steer(_ context.Context, _ int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.inbox = append(r.inbox, req.Consumed())
	return agentruntime.SteerReceipt{State: agentruntime.SteerAfterTurn}, nil
}

// Given agentred 上的引擎为两条排着的插话开了一轮，其中一条到它开口之前才报告读走，
// Then 桌面端先看到上一轮结束、紧接着看到这一轮，中间会话一直在跑；agentred 的转录里是一行提问
// 一行回复，图片与来源都在；重连补齐读到的是同一份。
func TestIntegration_QueuedTurn_IsOneUserTurnLiveAndOnReplay(t *testing.T) {
	const sid = int64(811)
	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
	engine := &queuedTurnRunner{first: make(chan agentruntime.Event, 4), turns: make(chan agentruntime.AutonomousTurn, 1)}
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, engine))
	t.Cleanup(func() { close(engine.turns) })
	turns := rig.runner.AutonomousTurns(sid)
	events, _ := rig.startRun(t, sid)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	require.NoError(t, steerErr(rig.runner.Steer(ctx, sid, agentruntime.SteerRequest{
		QueuedID: "q1", Text: "看图", Blocks: []blocks.ContentBlock{blocks.TextBlock{Text: "看图"}, shotBlock()},
	})))
	require.NoError(t, steerErr(rig.runner.Steer(ctx, sid, agentruntime.SteerRequest{QueuedID: "q2", Text: "还有"})))
	engine.first <- agentruntime.TextDelta{Text: "first answer"}
	close(engine.first)
	assert.Eventually(t, func() bool {
		rows := daemonMessages(t, rig.d, convID(sid))
		return len(rows) == 2 && rows[1].BlocksJSON == `[{"type":"text","data":{"text":"first answer"}}]`
	}, 5*time.Second, 10*time.Millisecond, "等的时候上一轮的回答已经在库里")
	inTurn, err := rig.runner.SessionInTurn(ctx, sid)
	require.NoError(t, err)
	assert.True(t, inTurn, "等引擎开下一轮的会话还在跑")

	queued := make(chan agentruntime.Event, 4)
	engine.turns <- agentruntime.AutonomousTurn{
		Events: queued, Result: &agentruntime.RunResult{UserAnchor: "anchor"}, Trigger: "queued_message", Queued: engine.inbox[:1],
	}
	drainRuntimeEvents(t, events, 5*time.Second)
	var turn agentruntime.AutonomousTurn
	select {
	case turn = <-turns:
	case <-time.After(5 * time.Second):
		t.Fatal("桌面端没有看到引擎开的那一轮")
	}
	require.Len(t, turn.Queued, 1)
	assert.Equal(t, "q1", turn.Queued[0].QueuedID)
	assert.Equal(t, rigDeviceFingerprint, turn.Queued[0].SourcePeer)

	queued <- agentruntime.SteerConsumed{Steers: engine.inbox[1:]}
	queued <- agentruntime.TextDelta{Text: "both"}
	close(queued)
	live := userTurn(drainRuntimeEvents(t, turn.Events, 5*time.Second))
	want := []any{"user:看图", "image", "user:还有", "text:both"}
	assert.Equal(t, want, live)
	assert.Equal(t, "anchor", turn.Result.UserAnchor)

	var rows []*transcript_entity.Message
	require.Eventually(t, func() bool {
		rows = daemonMessages(t, rig.d, convID(sid))
		return len(rows) == 4 && rows[3].BlocksJSON == `[{"type":"text","data":{"text":"both"}}]`
	}, 5*time.Second, 10*time.Millisecond, daemonRoleSummary(rows))
	assert.Equal(t, `[{"type":"text","data":{`+peerStamped+`,"text":"看图"}},`+storedShot+`,{"type":"text","data":{`+peerStamped+`,"text":"还有"}}]`,
		rows[2].BlocksJSON)
	require.Eventually(t, func() bool {
		inTurn, err := rig.runner.SessionInTurn(ctx, sid)
		return err == nil && !inTurn
	}, 5*time.Second, 10*time.Millisecond)

	var page wire.SessionPullResult
	require.NoError(t, callRig(t, rig.connectSameDevice(t), wire.MethodSessionPull,
		wire.SessionPullParams{ConversationID: convID(sid), Limit: 100}, &page))
	var replayed []agentruntime.Event
	for _, n := range page.Notifications {
		var frame wire.EventFrame
		if n.Method == wire.NotifyEvent {
			require.NoError(t, json.Unmarshal(n.Params.([]byte), &frame))
			replayed = append(replayed, frame.Event)
		}
	}
	assert.Equal(t, append([]any{"user:hi", "text:first answer"}, want...), userTurn(replayed))
}

// userTurn 只留下一轮里的提问、图片与正文。
func userTurn(events []agentruntime.Event) []any {
	var out []any
	for _, ev := range events {
		switch e := ev.(type) {
		case agentruntime.UserMessageEvent:
			out = append(out, "user:"+e.Text)
		case agentruntime.ImageBlockEvent:
			out = append(out, "image")
		case agentruntime.TextDelta:
			out = append(out, "text:"+e.Text)
		}
	}
	return out
}
