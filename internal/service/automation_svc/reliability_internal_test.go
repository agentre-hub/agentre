package automation_svc

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/scriptexec"
)

// staticRunner 交回一份准备好的脚本结果。
type staticRunner struct{ result *scriptexec.RunResult }

func (r staticRunner) Run(context.Context, scriptexec.RunSpec) (*scriptexec.RunResult, error) {
	return r.result, nil
}

func (e *schedEnv) waitFind(t *testing.T) {
	t.Helper()
	select {
	case <-e.arepo.findCh:
	case <-time.After(2 * time.Second):
		t.Fatal("没有等到读取自动化定义")
	}
}

func (e *schedEnv) waitStart(t *testing.T) StartRequest {
	t.Helper()
	select {
	case req := <-e.starter.calls:
		return req
	case <-time.After(2 * time.Second):
		t.Fatal("没有等到会话启动")
		return StartRequest{}
	}
}

func (e *schedEnv) waitSeenLookup(t *testing.T) {
	t.Helper()
	select {
	case <-e.seen.existingCh:
	case <-time.After(2 * time.Second):
		t.Fatal("没有等到去重查询")
	}
}

func errorCode(t *testing.T, err error) int {
	t.Helper()
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	return httpErr.Code
}

func reliabilityAutomation(id int64) *automation_entity.Automation {
	return &automation_entity.Automation{
		ID: id, Name: "七号", Enabled: 1, AgentID: 70, Prompt: "旧提示词", Status: consts.ACTIVE,
	}
}

type triggerOutcome struct {
	result *TriggerResult
	err    error
}

// 等锁期间定义被改过：拿到锁之后必须用最新的脚本 / 提示词，而不是排队前读到的那份。
func TestTrigger_GivenDefinitionChangedWhileWaitingForLock_ThenLatestIsUsed(t *testing.T) {
	e := newSchedEnv(t)
	e.arepo.add(reliabilityAutomation(7))

	unlock := e.svc.locks.acquire(7)
	out := make(chan triggerOutcome, 1)
	go func() {
		result, err := e.svc.Trigger(e.ctx, &TriggerRequest{
			AutomationID: 7, Source: automation_entity.TriggerManual,
		})
		out <- triggerOutcome{result: result, err: err}
	}()
	e.waitFind(t)
	e.arepo.update(7, func(a *automation_entity.Automation) { a.Prompt = "新提示词" })
	unlock()

	req := e.waitStart(t)
	assert.Equal(t, "新提示词", req.Prompt)
	res := <-out
	require.NoError(t, res.err)
	assert.Equal(t, TriggerOutcomeStarted, res.result.Outcome)
}

// 等锁期间自动化被删掉：不能拿着旧定义继续开一轮。
func TestTrigger_GivenAutomationDeletedWhileWaitingForLock_ThenNotFound(t *testing.T) {
	e := newSchedEnv(t)
	e.arepo.add(reliabilityAutomation(7))

	unlock := e.svc.locks.acquire(7)
	out := make(chan triggerOutcome, 1)
	go func() {
		result, err := e.svc.Trigger(e.ctx, &TriggerRequest{
			AutomationID: 7, Source: automation_entity.TriggerManual,
		})
		out <- triggerOutcome{result: result, err: err}
	}()
	e.waitFind(t)
	e.arepo.remove(7)
	unlock()

	res := <-out
	assert.Equal(t, code.AutomationNotFound, errorCode(t, res.err))
	assert.Equal(t, 0, e.starter.count())
}

// 等锁期间执行设备改成了另一台：这台机器不能再触发。
func TestTrigger_GivenExecutionDeviceMovedWhileWaitingForLock_ThenRejected(t *testing.T) {
	e := newSchedEnv(t)
	e.arepo.add(reliabilityAutomation(7))

	unlock := e.svc.locks.acquire(7)
	out := make(chan triggerOutcome, 1)
	go func() {
		result, err := e.svc.Trigger(e.ctx, &TriggerRequest{
			AutomationID: 7, Source: automation_entity.TriggerManual,
		})
		out <- triggerOutcome{result: result, err: err}
	}()
	e.waitFind(t)
	e.arepo.update(7, func(a *automation_entity.Automation) { a.ExecutionDeviceFingerprint = otherTestFP })
	unlock()

	res := <-out
	assert.Equal(t, code.AutomationNotExecutionDevice, errorCode(t, res.err))
	assert.Equal(t, 0, e.starter.count())
}

// 有一条排队记录、却没有运行中的记录（上一次开始失败了）：下一次触发并入它之后要把它启动，
// 但它只能被启动一次。
func TestTrigger_GivenOrphanQueuedRun_ThenTriggerStartsItOnce(t *testing.T) {
	e := newSchedEnv(t)
	e.arepo.add(reliabilityAutomation(7))
	queued := e.rrepo.add(&automation_entity.AutomationRun{
		AutomationID: 7, RunStatus: automation_entity.RunStatusQueued, FiredAt: now - 10, PendingEventsJSON: "[]",
	})

	res, err := e.svc.Trigger(e.ctx, &TriggerRequest{AutomationID: 7, Source: automation_entity.TriggerManual})
	require.NoError(t, err)
	assert.Equal(t, TriggerOutcomeMerged, res.Outcome)
	req := e.waitStart(t)
	assert.Equal(t, int64(70), req.AgentID)
	e.waitStateWritten(t, 7)
	assert.Equal(t, 1, e.starter.count())
	assert.NotEqual(t, automation_entity.RunStatusQueued, e.rrepo.persistedOf(queued.ID).status)

	res2, err := e.svc.Trigger(e.ctx, &TriggerRequest{AutomationID: 7, Source: automation_entity.TriggerManual})
	require.NoError(t, err)
	assert.Equal(t, TriggerOutcomeQueued, res2.Outcome, "已经有一条运行在跑时，新触发只排队")
	assert.Equal(t, 1, e.starter.count(), "排队记录不会被启动第二次")
}

// 排队记录的开始失败了（数据库错误）：调度器的下一轮要再试，不需要重启应用。
func TestTick_GivenOrphanQueuedRunWhoseStartFailed_ThenRetriesOnNextTick(t *testing.T) {
	e := newSchedEnv(t)
	e.arepo.add(reliabilityAutomation(7))
	queued := e.rrepo.add(&automation_entity.AutomationRun{
		AutomationID: 7, RunStatus: automation_entity.RunStatusQueued, FiredAt: now - 1,
		PendingEventsJSON: `[{"id":"e1","source":"remote"}]`,
	})
	e.seen.setExistingErr(errors.New("database is down"))

	e.svc.tick(e.ctx)
	e.waitSeenLookup(t)
	assert.Equal(t, 0, e.starter.count())
	assert.Equal(t, automation_entity.RunStatusQueued, e.rrepo.persistedOf(queued.ID).status)

	e.seen.setExistingErr(nil)
	e.svc.tick(e.ctx)
	req := e.waitStart(t)
	assert.Equal(t, int64(70), req.AgentID)
	e.waitStateWritten(t, 7)
	assert.Equal(t, 1, e.starter.count())
}

// 收尾写库失败要重试到成功，然后启动排队记录；等待由可注入的等待口驱动，测试不睡觉。
func TestFinishRun_GivenTransientWriteFailures_ThenTerminalStateIsRetried(t *testing.T) {
	e := newSchedEnv(t)
	e.arepo.add(reliabilityAutomation(7))
	run := e.rrepo.add(&automation_entity.AutomationRun{
		AutomationID: 7, RunStatus: automation_entity.RunStatusRunning, SessionID: 5, StartedAt: now,
	})
	e.rrepo.add(&automation_entity.AutomationRun{
		AutomationID: 7, RunStatus: automation_entity.RunStatusQueued, FiredAt: now - 1, PendingEventsJSON: "[]",
	})
	e.rrepo.updateFailures = 2
	e.svc.retryWait = func(context.Context, time.Duration) bool { return true }

	e.svc.finishRun(e.ctx, run, SessionState{Phase: SessionPhaseCompleted})

	assert.GreaterOrEqual(t, e.rrepo.calls(), 3)
	assert.Equal(t, automation_entity.RunStatusCompleted, e.rrepo.persistedOf(run.ID).status)
	req := e.waitStart(t)
	assert.Equal(t, int64(70), req.AgentID, "收尾之后要接着启动排队记录")
	e.waitStateWritten(t, 7)
}

// 收尾重试有上限：一直失败就停手，记录仍是未收尾状态。
func TestFinishRun_GivenPersistentWriteFailures_ThenRetryIsBounded(t *testing.T) {
	e := newSchedEnv(t)
	e.arepo.add(reliabilityAutomation(7))
	run := e.rrepo.add(&automation_entity.AutomationRun{
		AutomationID: 7, RunStatus: automation_entity.RunStatusRunning, SessionID: 5, StartedAt: now,
	})
	e.rrepo.updateFailures = 100
	e.svc.retryWait = func(context.Context, time.Duration) bool { return true }

	e.svc.finishRun(e.ctx, run, SessionState{Phase: SessionPhaseCompleted})

	assert.Equal(t, terminalWriteMaxAttempts, e.rrepo.calls())
	assert.Equal(t, automation_entity.RunStatusRunning, e.rrepo.persistedOf(run.ID).status)
	assert.Equal(t, 0, e.starter.count())
}

// 重试期间关停：记录保持未收尾，留给下次启动恢复。
func TestFinishRun_GivenShutdownDuringRetry_ThenRecordStaysUnfinished(t *testing.T) {
	e := newSchedEnv(t)
	e.arepo.add(reliabilityAutomation(7))
	run := e.rrepo.add(&automation_entity.AutomationRun{
		AutomationID: 7, RunStatus: automation_entity.RunStatusRunning, SessionID: 5, StartedAt: now,
	})
	e.rrepo.updateFailures = 1
	ctx, cancel := context.WithCancel(context.Background())
	e.svc.retryWait = func(context.Context, time.Duration) bool {
		cancel()
		return false
	}

	e.svc.finishRun(ctx, run, SessionState{Phase: SessionPhaseCompleted})

	assert.Equal(t, 1, e.rrepo.calls())
	assert.Equal(t, automation_entity.RunStatusRunning, e.rrepo.persistedOf(run.ID).status)
	assert.Equal(t, 0, e.starter.count())
}

// 派发成功后调用方的上下文被取消：会话、去重与 state 仍要落库，否则恢复会把活着的会话收成出错。
func TestTrigger_GivenContextCancelledAfterStart_ThenSessionAndDedupeAreWritten(t *testing.T) {
	e := newSchedEnv(t)
	a := reliabilityAutomation(7)
	a.SourceEnabled = 1
	a.SourceInterpreter = "bash"
	a.SourceScript = "printf '{}'"
	a.Prompt = "处理 {{items}}"
	e.arepo.add(a)
	e.svc.runner = staticRunner{result: &scriptexec.RunResult{
		Stdout: []byte(`{"items":[{"title":"PR #1","dedupeKey":"k1"}],"state":{"cursor":2}}`),
	}}
	ctx, cancel := context.WithCancel(context.Background())
	e.starter.fn = func(StartRequest) (*StartedSession, error) {
		cancel()
		ch := make(chan SessionState)
		close(ch)
		return &StartedSession{SessionID: 42, ConversationID: "conv-42", Outcome: ch}, nil
	}

	res, err := e.svc.Trigger(ctx, &TriggerRequest{AutomationID: 7, Source: automation_entity.TriggerManual})
	require.NoError(t, err)
	require.Equal(t, TriggerOutcomeStarted, res.Outcome)

	persisted := e.rrepo.persistedOf(res.RunID)
	assert.Equal(t, automation_entity.RunStatusRunning, persisted.status)
	assert.Equal(t, int64(42), persisted.sessionID, "会话要落库")
	assert.Equal(t, map[string]struct{}{"k1": {}}, e.seen.snapshot(7), "去重要落库")
	state, _ := e.arepo.stateOf(7)
	assert.Equal(t, `{"cursor":2}`, state, "state 要落库")
}

// 派发失败时调用方的上下文被取消：失败记录仍要写下去，不能留下一条假的「运行中」。
func TestTrigger_GivenContextCancelledDuringDispatchFailure_ThenFailureIsRecorded(t *testing.T) {
	e := newSchedEnv(t)
	e.arepo.add(reliabilityAutomation(7))
	ctx, cancel := context.WithCancel(context.Background())
	e.starter.fn = func(StartRequest) (*StartedSession, error) {
		cancel()
		return nil, errors.New("没有能运行的设备")
	}

	res, err := e.svc.Trigger(ctx, &TriggerRequest{AutomationID: 7, Source: automation_entity.TriggerManual})
	require.NoError(t, err)
	require.Equal(t, TriggerOutcomeDispatchFailed, res.Outcome)
	assert.Equal(t, automation_entity.RunStatusDispatchFailed, e.rrepo.persistedOf(res.RunID).status)
}

// 调度器停掉之后，跟随器必须拿到已取消的上下文：只允许在从未启动过调度器时才用 Background。
func TestLifetime_GivenSchedulerStopped_ThenReturnsCancelledContext(t *testing.T) {
	e := newSchedEnv(t)
	assert.NoError(t, e.svc.lifetime().Err(), "从未启动调度器时用 background")

	cancel := e.svc.StartScheduler(e.ctx)
	cancel()
	assert.Error(t, e.svc.lifetime().Err(), "停掉调度器后要继续交回那个已取消的上下文")
}

// 截断脚本输出时只修复切点，不能因为中间有一个非法字节就把前面全部丢掉。
func TestScriptFailureReason_GivenInvalidByteInsideTail_ThenKeepsThePrefix(t *testing.T) {
	stderr := strings.Repeat("a", 5000) + "\xff" + "last-line-marker"
	res := &SourceResult{Reason: "脚本失败", Stderr: stderr}

	reason := scriptFailureReason(context.Background(), res)

	assert.Contains(t, reason, "脚本失败")
	assert.Contains(t, reason, "last-line-marker")
	assert.Contains(t, reason, strings.Repeat("a", 100), "切点之前的正常内容要保留")
}
