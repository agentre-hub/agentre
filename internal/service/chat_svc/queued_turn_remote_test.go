package chat_svc

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
)

var _ remoteTurns = (*remote.Runtime)(nil)

// remoteEngineStub 是在 agentred 上执行的 runtime：引擎在那边开轮次，这边问得到它是否还在跑。
type remoteEngineStub struct {
	mu      sync.Mutex
	inTurn  bool
	askErr  error
	opening bool
	asked   int
}

func (*remoteEngineStub) Capabilities() capability.Capabilities { return capability.Capabilities{} }
func (*remoteEngineStub) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	return nil, nil, errors.New("not used")
}
func (*remoteEngineStub) AutonomousTurns(int64) <-chan agentruntime.AutonomousTurn { return nil }

func (r *remoteEngineStub) QueuedTurnOpen(int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.opening
}

func (r *remoteEngineStub) SessionInTurn(context.Context, int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked++
	return r.inTurn, r.askErr
}

// Given 会话在 agentred 上执行，When 那边的引擎为排队消息开了一轮，
// Then 桌面端从持久帧认回同一行提问：图片、来源都在，之后送达的接在它后面；锚点落在这一行上。
func TestQueuedTurn_RemoteRowsComeFromTheDurableFrames(t *testing.T) {
	rig := newRemoteRowsRig(t)
	rig.sess.TitleSource = chat_entity.TitleSourceCustom
	db.SetDefault(db.Ctx(rig.ctx))
	for name, open := range map[string]func(q *queuedTurn){
		"独立一轮": func(q *queuedTurn) {
			next := &leftoverTurn{svc: rig.svc, sess: rig.sess, be: rig.be, runner: q.runner, engine: q}
			require.True(t, next.begin(rig.ctx))
			next.run(rig.ctx, rig.ctx)
		},
		"用户的下一轮已在排队": func(q *queuedTurn) { rig.svc.driveUnseatedTurn(q) },
	} {
		t.Run(name, func(t *testing.T) {
			rig.rows = nil
			open(&queuedTurn{
				svc: rig.svc, sessionID: 100, be: rig.be, runner: &remoteEngineStub{}, releaseProcess: func() {},
				previews: make(chan agentruntime.Event),
				at: agentruntime.AutonomousTurn{
					Trigger: "queued_message", Result: &agentruntime.RunResult{UserAnchor: "anchor"},
					Queued: []agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "看图", SourcePeer: phone}},
					Events: closedEvents(
						agentruntime.UserMessageEvent{Text: "看图", SourceDevice: phone}, durableImage(1),
						agentruntime.UserMessageEvent{Text: "还有这张", SourceDevice: phone}, durableImage(2),
						agentruntime.TextDelta{Text: "answer"}, agentruntime.Done{},
						agentruntime.UserMessageEvent{Text: "插一句", SourceDevice: phone}, agentruntime.TextDelta{Text: "more"},
					),
				},
			})
			assert.Equal(t, []remoteRow{
				{role: "user", text: "看图\n\n还有这张", images: []string{pngURL1, pngURL2}, source: phone},
				{role: "assistant", text: "answer"},
				{role: "user", text: "插一句", source: phone},
				{role: "assistant", text: "more"},
			}, rig.projected(t))
			for _, row := range rig.rows {
				assert.Empty(t, row.TurnTrigger)
			}
			assert.Equal(t, "anchor", rig.updated[rig.rows[0].ID].ForkAnchor)
			assert.Equal(t, rig.rows[0].BlocksJSON, rig.updated[rig.rows[0].ID].BlocksJSON, "写锚点不能冲掉后来补上的内容")
		})
	}
}

// Given 引擎为排队消息开的一轮跑在断线期间，When 重连补齐把它的持久帧重放回来，
// Then 落下的是同一轮：同一行提问、没有空回复，锚点也在，排队条收掉。
func TestQueuedTurn_ReplayedAfterReconnect(t *testing.T) {
	rig := newRemoteRowsRig(t)
	rig.svc.turnHandover.Accept(100, turnhandover.Message{ID: "q1", Text: "看图"})
	rig.svc.driveAutonomousTurn(rig.ctx, 100, rig.be, agentruntime.AutonomousTurn{
		Trigger: remote.TriggerCatchUp, Result: &agentruntime.RunResult{UserAnchor: "anchor"},
		Events: closedEvents(
			agentruntime.UserMessageEvent{Text: "看图", SourceDevice: phone}, durableImage(1),
			agentruntime.UserMessageEvent{Text: "还有这张", SourceDevice: phone}, durableImage(2),
			agentruntime.TextDelta{Text: "answer"}, agentruntime.Done{},
		),
	})
	assert.Equal(t, []remoteRow{
		{role: "user", text: "看图\n\n还有这张", images: []string{pngURL1, pngURL2}, source: phone},
		{role: "assistant", text: "answer"},
	}, rig.projected(t))
	assert.Equal(t, "anchor", rig.updated[rig.rows[0].ID].ForkAnchor)
	assert.Empty(t, rig.svc.turnHandover.Owed(100))
	var ids []string
	for _, ev := range rig.emitter.events {
		if ev.Kind == StreamAutonomousStarted {
			ids = ev.QueuedIDs
		}
	}
	assert.Equal(t, []string{"q1"}, ids)
}

// Given 与 agentred 断开时还排着一条，本机只能先当「未发送」交还给用户，
// When agentred 其实照样送达了它、重连之后补齐回来，Then 界面知道它已经取走，不会再留着让人重发。
func TestQueuedTurn_LostConnectionStillRecognisesWhatWasDelivered(t *testing.T) {
	assertRecognised := func(t *testing.T, rig *remoteRowsRig) {
		t.Helper()
		assert.Empty(t, rig.svc.turnHandover.Owed(100), "断开之后会话不等它")
		assert.Empty(t, rig.svc.turnHandover.Snapshot(100).Undelivered, "不知道送没送到，不算未发送")
		rig.svc.driveAutonomousTurn(rig.ctx, 100, rig.be, agentruntime.AutonomousTurn{
			Trigger: remote.TriggerCatchUp, Result: &agentruntime.RunResult{},
			Events: closedEvents(agentruntime.UserMessageEvent{Text: "排着的"}, agentruntime.TextDelta{Text: "answer"}, agentruntime.Done{}),
		})
		var ids []string
		for _, ev := range rig.emitter.events {
			if ev.Kind == StreamAutonomousStarted {
				ids = ev.QueuedIDs
			}
		}
		assert.Equal(t, []string{"q1"}, ids)
	}
	t.Run("一轮跑到一半断开", func(t *testing.T) {
		rig := newRemoteRowsRig(t)
		rig.be.DeviceFingerprint = "sha256:remote"
		rig.svc.turnHandover.Accept(100, turnhandover.Message{ID: "q1", Text: "排着的"})
		tr := rig.newTurn()
		tr.result = &agentruntime.RunResult{StopErr: remote.ErrDaemonDisconnected}
		tr.finalize(rig.ctx)
		assertRecognised(t, rig)
	})
	t.Run("等下一轮时断开", func(t *testing.T) {
		rig := newRemoteRowsRig(t)
		rig.be.DeviceFingerprint = "sha256:remote"
		rig.svc.turnHandover.Accept(100, turnhandover.Message{ID: "q1", Text: "排着的"})
		seat := rig.svc.turnHandover.Begin(100)
		seat.Over()
		_, outcome := rig.svc.awaitQueuedTurn(rig.ctx, seat, rig.sess, &remoteEngineStub{askErr: errors.New("connection lost")}, nil, nil)
		assert.Equal(t, turnhandover.EngineGone, outcome)
		seat.End()
		assertRecognised(t, rig)
	})
}

// Given 桌面端收下的消息还没有下落，When 会话在 agentred 上的那一轮结束，
// Then 只有 agentred 说还在跑时才等；它说跑完了，消息就交还给用户。
func TestQueuedTurn_RemoteWaitFollowsWhatTheDaemonSays(t *testing.T) {
	for name, tc := range map[string]struct {
		engine *remoteEngineStub
		want   turnhandover.Outcome
	}{
		"已经跑完": {&remoteEngineStub{}, turnhandover.EngineGone},
		"问不到":  {&remoteEngineStub{askErr: errors.New("connection lost")}, turnhandover.EngineGone},
	} {
		t.Run(name, func(t *testing.T) {
			rig := newRemoteRowsRig(t)
			defer rig.svc.turnHandover.Watch(100)()
			rig.svc.turnHandover.Accept(100, turnhandover.Message{ID: "q1", Text: "A"})
			seat := rig.svc.turnHandover.Begin(100)
			seat.Over()
			_, outcome := rig.svc.awaitQueuedTurn(rig.ctx, seat, rig.sess, tc.engine, nil, nil)
			assert.Equal(t, tc.want, outcome)
			assert.Empty(t, rig.svc.turnHandover.Owed(100))
		})
	}

	t.Run("还在跑，开了下一轮", func(t *testing.T) {
		rig := newRemoteRowsRig(t)
		closed := rig.svc.turnHandover.Watch(100)
		defer closed()
		rig.svc.turnHandover.Accept(100, turnhandover.Message{ID: "q1", Text: "A"})
		seat := rig.svc.turnHandover.Begin(100)
		seat.Over()
		engine := &remoteEngineStub{inTurn: true}
		go func() {
			assert.Eventually(t, func() bool { return rig.svc.turnHandover.Waiting(100) }, time.Second, time.Millisecond)
			rig.svc.turnHandover.Offer(100, &queuedTurn{sessionID: 100}, "q1")
		}()
		q, outcome := rig.svc.awaitQueuedTurn(rig.ctx, seat, rig.sess, engine, nil, nil)
		require.Equal(t, turnhandover.Opened, outcome)
		assert.Equal(t, int64(100), q.sessionID)
	})

	t.Run("连接断了", func(t *testing.T) {
		rig := newRemoteRowsRig(t)
		closed := rig.svc.turnHandover.Watch(100)
		rig.svc.turnHandover.Accept(100, turnhandover.Message{ID: "q1", Text: "A"})
		seat := rig.svc.turnHandover.Begin(100)
		seat.Over()
		go func() {
			assert.Eventually(t, func() bool { return rig.svc.turnHandover.Waiting(100) }, time.Second, time.Millisecond)
			closed()
		}()
		_, outcome := rig.svc.awaitQueuedTurn(rig.ctx, seat, rig.sess, &remoteEngineStub{inTurn: true}, nil, nil)
		assert.Equal(t, turnhandover.EngineGone, outcome)
	})
}

// Given 「已取走」的预览帧丢在重连里，When 那一行的持久帧到来，
// Then 排队条照样收掉，会话也不再等它。
func TestTurnRun_DurableRowSettlesAMessageWhoseReceiptWasLost(t *testing.T) {
	rig := newRemoteRowsRig(t)
	rig.svc.turnHandover.Accept(100, turnhandover.Message{ID: "q1", Text: "插一句"})
	rig.newTurn().applyDurable(rig.ctx, agentruntime.UserMessageEvent{Text: "插一句", SourceDevice: phone})
	assert.Empty(t, rig.svc.turnHandover.Owed(100))
	last := rig.emitter.events[len(rig.emitter.events)-1]
	assert.Equal(t, StreamSteerConsumed, last.Kind)
	assert.Equal(t, []string{"q1"}, last.QueuedIDs)
}
