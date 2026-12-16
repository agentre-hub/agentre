package automation_svc

import (
	"context"
	"errors"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/scriptexec"
	"github.com/agentre-hub/agentre/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

const now = int64(1796860800000)

const selfTestFP = devicefp.Carrier("sha256:self")
const otherTestFP = devicefp.Carrier("sha256:other")

// fakeClock 是可控时钟：调度与完成耗时都以它为准，测试里不睡觉。
type fakeClock struct {
	mu sync.Mutex
	ms int64
}

func (c *fakeClock) Now() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ms
}

func (c *fakeClock) Set(ms int64) {
	c.mu.Lock()
	c.ms = ms
	c.mu.Unlock()
}

type fakeIdentity struct {
	self     devicefp.Carrier
	loggedIn bool
}

func (f *fakeIdentity) SelfFingerprint(context.Context) (devicefp.Carrier, error) {
	return f.self, nil
}
func (f *fakeIdentity) LoggedIn(context.Context) (bool, error) { return f.loggedIn, nil }
func (f *fakeIdentity) DesktopDevices(context.Context) ([]AccountDevice, error) {
	return nil, nil
}
func (f *fakeIdentity) CurrentAccountID(context.Context) (int64, error) { return 0, nil }

type fakeAutomationRepo struct {
	mu     sync.Mutex
	rows   map[int64]*automation_entity.Automation
	list   []*automation_entity.Automation
	due    []*automation_entity.Automation
	dueErr error

	nextRunWrites map[int64]int64
	touchWrites   map[int64]int64
	stateWrites   map[int64]string
	stateDone     chan int64
	findCh        chan int64
}

func newFakeAutomationRepo() *fakeAutomationRepo {
	return &fakeAutomationRepo{
		rows:          map[int64]*automation_entity.Automation{},
		nextRunWrites: map[int64]int64{},
		touchWrites:   map[int64]int64{},
		stateWrites:   map[int64]string{},
		stateDone:     make(chan int64, 100),
		findCh:        make(chan int64, 100),
	}
}

func (r *fakeAutomationRepo) add(a *automation_entity.Automation) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a.Status == 0 {
		a.Status = consts.ACTIVE
	}
	r.rows[a.ID] = a
	r.list = append(r.list, a)
}

func (r *fakeAutomationRepo) setDue(a ...*automation_entity.Automation) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.due = append([]*automation_entity.Automation(nil), a...)
}

func (r *fakeAutomationRepo) nextRun(id int64) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.nextRunWrites[id]
}

func (r *fakeAutomationRepo) remove(id int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.rows, id)
	for i, a := range r.list {
		if a.ID == id {
			r.list = append(r.list[:i], r.list[i+1:]...)
			break
		}
	}
}

func (r *fakeAutomationRepo) update(id int64, fn func(*automation_entity.Automation)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a := r.rows[id]; a != nil {
		fn(a)
	}
}

func (r *fakeAutomationRepo) stateOf(id int64) (string, int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stateWrites[id], r.touchWrites[id]
}

func (r *fakeAutomationRepo) Create(context.Context, *automation_entity.Automation) error { return nil }
func (r *fakeAutomationRepo) Update(context.Context, *automation_entity.Automation) error { return nil }
func (r *fakeAutomationRepo) Find(_ context.Context, id int64) (*automation_entity.Automation, error) {
	r.mu.Lock()
	var snapshot *automation_entity.Automation
	if row := r.rows[id]; row != nil {
		// 每次读库都是一份新的快照，和真实仓储一样：调用方持有的旧对象不会跟着变。
		copied := *row
		snapshot = &copied
	}
	r.mu.Unlock()
	select {
	case r.findCh <- id:
	default:
	}
	return snapshot, nil
}
func (r *fakeAutomationRepo) FindByName(context.Context, string) (*automation_entity.Automation, error) {
	return nil, nil
}
func (r *fakeAutomationRepo) FindBySyncID(context.Context, string) (*automation_entity.Automation, error) {
	return nil, nil
}
func (r *fakeAutomationRepo) FindBySyncIDAnyStatus(context.Context, string) (*automation_entity.Automation, error) {
	return nil, nil
}
func (r *fakeAutomationRepo) List(context.Context) ([]*automation_entity.Automation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*automation_entity.Automation(nil), r.list...), nil
}
func (r *fakeAutomationRepo) ListDue(_ context.Context, now int64) ([]*automation_entity.Automation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.dueErr != nil {
		return nil, r.dueErr
	}
	out := make([]*automation_entity.Automation, 0, len(r.due))
	for _, a := range r.due {
		if a.IsEnabled() && a.IsScheduleEnabled() && a.NextRunAt > 0 && a.NextRunAt <= now {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NextRunAt < out[j].NextRunAt })
	return out, nil
}
func (r *fakeAutomationRepo) UpdateNextRunAt(_ context.Context, id, next int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextRunWrites[id] = next
	if a := r.rows[id]; a != nil {
		a.NextRunAt = next
	}
	return nil
}
func (r *fakeAutomationRepo) UpdateRuntimeState(_ context.Context, id, next, last int64, state string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextRunWrites[id] = next
	r.touchWrites[id] = last
	r.stateWrites[id] = state
	return nil
}
func (r *fakeAutomationRepo) TouchLastChecked(_ context.Context, id, last int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.touchWrites[id] = last
	return nil
}
func (r *fakeAutomationRepo) UpdateSourceState(ctx context.Context, id, last int64, state string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	r.touchWrites[id] = last
	r.stateWrites[id] = state
	r.mu.Unlock()
	r.stateDone <- id
	return nil
}
func (r *fakeAutomationRepo) Delete(context.Context, int64) error { return nil }

type runUpdate struct {
	id         int64
	status     string
	finishedAt int64
	durationMs int64
	reason     string
	sessionID  int64
}

type runPersist struct {
	status    string
	sessionID int64
}

type fakeRunRepo struct {
	mu             sync.Mutex
	rows           []*automation_entity.AutomationRun
	seq            int64
	updates        chan runUpdate
	listed         chan struct{}
	updateCalls    int
	updateFailures int
	persisted      map[int64]runPersist
}

func newFakeRunRepo() *fakeRunRepo {
	return &fakeRunRepo{
		updates:   make(chan runUpdate, 100),
		listed:    make(chan struct{}, 100),
		persisted: map[int64]runPersist{},
	}
}

func (r *fakeRunRepo) add(run *automation_entity.AutomationRun) *automation_entity.AutomationRun {
	r.mu.Lock()
	defer r.mu.Unlock()
	if run.ID == 0 {
		r.seq++
		run.ID = r.seq
	}
	if run.ID > r.seq {
		r.seq = run.ID
	}
	r.rows = append(r.rows, run)
	r.persisted[run.ID] = runPersist{status: run.RunStatus, sessionID: run.SessionID}
	return run
}

func (r *fakeRunRepo) get(id int64) *automation_entity.AutomationRun {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, row := range r.rows {
		if row.ID == id {
			return row
		}
	}
	return nil
}

func (r *fakeRunRepo) Create(ctx context.Context, run *automation_entity.AutomationRun) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.add(run)
	return nil
}

func (r *fakeRunRepo) Update(ctx context.Context, run *automation_entity.AutomationRun) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	r.updateCalls++
	if r.updateFailures > 0 {
		r.updateFailures--
		r.mu.Unlock()
		return errors.New("database write failed")
	}
	r.persisted[run.ID] = runPersist{status: run.RunStatus, sessionID: run.SessionID}
	u := runUpdate{id: run.ID, status: run.RunStatus, finishedAt: run.FinishedAt, durationMs: run.DurationMs, reason: run.Reason, sessionID: run.SessionID}
	r.mu.Unlock()
	r.updates <- u
	return nil
}

func (r *fakeRunRepo) persistedOf(id int64) runPersist {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.persisted[id]
}

func (r *fakeRunRepo) calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.updateCalls
}

func (r *fakeRunRepo) Find(_ context.Context, id int64) (*automation_entity.AutomationRun, error) {
	return r.get(id), nil
}

func (r *fakeRunRepo) ListByAutomation(_ context.Context, automationID int64, limit int) ([]*automation_entity.AutomationRun, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*automation_entity.AutomationRun, 0)
	for _, row := range r.rows {
		if row.AutomationID == automationID {
			out = append(out, row)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FiredAt > out[j].FiredAt })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (r *fakeRunRepo) LatestByAutomationIDs(context.Context, []int64) (map[int64]*automation_entity.AutomationRun, error) {
	return map[int64]*automation_entity.AutomationRun{}, nil
}

func (r *fakeRunRepo) ListUnfinished(context.Context) ([]*automation_entity.AutomationRun, error) {
	r.mu.Lock()
	out := make([]*automation_entity.AutomationRun, 0)
	for _, row := range r.rows {
		if row.IsActive() {
			out = append(out, row)
		}
	}
	r.mu.Unlock()
	r.listed <- struct{}{}
	return out, nil
}

func (e *schedEnv) waitListUnfinished(t *testing.T) {
	t.Helper()
	select {
	case <-e.rrepo.listed:
	case <-time.After(2 * time.Second):
		t.Fatal("跟随器没有走完收尾流程")
	}
}

func (r *fakeRunRepo) ListNeedingReport(context.Context, int64, int) ([]*automation_entity.AutomationRun, error) {
	return nil, nil
}
func (r *fakeRunRepo) MarkReported(context.Context, int64, int64) error { return nil }

type fakeSeenRepo struct {
	mu          sync.Mutex
	keys        map[int64]map[string]struct{}
	existingErr error
	existingCh  chan struct{}
}

func newFakeSeenRepo() *fakeSeenRepo {
	return &fakeSeenRepo{keys: map[int64]map[string]struct{}{}, existingCh: make(chan struct{}, 100)}
}

func (r *fakeSeenRepo) ExistingKeys(ctx context.Context, automationID int64, keys []string) (map[string]struct{}, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	err := r.existingErr
	out := map[string]struct{}{}
	for _, key := range keys {
		if _, ok := r.keys[automationID][key]; ok {
			out[key] = struct{}{}
		}
	}
	r.mu.Unlock()
	r.existingCh <- struct{}{}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *fakeSeenRepo) setExistingErr(err error) {
	r.mu.Lock()
	r.existingErr = err
	r.mu.Unlock()
}

func (r *fakeSeenRepo) snapshot(automationID int64) map[string]struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]struct{}{}
	for key := range r.keys[automationID] {
		out[key] = struct{}{}
	}
	return out
}

func (r *fakeSeenRepo) InsertIgnore(ctx context.Context, automationID int64, keys []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.keys[automationID] == nil {
		r.keys[automationID] = map[string]struct{}{}
	}
	for _, key := range keys {
		if key != "" {
			r.keys[automationID][key] = struct{}{}
		}
	}
	return nil
}

type fakeStarter struct {
	mu       sync.Mutex
	fn       func(StartRequest) (*StartedSession, error)
	requests []StartRequest
	calls    chan StartRequest
}

func newFakeStarter() *fakeStarter {
	return &fakeStarter{calls: make(chan StartRequest, 16)}
}

func (s *fakeStarter) Start(_ context.Context, req StartRequest) (*StartedSession, error) {
	s.mu.Lock()
	s.requests = append(s.requests, req)
	fn := s.fn
	s.mu.Unlock()
	s.calls <- req
	if fn != nil {
		return fn(req)
	}
	ch := make(chan SessionState)
	close(ch) // 没有终态的关闭 = 跟随器退出且记录保持未收尾，测试不必再等它
	return &StartedSession{SessionID: 1, ConversationID: "conv", Title: req.Title, Outcome: ch}, nil
}

func (s *fakeStarter) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

type fakeWatcher struct {
	mu sync.Mutex
	fn func(int64) (<-chan SessionState, error)
}

func (w *fakeWatcher) Resume(_ context.Context, sessionID int64) (<-chan SessionState, error) {
	w.mu.Lock()
	fn := w.fn
	w.mu.Unlock()
	if fn == nil {
		return nil, ErrSessionGone
	}
	return fn(sessionID)
}

type fakePublisher struct {
	mu  sync.Mutex
	ids []int64
}

func (p *fakePublisher) AutomationChanged(id int64) {
	p.mu.Lock()
	p.ids = append(p.ids, id)
	p.mu.Unlock()
}

type errRunner struct{}

func (errRunner) Run(context.Context, scriptexec.RunSpec) (*scriptexec.RunResult, error) {
	return nil, errors.New("unexpected script run")
}

type schedEnv struct {
	ctx      context.Context
	arepo    *fakeAutomationRepo
	rrepo    *fakeRunRepo
	seen     *fakeSeenRepo
	identity *fakeIdentity
	starter  *fakeStarter
	watcher  *fakeWatcher
	pub      *fakePublisher
	clock    *fakeClock
	svc      *automationSvc
}

func newSchedEnv(t *testing.T) *schedEnv {
	t.Helper()
	e := &schedEnv{
		ctx:      context.Background(),
		arepo:    newFakeAutomationRepo(),
		rrepo:    newFakeRunRepo(),
		seen:     newFakeSeenRepo(),
		identity: &fakeIdentity{self: selfTestFP},
		starter:  newFakeStarter(),
		watcher:  &fakeWatcher{},
		pub:      &fakePublisher{},
		clock:    &fakeClock{ms: now},
	}
	automation_repo.RegisterAutomation(e.arepo)
	automation_repo.RegisterAutomationRun(e.rrepo)
	automation_repo.RegisterAutomationSeenKey(e.seen)
	t.Cleanup(func() {
		automation_repo.RegisterAutomation(nil)
		automation_repo.RegisterAutomationRun(nil)
		automation_repo.RegisterAutomationSeenKey(nil)
	})
	if e.svc == nil {
		e.svc = New(
			WithDeviceIdentity(e.identity),
			WithScriptRunner(errRunner{}),
			WithSessionStarter(e.starter),
			WithSessionWatcher(e.watcher),
			WithPublisher(e.pub),
			WithClock(e.clock),
		).(*automationSvc)
	}
	return e
}

func (e *schedEnv) waitStateWritten(t *testing.T, id int64) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case got := <-e.arepo.stateDone:
			if got == id {
				return
			}
		case <-deadline:
			t.Fatalf("没有等到自动化 %d 的 state 写入", id)
		}
	}
}

func (e *schedEnv) waitRunUpdate(t *testing.T, id int64, status string) runUpdate {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case u := <-e.rrepo.updates:
			if u.id == id && u.status == status {
				return u
			}
		case <-deadline:
			t.Fatalf("没有等到运行 %d 变成 %q", id, status)
		}
	}
}

// 会话订阅通道没交终态就关闭（进程关停）：记录保持未收尾，留给下一次启动恢复。
func TestFollow_GivenChannelClosedWithoutTerminal_ThenRecordStaysUnfinished(t *testing.T) {
	e := newSchedEnv(t)
	run := e.rrepo.add(&automation_entity.AutomationRun{
		AutomationID: 7, RunStatus: automation_entity.RunStatusRunning, SessionID: 5, StartedAt: now,
	})
	ch := make(chan SessionState)
	close(ch)

	e.svc.follow(context.Background(), run, ch)

	stored := e.rrepo.get(run.ID)
	assert.Equal(t, automation_entity.RunStatusRunning, stored.RunStatus)
	select {
	case u := <-e.rrepo.updates:
		t.Fatalf("关停不该写终态，却写了 %v", u)
	default:
	}
}

// 调度器取消后再来终态也不写：取消要停得干净，且不能把记录收成失败。
func TestFollow_GivenCanceledContext_ThenNoTerminalWrite(t *testing.T) {
	e := newSchedEnv(t)
	run := e.rrepo.add(&automation_entity.AutomationRun{
		AutomationID: 7, RunStatus: automation_entity.RunStatusRunning, SessionID: 5, StartedAt: now,
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ch := make(chan SessionState, 1)
	e.svc.follow(ctx, run, ch)
	ch <- SessionState{Phase: SessionPhaseCompleted}

	assert.Equal(t, automation_entity.RunStatusRunning, e.rrepo.get(run.ID).RunStatus)
	select {
	case u := <-e.rrepo.updates:
		t.Fatalf("取消后不该写终态，却写了 %v", u)
	default:
	}
}

// 启动时把错过的定时点从「现在」重算：纽约 9 点、跨过夏令时切换后仍是当地 9 点。
func TestStartScheduler_GivenMissedSchedule_ThenNextRunRecomputedFromNow(t *testing.T) {
	e := newSchedEnv(t)
	a := &automation_entity.Automation{
		ID: 7, Name: "daily", Enabled: 1, ScheduleEnabled: 1, Status: consts.ACTIVE,
	}
	a.ScheduleCron = "0 9 * * *"
	a.ScheduleTimezone = "America/New_York"
	a.NextRunAt = now - 3_600_000
	e.arepo.add(a)
	// 2026-03-07 09:30 EST（14:30Z）；下一次是 2026-03-08 09:00 EDT（13:00Z）。
	at := time.Date(2026, 3, 7, 14, 30, 0, 0, time.UTC)
	e.clock.Set(at.UnixMilli())
	want := time.Date(2026, 3, 8, 13, 0, 0, 0, time.UTC).UnixMilli()

	cancel := e.svc.StartScheduler(e.ctx)
	defer cancel()

	assert.Equal(t, want, e.arepo.nextRun(a.ID), "错过的点不补跑，直接从现在的下次点开始")
	assert.Equal(t, 0, e.starter.count(), "下次运行在未来，现在不该触发")
}

// 启动恢复：运行中的继续跟随、已消失的收为出错；排队中的等同一条自动化收尾后再开始。
func TestStartScheduler_GivenRunningAndQueued_ThenQueuedStartsAfterRunning(t *testing.T) {
	e := newSchedEnv(t)
	e.arepo.add(&automation_entity.Automation{ID: 7, Name: "七号", Enabled: 1, AgentID: 70, Prompt: "p7", Status: consts.ACTIVE})
	e.arepo.add(&automation_entity.Automation{ID: 8, Name: "八号", Enabled: 1, AgentID: 80, Prompt: "p8", Status: consts.ACTIVE})
	e.rrepo.add(&automation_entity.AutomationRun{
		AutomationID: 7, RunStatus: automation_entity.RunStatusRunning, SessionID: 11, StartedAt: now,
	})
	e.rrepo.add(&automation_entity.AutomationRun{
		AutomationID: 7, RunStatus: automation_entity.RunStatusQueued, FiredAt: now - 10, PendingEventsJSON: "[]",
	})
	e.rrepo.add(&automation_entity.AutomationRun{
		AutomationID: 8, RunStatus: automation_entity.RunStatusQueued, FiredAt: now - 9, PendingEventsJSON: "[]",
	})
	resumed := make(chan SessionState, 4)
	e.watcher.fn = func(sessionID int64) (<-chan SessionState, error) {
		assert.Equal(t, int64(11), sessionID)
		return resumed, nil
	}
	e.clock.Set(now + 1_000)

	cancel := e.svc.StartScheduler(e.ctx)
	defer cancel()

	first := <-e.starter.calls
	require.NotNil(t, first)
	assert.Equal(t, int64(80), first.AgentID, "先启动没有运行中记录的排队自动化")
	e.waitStateWritten(t, 8)
	// 七号还在跑，它的排队记录不能抢跑。
	assert.Equal(t, 1, e.starter.count())

	e.clock.Set(now + 60_000)
	resumed <- SessionState{Phase: SessionPhaseCompleted}
	e.waitRunUpdate(t, 1, automation_entity.RunStatusCompleted)
	second := <-e.starter.calls
	assert.Equal(t, int64(70), second.AgentID, "七号的运行收尾后才启动它的排队记录")
	e.waitStateWritten(t, 7)
}

// 恢复时会话已不存在：记录收为 failed，原因可读。
func TestStartScheduler_GivenSessionGone_ThenRunFailed(t *testing.T) {
	e := newSchedEnv(t)
	e.arepo.add(&automation_entity.Automation{ID: 7, Name: "七号", Enabled: 1, AgentID: 70, Prompt: "p", Status: consts.ACTIVE})
	e.rrepo.add(&automation_entity.AutomationRun{
		AutomationID: 7, RunStatus: automation_entity.RunStatusWaiting, SessionID: 11, StartedAt: now,
	})
	e.watcher.fn = func(int64) (<-chan SessionState, error) { return nil, ErrSessionGone }

	cancel := e.svc.StartScheduler(e.ctx)
	defer cancel()

	u := e.waitRunUpdate(t, 1, automation_entity.RunStatusFailed)
	e.waitListUnfinished(t)
	assert.Equal(t, i18n.T(e.ctx, code.AutomationSessionGone), u.reason)
}

// 到点触发：先推进下次运行时间，再在后台触发；执行设备是别的机器时只推进不触发。
// 某个 tick 的数据库错误不能让下一轮停摆。
func TestTick_GivenDueRows_ThenAdvanceFirstAndTriggerOnlyLocally(t *testing.T) {
	e := newSchedEnv(t)
	local := &automation_entity.Automation{
		ID: 7, Name: "本机", Enabled: 1, AgentID: 70, Prompt: "p7", Status: consts.ACTIVE,
		ScheduleEnabled: 1, ScheduleCron: "0 9 * * *", ScheduleTimezone: "UTC", NextRunAt: now,
	}
	remote := &automation_entity.Automation{
		ID: 8, Name: "另一台", Enabled: 1, AgentID: 80, Prompt: "p8", Status: consts.ACTIVE,
		ExecutionDeviceFingerprint: otherTestFP,
		ScheduleEnabled:            1, ScheduleCron: "0 9 * * *", ScheduleTimezone: "UTC", NextRunAt: now,
	}
	e.arepo.add(local)
	e.arepo.add(remote)
	e.arepo.setDue(local, remote)

	// 一个到点的 tick 里数据库报错：tick 正常返回，下一轮照常工作。
	e.arepo.dueErr = errors.New("db is busy")
	e.svc.tick(e.ctx)
	assert.Equal(t, 0, e.starter.count())
	e.arepo.dueErr = nil

	e.svc.tick(e.ctx)
	req := <-e.starter.calls
	assert.Equal(t, int64(70), req.AgentID)
	e.waitStateWritten(t, 7)
	assert.Greater(t, e.arepo.nextRun(local.ID), now, "先推进下次运行时间再触发")
	assert.Equal(t, 1, e.starter.count(), "另一台设备只推进不触发")
}

// 取消调度器：tick 循环结束，跟随中的会话不再写终态。
func TestStartScheduler_GivenCancel_ThenLoopAndFollowersStop(t *testing.T) {
	e := newSchedEnv(t)
	e.arepo.add(&automation_entity.Automation{ID: 7, Name: "七号", Enabled: 1, AgentID: 70, Prompt: "p", Status: consts.ACTIVE})
	e.rrepo.add(&automation_entity.AutomationRun{
		AutomationID: 7, RunStatus: automation_entity.RunStatusRunning, SessionID: 11, StartedAt: now,
	})
	resumed := make(chan SessionState, 4)
	e.watcher.fn = func(int64) (<-chan SessionState, error) { return resumed, nil }

	cancel := e.svc.StartScheduler(e.ctx)
	e.svc.sched.mu.Lock()
	done := e.svc.sched.loopDone
	e.svc.sched.mu.Unlock()
	require.NotNil(t, done)

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("取消后 tick 循环没有退出")
	}

	resumed <- SessionState{Phase: SessionPhaseFailed, Error: "不该写进去"}
	select {
	case u := <-e.rrepo.updates:
		t.Fatalf("取消后跟随器仍写了状态 %v", u)
	case <-time.After(100 * time.Millisecond):
	}
	assert.Equal(t, automation_entity.RunStatusRunning, e.rrepo.get(1).RunStatus)
}

// 自动化删除后它的排队记录不能再开始：找不到定义就停在排队里，不派发也不报错刷屏。
func TestStartQueuedRun_GivenDeletedAutomation_ThenNothingStarts(t *testing.T) {
	e := newSchedEnv(t)
	e.rrepo.add(&automation_entity.AutomationRun{
		AutomationID: 99, RunStatus: automation_entity.RunStatusQueued, FiredAt: now, PendingEventsJSON: "[]",
	})

	e.svc.startQueuedRun(e.ctx, 99, 1)

	assert.Equal(t, 0, e.starter.count())
	assert.Equal(t, automation_entity.RunStatusQueued, e.rrepo.get(1).RunStatus)
}
