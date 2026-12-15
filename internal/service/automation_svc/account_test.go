package automation_svc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// fakeInbox 是 server 收件箱的测试替身：记下每次认领与确认，认领内容由用例给。
type fakeInbox struct {
	mu       sync.Mutex
	claims   []*syncwire.AutomationInboxClaim
	claimAt  int
	claimN   int32
	ackIDs   []string
	ackCalls int
	block    chan struct{}
	entered  chan struct{}
	err      error
	// respectContext 让认领检查调用方的 ctx：用来证明拉取跑在调度器上下文上。
	respectContext bool
}

func (f *fakeInbox) Claim(ctx context.Context, _ int) (*syncwire.AutomationInboxClaim, error) {
	if f.respectContext && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	atomic.AddInt32(&f.claimN, 1)
	if f.entered != nil {
		select {
		case f.entered <- struct{}{}:
		default:
		}
	}
	if f.block != nil {
		<-f.block
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	if f.claimAt >= len(f.claims) {
		return &syncwire.AutomationInboxClaim{Events: []syncwire.AutomationTriggerEvent{}}, nil
	}
	claim := f.claims[f.claimAt]
	f.claimAt++
	return claim, nil
}

func (f *fakeInbox) Ack(_ context.Context, ids []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ackCalls++
	f.ackIDs = append(f.ackIDs, ids...)
	return nil
}

func (f *fakeInbox) acked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.ackIDs...)
}

// fakeReporter 是运行记录账号侧读写的测试替身。
type fakeReporter struct {
	mu       sync.Mutex
	reports  [][]syncwire.AutomationRunReport
	result   *syncwire.AutomationRunsResult
	err      error
	listRuns []syncwire.AutomationRunReport
	lastRuns []syncwire.AutomationLastRun
	// rejectBatch 让多条的请求以「坏请求 / 太大」被拒；rejectUID 让单条请求按 uid 被拒。
	rejectBatch bool
	rejectUID   map[string]int
	calls       [][]string
}

func (f *fakeReporter) Report(_ context.Context, runs []syncwire.AutomationRunReport) (*syncwire.AutomationRunsResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reports = append(f.reports, append([]syncwire.AutomationRunReport(nil), runs...))
	uids := make([]string, 0, len(runs))
	for _, run := range runs {
		uids = append(uids, run.RunUID)
	}
	f.calls = append(f.calls, uids)
	if f.err != nil {
		return nil, f.err
	}
	if f.rejectBatch && len(runs) > 1 {
		return nil, &automation_svc.ServerError{StatusCode: 413, Message: "too large"}
	}
	for _, run := range runs {
		if status, ok := f.rejectUID[run.RunUID]; ok {
			return nil, &automation_svc.ServerError{StatusCode: status, Message: "bad run"}
		}
	}
	if f.result != nil {
		return f.result, nil
	}
	out := &syncwire.AutomationRunsResult{}
	for _, run := range runs {
		out.Accepted = append(out.Accepted, run.RunUID)
	}
	return out, nil
}

func (f *fakeReporter) ListRuns(context.Context, string, int) ([]syncwire.AutomationRunReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]syncwire.AutomationRunReport(nil), f.listRuns...), f.err
}

func (f *fakeReporter) ListLastRuns(context.Context) ([]syncwire.AutomationLastRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]syncwire.AutomationLastRun(nil), f.lastRuns...), nil
}

func (f *fakeReporter) sent() []syncwire.AutomationRunReport {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []syncwire.AutomationRunReport{}
	for _, batch := range f.reports {
		out = append(out, batch...)
	}
	return out
}

// fakeRemote 是「由另一台设备执行」时的那三个 server 动作。
type fakeRemote struct {
	mu      sync.Mutex
	run     *syncwire.AutomationRunResult
	hook    *syncwire.AutomationWebhook
	err     error
	request []string
	secret  string
}

func (f *fakeRemote) RequestRun(_ context.Context, syncID string) (*syncwire.AutomationRunResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.request = append(f.request, syncID)
	return f.run, f.err
}

func (f *fakeRemote) OpenWebhook(_ context.Context, syncID string) (*syncwire.AutomationWebhook, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.request = append(f.request, "webhook:"+syncID)
	return f.hook, f.err
}

func (f *fakeRemote) RotateWebhook(_ context.Context, syncID string) (*syncwire.AutomationWebhook, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.request = append(f.request, "rotate:"+syncID)
	return f.hook, f.err
}

func (f *fakeRemote) SetWebhookSecret(_ context.Context, syncID, secret string) (*syncwire.AutomationWebhook, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.request = append(f.request, "secret:"+syncID)
	f.secret = secret
	return f.hook, f.err
}

// withAccountPorts 在 runEnv 的触发装配上再接三个账号侧端口。
func withAccountPorts(t *testing.T, e *runEnv, inbox automation_svc.Inbox, reporter automation_svc.RunReporter, remote automation_svc.RemoteAutomations) automation_svc.AutomationSvc {
	t.Helper()
	return automation_svc.New(
		automation_svc.WithDeviceIdentity(e.id),
		automation_svc.WithScriptRunner(e.runner),
		automation_svc.WithSessionStarter(e.start),
		automation_svc.WithPublisher(e.pub),
		automation_svc.WithClock(e.clock),
		automation_svc.WithInbox(inbox),
		automation_svc.WithRunReporter(reporter),
		automation_svc.WithRemoteAutomations(remote),
	)
}

// startAccountScheduler 让账号侧的拉取 / 上报运行在调度器的生命周期里（它们是主实例
// 才做的事）；用例结束停掉。
func startAccountScheduler(t *testing.T, svc automation_svc.AutomationSvc) {
	t.Helper()
	cancel := svc.StartScheduler(context.Background())
	t.Cleanup(cancel)
}

func storedAccountAutomation(id int64, syncID string, accountID int64, exec devicefp.Carrier) *automation_entity.Automation {
	a := storedAutomation(nil)
	a.ID = id
	a.SyncID = syncID
	a.SyncAccountID = accountID
	a.ExecutionDeviceFingerprint = exec
	return a
}

// Given 收件箱里混着本机执行、别的设备执行与本地未知的自动化的事件 When 拉取 Then
// 只触发本机执行的那些、按到达顺序，并且只确认真正持久处理过的事件。
func TestPullInbox_GivenMixedEvents_ThenOnlyHandledLocalEventsAreAcked(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	a := storedAccountAutomation(7, "01AUTO", 7, "")
	b := storedAccountAutomation(8, "02OTHER", 7, otherFP)
	e.addAutomation(a)
	e.addAutomation(b)
	e.repo.EXPECT().FindBySyncID(gomock.Any(), "01AUTO").Return(a, nil).AnyTimes()
	e.repo.EXPECT().FindBySyncID(gomock.Any(), "02OTHER").Return(b, nil).AnyTimes()
	e.repo.EXPECT().FindBySyncID(gomock.Any(), "03UNKNOWN").Return(nil, nil).AnyTimes()

	inbox := &fakeInbox{claims: []*syncwire.AutomationInboxClaim{{Events: []syncwire.AutomationTriggerEvent{
		{EventID: "e1", AutomationSyncID: "01AUTO", Source: "webhook", Headers: map[string]string{"X-GitHub-Event": "issues"}, Body: json.RawMessage(`{"action":"opened"}`)},
		{EventID: "e2", AutomationSyncID: "02OTHER", Source: "remote"},
		{EventID: "e3", AutomationSyncID: "03UNKNOWN", Source: "webhook"},
		{EventID: "e4", AutomationSyncID: "01AUTO", Source: "remote"},
	}}}}
	svc := withAccountPorts(t, e, inbox, nil, nil)
	startAccountScheduler(t, svc)

	require.NoError(t, svc.PullInbox(e.ctx))

	assert.Equal(t, []string{"e1", "e4"}, inbox.acked(), "只确认本机执行、确实处理过的事件")
	requests := e.startedRequests()
	require.Len(t, requests, 1, "同一自动化的一批事件只开一轮会话")
	assert.Equal(t, "webhook", e.runRowsCopy()[0].TriggerSource, "按第一条事件的来源触发")
	rows := e.runRowsCopy()
	require.Len(t, rows, 1, "同一条自动化的一批事件合并成一次触发")
	assert.JSONEq(t, `[{"id":"e1","source":"webhook","receivedAt":0,"headers":{"X-GitHub-Event":"issues"},"body":{"action":"opened"}},{"id":"e4","source":"remote","receivedAt":0,"headers":null,"body":null}]`, rows[0].PendingEventsJSON)
}

// Given 未登录 When 拉取收件箱 Then 一次认领都不发（未登录 = 没有任何账号侧网络请求）。
func TestPullInbox_GivenLoggedOut_ThenNothingIsClaimed(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(false, 0)
	inbox := &fakeInbox{}
	svc := withAccountPorts(t, e, inbox, nil, nil)
	startAccountScheduler(t, svc)

	require.NoError(t, svc.PullInbox(e.ctx))
	assert.Zero(t, atomic.LoadInt32(&inbox.claimN))
}

// Given 处理事件时本地触发出错（会话派发端口没配） When 拉取 Then 这些事件保持已认领，
// 不确认；租约到期后 server 会重新交回，别的执行设备也能接手。
func TestPullInbox_GivenTriggerFailure_ThenEventsStayClaimed(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	a := storedAccountAutomation(7, "01AUTO", 7, "")
	e.addAutomation(a)
	e.repo.EXPECT().FindBySyncID(gomock.Any(), "01AUTO").Return(a, nil).AnyTimes()

	inbox := &fakeInbox{claims: []*syncwire.AutomationInboxClaim{{Events: []syncwire.AutomationTriggerEvent{
		{EventID: "e1", AutomationSyncID: "01AUTO", Source: "webhook"},
	}}}}
	svc := automation_svc.New(
		automation_svc.WithDeviceIdentity(e.id),
		automation_svc.WithClock(e.clock),
		automation_svc.WithInbox(inbox),
	)
	startAccountScheduler(t, svc)

	require.NoError(t, svc.PullInbox(e.ctx))
	assert.Empty(t, inbox.acked(), "没持久处理的事件不能确认")
}

// Given 一次拉取还没结束 When 又来一次拉取请求 Then 它并入这一次，并在这次结束后再跑一遍。
func TestPullInbox_GivenRequestDuringPull_ThenRunsOnceMoreAfterwards(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	e.addAutomation(storedAccountAutomation(7, "01AUTO", 7, ""))
	inbox := &fakeInbox{entered: make(chan struct{}, 4), block: make(chan struct{})}
	svc := withAccountPorts(t, e, inbox, nil, nil)
	startAccountScheduler(t, svc)

	done := make(chan error, 1)
	go func() { done <- svc.PullInbox(e.ctx) }()
	<-inbox.entered
	// 第一次拉取正卡在 Claim 里；这次请求只登记「结束后再来一次」。
	require.NoError(t, svc.PullInbox(e.ctx))
	close(inbox.block)
	require.NoError(t, <-done)
	assert.GreaterOrEqual(t, atomic.LoadInt32(&inbox.claimN), int32(2), "拉取期间的请求要在结束后再跑一次")
}

// Given 有待上报的运行记录 When 上报 Then 只发属于当前账号、已同步且 revision 前进的那些；
// accepted 之后把上报游标推进到发出去的那一版。
func TestReportRuns_GivenUnreportedRows_ThenOnlyThisAccountsSyncedRevisionsAreSent(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	a := storedAccountAutomation(7, "01AUTO", 7, "")
	otherAccount := storedAccountAutomation(8, "02OTHER", 9, "")
	unsynced := storedAccountAutomation(9, "03UNSYNCED", 0, "")
	e.addAutomation(a)
	e.addAutomation(otherAccount)
	e.addAutomation(unsynced)

	head := strings.Repeat("审查", syncwire.AutomationReportTextLimit)
	r1 := &automation_entity.AutomationRun{
		ID: 1, AutomationID: 7, RunUID: "01RUN", Revision: 2, LastReportedRevision: 1,
		RunStatus: automation_entity.RunStatusCompleted, TriggerSource: automation_entity.TriggerSchedule,
		FiredAt: 1700, StartedAt: 1710, FinishedAt: 1800, DurationMs: 90, ItemCount: 2,
		ItemsJSON: `[{"title":"PR #1","dedupeKey":"k1"},{"title":"PR #2"}]`,
		Prompt:    head, Reason: head, ConversationID: "conv-1", SessionTitle: "每日审查 · 12-10",
		SessionDeviceFingerprint: selfFP, SessionDeviceName: "本机 Mac", Status: consts.ACTIVE,
	}
	r2 := &automation_entity.AutomationRun{ID: 2, AutomationID: 8, RunUID: "02RUN", Revision: 1, RunStatus: automation_entity.RunStatusCompleted, Status: consts.ACTIVE}
	r3 := &automation_entity.AutomationRun{ID: 3, AutomationID: 9, RunUID: "03RUN", Revision: 1, RunStatus: automation_entity.RunStatusCompleted, Status: consts.ACTIVE}
	r4 := &automation_entity.AutomationRun{ID: 4, AutomationID: 7, RunUID: "04RUN", Revision: 1, LastReportedRevision: 1, Status: consts.ACTIVE}
	e.runs.EXPECT().ListNeedingReport(gomock.Any(), gomock.Any(), gomock.Any()).Return([]*automation_entity.AutomationRun{r1, r2, r3, r4}, nil)
	e.runs.EXPECT().MarkReported(gomock.Any(), int64(1), int64(2)).Return(nil)

	reporter := &fakeReporter{result: &syncwire.AutomationRunsResult{Accepted: []string{"01RUN"}}}
	svc := withAccountPorts(t, e, nil, reporter, nil)
	startAccountScheduler(t, svc)
	require.NoError(t, svc.ReportRuns(e.ctx))

	sent := reporter.sent()
	require.Len(t, sent, 1, "别的账号与从未同步的自动化不上报；没变化的 revision 也不重发")
	report := sent[0]
	assert.Equal(t, "01RUN", report.RunUID)
	assert.Equal(t, int64(2), report.Revision)
	assert.Equal(t, "01AUTO", report.AutomationSyncID)
	assert.Equal(t, "completed", report.Status)
	assert.Equal(t, "schedule", report.Trigger)
	assert.Equal(t, []syncwire.AutomationRunReportItem{{Title: "PR #1", DedupeKey: "k1"}, {Title: "PR #2"}}, report.Items)
	assert.Equal(t, "conv-1", report.ConversationID)
	assert.Equal(t, "sha256:self", report.SessionDeviceFingerprint)
	assert.LessOrEqual(t, len(report.Prompt), syncwire.AutomationReportTextLimit)
	assert.LessOrEqual(t, len(report.Reason), syncwire.AutomationReportTextLimit)
	assert.True(t, strings.HasSuffix(report.Prompt, syncwire.AutomationTruncatedMarker))
}

// Given server 说一条运行记录所属的自动化已经不存在 When 上报 Then 照样推进上报游标，
// 客户端不再重复上报它。
func TestReportRuns_GivenGoneRun_ThenStopsReportingIt(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	e.addAutomation(storedAccountAutomation(7, "01AUTO", 7, ""))
	r1 := &automation_entity.AutomationRun{ID: 1, AutomationID: 7, RunUID: "01GONE", Revision: 3, RunStatus: automation_entity.RunStatusCompleted, Status: consts.ACTIVE}
	e.runs.EXPECT().ListNeedingReport(gomock.Any(), gomock.Any(), gomock.Any()).Return([]*automation_entity.AutomationRun{r1}, nil)
	e.runs.EXPECT().MarkReported(gomock.Any(), int64(1), int64(3)).Return(nil)

	reporter := &fakeReporter{result: &syncwire.AutomationRunsResult{Gone: []string{"01GONE"}}}
	svc := withAccountPorts(t, e, nil, reporter, nil)
	startAccountScheduler(t, svc)
	require.NoError(t, svc.ReportRuns(e.ctx))
	assert.Equal(t, []string{"01GONE"}, []string{reporter.sent()[0].RunUID})
}

// Given 上报失败 When 这次结束 Then 一条都不标记；下一轮节奏会重发同一版。
func TestReportRuns_GivenServerFailure_ThenNothingIsMarked(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	e.addAutomation(storedAccountAutomation(7, "01AUTO", 7, ""))
	r1 := &automation_entity.AutomationRun{ID: 1, AutomationID: 7, RunUID: "01RUN", Revision: 2, RunStatus: automation_entity.RunStatusCompleted, Status: consts.ACTIVE}
	e.runs.EXPECT().ListNeedingReport(gomock.Any(), gomock.Any(), gomock.Any()).Return([]*automation_entity.AutomationRun{r1}, nil)

	reporter := &fakeReporter{err: errors.New("server unreachable")}
	svc := withAccountPorts(t, e, nil, reporter, nil)
	startAccountScheduler(t, svc)
	require.Error(t, svc.ReportRuns(e.ctx))
}

// Given 未登录 When 上报 Then 一个网络请求都不发、一条记录也不丢（下一次照样会选中它们）。
func TestReportRuns_GivenLoggedOut_ThenNothingIsSent(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(false, 0)
	reporter := &fakeReporter{}
	svc := withAccountPorts(t, e, nil, reporter, nil)
	startAccountScheduler(t, svc)

	require.NoError(t, svc.ReportRuns(e.ctx))
	assert.Empty(t, reporter.sent())
}

// Given 自动化由另一台设备执行 When 立即运行 Then 走 server 收件箱并交回设备名与在线状态。
func TestRunNow_GivenAnotherExecutionDevice_ThenSendsThroughTheServer(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7, automation_svc.AccountDevice{Fingerprint: selfFP, Name: "本机 Mac", Online: true})
	a := storedAccountAutomation(7, "01AUTO", 7, otherFP)
	e.addAutomation(a)
	remote := &fakeRemote{run: &syncwire.AutomationRunResult{
		EventID: "e9", Device: syncwire.AutomationRunDevice{Fingerprint: string(otherFP), Name: "客厅 iMac", Online: true},
	}}
	svc := withAccountPorts(t, e, nil, nil, remote)

	res, err := svc.RunNow(e.ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, automation_svc.TriggerOutcomeSent, res.Outcome)
	assert.Equal(t, "客厅 iMac", res.DeviceName)
	assert.True(t, res.DeviceOnline)
	assert.Equal(t, []string{"01AUTO"}, remote.request)
	assert.Empty(t, e.startedRequests(), "这台机器不开会话")
}

// Given 自动化由本机执行 When 立即运行 Then 走本机触发管线，不问 server。
func TestRunNow_GivenThisExecutionDevice_ThenStaysLocal(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7, automation_svc.AccountDevice{Fingerprint: selfFP, Name: "本机 Mac", Online: true})
	e.addAutomation(storedAccountAutomation(7, "01AUTO", 7, ""))
	remote := &fakeRemote{}
	svc := withAccountPorts(t, e, nil, nil, remote)

	res, err := svc.RunNow(e.ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, automation_svc.TriggerOutcomeStarted, res.Outcome)
	assert.Empty(t, remote.request)
	require.Len(t, e.startedRequests(), 1)
}

// Given 由另一台设备执行 When server 够不着 Then 交回可读错误，不假装已发送。
func TestRunNow_GivenServerFailure_ThenReturnsTheError(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	e.addAutomation(storedAccountAutomation(7, "01AUTO", 7, otherFP))
	cause := errors.New("connection refused")
	remote := &fakeRemote{err: cause}
	svc := withAccountPorts(t, e, nil, nil, remote)

	_, err := svc.RunNow(e.ctx, 7)
	assert.Equal(t, code.AutomationServerRefused, errCode(t, err), "用户看到本地化的通用拒绝文案")
	assert.ErrorIs(t, err, cause, "原始错误仍留在 wrap 里供日志追")
}

// Given 自动化由另一台设备执行 When 读运行记录 Then 从 server 读并投影成界面 DTO。
func TestListRuns_GivenAnotherExecutionDevice_ThenReadsFromTheServer(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	e.addAutomation(storedAccountAutomation(7, "01AUTO", 7, otherFP))
	reporter := &fakeReporter{listRuns: []syncwire.AutomationRunReport{{
		RunUID: "01RUN", AutomationSyncID: "01AUTO", Status: "waiting", Trigger: "remote",
		FiredAt: 1700, StartedAt: 1710, ItemCount: 1,
		Items:          []syncwire.AutomationRunReportItem{{Title: "PR #1", DedupeKey: "k1"}},
		Prompt:         "审查 PR #1",
		ConversationID: "conv-9", SessionTitle: "每日审查 · 12-10",
		SessionDeviceFingerprint: string(otherFP), SessionDeviceName: "客厅 iMac",
	}}}
	svc := withAccountPorts(t, e, nil, reporter, nil)

	runs, err := svc.ListRuns(e.ctx, 7, 200)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, "waiting", runs[0].Status)
	assert.Equal(t, "remote", runs[0].Trigger)
	assert.Equal(t, "审查 PR #1", runs[0].Prompt)
	require.NotNil(t, runs[0].Session)
	assert.Equal(t, "conv-9", runs[0].Session.ConversationID)
	assert.Equal(t, otherFP, runs[0].Session.DeviceFingerprint)
	assert.Equal(t, []automation_svc.RunItem{{Title: "PR #1", DedupeKey: "k1"}}, runs[0].Items)
}

// Given 自动化由本机执行 When 读运行记录 Then 仍读本地，不依赖账号。
func TestListRuns_GivenThisExecutionDevice_ThenStaysLocal(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(false, 0)
	e.addAutomation(storedAccountAutomation(7, "01AUTO", 0, ""))
	e.addRun(&automation_entity.AutomationRun{AutomationID: 7, RunUID: "01LOCAL", RunStatus: automation_entity.RunStatusCompleted, TriggerSource: automation_entity.TriggerManual, FiredAt: 1700, Status: consts.ACTIVE})
	svc := withAccountPorts(t, e, nil, nil, nil)

	runs, err := svc.ListRuns(e.ctx, 7, 200)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, "completed", runs[0].Status)
}

// Given 登录着 When 看可做执行设备的桌面端 Then 列出账号里的桌面端并标出本机；
// 未登录时是 null（界面不显示执行设备字段）。
func TestListExecDevices_GivenLoggedIn_ThenMarksThisDesktop(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7,
		automation_svc.AccountDevice{Fingerprint: selfFP, Name: "本机 Mac", Online: true},
		automation_svc.AccountDevice{Fingerprint: otherFP, Name: "客厅 iMac"},
	)
	svc := withAccountPorts(t, e, nil, nil, nil)

	devices, err := svc.ListExecDevices(e.ctx)
	require.NoError(t, err)
	require.Len(t, devices, 2)
	assert.True(t, devices[0].IsCurrent)
	assert.Equal(t, "客厅 iMac", devices[1].Name)
	assert.False(t, devices[1].Online)

	e.setAccount(false, 0)
	devices, err = svc.ListExecDevices(e.ctx)
	require.NoError(t, err)
	assert.Nil(t, devices, "未登录时执行设备字段为 null")
}

// Given 登录着且自动化已经同步 When 查看 / 重新生成 / 设置签名密钥 Then 都走 server，
// 密钥只放进请求、不回到界面之外。
func TestWebhook_GivenSyncedAutomation_ThenManagedThroughTheServer(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	auto := storedAccountAutomation(7, "01AUTO", 7, otherFP)
	e.addAutomation(auto)
	remote := &fakeRemote{hook: &syncwire.AutomationWebhook{URL: "https://app.example/v1/automations/hook/tok", HasSecret: false}}
	svc := withAccountPorts(t, e, nil, nil, remote)

	hook, err := svc.GetWebhook(e.ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, "https://app.example/v1/automations/hook/tok", hook.URL)
	assert.False(t, hook.HasSecret)
	_, err = svc.RotateWebhook(e.ctx, 7)
	require.NoError(t, err)
	_, err = svc.SetWebhookSecret(e.ctx, 7, "s3cret")
	require.NoError(t, err)
	assert.Equal(t, "s3cret", remote.secret)
	assert.Equal(t, []string{"webhook:01AUTO", "rotate:01AUTO", "secret:01AUTO"}, remote.request)
}

// Given 未登录 When 管理 Webhook Then 明确要求登录，不发请求。
func TestWebhook_GivenLoggedOut_ThenLoginRequired(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(false, 0)
	e.addAutomation(storedAccountAutomation(7, "01AUTO", 0, ""))
	remote := &fakeRemote{}
	svc := withAccountPorts(t, e, nil, nil, remote)

	_, err := svc.GetWebhook(e.ctx, 7)
	assert.Equal(t, code.AutomationLoginRequired, errCode(t, err))
	assert.Empty(t, remote.request)
}

// Given 登录着但这条自动化还没同步到账号 When 管理 Webhook Then 交回可重试的「尚未同步」，
// 不把 server 上的 404 直接透给用户。
func TestWebhook_GivenUnsyncedAutomation_ThenClearRetryableError(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	e.addAutomation(storedAccountAutomation(7, "01AUTO", 0, ""))
	remote := &fakeRemote{}
	svc := withAccountPorts(t, e, nil, nil, remote)

	_, err := svc.GetWebhook(e.ctx, 7)
	assert.Equal(t, code.AutomationNotSynced, errCode(t, err))
	assert.Empty(t, remote.request)
}

// Given 调度器没在跑（非主实例 / 已关停） When 拉取或上报 Then 什么都不做：不看库、不发请求。
func TestAccountCadence_GivenSchedulerStopped_ThenDoesNothing(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	e.addAutomation(storedAccountAutomation(7, "01AUTO", 7, ""))
	inbox := &fakeInbox{}
	reporter := &fakeReporter{}
	svc := withAccountPorts(t, e, inbox, reporter, nil)

	require.NoError(t, svc.PullInbox(e.ctx))
	require.NoError(t, svc.ReportRuns(e.ctx))
	assert.Zero(t, atomic.LoadInt32(&inbox.claimN))
	assert.Empty(t, reporter.sent())
}

// Given 本机没有任何「当前账号、本机执行」的自动化 When 拉取收件箱 Then 一次认领都不发：
// 没有可能的事件，不用拿账号去问 server。
func TestPullInbox_GivenNoLocalExecutionAutomation_ThenNoClaim(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7, automation_svc.AccountDevice{Fingerprint: selfFP, Name: "本机 Mac", Online: true})
	// 只有一条由别的设备执行的自动化。
	other := storedAccountAutomation(8, "02OTHER", 7, otherFP)
	e.addAutomation(other)
	inbox := &fakeInbox{}
	svc := withAccountPorts(t, e, inbox, nil, nil)
	startAccountScheduler(t, svc)

	require.NoError(t, svc.PullInbox(e.ctx))
	assert.Zero(t, atomic.LoadInt32(&inbox.claimN))
}

// Given 调度器在跑 When 调用方自己的上下文已经取消 Then 拉取仍按调度器的生命周期完成：
// sync_svc 重启 / Wails 调用返回不能把一次触发砍在半路。
func TestPullInbox_GivenCanceledCaller_ThenRunsUnderTheSchedulerContext(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	a := storedAccountAutomation(7, "01AUTO", 7, "")
	e.addAutomation(a)
	e.repo.EXPECT().FindBySyncID(gomock.Any(), "01AUTO").Return(a, nil).AnyTimes()
	inbox := &fakeInbox{
		respectContext: true,
		claims: []*syncwire.AutomationInboxClaim{{Events: []syncwire.AutomationTriggerEvent{
			{EventID: "e1", AutomationSyncID: "01AUTO", Source: "webhook"},
		}}},
	}
	svc := withAccountPorts(t, e, inbox, nil, nil)
	startAccountScheduler(t, svc)

	ctx, cancel := context.WithCancel(e.ctx)
	cancel()
	require.NoError(t, svc.PullInbox(ctx))
	assert.Equal(t, int32(1), atomic.LoadInt32(&inbox.claimN))
	assert.Equal(t, []string{"e1"}, inbox.acked())
}

// Given 一条拉取里有两条自动化的慢脚本 When 第一条已经持久处理 Then 它的事件在第二条还
// 在跑时就已经确认，不会因为整批拖过 10 分钟租约而让 server 重发。
func TestPullInbox_GivenSeveralGroups_ThenEachGroupIsAckedAsSoonAsHandled(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	first := storedAccountAutomation(7, "01FIRST", 7, "")
	first.Name = "first"
	second := storedAccountAutomation(8, "02SECOND", 7, "")
	second.Name = "second"
	e.addAutomation(first)
	e.addAutomation(second)
	e.repo.EXPECT().FindBySyncID(gomock.Any(), "01FIRST").Return(first, nil).AnyTimes()
	e.repo.EXPECT().FindBySyncID(gomock.Any(), "02SECOND").Return(second, nil).AnyTimes()

	entered, release := make(chan struct{}), make(chan struct{})
	e.setStart(func(req automation_svc.StartRequest) (*automation_svc.StartedSession, error) {
		if strings.Contains(req.Title, "second") {
			close(entered)
			<-release
		}
		return e.defaultStarted(req)
	})
	inbox := &fakeInbox{claims: []*syncwire.AutomationInboxClaim{{Events: []syncwire.AutomationTriggerEvent{
		{EventID: "e1", AutomationSyncID: "01FIRST", Source: "webhook"},
		{EventID: "e2", AutomationSyncID: "02SECOND", Source: "webhook"},
	}}}}
	svc := withAccountPorts(t, e, inbox, nil, nil)
	startAccountScheduler(t, svc)

	done := make(chan error, 1)
	go func() { done <- svc.PullInbox(e.ctx) }()
	<-entered
	assert.Equal(t, []string{"e1"}, inbox.acked(), "第一条自动化处理完就确认，不等第二条慢脚本")
	close(release)
	require.NoError(t, <-done)
	assert.Equal(t, []string{"e1", "e2"}, inbox.acked())
}

// Given 一次上报还在跑 When 又来了一个上报请求 Then 它并入这次，并在这次结束后立刻再跑
// 一遍：新变化不能只等下一个周期。
func TestReportRuns_GivenRequestDuringReport_ThenRunsOnceMoreAfterwards(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	e.addAutomation(storedAccountAutomation(7, "01AUTO", 7, ""))
	r1 := &automation_entity.AutomationRun{ID: 1, AutomationID: 7, RunUID: "01RUN", Revision: 2, RunStatus: automation_entity.RunStatusCompleted, Status: consts.ACTIVE}
	e.runs.EXPECT().ListNeedingReport(gomock.Any(), gomock.Any(), gomock.Any()).Return([]*automation_entity.AutomationRun{r1}, nil).AnyTimes()
	e.runs.EXPECT().MarkReported(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	reporter := &blockingReporter{entered: make(chan struct{}, 1), release: make(chan struct{})}
	svc := withAccountPorts(t, e, nil, reporter, nil)
	startAccountScheduler(t, svc)

	done := make(chan error, 1)
	go func() { done <- svc.ReportRuns(e.ctx) }()
	<-reporter.entered
	require.NoError(t, svc.ReportRuns(e.ctx))
	reporter.release <- struct{}{}
	require.NoError(t, <-done)
	assert.GreaterOrEqual(t, reporter.count(), 2, "上报期间来的请求要在结束后再跑一次")
}

// blockingReporter 第一次上报卡住，直到用例放行。
type blockingReporter struct {
	mu      sync.Mutex
	n       int
	entered chan struct{}
	release chan struct{}
}

func (r *blockingReporter) Report(_ context.Context, runs []syncwire.AutomationRunReport) (*syncwire.AutomationRunsResult, error) {
	r.mu.Lock()
	r.n++
	first := r.n == 1
	r.mu.Unlock()
	if first {
		r.entered <- struct{}{}
		<-r.release
	}
	out := &syncwire.AutomationRunsResult{}
	for _, run := range runs {
		out.Accepted = append(out.Accepted, run.RunUID)
	}
	return out, nil
}

func (r *blockingReporter) ListRuns(context.Context, string, int) ([]syncwire.AutomationRunReport, error) {
	return nil, nil
}
func (r *blockingReporter) ListLastRuns(context.Context) ([]syncwire.AutomationLastRun, error) {
	return nil, nil
}
func (r *blockingReporter) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.n
}

// Given 一批里有一条被 server 判成坏请求 When 上报 Then 这一批拆成逐条重发；坏的那条
// 只记录 run id 与状态并跳过，其余照常接受 —— 一条坏记录不能挡住所有记录。
func TestReportRuns_GivenBadBatch_ThenSplitsAndSkipsOnlyTheRejectedRun(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	e.addAutomation(storedAccountAutomation(7, "01AUTO", 7, ""))
	bad := &automation_entity.AutomationRun{ID: 1, AutomationID: 7, RunUID: "01BAD", Revision: 2, RunStatus: automation_entity.RunStatusCompleted, Status: consts.ACTIVE}
	good := &automation_entity.AutomationRun{ID: 2, AutomationID: 7, RunUID: "01GOOD", Revision: 1, RunStatus: automation_entity.RunStatusCompleted, Status: consts.ACTIVE}
	e.runs.EXPECT().ListNeedingReport(gomock.Any(), gomock.Any(), gomock.Any()).Return([]*automation_entity.AutomationRun{bad, good}, nil)
	e.runs.EXPECT().MarkReported(gomock.Any(), int64(2), int64(1)).Return(nil)
	e.runs.EXPECT().MarkReported(gomock.Any(), int64(1), int64(2)).Return(nil)

	reporter := &fakeReporter{rejectBatch: true, rejectUID: map[string]int{"01BAD": 400}}
	svc := withAccountPorts(t, e, nil, reporter, nil)
	startAccountScheduler(t, svc)
	require.NoError(t, svc.ReportRuns(e.ctx))

	reporter.mu.Lock()
	calls := append([][]string(nil), reporter.calls...)
	reporter.mu.Unlock()
	require.Len(t, calls, 3, "先整批，再逐条")
	assert.Equal(t, []string{"01BAD", "01GOOD"}, calls[0])
	assert.Equal(t, []string{"01BAD"}, calls[1])
	assert.Equal(t, []string{"01GOOD"}, calls[2])
}

// Given 上报遇到网络错误 / 限流 When 这一轮结束 Then 不拆批、不标记，下一轮节奏重试。
func TestReportRuns_GivenRetryableServerError_ThenStopsTheRound(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	e.addAutomation(storedAccountAutomation(7, "01AUTO", 7, ""))
	row := &automation_entity.AutomationRun{ID: 1, AutomationID: 7, RunUID: "01RUN", Revision: 2, RunStatus: automation_entity.RunStatusCompleted, Status: consts.ACTIVE}
	e.runs.EXPECT().ListNeedingReport(gomock.Any(), gomock.Any(), gomock.Any()).Return([]*automation_entity.AutomationRun{row}, nil)

	reporter := &fakeReporter{err: &automation_svc.ServerError{StatusCode: 429, Message: "slow down"}}
	svc := withAccountPorts(t, e, nil, reporter, nil)
	startAccountScheduler(t, svc)
	require.Error(t, svc.ReportRuns(e.ctx))

	reporter.mu.Lock()
	defer reporter.mu.Unlock()
	assert.Len(t, reporter.calls, 1, "429 不拆批")
}

// Given server 还没有运行记录接口（404）或路由不接受这个请求（405） When 上报 Then
// 当轮停下、不推进上报游标：这两样都不代表「这条记录本身有问题」，下一次节奏要重发，
// 否则记录会被永远当成已上报而丢失。
func TestReportRuns_GivenEndpointNotAvailable_ThenKeepsTheRecordsForRetry(t *testing.T) {
	for _, status := range []int{404, 405} {
		t.Run(fmt.Sprintf("status %d", status), func(t *testing.T) {
			e := newRunEnv(t)
			e.setAccount(true, 7)
			e.addAutomation(storedAccountAutomation(7, "01AUTO", 7, ""))
			row := &automation_entity.AutomationRun{ID: 1, AutomationID: 7, RunUID: "01RUN", Revision: 2, RunStatus: automation_entity.RunStatusCompleted, Status: consts.ACTIVE}
			e.runs.EXPECT().ListNeedingReport(gomock.Any(), gomock.Any(), gomock.Any()).Return([]*automation_entity.AutomationRun{row}, nil)

			reporter := &fakeReporter{err: &automation_svc.ServerError{StatusCode: status, Message: "endpoint not available"}}
			svc := withAccountPorts(t, e, nil, reporter, nil)
			startAccountScheduler(t, svc)
			require.Error(t, svc.ReportRuns(e.ctx), "server 还没有这个接口不算坏记录，这一轮要停下等下个节奏")

			reporter.mu.Lock()
			calls := len(reporter.calls)
			reporter.mu.Unlock()
			assert.Equal(t, 1, calls, "不拆批：整轮一起重试")
		})
	}
}

// Given server 判定单条记录本身不合法（422） When 上报 Then 只跳过那一条、推进它的上报
// 游标，不把整轮拖进重试。
func TestReportRuns_GivenUnprocessableRun_ThenSkipsOnlyThatRun(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	e.addAutomation(storedAccountAutomation(7, "01AUTO", 7, ""))
	row := &automation_entity.AutomationRun{ID: 1, AutomationID: 7, RunUID: "01RUN", Revision: 2, RunStatus: automation_entity.RunStatusCompleted, Status: consts.ACTIVE}
	e.runs.EXPECT().ListNeedingReport(gomock.Any(), gomock.Any(), gomock.Any()).Return([]*automation_entity.AutomationRun{row}, nil)
	e.runs.EXPECT().MarkReported(gomock.Any(), int64(1), int64(2)).Return(nil)

	reporter := &fakeReporter{err: &automation_svc.ServerError{StatusCode: 422, Message: "invalid run"}}
	svc := withAccountPorts(t, e, nil, reporter, nil)
	startAccountScheduler(t, svc)
	require.NoError(t, svc.ReportRuns(e.ctx), "校验不过的记录不会因重试而变好")
}

// withDefaultSvc 把服务装成全局单例（Notify* 那几个包级入口按它找实现），用例结束换回。
func withDefaultSvc(t *testing.T, svc automation_svc.AutomationSvc) {
	t.Helper()
	prev := automation_svc.Automation()
	automation_svc.SetDefault(svc)
	t.Cleanup(func() { automation_svc.SetDefault(prev) })
}

// Given 调度器没起（非主实例 / 退出流程已经开过） When 收到收件箱提醒 Then 一次认领都不发，
// 也不碰库（关停之后不能还有网上下手）。
func TestNotifyInbox_GivenSchedulerNotRunning_ThenNothingIsClaimed(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	e.addAutomation(storedAccountAutomation(7, "01AUTO", 7, ""))
	inbox := &fakeInbox{}
	withDefaultSvc(t, withAccountPorts(t, e, inbox, nil, nil))

	automation_svc.NotifyInbox(e.ctx)
	assert.Zero(t, atomic.LoadInt32(&inbox.claimN))
}

// Given 调度器已经停止 When 收件箱提醒到达 Then 不再拉取。
func TestNotifyInbox_GivenSchedulerStopped_ThenNothingIsClaimed(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	e.addAutomation(storedAccountAutomation(7, "01AUTO", 7, ""))
	inbox := &fakeInbox{}
	svc := withAccountPorts(t, e, inbox, nil, nil)
	withDefaultSvc(t, svc)
	cancel := svc.StartScheduler(context.Background())
	cancel()

	automation_svc.NotifyInbox(e.ctx)
	assert.Zero(t, atomic.LoadInt32(&inbox.claimN))
}

// Given 调度器在跑但已登出 When 收件箱提醒到达 Then 一次认领都不发（未登录 = 没有账号侧请求）。
func TestNotifyInbox_GivenLoggedOut_ThenNothingIsClaimed(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(false, 0)
	inbox := &fakeInbox{}
	svc := withAccountPorts(t, e, inbox, nil, nil)
	withDefaultSvc(t, svc)
	startAccountScheduler(t, svc)

	automation_svc.NotifyInbox(e.ctx)
	assert.Zero(t, atomic.LoadInt32(&inbox.claimN))
}

// Given 调度器在跑且登录着 When 点名本机的收件箱提醒到达 Then 立刻拉一次并处理事件。
func TestNotifyInbox_GivenRunning_ThenPullsTheInbox(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	a := storedAccountAutomation(7, "01AUTO", 7, "")
	e.addAutomation(a)
	e.repo.EXPECT().FindBySyncID(gomock.Any(), "01AUTO").Return(a, nil).AnyTimes()
	inbox := &fakeInbox{claims: []*syncwire.AutomationInboxClaim{{Events: []syncwire.AutomationTriggerEvent{
		{EventID: "e1", AutomationSyncID: "01AUTO", Source: "remote"},
	}}}}
	svc := withAccountPorts(t, e, inbox, nil, nil)
	withDefaultSvc(t, svc)
	startAccountScheduler(t, svc)

	automation_svc.NotifyInbox(e.ctx)
	assert.GreaterOrEqual(t, atomic.LoadInt32(&inbox.claimN), int32(1), "提醒到达就拉一次，不等下一个同步节奏")
	assert.Equal(t, []string{"e1"}, inbox.acked())
}

// Given 自动化还没同步到当前账号 When 跨设备立即运行 / 读运行记录 Then 与 Webhook 一样
// 交回可重试的「尚未同步」，不发请求。
func TestRemoteRunAndRuns_GivenUnsyncedAutomation_ThenNotSynced(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	e.addAutomation(storedAccountAutomation(7, "01AUTO", 0, otherFP))
	remote := &fakeRemote{}
	reporter := &fakeReporter{}
	svc := withAccountPorts(t, e, nil, reporter, remote)

	_, err := svc.RunNow(e.ctx, 7)
	assert.Equal(t, code.AutomationNotSynced, errCode(t, err))
	_, err = svc.ListRuns(e.ctx, 7, 10)
	assert.Equal(t, code.AutomationNotSynced, errCode(t, err))
	assert.Empty(t, remote.request)
}

// Given server 明确拒绝（带自己的消息） When 用户立即运行 / 看 Webhook Then 交回可读的
// 本地化错误并保留 server 的原话；网络错误与未登录各有专门的本地化错误。
func TestAccountActions_GivenServerErrors_ThenLocalizedReadableErrors(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	e.addAutomation(storedAccountAutomation(7, "01AUTO", 7, otherFP))

	remote := &fakeRemote{err: &automation_svc.ServerError{StatusCode: 400, Code: 10004, Message: "server says no"}}
	svc := withAccountPorts(t, e, nil, nil, remote)
	_, err := svc.RunNow(e.ctx, 7)
	assert.Equal(t, code.AutomationServerRejected, errCode(t, err))
	assert.Contains(t, err.Error(), "server says no")

	remote.err = &automation_svc.ServerError{StatusCode: 500}
	_, err = svc.RunNow(e.ctx, 7)
	assert.Equal(t, code.AutomationServerRefused, errCode(t, err))

	remote.err = automation_svc.ErrAccountServerUnreachable
	_, err = svc.RunNow(e.ctx, 7)
	assert.Equal(t, code.ServerUnreachable, errCode(t, err))

	remote.err = automation_svc.ErrAccountRequired
	_, err = svc.RunNow(e.ctx, 7)
	assert.Equal(t, code.AutomationLoginRequired, errCode(t, err))

	remote.err = &automation_svc.ServerError{StatusCode: 401, Message: "token expired"}
	_, err = svc.GetWebhook(e.ctx, 7)
	assert.Equal(t, code.AutomationLoginRequired, errCode(t, err))

	remote.err = automation_svc.ErrAccountClientMissing
	_, err = svc.GetWebhook(e.ctx, 7)
	assert.Equal(t, code.OperationFailed, errCode(t, err), "客户端未装配是接线故障，不能谎报需要登录账号")
}

// Given 账号已登录但账号侧客户端未装配（ErrAccountClientMissing） When 拉取收件箱或上报运行记录
// Then 不按「未登录」静默吞掉，错误原样上抛给调用方。
func TestAccountSync_GivenClientMissingError_ThenNotSwallowed(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	a := storedAccountAutomation(7, "01AUTO", 7, "")
	e.addAutomation(a)
	r := &automation_entity.AutomationRun{
		ID: 1, AutomationID: 7, RunUID: "r-missing", Revision: 1, LastReportedRevision: 0,
		RunStatus: automation_entity.RunStatusCompleted, TriggerSource: automation_entity.TriggerManual,
		Status: consts.ACTIVE,
	}
	e.runs.EXPECT().ListNeedingReport(gomock.Any(), gomock.Any(), gomock.Any()).Return([]*automation_entity.AutomationRun{r}, nil)
	inbox := &fakeInbox{err: automation_svc.ErrAccountClientMissing}
	reporter := &fakeReporter{err: automation_svc.ErrAccountClientMissing}
	svc := withAccountPorts(t, e, inbox, reporter, nil)
	startAccountScheduler(t, svc)

	require.ErrorIs(t, svc.PullInbox(e.ctx), automation_svc.ErrAccountClientMissing)
	require.ErrorIs(t, svc.ReportRuns(e.ctx), automation_svc.ErrAccountClientMissing)
}

// Given 一条自动化的排队记录已经合并到上限 When 拉取收件箱 Then 这一组不确认（事件留在
// server 上，租约到期后再交回），同一批里别的自动化照常确认，也不把这次拒绝当成拉取失败。
func TestPullInbox_GivenQueuedRunFull_ThenThatGroupStaysOnTheServer(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	full := storedAccountAutomation(7, "01FULL", 7, "")
	full.Name = "已满"
	other := storedAccountAutomation(8, "02OTHER", 7, "")
	other.Name = "不受影响"
	e.addAutomation(full)
	e.addAutomation(other)
	queued := e.busyWithQueued(full.ID, mergeCandidates(200, "queued-"))
	before := queued.PendingEventsJSON
	e.repo.EXPECT().FindBySyncID(gomock.Any(), "01FULL").Return(full, nil).AnyTimes()
	e.repo.EXPECT().FindBySyncID(gomock.Any(), "02OTHER").Return(other, nil).AnyTimes()

	inbox := &fakeInbox{claims: []*syncwire.AutomationInboxClaim{{Events: []syncwire.AutomationTriggerEvent{
		{EventID: "f1", AutomationSyncID: "01FULL", Source: "webhook"},
		{EventID: "o1", AutomationSyncID: "02OTHER", Source: "webhook"},
	}}}}
	svc := withAccountPorts(t, e, inbox, nil, nil)
	startAccountScheduler(t, svc)

	require.NoError(t, svc.PullInbox(e.ctx), "排队满不是拉取的失败")
	assert.Equal(t, []string{"o1"}, inbox.acked(), "只确认真正持久处理过的那一组")
	assert.Equal(t, before, queued.PendingEventsJSON, "被拒的这组一个字节都没写")
	require.Len(t, e.startedRequests(), 1, "只有不受影响的那条自动化开了会话")
}

// Given 排队记录满了、这次认领的事件 id 都已经合并过 When 拉取收件箱 Then 照常确认它们：
// 去重已经接管，不需要为它们腾地方。
func TestPullInbox_GivenFullQueueAndDuplicateEvents_ThenTheyAreAcked(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	a := storedAccountAutomation(7, "01AUTO", 7, "")
	e.addAutomation(a)
	e.busyWithQueued(a.ID, mergeCandidates(200, "queued-"))
	e.repo.EXPECT().FindBySyncID(gomock.Any(), "01AUTO").Return(a, nil).AnyTimes()

	inbox := &fakeInbox{claims: []*syncwire.AutomationInboxClaim{{Events: []syncwire.AutomationTriggerEvent{
		{EventID: "queued-7", AutomationSyncID: "01AUTO", Source: "webhook"},
		{EventID: "queued-8", AutomationSyncID: "01AUTO", Source: "webhook"},
	}}}}
	svc := withAccountPorts(t, e, inbox, nil, nil)
	startAccountScheduler(t, svc)

	require.NoError(t, svc.PullInbox(e.ctx))
	assert.Equal(t, []string{"queued-7", "queued-8"}, inbox.acked(), "已经合并过的 id 仍算已接管")
}

// Given 上一次运行结束后排队记录开始跑 When 再拉一次收件箱 Then 上次被拒的事件这次被收下
// 并确认（拒绝只是把它留在 server 上，不是丢掉）。
func TestPullInbox_GivenQueuedRunStarted_ThenRefusedEventsAreAcceptedOnTheNextPull(t *testing.T) {
	e := newRunEnv(t)
	e.setAccount(true, 7)
	a := storedAccountAutomation(7, "01AUTO", 7, "")
	e.addAutomation(a)
	active := e.addRun(&automation_entity.AutomationRun{
		AutomationID: a.ID, RunStatus: automation_entity.RunStatusRunning,
		TriggerSource: automation_entity.TriggerManual, SessionID: 9, FiredAt: now - 60_000,
	})
	queued := e.addRun(&automation_entity.AutomationRun{
		AutomationID: a.ID, RunStatus: automation_entity.RunStatusQueued,
		TriggerSource: automation_entity.TriggerWebhook, FiredAt: now - 30_000,
		PendingEventsJSON: queuedEventsJSON(t, mergeCandidates(200, "queued-")),
	})
	e.repo.EXPECT().FindBySyncID(gomock.Any(), "01AUTO").Return(a, nil).AnyTimes()
	events := []syncwire.AutomationTriggerEvent{{EventID: "f1", AutomationSyncID: "01AUTO", Source: "webhook"}}
	inbox := &fakeInbox{claims: []*syncwire.AutomationInboxClaim{{Events: events}, {Events: events}}}
	svc := withAccountPorts(t, e, inbox, nil, nil)
	startAccountScheduler(t, svc)

	require.NoError(t, svc.PullInbox(e.ctx))
	assert.Empty(t, inbox.acked(), "排队满时这组事件留在 server 上")

	// 上一次运行收尾、排队记录开始跑：队列不再是「排队中」，这次触发走正常管线。
	e.mu.Lock()
	active.RunStatus = automation_entity.RunStatusCompleted
	queued.RunStatus = automation_entity.RunStatusRunning
	e.mu.Unlock()
	require.NoError(t, svc.PullInbox(e.ctx))
	assert.Equal(t, []string{"f1"}, inbox.acked(), "队列让开之后这次认领被收下并确认")
}
