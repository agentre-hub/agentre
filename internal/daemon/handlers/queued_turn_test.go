package handlers_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// queued_turn_test.go 钉住 agentred 上「引擎为排着的插话自己开的一轮」：它接在上一轮后面，会话
// 中途不落回 idle，插话、停止照常找得到它；等它的会话总放得开。

// queuedRig 是一个自己管插话队列的引擎，和它在 agentred 上跑着的第一轮。
type queuedRig struct {
	t     *testing.T
	rt    *fullRT
	h     *handlers.RuntimeHandlers
	notif *recordingOutbound
	sess  *recordingSessions
	turns *scriptedTurns
	opens chan agentruntime.AutonomousTurn
	cid   string
	// kept 为真时引擎撤不回任何一条，也不说是哪几条：它们已经随停下的一轮作废了。
	kept bool
	// cancelErr 非 nil 时撤回失败：引擎里还剩什么没人知道。
	cancelErr error
	held      []string
	exitOnce  sync.Once
}

func newQueuedRig(t *testing.T, seq int64, queued ...string) *queuedRig {
	t.Helper()
	rig := &queuedRig{
		t: t, turns: newScriptedTurns(2), opens: make(chan agentruntime.AutonomousTurn, 4), cid: convID(seq), held: queued,
	}
	rig.rt = &fullRT{
		runFn:  rig.turns.run,
		autoFn: func(int64) <-chan agentruntime.AutonomousTurn { return rig.opens },
		cancelSteerFn: func(_ int64, id string) ([]string, error) {
			if rig.kept || rig.cancelErr != nil {
				return nil, rig.cancelErr
			}
			var removed []string
			rig.held = slices.DeleteFunc(rig.held, func(q string) bool {
				if id != "" && id != q {
					return false
				}
				removed = append(removed, q)
				return true
			})
			return removed, nil
		},
	}
	rig.notif, rig.sess = newRecordingOutbound(), newRecordingSessions()
	rig.h = handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: rig.notif.notifierFor, Sessions: rig.sess, SessionQuery: rig.sess,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rig.rt },
	})
	t.Cleanup(rig.exit)
	runWithRT(t, rig.h, context.Background(), rig.cid)
	for _, id := range queued {
		_, err := rig.h.Steer(context.Background(), &agentrewire.RuntimeSteerRequest{ConversationId: rig.cid, QueuedId: id, Text: id})
		require.NoError(t, err)
	}
	return rig
}

// exit 让引擎的进程退出。
func (r *queuedRig) exit() { r.exitOnce.Do(func() { close(r.opens) }) }

// endTurn 让第 i 次 Run 的那一轮收场。
func (r *queuedRig) endTurn(i int, stopErr error) {
	r.turns.turns[i].result.StopErr = stopErr
	r.turns.turns[i].events <- agentruntime.TextDelta{Text: "answer"}
	close(r.turns.turns[i].events)
}

func (r *queuedRig) awaiting() {
	r.t.Helper()
	require.Eventually(r.t, func() bool { return r.h.AwaitingQueuedTurnForTest(r.cid) }, 2*time.Second, time.Millisecond)
	assert.Zero(r.t, countStep(r.sess.steps(), "finish:"+r.cid))
	assert.Negative(r.t, frameIndex(r.notif.snapshot(), isMethod(wire.NotifyRunResultDone)), "终态等下一轮开了再发")
}

func (r *queuedRig) open(ids ...string) (chan<- agentruntime.Event, *agentruntime.RunResult) {
	events, result := make(chan agentruntime.Event, 4), &agentruntime.RunResult{}
	queued := make([]agentruntime.ConsumedSteer, 0, len(ids))
	for _, id := range ids {
		queued = append(queued, agentruntime.ConsumedSteer{QueuedID: id, Text: id})
	}
	r.opens <- agentruntime.AutonomousTurn{Events: events, Result: result, Trigger: "queued_message", Queued: queued}
	return events, result
}

func (r *queuedRig) waitFrame(method string) []notifyFrame {
	r.t.Helper()
	return r.notif.waitFramesUntil(r.t, func(frames []notifyFrame) bool { return frameIndex(frames, isMethod(method)) >= 0 },
		func() string { return method })
}

// set 改引擎的状态;它的方法都在 rt.mu 下读。
func (r *queuedRig) set(fn func()) {
	r.rt.mu.Lock()
	defer r.rt.mu.Unlock()
	fn()
}

func (r *queuedRig) stillHeld() (held []string) {
	r.set(func() { held = slices.Clone(r.held) })
	return held
}

func (r *queuedRig) finished(times int) {
	r.t.Helper()
	r.sess.waitFor(r.t, func(steps []string) bool { return countStep(steps, "finish:"+r.cid) == times })
}

func TestQueuedTurn_FollowsTheTurnThatHeldItWithoutAGap(t *testing.T) {
	rig := newQueuedRig(t, 701, "q1", "q2")
	rig.endTurn(0, nil)
	rig.awaiting()

	events, result := rig.open("q1", "q2")
	frames := rig.waitFrame(wire.NotifyAutonomousTurnStarted)
	done, started := frameIndex(frames, isMethod(wire.NotifyRunResultDone)), frameIndex(frames, isMethod(wire.NotifyAutonomousTurnStarted))
	require.Greater(t, started, done)
	require.GreaterOrEqual(t, done, 0)
	assert.Len(t, frames[started].params.(*wire.AutonomousTurnStartedFrame).Queued, 2)
	assert.Zero(t, countStep(rig.sess.steps(), "finish:"+rig.cid))

	// 与任何一轮一样：插得进话、停得下来，停下之后按停止收场。
	require.Eventually(t, func() bool {
		_, err := rig.h.Steer(context.Background(), &agentrewire.RuntimeSteerRequest{ConversationId: rig.cid, QueuedId: "q3", Text: "q3"})
		return err == nil
	}, 2*time.Second, time.Millisecond)
	rig.set(func() {
		rig.held = []string{"q3"}
		rig.rt.abortOutcome = agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindAutonomous}
	})
	_, err := rig.h.Abort(context.Background(), &agentrewire.RuntimeAbortRequest{ConversationId: rig.cid})
	require.NoError(t, err)
	result.StopErr, result.UserAnchor = errors.New("interrupted"), "anchor"
	events <- agentruntime.TextDelta{Text: "half"}
	close(events)
	frames = rig.waitFrame(wire.NotifyAutonomousTurnDone)
	frame := frames[frameIndex(frames, isMethod(wire.NotifyAutonomousTurnDone))].params.(*wire.RunResultDoneFrame)
	assert.Equal(t, wire.ErrCodeAborted, frame.StopErrCode)
	assert.Equal(t, "anchor", frame.UserAnchor)
	rig.finished(1)
	assert.Empty(t, rig.stillHeld(), "停下之后不再自己跑排着的")
}

// stopCode 交回 method 那一族第 n 条终态帧的停止码。
func (r *queuedRig) stopCode(method string, n int) int {
	r.t.Helper()
	waitDone(r.t, r.notif, method, n, method)
	for _, f := range r.notif.snapshot() {
		if f.method != method {
			continue
		}
		if n--; n == 0 {
			return f.params.(*wire.RunResultDoneFrame).StopErrCode
		}
	}
	return 0
}

// Given 引擎里还排着插话，When 用户停止时这一轮刚好答完，
// Then 它照样按停止收场：见到正常结束，控制台会把排着的悄悄收掉，而不是交还给用户。
func TestQueuedTurn_StopThatMeetsTheEndStillReportsWhatWasLeft(t *testing.T) {
	abort := func(t *testing.T, rig *queuedRig) {
		rig.set(func() { rig.rt.abortOutcome = agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindUser} })
		_, err := rig.h.Abort(context.Background(), &agentrewire.RuntimeAbortRequest{ConversationId: rig.cid})
		require.NoError(t, err)
	}
	t.Run("用户的一轮", func(t *testing.T) {
		rig := newQueuedRig(t, 706, "q1")
		abort(t, rig)
		rig.endTurn(0, nil)
		assert.Equal(t, wire.ErrCodeAborted, rig.stopCode(wire.NotifyRunResultDone, 1))
		rig.finished(1)
		assert.Empty(t, rig.stillHeld())
	})
	t.Run("后台任务的续轮", func(t *testing.T) {
		rig := newQueuedRig(t, 707)
		rig.endTurn(0, nil)
		rig.finished(1)
		background := make(chan agentruntime.Event)
		rig.opens <- agentruntime.AutonomousTurn{Events: background, Result: &agentruntime.RunResult{}, Trigger: "background_task"}
		rig.waitFrame(wire.NotifyAutonomousTurnStarted)
		rig.h.AcceptSteerForTest(rig.cid, "q1")
		rig.h.Adopt(context.Background(), rig.cid, engine_profile_entity.TypeClaudeCode)
		abort(t, rig)
		close(background)
		assert.Equal(t, wire.ErrCodeAborted, rig.stopCode(wire.NotifyAutonomousTurnDone, 1))
		rig.finished(2)
	})
}

// 等引擎开下一轮的会话不能永远停在运行中。
func TestQueuedTurn_WaitIsAlwaysReleased(t *testing.T) {
	abort := func(t *testing.T, rig *queuedRig) {
		rig.set(func() { rig.rt.abortErr = agentruntime.ErrNoActiveTurn })
		_, err := rig.h.Abort(context.Background(), &agentrewire.RuntimeAbortRequest{ConversationId: rig.cid})
		require.NoError(t, err)
	}
	// 有收下的插话没送出去的，终态帧要说明，界面才会交还给用户。
	undelivered := map[string]bool{"进程退出": true, "用户停止": true, "用户停止，引擎没有逐条交代": true}
	for name, release := range map[string]func(t *testing.T, rig *queuedRig){
		"进程退出": func(_ *testing.T, rig *queuedRig) { rig.exit() },
		"用户停止": abort,
		"用户停止，引擎没有逐条交代": func(t *testing.T, rig *queuedRig) {
			rig.set(func() { rig.kept = true })
			abort(t, rig)
		},
		"撤回": func(t *testing.T, rig *queuedRig) {
			_, err := rig.h.CancelSteer(context.Background(), &agentrewire.RuntimeCancelSteerRequest{ConversationId: rig.cid})
			require.NoError(t, err)
		},
		"用户发来新的一条": func(t *testing.T, rig *queuedRig) {
			rig.set(func() { rig.rt.steerErr = agentruntime.ErrNoActiveTurn })
			_, err := rig.h.Steer(context.Background(), &agentrewire.RuntimeSteerRequest{ConversationId: rig.cid, QueuedId: "new", Text: "new"})
			require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
			assert.GreaterOrEqual(t, frameIndex(rig.notif.snapshot(), isMethod(wire.NotifyRunResultDone)), 0,
				"发起方改成直接发送时，上一轮要已经收场")
		},
	} {
		t.Run(name, func(t *testing.T) {
			rig := newQueuedRig(t, 702, "q1", "q2")
			rig.endTurn(0, nil)
			rig.awaiting()
			release(t, rig)
			want := 0
			if undelivered[name] {
				want = wire.ErrCodeAborted
			}
			assert.Equal(t, want, rig.stopCode(wire.NotifyRunResultDone, 1))
			rig.finished(1)
			wantQueued, wantLeft := []string{}, []string{}
			switch {
			case undelivered[name]:
				wantLeft = []string{"q1", "q2"}
			case name == "用户发来新的一条": // 还记着:引擎随后仍可能为它们开一轮
				wantQueued = []string{"q1", "q2"}
			}
			awaitQueue(t, rig.notif, wantQueued, wantLeft)
			// 会话真的放开了。
			runWithRT(t, rig.h, context.Background(), rig.cid)
			rig.endTurn(1, errors.New("boom"))
			rig.sess.waitFor(t, func(steps []string) bool { return countStep(steps, "fail:"+rig.cid) == 1 })
		})
	}
}

// 与桌面端 TestQueuedTurn_StopWarnsOnlyWhenTheEngineCannotBeAsked 同一口径。
func TestQueuedTurn_StopWarnsOnlyWhenTheEngineCannotBeAsked(t *testing.T) {
	for name, tc := range map[string]struct {
		cancelErr error
		warnings  int
	}{
		"随停止作废": {},
		"问不到引擎": {errors.New("write: broken pipe"), 1},
	} {
		t.Run(name, func(t *testing.T) {
			core, logs := observer.New(zapcore.InfoLevel)
			old := logger.Default()
			logger.SetLogger(zap.New(core))
			t.Cleanup(func() { logger.SetLogger(old) })
			rig := newQueuedRig(t, 706, "q1")
			rig.set(func() { rig.kept, rig.cancelErr = true, tc.cancelErr })
			rig.endTurn(0, agentruntime.ErrAborted)
			rig.waitFrame(wire.NotifyRunResultDone)
			rig.finished(1)

			warned := logs.FilterMessageSnippet("RuntimeHandlers.abandonQueued").FilterLevelExact(zapcore.WarnLevel).All()
			require.Len(t, warned, tc.warnings)
			for _, entry := range warned {
				assert.Equal(t, []any{"q1"}, entry.ContextMap()["queuedIds"])
			}
		})
	}
}

// Given 上一轮在等引擎开下一轮，When 用户的新一轮直接到达，Then 它照常开起来；引擎随后为排着的
// 那条开的一轮照样转发，会话直到用户那一轮跑完才闲下来。
func TestQueuedTurn_UserTurnDuringTheHandOver(t *testing.T) {
	rig := newQueuedRig(t, 703, "q1")
	rig.endTurn(0, nil)
	rig.awaiting()
	runWithRT(t, rig.h, context.Background(), rig.cid)
	rig.finished(1)

	events, _ := rig.open("q1")
	events <- agentruntime.TextDelta{Text: "answer to q1"}
	close(events)
	rig.waitFrame(wire.NotifyAutonomousTurnDone)
	assert.Equal(t, 1, countStep(rig.sess.steps(), "finish:"+rig.cid))
	rig.endTurn(1, nil)
	rig.finished(2)
}

func TestQueuedTurn_ErrorWaitsForNothing(t *testing.T) {
	rig := newQueuedRig(t, 704, "q1")
	rig.endTurn(0, errors.New("boom"))
	rig.waitFrame(wire.NotifyRunResultDone)
	rig.sess.waitFor(t, func(steps []string) bool { return countStep(steps, "fail:"+rig.cid) == 1 })
	assert.Empty(t, rig.stillHeld(), "界面已经把它交还给用户，引擎不能再自己跑")
}

// 后台任务的续轮里排的插话同样接得上。
func TestQueuedTurn_FollowsABackgroundTurn(t *testing.T) {
	rig := newQueuedRig(t, 705)
	rig.endTurn(0, nil)
	rig.finished(1)
	background := make(chan agentruntime.Event)
	rig.opens <- agentruntime.AutonomousTurn{Events: background, Result: &agentruntime.RunResult{}, Trigger: "background_task"}
	rig.waitFrame(wire.NotifyAutonomousTurnStarted)
	rig.h.AcceptSteerForTest(rig.cid, "q1")
	close(background)
	require.Eventually(t, func() bool { return rig.h.AwaitingQueuedTurnForTest(rig.cid) }, 2*time.Second, time.Millisecond)
	assert.Equal(t, 1, countStep(rig.sess.steps(), "finish:"+rig.cid))
	events, _ := rig.open("q1")
	close(events)
	rig.finished(2)
	waitDone(t, rig.notif, wire.NotifyAutonomousTurnDone, 2, "both turns to end") // 终态在落行之后才发
}
