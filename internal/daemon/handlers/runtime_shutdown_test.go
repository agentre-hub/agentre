package handlers_test

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	wire "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
	agentrewire "github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

func beginShutdownForTest(t *testing.T) {
	t.Helper()
	t.Cleanup(cliprocess.ResetShutdownForTest)
	agentruntime.BeginShutdown()
}

// Given agentred 已开始收尾, When 对端要开新一轮, Then 被拒成 ErrShuttingDown,backend 一轮都没收到。
func TestRuntime_Run_GivenShuttingDown_ThenRefusedBeforeReachingTheBackend(t *testing.T) {
	rt := &fullRT{}
	ctx, _, sess, h := setupRuntimeTestWithSessions(t, rt)
	beginShutdownForTest(t)

	_, err := h.Run(ctx, claudeRunRequest(t, convID(71)))

	require.ErrorIs(t, err, agentruntime.ErrShuttingDown)
	assert.Empty(t, rt.runRequests())
	assert.Empty(t, sess.steps(), "a refused turn leaves no session row behind")
}

// Given agentred 已开始收尾, When 对端设置 goal(codex 的 goal 会开轮), Then 被拒,runtime 没收到。
func TestRuntime_SetGoal_GivenShuttingDown_ThenRefused(t *testing.T) {
	rt := &fullRT{}
	ctx, _, _, _, h := setupRuntimeTest(t, rt)
	beginShutdownForTest(t)
	objective := "ship"

	_, err := h.SetGoal(ctx, &agentrewire.RuntimeGoalRequest{
		ConversationId: convID(72),
		AgentId:        7,
		EngineProfile: engineProfileProto(t, engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypeCodex),
			},
		}),
		Objective: &objective,
	})

	require.ErrorIs(t, err, agentruntime.ErrShuttingDown)
	assert.Empty(t, rt.setGoalCalls)
}

// Given 一轮跑着且排着插话, When 收尾开始后这一轮结束, Then 插话不被取走、不补发成下一轮
// (它们留在 backend 里,没有被标成已送达)。
func TestRuntime_Fanout_GivenShuttingDown_ThenLeftoverSteersAreNotTakenOrReplayed(t *testing.T) {
	turns := newScriptedTurns(2)
	var drained atomic.Int32
	rt := &fullRT{
		runFn: turns.run,
		drainFn: func(int64) []agentruntime.ConsumedSteer {
			drained.Add(1)
			return []agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "queued"}}
		},
	}
	ctx, notif, sess, h := setupRuntimeTestWithSessions(t, rt)
	_, err := h.Run(ctx, claudeRunRequest(t, convID(73)))
	require.NoError(t, err)

	beginShutdownForTest(t)
	close(turns.turns[0].events)
	notif.waitFramesUntil(t, func(frames []notifyFrame) bool {
		return frameIndex(frames, isMethod(wire.NotifyRunResultDone)) >= 0
	}, func() string { return "the turn to end" })

	assert.Zero(t, drained.Load(), "unsent steers stay in the backend")
	assert.Len(t, rt.runRequests(), 1, "no replay turn is opened")
	sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+convID(73)) == 1 })
}

// Given 一轮因收尾被 SIGTERM 打断(以 signal: terminated 收场), When 它结束,
// Then 不向对端发带信号名 / 退出码的终态帧,会话行也不落成 failed / idle(留给下次启动标 interrupted)。
func TestRuntime_Fanout_GivenTurnInterruptedByShutdown_ThenNoSignalNameIsReportedAndRowStaysRunning(t *testing.T) {
	turns := newScriptedTurns(1)
	rt := &fullRT{runFn: turns.run}
	ctx, notif, sess, h := setupRuntimeTestWithSessions(t, rt)
	_, err := h.Run(ctx, claudeRunRequest(t, convID(74)))
	require.NoError(t, err)

	beginShutdownForTest(t)
	turns.turns[0].result.StopErr = errors.New("signal: terminated")
	close(turns.turns[0].events)

	// The negative claim needs the fanout to have had time to end; a positive
	// sentinel does not exist because the turn deliberately emits nothing.
	time.Sleep(300 * time.Millisecond)

	notif.mu.Lock()
	frames := append([]notifyFrame(nil), notif.frames...)
	notif.mu.Unlock()
	for _, f := range frames {
		if done, ok := f.params.(*wire.RunResultDoneFrame); ok {
			assert.Failf(t, "unexpected terminal frame", "an interrupted turn sends no terminal frame, got %+v", done)
		}
	}
	assert.Zero(t, countStep(sess.steps(), "fail:"+convID(74)))
	assert.Zero(t, countStep(sess.steps(), "finish:"+convID(74)))
}

// Given agentred 已开始收尾, When agent 自己起了一轮自主续轮, Then 这一轮不开:不向对端发开轮帧、
// 会话行不翻 running,事件流照样被抽干(别让 CLI 的读循环卡住)。
func TestRuntime_AutonomousTurn_GivenShuttingDown_ThenItIsNotOpened(t *testing.T) {
	turns := newScriptedTurns(1)
	rt := &fullRT{runFn: turns.run}
	out := autonomousSource(rt)
	defer close(out)
	ctx, notif, sess, h := setupRuntimeTestWithSessions(t, rt)
	_, err := h.Run(ctx, claudeRunRequest(t, convID(75)))
	require.NoError(t, err)
	close(turns.turns[0].events)
	notif.waitFramesUntil(t, func(frames []notifyFrame) bool {
		return frameIndex(frames, isMethod(wire.NotifyRunResultDone)) >= 0
	}, func() string { return "the user turn to end" })
	runningBefore := countStep(sess.steps(), "running:"+convID(75))

	beginShutdownForTest(t)
	evs := make(chan agentruntime.Event)
	out <- agentruntime.AutonomousTurn{Events: evs, Result: &agentruntime.RunResult{}, Trigger: "background_task"}
	select {
	case evs <- agentruntime.TextDelta{Text: "after shutdown"}:
	case <-time.After(2 * time.Second):
		t.Fatal("the refused turn's events were never drained")
	}
	close(evs)

	notif.mu.Lock()
	frames := append([]notifyFrame(nil), notif.frames...)
	notif.mu.Unlock()
	assert.Negative(t, frameIndex(frames, isMethod(wire.NotifyAutonomousTurnStarted)), "no autonomous turn is opened")
	assert.Equal(t, runningBefore, countStep(sess.steps(), "running:"+convID(75)), "the row is not flipped to running")
}

// Given 一轮自主续轮跑着, When agentred 收尾把它打断(以 signal: terminated 收场), Then 与用户轮同一条
// 规则:不向对端发带信号名的终态帧,会话行不落 failed / idle(留给下次启动标 interrupted)。
func TestRuntime_AutonomousTurn_GivenInterruptedByShutdown_ThenNoSignalNameIsReportedAndRowStaysRunning(t *testing.T) {
	turns := newScriptedTurns(1)
	rt := &fullRT{runFn: turns.run}
	out := autonomousSource(rt)
	defer close(out)
	ctx, notif, sess, h := setupRuntimeTestWithSessions(t, rt)
	_, err := h.Run(ctx, claudeRunRequest(t, convID(76)))
	require.NoError(t, err)
	close(turns.turns[0].events)
	notif.waitFramesUntil(t, func(frames []notifyFrame) bool {
		return frameIndex(frames, isMethod(wire.NotifyRunResultDone)) >= 0
	}, func() string { return "the user turn to end" })
	settledBefore := countStep(sess.steps(), "finish:"+convID(76)) + countStep(sess.steps(), "fail:"+convID(76))

	evs := make(chan agentruntime.Event)
	result := &agentruntime.RunResult{}
	out <- agentruntime.AutonomousTurn{Events: evs, Result: result, Trigger: "background_task"}
	notif.waitFramesUntil(t, func(frames []notifyFrame) bool {
		return frameIndex(frames, isMethod(wire.NotifyAutonomousTurnStarted)) >= 0
	}, func() string { return "the autonomous turn to open" })
	beginShutdownForTest(t)
	result.StopErr = errors.New("signal: terminated")
	close(evs)

	// The negative claim needs the forwarder to have had time to end; the interrupted
	// turn deliberately emits nothing.
	time.Sleep(300 * time.Millisecond)

	notif.mu.Lock()
	frames := append([]notifyFrame(nil), notif.frames...)
	notif.mu.Unlock()
	assert.Negative(t, frameIndex(frames, isMethod(wire.NotifyAutonomousTurnDone)), "an interrupted autonomous turn sends no terminal frame")
	assert.Equal(t, settledBefore, countStep(sess.steps(), "finish:"+convID(76))+countStep(sess.steps(), "fail:"+convID(76)))
}
