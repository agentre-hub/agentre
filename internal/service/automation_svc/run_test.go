package automation_svc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/scriptexec"
	"github.com/agentre-hub/agentre/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre/internal/repository/automation_repo/mock_automation_repo"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/automation_svc/mock_automation_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// switchRunner 让每个用例在构造服务之后再换掉数据源脚本执行器。
type switchRunner struct {
	mu      sync.Mutex
	current automation_svc.ScriptRunner
}

func (r *switchRunner) Run(ctx context.Context, spec scriptexec.RunSpec) (*scriptexec.RunResult, error) {
	r.mu.Lock()
	cur := r.current
	r.mu.Unlock()
	if cur == nil {
		return nil, errors.New("script runner is not configured")
	}
	return cur.Run(ctx, spec)
}

// fixedRunner 交回一份准备好的脚本执行结果。
type fixedRunner struct {
	result *scriptexec.RunResult
	err    error
}

func (r *fixedRunner) Run(context.Context, scriptexec.RunSpec) (*scriptexec.RunResult, error) {
	return r.result, r.err
}

func sourceOK(state string) *scriptexec.RunResult {
	return &scriptexec.RunResult{
		ExitCode: 0,
		Stdout:   []byte(`{"items":[{"title":"PR #1","dedupeKey":"k1"}],"state":` + state + `}`),
	}
}

// runEnv 是触发 / 生命周期测试的装配：仓储用 mockgen 打桩，但数据放在一个内存表里，
// 这样并发、恢复、合并这些跨多次调用的场景才看得见彼此的效果。
type runEnv struct {
	t      *testing.T
	ctx    context.Context
	repo   *mock_automation_repo.MockAutomationRepo
	runs   *mock_automation_repo.MockAutomationRunRepo
	seen   *mock_automation_repo.MockAutomationSeenKeyRepo
	id     *mock_automation_svc.MockDeviceIdentity
	pub    *mock_automation_svc.MockPublisher
	clock  *mock_automation_svc.MockClock
	start  *mock_automation_svc.MockSessionStarter
	runner *switchRunner
	svc    automation_svc.AutomationSvc

	mu          sync.Mutex
	automations map[int64]*automation_entity.Automation
	runRows     []*automation_entity.AutomationRun
	runSeq      int64
	seenKeys    map[int64]map[string]struct{}
	nowMs       int64
	startFn     func(automation_svc.StartRequest) (*automation_svc.StartedSession, error)
	started     []automation_svc.StartRequest
	loggedIn    bool
	accountID   int64
	devices     []automation_svc.AccountDevice

	updateCh  chan string
	startedCh chan automation_svc.StartRequest
	listCh    chan struct{}

	chMu      sync.Mutex
	outcomes  []chan automation_svc.SessionState
	published []int64
}

func newRunEnv(t *testing.T) *runEnv {
	t.Helper()
	ctrl := gomock.NewController(t)
	e := &runEnv{
		t:           t,
		ctx:         context.Background(),
		repo:        mock_automation_repo.NewMockAutomationRepo(ctrl),
		runs:        mock_automation_repo.NewMockAutomationRunRepo(ctrl),
		seen:        mock_automation_repo.NewMockAutomationSeenKeyRepo(ctrl),
		id:          mock_automation_svc.NewMockDeviceIdentity(ctrl),
		pub:         mock_automation_svc.NewMockPublisher(ctrl),
		clock:       mock_automation_svc.NewMockClock(ctrl),
		start:       mock_automation_svc.NewMockSessionStarter(ctrl),
		runner:      &switchRunner{},
		automations: map[int64]*automation_entity.Automation{},
		seenKeys:    map[int64]map[string]struct{}{},
		nowMs:       now,
		updateCh:    make(chan string, 100),
		startedCh:   make(chan automation_svc.StartRequest, 16),
		listCh:      make(chan struct{}, 100),
	}
	automation_repo.RegisterAutomation(e.repo)
	automation_repo.RegisterAutomationRun(e.runs)
	automation_repo.RegisterAutomationSeenKey(e.seen)
	t.Cleanup(func() {
		automation_repo.RegisterAutomation(nil)
		automation_repo.RegisterAutomationRun(nil)
		automation_repo.RegisterAutomationSeenKey(nil)
	})
	// 关闭所有默认的会话通道：跟随器收到「没有终态的关闭」就退出，不影响下个用例。
	t.Cleanup(func() {
		e.chMu.Lock()
		defer e.chMu.Unlock()
		for _, ch := range e.outcomes {
			close(ch)
		}
	})

	e.id.EXPECT().SelfFingerprint(gomock.Any()).DoAndReturn(func(context.Context) (devicefp.Carrier, error) {
		return selfFP, nil
	}).AnyTimes()
	e.id.EXPECT().LoggedIn(gomock.Any()).DoAndReturn(func(context.Context) (bool, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.loggedIn, nil
	}).AnyTimes()
	e.id.EXPECT().CurrentAccountID(gomock.Any()).DoAndReturn(func(context.Context) (int64, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.accountID, nil
	}).AnyTimes()
	e.id.EXPECT().DesktopDevices(gomock.Any()).DoAndReturn(func(context.Context) ([]automation_svc.AccountDevice, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		return append([]automation_svc.AccountDevice(nil), e.devices...), nil
	}).AnyTimes()
	e.clock.EXPECT().Now().DoAndReturn(func() int64 { e.mu.Lock(); defer e.mu.Unlock(); return e.nowMs }).AnyTimes()
	e.pub.EXPECT().AutomationChanged(gomock.Any()).DoAndReturn(func(id int64) {
		e.mu.Lock()
		e.published = append(e.published, id)
		e.mu.Unlock()
	}).AnyTimes()

	e.repo.EXPECT().Find(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id int64) (*automation_entity.Automation, error) {
			e.mu.Lock()
			defer e.mu.Unlock()
			return e.automations[id], nil
		}).AnyTimes()
	e.repo.EXPECT().List(gomock.Any()).DoAndReturn(func(context.Context) ([]*automation_entity.Automation, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		out := make([]*automation_entity.Automation, 0, len(e.automations))
		for _, a := range e.automations {
			out = append(out, a)
		}
		return out, nil
	}).AnyTimes()
	e.repo.EXPECT().ListDue(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	e.repo.EXPECT().UpdateNextRunAt(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id, next int64) error {
			e.mu.Lock()
			defer e.mu.Unlock()
			if a := e.automations[id]; a != nil {
				a.NextRunAt = next
			}
			return nil
		}).AnyTimes()
	e.repo.EXPECT().TouchLastChecked(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id, at int64) error {
			e.mu.Lock()
			defer e.mu.Unlock()
			if a := e.automations[id]; a != nil {
				a.LastCheckedAt = at
			}
			return nil
		}).AnyTimes()
	e.repo.EXPECT().UpdateSourceState(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id, at int64, state string) error {
			e.mu.Lock()
			defer e.mu.Unlock()
			if a := e.automations[id]; a != nil {
				a.LastCheckedAt = at
				a.StateJSON = state
			}
			return nil
		}).AnyTimes()

	e.runs.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, run *automation_entity.AutomationRun) error {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.runSeq++
			run.ID = e.runSeq
			run.Revision = 1
			run.Status = consts.ACTIVE
			e.runRows = append(e.runRows, run)
			return nil
		}).AnyTimes()
	e.runs.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, run *automation_entity.AutomationRun) error {
			e.mu.Lock()
			run.Revision++
			status := run.RunStatus
			e.mu.Unlock()
			select {
			case e.updateCh <- status:
			default:
			}
			return nil
		}).AnyTimes()
	e.runs.EXPECT().Find(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id int64) (*automation_entity.AutomationRun, error) {
			e.mu.Lock()
			defer e.mu.Unlock()
			for _, r := range e.runRows {
				if r.ID == id {
					return r, nil
				}
			}
			return nil, nil
		}).AnyTimes()
	e.runs.EXPECT().ListUnfinished(gomock.Any()).DoAndReturn(
		func(context.Context) ([]*automation_entity.AutomationRun, error) {
			rows := e.unfinished()
			select {
			case e.listCh <- struct{}{}:
			default:
			}
			return rows, nil
		}).AnyTimes()
	e.runs.EXPECT().ListByAutomation(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, automationID int64, limit int) ([]*automation_entity.AutomationRun, error) {
			e.mu.Lock()
			defer e.mu.Unlock()
			out := make([]*automation_entity.AutomationRun, 0)
			for _, r := range e.runRows {
				if r.AutomationID == automationID {
					out = append(out, r)
				}
			}
			sort.Slice(out, func(i, j int) bool {
				if out[i].FiredAt != out[j].FiredAt {
					return out[i].FiredAt > out[j].FiredAt
				}
				return out[i].ID > out[j].ID
			})
			if limit > 0 && len(out) > limit {
				out = out[:limit]
			}
			return out, nil
		}).AnyTimes()

	e.seen.EXPECT().ExistingKeys(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, automationID int64, keys []string) (map[string]struct{}, error) {
			e.mu.Lock()
			defer e.mu.Unlock()
			out := map[string]struct{}{}
			for _, key := range keys {
				if _, ok := e.seenKeys[automationID][key]; ok {
					out[key] = struct{}{}
				}
			}
			return out, nil
		}).AnyTimes()
	e.seen.EXPECT().InsertIgnore(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, automationID int64, keys []string) error {
			e.mu.Lock()
			defer e.mu.Unlock()
			if e.seenKeys[automationID] == nil {
				e.seenKeys[automationID] = map[string]struct{}{}
			}
			for _, key := range keys {
				if key != "" {
					e.seenKeys[automationID][key] = struct{}{}
				}
			}
			return nil
		}).AnyTimes()

	e.start.EXPECT().Start(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, req automation_svc.StartRequest) (*automation_svc.StartedSession, error) {
			e.mu.Lock()
			e.started = append(e.started, req)
			fn := e.startFn
			e.mu.Unlock()
			select {
			case e.startedCh <- req:
			default:
			}
			if fn != nil {
				return fn(req)
			}
			return e.defaultStarted(req)
		}).AnyTimes()

	e.svc = automation_svc.New(
		automation_svc.WithDeviceIdentity(e.id),
		automation_svc.WithScriptRunner(e.runner),
		automation_svc.WithSessionStarter(e.start),
		automation_svc.WithPublisher(e.pub),
		automation_svc.WithClock(e.clock),
	)
	return e
}

func (e *runEnv) defaultStarted(req automation_svc.StartRequest) (*automation_svc.StartedSession, error) {
	ch := make(chan automation_svc.SessionState, 16)
	e.chMu.Lock()
	e.outcomes = append(e.outcomes, ch)
	e.chMu.Unlock()
	return &automation_svc.StartedSession{
		SessionID: 42, ConversationID: "conv-42", Title: req.Title,
		DeviceFingerprint: selfFP, DeviceName: "本机 Mac", Outcome: ch,
	}, nil
}

func (e *runEnv) withRunner(r automation_svc.ScriptRunner) {
	e.runner.mu.Lock()
	e.runner.current = r
	e.runner.mu.Unlock()
}

func (e *runEnv) addAutomation(a *automation_entity.Automation) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if a.Status == 0 {
		a.Status = consts.ACTIVE
	}
	e.automations[a.ID] = a
}

func (e *runEnv) addRun(r *automation_entity.AutomationRun) *automation_entity.AutomationRun {
	e.mu.Lock()
	defer e.mu.Unlock()
	if r.ID == 0 {
		e.runSeq++
		r.ID = e.runSeq
	}
	if r.ID > e.runSeq {
		e.runSeq = r.ID
	}
	e.runRows = append(e.runRows, r)
	return r
}

func (e *runEnv) unfinished() []*automation_entity.AutomationRun {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]*automation_entity.AutomationRun, 0)
	for _, r := range e.runRows {
		if r.IsActive() {
			out = append(out, r)
		}
	}
	return out
}

// setAccount 让这台机器以登录 / 未登录出现,并给出账号键与账号里的桌面端。
func (e *runEnv) setAccount(loggedIn bool, accountID int64, devices ...automation_svc.AccountDevice) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.loggedIn, e.accountID, e.devices = loggedIn, accountID, devices
}

func (e *runEnv) setNow(ms int64) {
	e.mu.Lock()
	e.nowMs = ms
	e.mu.Unlock()
}

func (e *runEnv) setStart(fn func(automation_svc.StartRequest) (*automation_svc.StartedSession, error)) {
	e.mu.Lock()
	e.startFn = fn
	e.mu.Unlock()
}

func (e *runEnv) startedRequests() []automation_svc.StartRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]automation_svc.StartRequest(nil), e.started...)
}

func (e *runEnv) runRowsCopy() []*automation_entity.AutomationRun {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]*automation_entity.AutomationRun(nil), e.runRows...)
}

func (e *runEnv) automationLastChecked(a *automation_entity.Automation) int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return a.LastCheckedAt
}

// drainListUnfinished 清掉触发阶段的那几次未收尾查询，只留下跟随器收尾时的那一次。
func (e *runEnv) drainListUnfinished() {
	for {
		select {
		case <-e.listCh:
		default:
			return
		}
	}
}

// waitListUnfinished 等跟随器收尾时再查一次未收尾记录：这是它最后会碰仓储的地方。
func (e *runEnv) waitListUnfinished(t *testing.T) {
	t.Helper()
	select {
	case <-e.listCh:
	case <-time.After(2 * time.Second):
		t.Fatal("跟随器没有走完收尾流程")
	}
}

// waitStatus 等一条运行状态写入（用于观察跟随会话的相位变化）。
func (e *runEnv) waitStatus(t *testing.T, want string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case got := <-e.updateCh:
			if got == want {
				return
			}
		case <-deadline:
			t.Fatalf("没有等到运行状态 %q", want)
		}
	}
}

func automationWithSource() *automation_entity.Automation {
	a := storedAutomation(nil)
	a.SourceEnabled = 1
	a.SourceScript = "printf '{\"items\":[{\"title\":\"PR #1\",\"dedupeKey\":\"k1\"}],\"state\":{\"cursor\":2}}'"
	return a
}

// 非执行设备上触发要被拒绝，并给出可读的专用错误（下一层的收件箱据此改走 server）。
func TestTrigger_GivenAnotherExecutionDevice_ThenDedicatedError(t *testing.T) {
	e := newRunEnv(t)
	a := storedAutomation(nil)
	a.ExecutionDeviceFingerprint = otherFP
	e.addAutomation(a)

	_, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerManual,
	})
	assert.Equal(t, code.AutomationNotExecutionDevice, errCode(t, err))
}

// 两个同时到达的手动触发只能开一轮会话：决策按自动化串行，后到的看到运行中记录就排队。
func TestTrigger_GivenTwoConcurrentTriggers_ThenOnlyOneSessionStarts(t *testing.T) {
	e := newRunEnv(t)
	a := storedAutomation(nil)
	e.addAutomation(a)

	var starts int32
	open := make(chan automation_svc.SessionState)
	t.Cleanup(func() { close(open) })
	e.setStart(func(req automation_svc.StartRequest) (*automation_svc.StartedSession, error) {
		atomic.AddInt32(&starts, 1)
		return &automation_svc.StartedSession{
			SessionID: 42, ConversationID: "conv-42", Title: req.Title,
			DeviceFingerprint: selfFP, DeviceName: "本机 Mac", Outcome: open,
		}, nil
	})

	var wg sync.WaitGroup
	results := make([]*automation_svc.TriggerResult, 2)
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
				AutomationID: a.ID, Source: automation_entity.TriggerManual,
			})
		}(i)
	}
	wg.Wait()

	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	assert.Equal(t, int32(1), atomic.LoadInt32(&starts), "只能开一次会话")
	outcomes := []string{results[0].Outcome, results[1].Outcome}
	assert.ElementsMatch(t, []string{automation_svc.TriggerOutcomeStarted, automation_svc.TriggerOutcomeQueued}, outcomes)
	assert.Len(t, e.runRowsCopy(), 2, "一次开始 + 一条排队记录")
}

// 上一次会话还在跑：定时记「已跳过」（原因写明是哪个会话），远程事件排队、后续事件并入同一条。
func TestTrigger_GivenBusyRunning_ThenScheduleSkipsAndRemoteEventsMergeInOrder(t *testing.T) {
	e := newRunEnv(t)
	a := storedAutomation(nil)
	e.addAutomation(a)
	e.addRun(&automation_entity.AutomationRun{
		AutomationID: a.ID, RunStatus: automation_entity.RunStatusRunning,
		TriggerSource: automation_entity.TriggerManual, SessionID: 9,
		SessionTitle: "每日审查 · 12-10", FiredAt: now - 60_000,
	})
	e.addRun(&automation_entity.AutomationRun{
		AutomationID: a.ID, RunStatus: automation_entity.RunStatusCompleted,
		TriggerSource: automation_entity.TriggerWebhook, FiredAt: now - 120_000,
		PendingEventsJSON: `[{"id":"old","source":"webhook"}]`,
	})

	skip, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerSchedule,
	})
	require.NoError(t, err)
	assert.Equal(t, automation_svc.TriggerOutcomeSkipped, skip.Outcome)
	assert.NotZero(t, skip.RunID)
	assert.Contains(t, skip.Reason, "每日审查 · 12-10", "原因要写明哪个会话还在跑")

	first, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerWebhook,
		Events: []automation_svc.TriggerEvent{
			{ID: "e1", Source: "webhook", Headers: map[string]string{"X-GitHub-Event": "issues"}},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, automation_svc.TriggerOutcomeQueued, first.Outcome)
	assert.NotZero(t, first.RunID)

	merged, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerRemote,
		Events: []automation_svc.TriggerEvent{
			{ID: "e2", Source: "remote"},
			{ID: "e1", Source: "webhook"},  // 已经在排队记录里了
			{ID: "old", Source: "webhook"}, // 已经在最近一条记录里了
			{ID: "e3", Source: "remote"},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, automation_svc.TriggerOutcomeMerged, merged.Outcome)
	assert.Equal(t, first.RunID, merged.RunID, "并入同一条排队记录，不新增")

	var queued *automation_entity.AutomationRun
	for _, r := range e.runRowsCopy() {
		if r.ID == first.RunID {
			queued = r
		}
	}
	require.NotNil(t, queued)
	e.mu.Lock()
	assert.Contains(t, e.published, a.ID, "记录变化要通知界面刷新")
	e.mu.Unlock()
	var events []automation_svc.TriggerEvent
	require.NoError(t, json.Unmarshal([]byte(queued.PendingEventsJSON), &events))
	got := make([]string, 0, len(events))
	for _, ev := range events {
		got = append(got, ev.ID)
	}
	assert.Equal(t, []string{"e1", "e2", "e3"}, got, "保持到达顺序并丢掉重复 / 已处理过的 id")
}

// 数据源没有新条目：只更新上次检查，不写记录、不开会话。
func TestTrigger_GivenSourceWithoutNewItems_ThenOnlyLastCheckedMoves(t *testing.T) {
	e := newRunEnv(t)
	a := automationWithSource()
	e.addAutomation(a)
	e.mu.Lock()
	e.seenKeys[a.ID] = map[string]struct{}{"k1": {}}
	e.mu.Unlock()
	e.withRunner(&fixedRunner{result: sourceOK(`{"cursor":9}`)})
	e.setNow(now + 1_000)

	res, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerSchedule,
	})
	require.NoError(t, err)
	assert.Equal(t, automation_svc.TriggerOutcomeNoItems, res.Outcome)
	assert.Zero(t, res.RunID, "没有记录")
	assert.Empty(t, e.runRowsCopy())
	assert.Equal(t, now+1_000, e.automationLastChecked(a))
	assert.Equal(t, "{}", a.StateJSON, "没有新条目时 state 不动")
	assert.Empty(t, e.startedRequests())
}

// 脚本失败：留下 script_failed 记录，原因里有可读的失败原因和 stderr 尾部，state / 去重不动。
func TestTrigger_GivenScriptFailure_ThenRecordKeepsCauseAndStderrTail(t *testing.T) {
	e := newRunEnv(t)
	a := automationWithSource()
	e.addAutomation(a)
	stderr := make([]byte, 0, 5000)
	for len(stderr) < 5000 {
		stderr = append(stderr, []byte("boom line\n")...)
	}
	stderr = append(stderr, []byte("last-line-marker")...)
	e.withRunner(&fixedRunner{result: &scriptexec.RunResult{ExitCode: 2, Stderr: stderr}})

	res, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerSchedule,
	})
	require.NoError(t, err)
	assert.Equal(t, automation_svc.TriggerOutcomeScriptFailed, res.Outcome)
	rows := e.runRowsCopy()
	require.Len(t, rows, 1)
	run := rows[0]
	assert.Equal(t, automation_entity.RunStatusScriptFailed, run.RunStatus)
	assert.Contains(t, run.Reason, "2", "原因里要有退出码")
	assert.Contains(t, run.Reason, "last-line-marker", "要有 stderr 尾部")
	assert.Less(t, len(run.Reason), 6000, "尾部要有上限")
	assert.Equal(t, "{}", a.StateJSON, "脚本失败不改 state")
	e.mu.Lock()
	assert.Empty(t, e.seenKeys[a.ID])
	e.mu.Unlock()
	assert.Equal(t, now, e.automationLastChecked(a))
}

// 派发失败：记下条目与提示词，但不写去重 / state；下一次触发仍把这些条目算新。
func TestTrigger_GivenDispatchFailure_ThenSeenKeysStayUnwrittenAndItemsComeBack(t *testing.T) {
	e := newRunEnv(t)
	a := automationWithSource()
	e.addAutomation(a)
	e.withRunner(&fixedRunner{result: sourceOK(`{"cursor":2}`)})

	calls := 0
	e.setStart(func(req automation_svc.StartRequest) (*automation_svc.StartedSession, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("没有能运行的设备")
		}
		ch := make(chan automation_svc.SessionState, 4)
		t.Cleanup(func() { close(ch) })
		return &automation_svc.StartedSession{
			SessionID: 42, ConversationID: "conv-42", Title: req.Title,
			DeviceFingerprint: selfFP, DeviceName: "本机 Mac", Outcome: ch,
		}, nil
	})

	first, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerManual,
	})
	require.NoError(t, err)
	assert.Equal(t, automation_svc.TriggerOutcomeDispatchFailed, first.Outcome)
	assert.Contains(t, first.Reason, "没有能运行的设备")
	rows := e.runRowsCopy()
	require.Len(t, rows, 1)
	assert.Equal(t, automation_entity.RunStatusDispatchFailed, rows[0].RunStatus)
	assert.Equal(t, 1, rows[0].ItemCount, "条目留在记录里")
	assert.Contains(t, rows[0].Prompt, "PR #1")
	e.mu.Lock()
	assert.Empty(t, e.seenKeys[a.ID], "派发失败不写去重")
	e.mu.Unlock()
	assert.Equal(t, "{}", a.StateJSON, "派发失败不写 state")
	assert.Equal(t, now, e.automationLastChecked(a), "脚本实际跑过，派发失败也要更新上次检查")

	second, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerManual,
	})
	require.NoError(t, err)
	assert.Equal(t, automation_svc.TriggerOutcomeStarted, second.Outcome)
	started := e.startedRequests()
	require.Len(t, started, 2)
	assert.Contains(t, started[1].Prompt, "PR #1", "派发失败的条目下次仍算新")
	e.mu.Lock()
	assert.Equal(t, map[string]struct{}{"k1": {}}, e.seenKeys[a.ID])
	e.mu.Unlock()
}

// 未启用数据源脚本时派发失败：没有跑过数据源脚本，上次检查时间保持不变。
func TestTrigger_GivenNoSourceAndDispatchFailure_ThenLastCheckedUnchanged(t *testing.T) {
	e := newRunEnv(t)
	a := storedAutomation(nil)
	e.addAutomation(a)
	e.setStart(func(automation_svc.StartRequest) (*automation_svc.StartedSession, error) {
		return nil, errors.New("没有能运行的设备")
	})

	res, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerManual,
	})
	require.NoError(t, err)
	assert.Equal(t, automation_svc.TriggerOutcomeDispatchFailed, res.Outcome)
	assert.Zero(t, e.automationLastChecked(a), "未跑数据源脚本不应更新上次检查")
}

// 记录跟随会话：等你处理 → 运行中 → 完成，记下开始 / 结束 / 耗时。
func TestTrigger_GivenSessionOutcome_ThenRecordFollowsWaitingRunningCompleted(t *testing.T) {
	e := newRunEnv(t)
	a := storedAutomation(nil)
	e.addAutomation(a)
	outcome := make(chan automation_svc.SessionState, 8)
	e.setStart(func(req automation_svc.StartRequest) (*automation_svc.StartedSession, error) {
		return &automation_svc.StartedSession{
			SessionID: 42, ConversationID: "conv-42", Title: req.Title,
			DeviceFingerprint: selfFP, DeviceName: "本机 Mac", Outcome: outcome,
		}, nil
	})

	res, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerManual,
	})
	require.NoError(t, err)
	assert.Equal(t, automation_svc.TriggerOutcomeStarted, res.Outcome)
	e.drainListUnfinished()
	e.waitStatus(t, automation_entity.RunStatusRunning)

	e.setNow(now + 5_000)
	outcome <- automation_svc.SessionState{Phase: automation_svc.SessionPhaseWaiting}
	e.waitStatus(t, automation_entity.RunStatusWaiting)
	e.setNow(now + 9_000)
	outcome <- automation_svc.SessionState{Phase: automation_svc.SessionPhaseRunning}
	e.waitStatus(t, automation_entity.RunStatusRunning)
	e.setNow(now + 30_000)
	outcome <- automation_svc.SessionState{Phase: automation_svc.SessionPhaseCompleted}
	e.waitStatus(t, automation_entity.RunStatusCompleted)
	e.waitListUnfinished(t)

	var run *automation_entity.AutomationRun
	for _, r := range e.runRowsCopy() {
		if r.ID == res.RunID {
			run = r
		}
	}
	require.NotNil(t, run)
	assert.Equal(t, int64(42), run.SessionID)
	assert.Equal(t, "conv-42", run.ConversationID)
	assert.Equal(t, now, run.StartedAt)
	assert.Equal(t, now+30_000, run.FinishedAt)
	assert.Equal(t, int64(30_000), run.DurationMs)
}

// 会话失败：原因取会话错误，状态收为 failed。
func TestTrigger_GivenSessionFailed_ThenReasonIsSessionError(t *testing.T) {
	e := newRunEnv(t)
	a := storedAutomation(nil)
	e.addAutomation(a)
	outcome := make(chan automation_svc.SessionState, 4)
	e.setStart(func(req automation_svc.StartRequest) (*automation_svc.StartedSession, error) {
		return &automation_svc.StartedSession{SessionID: 42, ConversationID: "conv-42", Outcome: outcome}, nil
	})
	res, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerManual,
	})
	require.NoError(t, err)
	e.drainListUnfinished()
	outcome <- automation_svc.SessionState{Phase: automation_svc.SessionPhaseFailed, Error: "模型拒绝了这次请求"}
	e.waitStatus(t, automation_entity.RunStatusFailed)
	e.waitListUnfinished(t)

	var run *automation_entity.AutomationRun
	for _, r := range e.runRowsCopy() {
		if r.ID == res.RunID {
			run = r
		}
	}
	require.NotNil(t, run)
	assert.Equal(t, "模型拒绝了这次请求", run.Reason)
}

// 最近记录里已经出现过的远程事件 id 视为重复投递：直接算已处理，不建记录、不开会话。
func TestTrigger_GivenDuplicateRemoteEvent_ThenNothingHappens(t *testing.T) {
	e := newRunEnv(t)
	a := storedAutomation(nil)
	e.addAutomation(a)
	e.addRun(&automation_entity.AutomationRun{
		AutomationID: a.ID, RunStatus: automation_entity.RunStatusCompleted, FiredAt: now - 1,
		PendingEventsJSON: `[{"id":"e1","source":"remote"}]`,
	})
	res, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerRemote,
		Events: []automation_svc.TriggerEvent{{ID: "e1", Source: "remote"}},
	})
	require.NoError(t, err)
	assert.Equal(t, automation_svc.TriggerOutcomeNoItems, res.Outcome)
	assert.Empty(t, e.startedRequests())
	assert.Len(t, e.runRowsCopy(), 1, "没有新增记录")
}

// 停用的自动化仍可「立即运行」。
func TestRunNow_GivenDisabledAutomation_ThenStillStarts(t *testing.T) {
	e := newRunEnv(t)
	a := storedAutomation(nil)
	a.Enabled = 0
	e.addAutomation(a)

	res, err := e.svc.RunNow(e.ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, automation_svc.TriggerOutcomeStarted, res.Outcome)
	assert.Len(t, e.startedRequests(), 1)
}

// 标题取自动化时区下的日期（MM-DD）：UTC 已经是 03-09，纽约还是 03-08。
func TestTrigger_GivenAutomationTimezone_ThenTitleUsesLocalDate(t *testing.T) {
	e := newRunEnv(t)
	a := storedAutomation(nil)
	a.ScheduleTimezone = "America/New_York"
	e.addAutomation(a)
	// 2026-03-09T03:30:00Z = 2026-03-08 23:30 EDT（夏令时已生效）。
	e.setNow(time.Date(2026, 3, 9, 3, 30, 0, 0, time.UTC).UnixMilli())
	open := make(chan automation_svc.SessionState)
	t.Cleanup(func() { close(open) })
	e.setStart(func(req automation_svc.StartRequest) (*automation_svc.StartedSession, error) {
		return &automation_svc.StartedSession{SessionID: 1, Outcome: open}, nil
	})

	_, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerManual,
	})
	require.NoError(t, err)
	require.Len(t, e.startedRequests(), 1)
	assert.Equal(t, "每日审查 · 03-08", e.startedRequests()[0].Title)
}

// 运行记录 DTO：字段名是 Wails 绑定用的 camelCase，没有会话时 session 为 null。
func TestListRuns_GivenRecords_ThenCamelCaseDTOWithOptionalSession(t *testing.T) {
	e := newRunEnv(t)
	a := storedAutomation(nil)
	e.addAutomation(a)
	e.addRun(&automation_entity.AutomationRun{
		AutomationID: a.ID, RunStatus: automation_entity.RunStatusCompleted,
		TriggerSource: automation_entity.TriggerManual, FiredAt: now, StartedAt: now,
		FinishedAt: now + 2_000, DurationMs: 2_000, ItemCount: 1,
		ItemsJSON: `[{"title":"PR #1","dedupeKey":"k1"}]`, Prompt: "审查 PR #1", Reason: "ok",
		SessionID: 42, ConversationID: "conv-42", SessionTitle: "每日审查 · 12-10",
		SessionDeviceFingerprint: selfFP, SessionDeviceName: "本机 Mac",
	})
	e.addRun(&automation_entity.AutomationRun{
		AutomationID: a.ID, RunStatus: automation_entity.RunStatusSkipped,
		TriggerSource: automation_entity.TriggerSchedule, FiredAt: now - 1,
		Reason: "上次会话还在跑",
	})

	items, err := e.svc.ListRuns(e.ctx, a.ID, 20)
	require.NoError(t, err)
	require.Len(t, items, 2)
	first := items[0] // 新的在前
	require.NotNil(t, first.Session)
	assert.Equal(t, int64(42), first.Session.ID)
	assert.Equal(t, "conv-42", first.Session.ConversationID)
	assert.Equal(t, "每日审查 · 12-10", first.Session.Title)
	assert.Equal(t, selfFP, first.Session.DeviceFingerprint)
	assert.Equal(t, "本机 Mac", first.Session.DeviceName)
	require.Len(t, first.Items, 1)
	assert.Equal(t, "PR #1", first.Items[0].Title)
	assert.Equal(t, "k1", first.Items[0].DedupeKey)
	assert.Nil(t, items[1].Session, "没有会话的记录 session 为 null")

	raw, err := json.Marshal(first)
	require.NoError(t, err)
	for _, key := range []string{`"firedAt"`, `"startedAt"`, `"finishedAt"`, `"durationMs"`, `"itemCount"`, `"session"`, `"conversationId"`, `"deviceFingerprint"`} {
		assert.Contains(t, string(raw), key)
	}
}

// seqRunner 按顺序交回几次脚本结果，并记下每次的 stdin。
type seqRunner struct {
	mu      sync.Mutex
	results []*scriptexec.RunResult
	stdins  [][]byte
}

func (r *seqRunner) Run(_ context.Context, spec scriptexec.RunSpec) (*scriptexec.RunResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stdins = append(r.stdins, append([]byte(nil), spec.Stdin...))
	if len(r.results) == 0 {
		return &scriptexec.RunResult{Stdout: []byte(`{"items":[]}`)}, nil
	}
	res := r.results[0]
	r.results = r.results[1:]
	return res, nil
}

func (r *seqRunner) snapshot() [][]byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([][]byte, 0, len(r.stdins))
	for _, in := range r.stdins {
		out = append(out, append([]byte(nil), in...))
	}
	return out
}

// 上一次会话结束后开始排队记录：同一个记录 id，排队期间合并的事件进脚本 stdin；
// 脚本这次没有新条目时，这条记录收为「无新条目」。
func TestTrigger_GivenQueuedEvents_ThenTheyReachTheScriptAsStdin(t *testing.T) {
	e := newRunEnv(t)
	a := automationWithSource()
	e.addAutomation(a)
	runner := &seqRunner{results: []*scriptexec.RunResult{
		{Stdout: []byte(`{"items":[{"title":"PR #1","dedupeKey":"k1"}]}`)},
		{Stdout: []byte(`{"items":[]}`)},
	}}
	e.withRunner(runner)
	outcome := make(chan automation_svc.SessionState, 8)
	e.setStart(func(req automation_svc.StartRequest) (*automation_svc.StartedSession, error) {
		return &automation_svc.StartedSession{
			SessionID: 42, ConversationID: "conv-42", Title: req.Title,
			DeviceFingerprint: selfFP, DeviceName: "本机 Mac", Outcome: outcome,
		}, nil
	})

	res, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerManual,
	})
	require.NoError(t, err)
	require.Equal(t, automation_svc.TriggerOutcomeStarted, res.Outcome)

	queued, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerWebhook,
		Events: []automation_svc.TriggerEvent{{ID: "w1", Source: "webhook",
			Headers: map[string]string{"X-GitHub-Event": "issues"}}},
	})
	require.NoError(t, err)
	assert.Equal(t, automation_svc.TriggerOutcomeQueued, queued.Outcome)
	e.waitStatus(t, automation_entity.RunStatusRunning)

	// 第一次运行的会话收尾，排队的记录才开始跑。
	e.setNow(now + 1_000)
	outcome <- automation_svc.SessionState{Phase: automation_svc.SessionPhaseCompleted}
	e.waitStatus(t, automation_entity.RunStatusNoItems)

	var run *automation_entity.AutomationRun
	for _, r := range e.runRowsCopy() {
		if r.ID == queued.RunID {
			run = r
		}
	}
	require.NotNil(t, run)
	assert.Equal(t, automation_entity.RunStatusNoItems, run.RunStatus, "排队记录沿用同一个 id 收为无新条目")

	stdins := runner.snapshot()
	require.Len(t, stdins, 2, "排队记录开始时脚本再跑一次")
	var events []automation_svc.TriggerEvent
	require.NoError(t, json.Unmarshal(stdins[1], &events))
	require.Len(t, events, 1)
	assert.Equal(t, "w1", events[0].ID)
}

// gateRunner 在脚本执行里停住，直到测试放行；用来观察全局同时执行的脚本数。
type gateRunner struct {
	mu        sync.Mutex
	entered   int
	enteredCh chan int
	release   chan struct{}
}

func (g *gateRunner) Run(ctx context.Context, _ scriptexec.RunSpec) (*scriptexec.RunResult, error) {
	g.mu.Lock()
	g.entered++
	n := g.entered
	g.mu.Unlock()
	g.enteredCh <- n
	select {
	case <-g.release:
		return &scriptexec.RunResult{Stdout: []byte(`{"items":[]}`)}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// 不同自动化可以并行跑脚本，但全局最多同时 4 个。
func TestTrigger_GivenManyAutomations_ThenAtMostFourScriptsRunAtOnce(t *testing.T) {
	e := newRunEnv(t)
	gate := &gateRunner{enteredCh: make(chan int, 8), release: make(chan struct{})}
	e.withRunner(gate)
	ids := make([]int64, 0, 5)
	for i := 0; i < 5; i++ {
		a := automationWithSource()
		a.ID = int64(100 + i)
		e.addAutomation(a)
		ids = append(ids, a.ID)
	}

	launched := make(chan struct{}, 5)
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			launched <- struct{}{}
			_, _ = e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
				AutomationID: id, Source: automation_entity.TriggerManual,
			})
		}(id)
	}
	for i := 0; i < 5; i++ {
		<-launched
	}
	deadline := time.After(2 * time.Second)
	for i := 0; i < 4; i++ {
		select {
		case <-gate.enteredCh:
		case <-deadline:
			t.Fatal("四个脚本槽没有都被占满")
		}
	}
	select {
	case n := <-gate.enteredCh:
		t.Fatalf("第 %d 个脚本越过了并发上限", n)
	case <-time.After(200 * time.Millisecond):
	}
	close(gate.release)
	wg.Wait()
}

// 没有数据源脚本的自动化收到重复投递的 Webhook（新 eventId，但 X-GitHub-Delivery 已交给过
// Agent）：去重后没有新条目，不能再调用 Agent，也不写运行记录（spec 硬不变式 + 数据源脚本）。
func TestTrigger_GivenNoSourceAndDuplicateWebhookDelivery_ThenAgentNotCalled(t *testing.T) {
	e := newRunEnv(t)
	a := storedAutomation(nil)
	a.SourceEnabled = 0
	a.WebhookEnabled = 1
	a.Prompt = "处理 {{itemCount}} 条：\n{{items}}"
	e.addAutomation(a)
	e.seenKeys[a.ID] = map[string]struct{}{"gh-delivery-dup": {}}

	res, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID,
		Source:       automation_entity.TriggerWebhook,
		Events: []automation_svc.TriggerEvent{{
			ID:         "ev-redelivered",
			Source:     automation_entity.TriggerWebhook,
			ReceivedAt: 1765353600000,
			Headers:    map[string]string{"X-GitHub-Event": "pull_request", "X-GitHub-Delivery": "gh-delivery-dup"},
			Body:       []byte(`{"action":"opened"}`),
		}},
	})
	require.NoError(t, err)
	assert.Equal(t, automation_svc.TriggerOutcomeNoItems, res.Outcome)
	assert.Zero(t, res.RunID)
	assert.Empty(t, e.startedRequests(), "重复的 Webhook 投递去重后无新条目，不得调用 Agent")
	assert.Empty(t, e.runRowsCopy(), "无新条目时不写运行记录")
}

// queuedEventsJSON 是一条排队记录里的事件数组（就是落库的那份 JSON）。
func queuedEventsJSON(t *testing.T, events []automation_svc.TriggerEvent) string {
	t.Helper()
	raw, err := json.Marshal(events)
	require.NoError(t, err)
	return string(raw)
}

// eventIDsOf 解析一段事件数组 JSON，只取事件 id（顺序照旧）。
func eventIDsOf(t *testing.T, raw string) []string {
	t.Helper()
	var events []automation_svc.TriggerEvent
	require.NoError(t, json.Unmarshal([]byte(raw), &events))
	ids := make([]string, 0, len(events))
	for _, ev := range events {
		ids = append(ids, ev.ID)
	}
	return ids
}

// mergeCandidates 造 n 条远程事件，id 带前缀。
func mergeCandidates(n int, prefix string) []automation_svc.TriggerEvent {
	events := make([]automation_svc.TriggerEvent, 0, n)
	for i := 0; i < n; i++ {
		events = append(events, automation_svc.TriggerEvent{
			ID: fmt.Sprintf("%s%d", prefix, i), Source: automation_entity.TriggerWebhook,
		})
	}
	return events
}

// busyWithQueued 摆出「上一次运行还在跑 + 已经合并了这些事件的排队记录」。
func (e *runEnv) busyWithQueued(automationID int64, events []automation_svc.TriggerEvent) *automation_entity.AutomationRun {
	e.addRun(&automation_entity.AutomationRun{
		AutomationID: automationID, RunStatus: automation_entity.RunStatusRunning,
		TriggerSource: automation_entity.TriggerManual, SessionID: 9,
		SessionTitle: "每日审查 · 12-10", FiredAt: now - 60_000,
	})
	return e.addRun(&automation_entity.AutomationRun{
		AutomationID: automationID, RunStatus: automation_entity.RunStatusQueued,
		TriggerSource: automation_entity.TriggerWebhook, FiredAt: now - 30_000,
		PendingEventsJSON: queuedEventsJSON(e.t, events),
	})
}

// 排队记录已经合并到条数上限时再来一个 Webhook：整批拒绝，什么都不写（记录原样、
// 不开会话），事件留在 server 上等它自己的限流与 24 小时过期规则收尾。
func TestTrigger_GivenQueuedRunAtTheEventLimit_ThenTheNextWebhookIsRefused(t *testing.T) {
	e := newRunEnv(t)
	a := storedAutomation(nil)
	e.addAutomation(a)
	queued := e.busyWithQueued(a.ID, mergeCandidates(200, "queued-"))
	before := queued.PendingEventsJSON

	_, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerWebhook,
		Events: []automation_svc.TriggerEvent{{ID: "overflow", Source: automation_entity.TriggerWebhook}},
	})
	assert.Equal(t, code.AutomationQueueFull, errCode(t, err), "要交回专用错误，不是通用失败")
	assert.Equal(t, before, queued.PendingEventsJSON, "拒绝必须发生在写库之前")
	assert.Len(t, e.runRowsCopy(), 2, "不新增运行记录")
	assert.Empty(t, e.startedRequests())
}

// 排队记录已经接近字节上限时，合并一个把总量推过 8 MiB 的事件被拒绝；小事件仍然并得进去
// （挡的是体积，不是「排队记录已经有事件」）。
func TestTrigger_GivenQueuedRunNearTheByteLimit_ThenMergingPastItIsRefused(t *testing.T) {
	e := newRunEnv(t)
	a := storedAutomation(nil)
	e.addAutomation(a)
	pending := []automation_svc.TriggerEvent{{
		ID: "big", Source: automation_entity.TriggerWebhook,
		Body: json.RawMessage(`"` + strings.Repeat("x", 7<<20) + `"`),
	}}
	queued := e.busyWithQueued(a.ID, pending)
	before := queued.PendingEventsJSON

	_, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerWebhook,
		Events: []automation_svc.TriggerEvent{{
			ID: "more", Source: automation_entity.TriggerWebhook,
			Body: json.RawMessage(`"` + strings.Repeat("y", 2<<20) + `"`),
		}},
	})
	assert.Equal(t, code.AutomationQueueFull, errCode(t, err))
	assert.Equal(t, before, queued.PendingEventsJSON, "拒绝发生在写库之前")

	merged, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerWebhook,
		Events: []automation_svc.TriggerEvent{{ID: "small", Source: automation_entity.TriggerWebhook}},
	})
	require.NoError(t, err)
	assert.Equal(t, automation_svc.TriggerOutcomeMerged, merged.Outcome, "没超上限的事件照常合并")
	assert.Equal(t, []string{"big", "small"}, eventIDsOf(t, queued.PendingEventsJSON))
}

// 排队记录满了，但这次投递的事件 id 都已经合并过：算已接管（收件箱照常确认），不是错误。
func TestTrigger_GivenFullQueueAndDuplicateEventID_ThenItCountsAsHandled(t *testing.T) {
	e := newRunEnv(t)
	a := storedAutomation(nil)
	e.addAutomation(a)
	e.busyWithQueued(a.ID, mergeCandidates(200, "queued-"))

	res, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerWebhook,
		Events: []automation_svc.TriggerEvent{{ID: "queued-7", Source: automation_entity.TriggerWebhook}},
	})
	require.NoError(t, err)
	assert.Equal(t, automation_svc.TriggerOutcomeNoItems, res.Outcome)
	assert.Zero(t, res.RunID)
	assert.Len(t, e.runRowsCopy(), 2, "重复投递不新增记录")
}

// 满的只是远程事件数组：本机手动运行不带事件，照样并进排队记录。
func TestTrigger_GivenFullQueue_ThenManualTriggerStillMerges(t *testing.T) {
	e := newRunEnv(t)
	a := storedAutomation(nil)
	e.addAutomation(a)
	queued := e.busyWithQueued(a.ID, mergeCandidates(200, "queued-"))

	res, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerManual,
	})
	require.NoError(t, err)
	assert.Equal(t, automation_svc.TriggerOutcomeMerged, res.Outcome)
	assert.Equal(t, queued.ID, res.RunID)
	assert.Len(t, eventIDsOf(t, queued.PendingEventsJSON), 200, "手动运行不带来事件，队列不增长")
}

// 记录里已经存着超出上限的事件数组（旧版本写下的）：本机手动运行照样并得进去 —— 它一条
// 事件都不带，不会让数组再变大。
func TestTrigger_GivenQueueAlreadyOverTheLimit_ThenManualTriggerStillMerges(t *testing.T) {
	e := newRunEnv(t)
	a := storedAutomation(nil)
	e.addAutomation(a)
	queued := e.busyWithQueued(a.ID, mergeCandidates(201, "legacy-"))

	res, err := e.svc.Trigger(e.ctx, &automation_svc.TriggerRequest{
		AutomationID: a.ID, Source: automation_entity.TriggerManual,
	})
	require.NoError(t, err)
	assert.Equal(t, automation_svc.TriggerOutcomeMerged, res.Outcome)
	assert.Equal(t, queued.ID, res.RunID)
}
