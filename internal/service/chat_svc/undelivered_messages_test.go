package chat_svc_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 没送到的消息不会显示成「已取走」，也不会无声消失；用户停止之后不会自己开启新的一轮。
// 这组用例钉住几个凑巧的时刻：停止撞上一轮正常结束、下一轮落不了库、引擎报的停止。

// watchStopErrs 记下这条会话每次收场报给进程内观察者（与对端同一个理由）的终止理由。
func watchStopErrs(t *testing.T) func() []error {
	t.Helper()
	var mu sync.Mutex
	var errs []error
	t.Cleanup(chat_svc.AddTurnEndedObserver(func(_ context.Context, ev chat_svc.TurnEndedEvent) {
		mu.Lock()
		defer mu.Unlock()
		if ev.SessionID == 100 {
			errs = append(errs, ev.StopErr)
		}
	}))
	return func() []error {
		mu.Lock()
		defer mu.Unlock()
		return append([]error(nil), errs...)
	}
}

func requireEndedAsStopped(t *testing.T, ends func() []error) {
	t.Helper()
	require.Eventually(t, func() bool { return len(ends()) == 1 }, 5*time.Second, time.Millisecond)
	assert.ErrorIs(t, ends()[0], agentruntime.ErrAborted, "对端据此把没送到的交还给用户")
}

// Given 一轮正常结束、正在收尾时还排着一条，When 用户点了停止，
// Then 它不作为下一轮跑起来，而是交还给用户。
func TestStopWhileATurnIsWrappingUp_StartsNothing(t *testing.T) {
	ends := watchStopErrs(t)
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)
	_, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "排着的"})
	require.NoError(t, err)
	var stop sync.Once
	rig.setOnSave(func() {
		stop.Do(func() {
			_, err := rig.svc.Stop(rig.ctx, &chat_svc.StopRequest{SessionID: 100})
			assert.NoError(t, err)
		})
	})
	runner.finish <- answered
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

	assert.Equal(t, []string{"user", "assistant"}, rig.roles())
	assert.Len(t, runner.requests(), 1)
	assert.Empty(t, rig.streamEvents(chat_svc.StreamSteerConsumed))
	assert.Len(t, rig.streamEvents(chat_svc.StreamAborted), 1)
	assert.Equal(t, "idle", rig.sessionStatus())
	assert.Empty(t, runner.DrainPending(rig.ctx, 100), "引擎里也不能留一份")
	requireEndedAsStopped(t, ends)
}

// Given 一轮结束时排着的几条要作为下一轮发出，When 新的一轮落不了库，
// Then 它们没有送达：不报「已取走」，一并交还给用户，引擎里也不留。
func TestNextTurnThatCannotBeSaved_LeavesItsMessagesToTheUser(t *testing.T) {
	start := map[string]func(t *testing.T, rig *leftoverRig, runner *queueRunner){
		"用户的一轮之后": func(t *testing.T, rig *leftoverRig, runner *queueRunner) {
			resp, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
			require.NoError(t, err)
			runner.waitTurn(t)
			rig.failCreate(errors.New("disk full"))
			runner.finish <- answered
			chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
		},
		"自动接续的一轮之后": func(_ *testing.T, rig *leftoverRig, _ *queueRunner) {
			at := autonomousTurnOf(&agentruntime.RunResult{})
			produced, events := at.Events, make(chan agentruntime.Event)
			go func() {
				defer close(events)
				for ev := range produced {
					events <- ev
				}
				rig.failCreate(errors.New("disk full"))
			}()
			at.Events = events
			chat_svc.DriveAutonomousTurnForTest(rig.ctx, rig.svc, 100, rig.be, at)
		},
	}
	for name, run := range start {
		t.Run(name, func(t *testing.T) {
			ends := watchStopErrs(t)
			runner := newQueueRunner()
			rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, runner)
			for _, text := range []string{"/compact", "压缩完再做"} {
				_, err := runner.Steer(rig.ctx, 100, agentruntime.SteerRequest{QueuedID: text, Text: text, Mode: afterMode})
				require.NoError(t, err)
			}
			run(t, rig, runner)

			assert.Empty(t, rig.streamEvents(chat_svc.StreamSteerConsumed), "没送到就不能说取走了")
			assert.Len(t, rig.streamEvents(chat_svc.StreamAborted), 1)
			assert.Empty(t, rig.streamEvents(chat_svc.StreamDone))
			assert.Equal(t, "idle", rig.sessionStatus())
			assert.Empty(t, runner.DrainPending(rig.ctx, 100), "后面那条也不能留着自己跑")
			requireEndedAsStopped(t, ends)
		})
	}
}

// Given 停止不是从这里点的（浏览器、引擎自己的界面），或停的是引擎自己开的一轮，
// When 引擎报这一轮被停下，Then 它按停止收场，不是一次故障。
func TestTurnTheEngineReportsAsStopped_IsNotAFailure(t *testing.T) {
	for name, run := range map[string]func(t *testing.T, rig *leftoverRig, runner *queueRunner){
		"用户的一轮": func(t *testing.T, rig *leftoverRig, runner *queueRunner) {
			resp, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
			require.NoError(t, err)
			runner.waitTurn(t)
			_, err = rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "排着的"})
			require.NoError(t, err)
			runner.finish <- turnEnd{stopErr: agentruntime.ErrAborted}
			chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
		},
		"引擎自己开的一轮": func(t *testing.T, rig *leftoverRig, runner *queueRunner) {
			_, err := runner.Steer(rig.ctx, 100, agentruntime.SteerRequest{QueuedID: "q", Text: "排着的", Mode: afterMode})
			require.NoError(t, err)
			chat_svc.DriveAutonomousTurnForTest(rig.ctx, rig.svc, 100, rig.be, autonomousTurnOf(&agentruntime.RunResult{StopErr: agentruntime.ErrAborted}))
		},
	} {
		t.Run(name, func(t *testing.T) {
			ends := watchStopErrs(t)
			runner := newQueueRunner()
			rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, runner)
			run(t, rig, runner)
			assert.Equal(t, "idle", rig.sessionStatus())
			assert.Empty(t, rig.errorTexts())
			assert.Len(t, rig.streamEvents(chat_svc.StreamAborted), 1)
			assert.Empty(t, rig.streamEvents(chat_svc.StreamError))
			assert.Empty(t, runner.DrainPending(rig.ctx, 100))
			requireEndedAsStopped(t, ends)
		})
	}
}

// Given 后台任务的续轮结束后会话在等引擎开下一轮，When 用户停止或进程退出，
// Then 排着的交还给用户，对端也知道这一轮不是正常结束。
func TestBackgroundTurnWaitingForTheEngine_TellsPeersWhatWasNotDelivered(t *testing.T) {
	for name, release := range map[string]func(t *testing.T, rig *leftoverRig, engine *queuedEngine){
		"用户停止": func(t *testing.T, rig *leftoverRig, _ *queuedEngine) {
			_, err := rig.svc.Stop(rig.ctx, &chat_svc.StopRequest{SessionID: 100})
			require.NoError(t, err)
		},
		"进程退出": func(_ *testing.T, _ *leftoverRig, engine *queuedEngine) { engine.exit() },
	} {
		t.Run(name, func(t *testing.T) {
			engine, rig, resp, _ := queuedRig(t)
			engine.finish <- answered
			chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
			time.Sleep(20 * time.Millisecond) // 第一轮的收场也报给观察者
			ends := watchStopErrs(t)
			background := &openedTurn{events: make(chan agentruntime.Event, 8), result: &agentruntime.RunResult{}, engine: engine}
			engine.setRunning(true)
			engine.turns <- agentruntime.AutonomousTurn{Events: background.events, Result: background.result, Trigger: "background_task"}
			background.events <- agentruntime.TextDelta{Text: "task finished"}
			require.Eventually(t, func() bool { return len(rig.streamEvents(chat_svc.StreamAutonomousStarted)) == 1 }, 5*time.Second, time.Millisecond)
			_, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "顺便"})
			require.NoError(t, err)
			background.end()
			requireAwaiting(t, rig)

			release(t, rig, engine)
			require.Eventually(t, func() bool { return len(rig.streamEvents(chat_svc.StreamAborted)) == 1 }, 5*time.Second, time.Millisecond)
			assert.Equal(t, "idle", rig.sessionStatus())
			requireEndedAsStopped(t, ends)
		})
	}
}

// Given 会话在另一台机器上执行、那台机器此刻连不上，When 用户处理「未发送」的消息，
// Then 不能答「没有可撤的」：它也许还排在那边，界面据此留着横幅，等连上再说。
func TestCancelQueued_UnreachableDeviceIsNotNothingToWithdraw(t *testing.T) {
	rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, newQueueRunner())
	ctrl := gomock.NewController(t)
	devices := mock_remote_device_svc.NewMockRemoteDeviceSvc(ctrl)
	devices.EXPECT().DeviceFingerprint().Return(devicefp.Carrier("sha256:self"), nil).AnyTimes()
	devices.EXPECT().List(gomock.Any()).Return([]*remote_device_svc.DeviceView{{ID: 42, DaemonFingerprint: "sha256:device-42", Online: true}}, nil).AnyTimes()
	remote_device_svc.SetDefault(devices)
	t.Cleanup(func() { remote_device_svc.SetDefault(nil) })
	pool := mock_remote_device_svc.NewMockConnPool(ctrl)
	pool.EXPECT().Borrow(gomock.Any(), int64(42)).Return(nil, errors.New("dial timeout")).AnyTimes()
	chat_svc.SetConnPoolForTest(rig.svc, pool)
	t.Cleanup(func() { chat_svc.SetConnPoolForTest(rig.svc, nil) })
	rig.execDevice = "sha256:device-42"

	_, err := rig.svc.CancelQueued(rig.ctx, &chat_svc.CancelQueuedRequest{SessionID: 100, QueuedID: "q"})
	assert.Equal(t, code.RemoteRunnerDialFailed, httpErrCode(t, err))
}

// setOnSave 让 fn 在每次写入一条消息的内容时先跑。
func (rig *leftoverRig) setOnSave(fn func()) {
	rig.mu.Lock()
	defer rig.mu.Unlock()
	rig.onSave = fn
}

func (rig *leftoverRig) saving() {
	rig.mu.Lock()
	fn := rig.onSave
	rig.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// failCreate 让此后用户的一行都落不了库。
func (rig *leftoverRig) failCreate(err error) {
	rig.mu.Lock()
	defer rig.mu.Unlock()
	rig.createErr = err
}
