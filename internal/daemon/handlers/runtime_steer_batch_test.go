package handlers_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// runtime_steer_batch_test.go 补齐 runtime_steer_replay_test.go 没覆盖的三种收尾:自主续轮、
// Pi 的 generation,以及排队的 /compact 要自己占一轮。

// drainBatches 一次交出一批(真 runtime 的 DrainPending 语义)。
func drainBatches(batches ...[]agentruntime.ConsumedSteer) func(int64) []agentruntime.ConsumedSteer {
	var mu sync.Mutex
	return func(int64) []agentruntime.ConsumedSteer {
		mu.Lock()
		defer mu.Unlock()
		if len(batches) == 0 {
			return nil
		}
		out := batches[0]
		batches = batches[1:]
		return out
	}
}

// autonomousSource 让用例往会话里送自主续轮。
func autonomousSource(rt *fullRT) chan agentruntime.AutonomousTurn {
	src := make(chan agentruntime.AutonomousTurn, 1)
	rt.autoFn = func(int64) <-chan agentruntime.AutonomousTurn { return src }
	return src
}

func waitDone(t *testing.T, notif *recordingOutbound, method string, count int, what string) {
	t.Helper()
	notif.waitFramesUntil(t, func(frames []notifyFrame) bool {
		n := 0
		for _, f := range frames {
			if f.method == method {
				n++
			}
		}
		return n >= count
	}, func() string { return what })
}

// Given 用户那一轮早已结束、agentred 正转发一轮自主续轮,其间排进一条没送到的插话,
// When 自主续轮正常收尾, Then 这条插话作为下一轮跑起来,会话中途不落回 idle。
func TestRuntime_AutonomousTurn_GivenSteersLeftWhenItEnds_ThenTheyBecomeTheNextTurn(t *testing.T) {
	turns := newScriptedTurns(2)
	turns.turns[0].result.ProviderSessionID = "provider-session-1"
	rt := &fullRT{runFn: turns.run, drainFn: drainBatches(nil, []agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "later"}})}
	src := autonomousSource(rt)
	defer close(src)
	ctx, notif, sess, h := setupRuntimeTestWithSessions(t, rt)
	cid := convID(81)
	req := claudeRunRequest(t, cid)
	req.Cwd, req.UserText = "/work", "the original question"
	_, err := h.Run(ctx, req)
	require.NoError(t, err)
	close(turns.turns[0].events)
	sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })

	events := make(chan agentruntime.Event)
	src <- agentruntime.AutonomousTurn{Events: events, Result: &agentruntime.RunResult{ProviderSessionID: "provider-session-2"}, Trigger: "background_task"}
	close(events)
	waitDone(t, notif, wire.NotifyAutonomousTurnStarted, 2, "the replay turn to be announced")

	runs := rt.runRequests()
	require.Len(t, runs, 2)
	assert.Equal(t, "later", runs[1].UserText)
	assert.Equal(t, "/work", runs[1].Cwd)
	assert.Equal(t, "provider-session-2", runs[1].ProviderSessionID, "it resumes the session the autonomous turn confirmed")
	assert.Equal(t, 1, countStep(sess.steps(), "finish:"+cid), "the row stays running: the next turn already holds it")
	_, err = h.Run(ctx, claudeRunRequest(t, cid))
	assert.ErrorIs(t, err, wire.ErrSessionRunning)

	close(turns.turns[1].events)
	sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 2 })
	assert.Len(t, rt.runRequests(), 2)
}

// Given 自主续轮以故障收场, 或用户在它跑着时停止, Then 不替用户续跑。
func TestRuntime_AutonomousTurn_GivenItFailedOrWasStopped_ThenLeftoverSteersAreNotReplayed(t *testing.T) {
	for name, stopped := range map[string]bool{"failed": false, "stopped": true} {
		t.Run(name, func(t *testing.T) {
			turns := newScriptedTurns(1)
			rt := &fullRT{
				runFn:        turns.run,
				drainFn:      drainBatches(nil, []agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "later"}}),
				abortOutcome: agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindAutonomous},
			}
			src := autonomousSource(rt)
			defer close(src)
			ctx, notif, sess, h := setupRuntimeTestWithSessions(t, rt)
			cid := convID(82)
			if stopped {
				cid = convID(83)
			}
			runWithRT(t, h, ctx, cid)
			close(turns.turns[0].events)
			sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })

			events := make(chan agentruntime.Event)
			result := &agentruntime.RunResult{}
			if !stopped {
				result.StopErr = errors.New("upstream exploded")
			}
			src <- agentruntime.AutonomousTurn{Events: events, Result: result, Trigger: "background_task"}
			waitDone(t, notif, wire.NotifyAutonomousTurnStarted, 1, "the autonomous turn to start")
			if stopped {
				h.Adopt(ctx, cid, engine_profile_entity.TypeClaudeCode)
				_, err := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
				require.NoError(t, err)
			}
			close(events)
			waitDone(t, notif, wire.NotifyAutonomousTurnDone, 1, "the autonomous turn to end")

			assert.Len(t, rt.runRequests(), 1)
			assert.Equal(t, 1, rt.drainCount(), "only the user turn asked")
		})
	}
}

// Given 一轮收尾时排着 /compact 和后续一句, When agentred 续跑, Then 有压缩调用的后端
// 先压缩(不带提示),再把后续一句作为下一轮。
func TestRuntime_Fanout_GivenAQueuedCompact_ThenItRunsAsACompactionBeforeTheRest(t *testing.T) {
	turns := newScriptedTurns(3)
	rt := &fullRT{
		cap:   capability.Capabilities{Set: map[capability.Capability]bool{capability.CapCompact: true}},
		runFn: turns.run,
		drainFn: drainBatches(
			[]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "/compact"}},
			[]agentruntime.ConsumedSteer{{QueuedID: "q2", Text: "after"}},
		),
	}
	ctx, notif, sess, h := setupRuntimeTestWithSessions(t, rt)
	cid := convID(84)
	be := engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypeCodex)}}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), ConversationId: cid, UserText: "hi"})
	require.NoError(t, err)
	for i := range turns.turns {
		close(turns.turns[i].events)
	}
	waitDone(t, notif, wire.NotifyAutonomousTurnDone, 2, "both replay turns to end")
	sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })

	runs := rt.runRequests()
	require.Len(t, runs, 3)
	assert.True(t, runs[1].Compact)
	assert.Empty(t, runs[1].UserText, "a compaction carries no prompt")
	assert.False(t, runs[2].Compact)
	assert.Equal(t, "after", runs[2].UserText)
}

// leftoverPiRT 是带排队插话的 Pi:第一轮走三步 generation,补发的那一轮走 Run。
type leftoverPiRT struct {
	*scriptedPreparedPiRT
	drain  func(int64) []agentruntime.ConsumedSteer
	replay scriptedTurn

	runMu sync.Mutex
	runs  []agentruntime.RunRequest
}

func (r *leftoverPiRT) DrainPending(_ context.Context, sid int64) []agentruntime.ConsumedSteer {
	return r.drain(sid)
}

func (r *leftoverPiRT) Run(_ context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.runMu.Lock()
	defer r.runMu.Unlock()
	r.runs = append(r.runs, req)
	return r.replay.events, r.replay.result, r.replay.err
}

func (r *leftoverPiRT) runRequests() []agentruntime.RunRequest {
	r.runMu.Lock()
	defer r.runMu.Unlock()
	return append([]agentruntime.RunRequest(nil), r.runs...)
}

func startPiTurn(t *testing.T, h interface {
	Run(context.Context, *agentrewire.RuntimeRunRequest) (*agentrewire.RuntimeRunResponse, error)
}, cid, generation string) {
	t.Helper()
	be := engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypePiAgent)}}
	params := &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), ConversationId: cid, PermissionMode: generation, Cwd: "/work", Compact: true,
	}
	_, err := h.Run(context.Background(), params)
	require.NoError(t, err)
	ack, err := h.Run(context.Background(), params)
	require.NoError(t, err)
	params.ProviderSessionId = ack.GetProviderSessionId()
	_, err = h.Run(context.Background(), params)
	require.NoError(t, err)
}

// Given 远端 Pi 正在压缩、其间排进一条插话(Pi runtime 扣着等下一轮), When 压缩正常结束,
// Then agentred 把它作为下一轮跑起来 —— 没有别人会来取它。
func TestRuntime_PiFanout_GivenSteersHeldDuringACompaction_ThenTheyBecomeTheNextTurn(t *testing.T) {
	rt := &leftoverPiRT{
		scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-session"),
		drain:                drainBatches([]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "after compact"}}),
		replay:               scriptedTurn{events: make(chan agentruntime.Event), result: &agentruntime.RunResult{}},
	}
	ctx, notif, sess, h := setupRuntimeTestWithSessions(t, rt)
	cid := convID(85)
	startPiTurn(t, h, cid, "generation-85")

	rt.prepared[0].finish()
	waitDone(t, notif, wire.NotifyAutonomousTurnStarted, 1, "the replay turn to be announced")

	runs := rt.runRequests()
	require.Len(t, runs, 1)
	assert.Equal(t, "after compact", runs[0].UserText)
	assert.False(t, runs[0].Compact)
	assert.Equal(t, "/work", runs[0].Cwd)
	assert.Equal(t, "pi-session", runs[0].ProviderSessionID)
	_, closed := rt.prepared[0].counts()
	assert.Equal(t, 1, closed, "the finished generation releases its process before the next turn")
	assert.Zero(t, countStep(sess.steps(), "finish:"+cid), "the row stays running: the next turn already holds it")

	be := engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypePiAgent)}}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), ConversationId: cid, PermissionMode: "generation-other"})
	assert.ErrorIs(t, err, wire.ErrSessionRunning, "nobody can squeeze a turn in between")

	close(rt.replay.events)
	sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
}

// Given 补发那一轮开不起来, 或这一轮是用户停止的, Then 会话照常收场、之后还能开新一轮。
func TestRuntime_PiFanout_GivenNoReplayTurn_ThenTheConversationSettles(t *testing.T) {
	for name, stopped := range map[string]bool{"replay cannot start": false, "stopped": true} {
		t.Run(name, func(t *testing.T) {
			rt := &leftoverPiRT{
				scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-1", "pi-2"),
				drain:                drainBatches([]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "later"}}),
				replay:               scriptedTurn{err: errors.New("pi: spawn failed")},
			}
			ctx, notif, sess, h := setupRuntimeTestWithSessions(t, rt)
			cid := convID(86)
			if stopped {
				cid = convID(87)
			}
			startPiTurn(t, h, cid, "generation-1")
			wantRuns := 1
			if stopped {
				wantRuns = 0
				_, err := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
				require.NoError(t, err)
			} else {
				rt.prepared[0].finish()
			}
			waitDone(t, notif, wire.NotifyRunResultDone, 1, "the turn to end")
			// 开不起来的那一轮照实以出错收场:插话已经取出,留在转录里而不是无声消失。
			settled, replays := "finish:", 0
			if !stopped {
				settled, replays = "fail:", 1
			}
			sess.waitFor(t, func(steps []string) bool { return countStep(steps, settled+cid) == 1 })
			waitDone(t, notif, wire.NotifyAutonomousTurnDone, replays, "the turn that never started to end")
			assert.Len(t, rt.runRequests(), wantRuns)

			startPiTurn(t, h, cid, "generation-2")
			rt.prepared[1].finish()
			waitDone(t, notif, wire.NotifyRunResultDone, 2, "the next turn to end")
		})
	}
}

// partlyCancelableRT 只有扣在宿主这边的插话还撤得回来(codex / pi)。
type partlyCancelableRT struct {
	steerOnlyRT
	held string
}

func (partlyCancelableRT) CancelSteer(context.Context, int64, string) ([]string, error) {
	return nil, nil
}
func (r partlyCancelableRT) Steer(_ context.Context, _ int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	return agentruntime.SteerReceipt{Cancellable: req.QueuedID == r.held}, nil
}

func TestRuntime_Steer_CancellableFollowsTheMessage(t *testing.T) {
	ctx, _, h, live := runtimeWithLiveSession(t, &fullRT{}, 88)
	defer close(live)
	h.SwapRuntimeFor(func(engine_profile_entity.BackendType) agentruntime.Runtime {
		return partlyCancelableRT{held: "q-held"}
	})

	for id, want := range map[string]bool{"q-held": true, "q-sent": false} {
		res, err := h.Steer(ctx, &agentrewire.RuntimeSteerRequest{ConversationId: convID(88), QueuedId: id, Text: "x"})
		require.NoError(t, err)
		assert.Equal(t, want, res.GetCancellable(), id)
	}
}

// Given 一轮以故障收场、backend 的队列里还留着没送达的插话(下一轮照常带上), When 用户
// 领回原文、界面随之撤回, Then 撤得掉 —— 这一轮已经不在会话表里,但那份队列还在。
func TestRuntime_CancelSteer_GivenTheTurnAlreadyEnded_ThenItStillReachesTheQueue(t *testing.T) {
	turns := newScriptedTurns(1)
	turns.turns[0].result.StopErr = errors.New("upstream exploded")
	rt := &fullRT{
		runFn:         turns.run,
		cancelSteerFn: func(_ int64, id string) ([]string, error) { return []string{id}, nil },
	}
	ctx, notif, _, h := setupRuntimeTestWithSessions(t, rt)
	cid := convID(89)
	runWithRT(t, h, ctx, cid)
	close(turns.turns[0].events)
	waitDone(t, notif, wire.NotifyRunResultDone, 1, "the turn to end")

	res, err := h.CancelSteer(ctx, &agentrewire.RuntimeCancelSteerRequest{ConversationId: cid, QueuedId: "q1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"q1"}, res.GetRemoved())

	_, err = h.CancelSteer(ctx, &agentrewire.RuntimeCancelSteerRequest{ConversationId: convID(90), QueuedId: "q1"})
	assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn, "a conversation that never ran here has no queue")
}

// Pi 的 generation 同样在收场时离开会话表,它扣着的插话也撤得掉。
func TestRuntime_CancelSteer_GivenAPiTurnAlreadyEnded_ThenItStillReachesTheQueue(t *testing.T) {
	rt := &cancelablePiRT{leftoverPiRT: leftoverPiRT{
		scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-1"),
		drain:                drainBatches(),
	}}
	ctx, notif, _, h := setupRuntimeTestWithSessions(t, rt)
	cid := convID(91)
	startPiTurn(t, h, cid, "generation-91")
	rt.prepared[0].result.StopErr = errors.New("pi exploded")
	rt.prepared[0].finish()
	waitDone(t, notif, wire.NotifyRunResultDone, 1, "the turn to end")

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		res, err := h.CancelSteer(ctx, &agentrewire.RuntimeCancelSteerRequest{ConversationId: cid, QueuedId: "q1"})
		if assert.NoError(c, err) {
			assert.Equal(c, []string{"q1"}, res.GetRemoved())
		}
	}, 2*time.Second, 5*time.Millisecond)
}

type cancelablePiRT struct {
	leftoverPiRT
	withdrawn atomic.Int32
}

func (r *cancelablePiRT) CancelSteer(_ context.Context, _ int64, id string) ([]string, error) {
	r.withdrawn.Add(1)
	return []string{id}, nil
}
