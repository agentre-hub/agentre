package handlers_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/handlers/mock_handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	piagentrt "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/piagent"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// session_queue_test.go 钉住 agentred 的排队消息什么时候在队列里、什么时候算没有送到。线上看到的样子
// 见 internal/daemon/message_queue_integration_test.go。

func entryIDs(ms []wire.QueuedMessage) []string {
	ids := make([]string, 0, len(ms))
	for _, m := range ms {
		ids = append(ids, m.QueuedID)
	}
	return ids
}

// awaitQueue 等到最近推出去的那份队列恰好是 queued 与 undelivered。
func awaitQueue(t *testing.T, notif *recordingOutbound, queued, undelivered []string) {
	t.Helper()
	require.Eventually(t, func() bool {
		last := lastQueue(notif.snapshot())
		return last != nil && slices.Equal(entryIDs(last.Queued), queued) && slices.Equal(entryIDs(last.Undelivered), undelivered)
	}, 2*time.Second, time.Millisecond, "want queued %v undelivered %v, last %+v", queued, undelivered, lastQueue(notif.snapshot()))
}

// everUndelivered 报告有没有哪一份队列说过 id 没有送到。
func everUndelivered(frames []notifyFrame, id string) bool {
	return slices.ContainsFunc(frames, func(f notifyFrame) bool {
		q, ok := f.params.(*wire.MessageQueueFrame)
		return ok && slices.Contains(entryIDs(q.Undelivered), id)
	})
}

func steerRequest(cid, id string) *agentrewire.RuntimeSteerRequest {
	return &agentrewire.RuntimeSteerRequest{ConversationId: cid, QueuedId: id, Text: "text of " + id}
}

// queuedPiRT 是收得下插话的 Pi:插话扣到轮末由 agentred 取走。
type queuedPiRT struct {
	*handoverLeftoverPiRT
	startErr error

	heldMu sync.Mutex
	held   []agentruntime.ConsumedSteer
}

func newQueuedPiRT(sessions ...string) *queuedPiRT {
	rt := &queuedPiRT{}
	rt.handoverLeftoverPiRT = &handoverLeftoverPiRT{
		leftoverPiRT: &leftoverPiRT{
			scriptedPreparedPiRT: newScriptedPreparedPiRT(sessions...),
			drain:                func(int64) []agentruntime.ConsumedSteer { return rt.take() },
			replay:               scriptedTurn{events: make(chan agentruntime.Event), result: &agentruntime.RunResult{}},
		},
		closeEntered: make(chan struct{}), allowClose: make(chan struct{}),
	}
	return rt
}

func (r *queuedPiRT) take() []agentruntime.ConsumedSteer {
	r.heldMu.Lock()
	defer r.heldMu.Unlock()
	held := r.held
	r.held = nil
	return held
}

func (r *queuedPiRT) Steer(_ context.Context, _ int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	r.heldMu.Lock()
	defer r.heldMu.Unlock()
	r.held = append(r.held, req.Consumed())
	return agentruntime.SteerReceipt{Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true}, nil
}

func (r *queuedPiRT) CancelSteer(context.Context, int64, string) (removed []string, err error) {
	for _, st := range r.take() {
		removed = append(removed, st.QueuedID)
	}
	return removed, nil
}

func (r *queuedPiRT) PrepareRun(ctx context.Context, req agentruntime.RunRequest) (piagentrt.PreparedRun, error) {
	run, err := r.handoverLeftoverPiRT.PrepareRun(ctx, req)
	if err != nil || r.startErr == nil {
		return run, err
	}
	return &failingStartPiRun{gatedClosePiRun: run.(*gatedClosePiRun), err: r.startErr}, nil
}

type failingStartPiRun struct {
	*gatedClosePiRun
	err error
}

func (p *failingStartPiRun) Start(context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	return nil, nil, p.err
}

// Given Pi 的一轮还排着一条插话,When 它出错、被停止(跑着时或正交给下一轮时)或没有开起来,Then 那条
// 进「未发送」,在终态帧之前就看得到;停止的应答说出条数,引擎里不留。
func TestSessionQueue_WhenAPiTurnDoesNotEndNormally_ThenWhatItHeldIsUndelivered(t *testing.T) {
	stop := func(t *testing.T, h *handlers.RuntimeHandlers, cid string) {
		res, err := h.Abort(context.Background(), &agentrewire.RuntimeAbortRequest{ConversationId: cid})
		require.NoError(t, err)
		assert.Equal(t, int32(1), res.GetUndelivered())
	}
	for name, end := range map[string]func(t *testing.T, rt *queuedPiRT, h *handlers.RuntimeHandlers, cid string){
		"出错": func(_ *testing.T, rt *queuedPiRT, _ *handlers.RuntimeHandlers, _ string) {
			close(rt.allowClose)
			rt.prepared[0].result.StopErr = errors.New("boom")
			rt.prepared[0].finish()
		},
		"停止": func(t *testing.T, rt *queuedPiRT, h *handlers.RuntimeHandlers, cid string) {
			close(rt.allowClose)
			rt.onAbort = func(bool) (agentruntime.AbortOutcome, error) {
				rt.prepared[0].result.StopErr = agentruntime.ErrAborted
				rt.prepared[0].finish()
				return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindUser}, nil
			}
			stop(t, h, cid)
		},
		"交给下一轮的途中停止": func(t *testing.T, rt *queuedPiRT, h *handlers.RuntimeHandlers, cid string) {
			rt.prepared[0].finish()
			<-rt.closeEntered
			go func() {
				time.Sleep(20 * time.Millisecond)
				close(rt.allowClose)
			}()
			stop(t, h, cid) // 插话已经从引擎里取出来,却没有送给 AI
		},
	} {
		t.Run(name, func(t *testing.T) {
			rt := newQueuedPiRT("pi-session")
			ctx, notif, sess, h := setupRuntimeTestWithSessions(t, rt)
			cid := convID(950)
			startPiTurn(t, h, cid, "generation-950")
			_, err := h.Steer(ctx, steerRequest(cid, "q1"))
			require.NoError(t, err)

			end(t, rt, h, cid)

			waitDone(t, notif, wire.NotifyRunResultDone, 1, "the turn to end")
			frames := notif.snapshot()
			last := lastQueue(frames[:frameIndex(frames, isMethod(wire.NotifyRunResultDone))])
			require.NotNil(t, last)
			assert.Equal(t, []string{"q1"}, entryIDs(last.Undelivered), "终态帧之前就看得到")
			assert.Empty(t, last.Queued)
			assert.Empty(t, rt.take())
			assert.Empty(t, rt.runRequests())
			sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid)+countStep(steps, "fail:"+cid) == 1 })
		})
	}
	t.Run("没有开起来", func(t *testing.T) {
		rt := newQueuedPiRT("pi-session")
		rt.startErr = errors.New("spawn failed")
		close(rt.allowClose)
		ctx, notif, _, h := setupRuntimeTestWithSessions(t, rt)
		cid := convID(951)
		be := engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypePiAgent)}}
		req := &agentrewire.RuntimeRunRequest{ConversationId: cid, PermissionMode: "generation-951", EngineProfile: engineProfileProto(t, be)}
		for range 2 {
			ack, err := h.Run(ctx, req)
			require.NoError(t, err)
			req.ProviderSessionId = ack.GetProviderSessionId()
		}
		_, err := h.Steer(ctx, steerRequest(cid, "q1"))
		require.NoError(t, err)
		_, err = h.Run(ctx, req)
		require.ErrorContains(t, err, "spawn failed")
		awaitQueue(t, notif, []string{}, []string{"q1"})
	})
}

// Given Pi 的一轮正常结束、插话由 agentred 续成下一轮,Then 它一直看得见,直到下一轮的提问写好才离开
// 队列,任何时候都没有说过它没送到。
func TestSessionQueue_WhenAPiTurnHandsItsSteersOn_ThenTheyStayVisibleUntilTheNextTurnOpens(t *testing.T) {
	rt := newQueuedPiRT("pi-session")
	close(rt.allowClose)
	ctx, notif, sess, h := setupRuntimeTestWithSessions(t, rt)
	cid := convID(952)
	startPiTurn(t, h, cid, "generation-952")
	_, err := h.Steer(ctx, steerRequest(cid, "q1"))
	require.NoError(t, err)
	rt.prepared[0].finish()

	waitDone(t, notif, wire.NotifyAutonomousTurnStarted, 1, "the replay turn")
	frames := notif.snapshot()
	atEnd := lastQueue(frames[:frameIndex(frames, isMethod(wire.NotifyRunResultDone))])
	require.NotNil(t, atEnd)
	assert.Equal(t, []string{"q1"}, entryIDs(atEnd.Queued))
	assert.Equal(t, agentruntime.SteerSent, atEnd.Queued[0].State)
	awaitQueue(t, notif, []string{}, []string{})
	assert.False(t, everUndelivered(notif.snapshot(), "q1"))
	close(rt.replay.events)
	sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
}

// Given 引擎停下前交代了一条已经送出(带注记),另一条它没有交代,When 这一轮收场,Then 前者写进对话,
// 只有后者进「未发送」。写不进对话时,读走的那条交还给用户,带注记的仍不算没送到。
func TestSessionQueue_AMessageSettledWithANoteIsNeverUndelivered(t *testing.T) {
	for name, tc := range map[string]struct {
		writeErr error
		left     []string
	}{
		"写进对话":  {nil, []string{"held"}},
		"写不进对话": {errors.New("disk full"), []string{"held", "read"}},
	} {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			tp := mock_handlers.NewMockTranscriptPort(ctrl)
			tp.EXPECT().ReleaseFrames(gomock.Any()).AnyTimes()
			tp.EXPECT().StartTurn(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return(nil, &transcript_entity.Message{ID: 2, SessionID: 5, Role: "assistant", BlocksJSON: "[]"}, nil)
			tp.EXPECT().AllocateFrameSeqs(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errors.New("frames not under test")).AnyTimes()
			tp.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			tp.EXPECT().FinishTurn(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			tp.EXPECT().SegmentTurn(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil, tc.writeErr).AnyTimes()
			var written []string
			tp.EXPECT().AppendUserMessages(gomock.Any(), int64(5), gomock.Any()).
				DoAndReturn(func(_ context.Context, _ int64, steers []handlers.SteerRow) ([]*transcript_entity.Message, error) {
					for _, st := range steers {
						written = append(written, st.QueuedID)
					}
					return nil, tc.writeErr
				})
			turns := newScriptedTurns(1)
			notif, sess := newRecordingOutbound(), newRecordingSessions()
			rt := &fullRT{runFn: turns.run}
			h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
				NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess, Transcript: tp,
				RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
			})
			cid := convID(953)
			runWithRT(t, h, context.Background(), cid)
			for _, id := range []string{"noted", "read", "held"} {
				_, err := h.Steer(context.Background(), steerRequest(cid, id))
				require.NoError(t, err)
			}
			events := turns.turns[0].events
			events <- agentruntime.TextDelta{Text: "answer"}
			events <- agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{
				{QueuedID: "noted", Text: "text of noted", Note: agentruntime.SteerNoteSentBeforeStop}, {QueuedID: "read", Text: "text of read"},
			}}
			turns.turns[0].result.StopErr = agentruntime.ErrAborted
			close(events)

			waitDone(t, notif, wire.NotifyRunResultDone, 1, "the turn to end")
			awaitQueue(t, notif, []string{}, tc.left)
			assert.Equal(t, []string{"noted", "read"}, written)
			assert.False(t, everUndelivered(notif.snapshot(), "noted"))
		})
	}
}

// Given 一轮跑在一条连接上,When 插话与停止来自另一条连接,Then 两边说的是同一份队列。
func TestSessionQueue_IsSharedAcrossConnections(t *testing.T) {
	turns := newScriptedTurns(1)
	rt := &fullRT{runFn: turns.run, abortOutcome: agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindUser}}
	rt.abortFn = func() { close(turns.turns[0].events) }
	notif, sess := newRecordingOutbound(), newRecordingSessions()
	deps := handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess, Queue: handlers.NewSessionQueue(notif.notifierFor),
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
	}
	first, second := handlers.NewRuntimeHandlersForTest(t, deps), handlers.NewRuntimeHandlersForTest(t, deps)
	cid := convID(954)
	runWithRT(t, first, context.Background(), cid)
	second.Adopt(context.Background(), cid, engine_profile_entity.TypeClaudeCode)
	_, err := second.Steer(context.Background(), steerRequest(cid, "q1"))
	require.NoError(t, err)
	_, err = first.Steer(context.Background(), steerRequest(cid, "q1"))
	require.Error(t, err, "同一个编号不能再用")

	res, err := second.Abort(context.Background(), &agentrewire.RuntimeAbortRequest{ConversationId: cid})
	require.NoError(t, err)
	assert.Equal(t, int32(1), res.GetUndelivered())
	awaitQueue(t, notif, []string{}, []string{"q1"})
}

// Given 有对端在消息变成「未发送」的当下就把它领走,When 停止,Then 应答的条数照样把它算在内。
func TestSessionQueue_AnAbortCountsWhatWasClaimedAtOnce(t *testing.T) {
	turns := newScriptedTurns(1)
	rt := &fullRT{runFn: turns.run, abortOutcome: agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindUser}}
	rt.abortFn = func() { close(turns.turns[0].events) }
	notif, sess := newRecordingOutbound(), newRecordingSessions()
	queue := handlers.NewSessionQueue(notif.notifierFor)
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess, Queue: queue,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
	})
	cid := convID(956)
	runWithRT(t, h, context.Background(), cid)
	for _, id := range []string{"q1", "q2"} {
		_, err := h.Steer(context.Background(), steerRequest(cid, id))
		require.NoError(t, err)
	}
	queue.ClaimAtOnceForTest(cid)

	res, err := h.Abort(context.Background(), &agentrewire.RuntimeAbortRequest{ConversationId: cid})
	require.NoError(t, err)
	assert.Equal(t, int32(2), res.GetUndelivered())
	awaitQueue(t, notif, []string{}, []string{})
}

// Given 停止什么都没停下(过期的轮 token),或停了却迟迟不收场,Then 排着的原样不动,应答也不一直等。
func TestSessionQueue_AnAbortThatEndsNothingLeavesTheQueue(t *testing.T) {
	for name, kind := range map[string]agentruntime.TurnKind{"过期的 token": agentruntime.TurnKindNone, "迟迟不收场": agentruntime.TurnKindUser} {
		t.Run(name, func(t *testing.T) {
			rt := &fullRT{abortOutcome: agentruntime.AbortOutcome{TurnKind: kind}}
			_, notif, h, live := runtimeWithLiveSession(t, rt, 955)
			defer close(live)
			cid := convID(955)
			_, err := h.Steer(context.Background(), steerRequest(cid, "q1"))
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			res, err := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: cid, TurnToken: 9})
			require.NoError(t, err)
			assert.Zero(t, res.GetUndelivered())
			assert.Equal(t, kind == agentruntime.TurnKindNone, ctx.Err() == nil, "什么都没停下时不等")
			awaitQueue(t, notif, []string{"q1"}, []string{})
		})
	}
}

// hostOpensRT 不会自己为排着的插话另开一轮。
type hostOpensRT struct {
	bareRT
	events chan agentruntime.Event
	errs   []error
}

func (r *hostOpensRT) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	return r.events, &agentruntime.RunResult{}, nil
}

func (r *hostOpensRT) Steer(context.Context, int64, agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	err := r.errs[0]
	r.errs = r.errs[1:]
	return agentruntime.SteerReceipt{}, err
}

// Given 引擎不会自己开下一轮、已经排着一条,When 又来一条时引擎说没有在跑的一轮,Then 立刻如实回答,
// 不去等占着会话的那一轮:它不会因此让开。没给编号的由 agentred 造一个。
func TestSessionQueue_ARefusalIsAnsweredWithoutWaitingForTheTurn(t *testing.T) {
	rt := &hostOpensRT{events: make(chan agentruntime.Event), errs: []error{nil, agentruntime.ErrNoActiveTurn}}
	_, notif, _, h := setupRuntimeTestWithSessions(t, rt)
	defer close(rt.events)
	cid := convID(956)
	runWithRT(t, h, context.Background(), cid)
	res, err := h.Steer(context.Background(), &agentrewire.RuntimeSteerRequest{ConversationId: cid, Text: "没有编号"})
	require.NoError(t, err)
	require.NotEmpty(t, res.GetQueuedId())
	awaitQueue(t, notif, []string{res.GetQueuedId()}, []string{})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err = h.Steer(ctx, steerRequest(cid, "q2"))
	require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
	require.NoError(t, ctx.Err())
	awaitQueue(t, notif, []string{res.GetQueuedId()}, []string{})
}

// Given 等着引擎开下一轮时被停止、排着的已经算没送到,When 引擎其实刚为它开了一轮,Then 它写进对话,
// 不再留在「未发送」里。
func TestSessionQueue_AnEngineTurnThatArrivesLateTakesItsMessageBack(t *testing.T) {
	rig := newQueuedRig(t, 957, "q1")
	rig.endTurn(0, nil)
	rig.awaiting()
	rig.set(func() { rig.rt.abortErr = agentruntime.ErrNoActiveTurn })
	res, err := rig.h.Abort(context.Background(), &agentrewire.RuntimeAbortRequest{ConversationId: rig.cid})
	require.NoError(t, err)
	assert.Equal(t, int32(1), res.GetUndelivered())
	awaitQueue(t, rig.notif, []string{}, []string{"q1"})

	events, _ := rig.open("q1")
	close(events)
	rig.waitFrame(wire.NotifyAutonomousTurnDone)
	awaitQueue(t, rig.notif, []string{}, []string{})
}

// Given 引擎为排着的插话自己开了一轮,Then 开轮之后它离开队列,任何时候都没有说过它没送到。
func TestSessionQueue_AnEngineOpenedTurnTakesItsMessages(t *testing.T) {
	rig := newQueuedRig(t, 958, "q1", "q2")
	awaitQueue(t, rig.notif, []string{"q1", "q2"}, []string{})
	rig.endTurn(0, nil)
	rig.awaiting()
	events, _ := rig.open("q1")
	rig.waitFrame(wire.NotifyAutonomousTurnStarted)
	awaitQueue(t, rig.notif, []string{"q2"}, []string{})
	events <- agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{{QueuedID: "q2", Text: "q2"}}}
	close(events)
	awaitQueue(t, rig.notif, []string{}, []string{})
	assert.False(t, everUndelivered(rig.notif.snapshot(), "q1") || everUndelivered(rig.notif.snapshot(), "q2"))
	rig.finished(1)
}

// Given 一条会话的队列在许多 goroutine 上同时变,对端又随时接管,Then 推出去的每一份都不比前一份旧,
// 最后一份就是此刻的样子。
func TestSessionQueue_PushesInOrderUnderConcurrentChanges(t *testing.T) {
	notif := newRecordingOutbound()
	q := handlers.NewSessionQueue(notif.notifierFor)
	cid := convID(959)
	q.SendCurrent("", cid)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for j := range 20 {
				id := string(rune('a'+i)) + string(rune('a'+j))
				q.AcceptForTest(cid, turnhandover.Message{ID: id})
				if j%5 == 0 {
					q.SendCurrent("", cid)
				}
				if j%2 == 0 {
					q.WithdrawForTest(cid, id)
				}
			}
		})
	}
	wg.Wait()
	want := q.SnapshotForTest(cid)
	require.Len(t, want.Queued, 80)
	require.Eventually(t, func() bool { return len(lastQueue(notif.snapshot()).Queued) == 80 }, 2*time.Second, time.Millisecond)
	q.SendCurrent("", cid)
	var revision uint64
	for _, f := range notif.snapshot() {
		frame := f.params.(*wire.MessageQueueFrame)
		require.GreaterOrEqual(t, frame.Revision, revision)
		revision = frame.Revision
	}
	last := lastQueue(notif.snapshot())
	for i, e := range want.Queued {
		assert.Equal(t, e.ID, last.Queued[i].QueuedID)
	}
}
