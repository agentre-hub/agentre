package ctlcmd

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/ctl_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// run_e2e_test.go 把 `agrctl run automation` 对着真正的 ctl_svc 控制 handler 跑一遍：两边的
// 普通 JSON 契约（automationId / dryRun / caller / callerInfo / command）、审批去向与失败时的
// 退出码都在这里对上，不只各自的假件各自通过。

// e2eRunList 是运行端到端用例里的自动化目录。
type e2eRunList struct{ items []*agentrewire.CtlAutomation }

func (l e2eRunList) ListAutomations(context.Context) ([]*agentrewire.CtlAutomation, error) {
	return l.items, nil
}

func (l e2eRunList) GetAutomation(_ context.Context, id int64) (*agentrewire.CtlAutomation, error) {
	for _, it := range l.items {
		if it.GetId() == id {
			return it, nil
		}
	}
	return nil, nil
}

// e2eRuns 是运行 / 试运行网关：记下被触发的是哪条自动化，按用例作答。
type e2eRuns struct {
	mu      sync.Mutex
	runs    []int64
	dryRuns []int64
	result  *automation_svc.TriggerResult
	dry     *automation_svc.DryRunResult
	dryErr  error
}

func (r *e2eRuns) Run(_ context.Context, id int64) (*automation_svc.TriggerResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runs = append(r.runs, id)
	return r.result, nil
}

func (r *e2eRuns) DryRun(_ context.Context, id int64) (*automation_svc.DryRunResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dryRuns = append(r.dryRuns, id)
	return r.dry, r.dryErr
}

func (r *e2eRuns) counts() (runs, dryRuns int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.runs), len(r.dryRuns)
}

// recordingApprovals 立即以 allow 作答，同时记下审批卡与桌面端入队的请求。
type recordingApprovals struct {
	allow bool
	mu    sync.Mutex
	begun []*blocks.ToolApprovalBlock
	queue []ctl_svc.ExternalApproval
}

func (a *recordingApprovals) BeginToolApproval(_ context.Context, _ int64, blk *blocks.ToolApprovalBlock) (<-chan agenttool.Decision, error) {
	a.mu.Lock()
	a.begun = append(a.begun, blk)
	a.mu.Unlock()
	ch := make(chan agenttool.Decision, 1)
	if a.allow {
		ch <- agenttool.Decision{Kind: agenttool.DecisionOnce}
	} else {
		ch <- agenttool.Decision{Kind: agenttool.DecisionDeny}
	}
	return ch, nil
}

func (a *recordingApprovals) FinishToolApproval(context.Context, int64, string, string, string, agenttool.Decision) error {
	return nil
}

func (a *recordingApprovals) Enqueue(_ context.Context, ap ctl_svc.ExternalApproval) (<-chan bool, error) {
	a.mu.Lock()
	a.queue = append(a.queue, ap)
	a.mu.Unlock()
	ch := make(chan bool, 1)
	ch <- a.allow
	return ch, nil
}

func (a *recordingApprovals) Answer(string, bool) error              { return nil }
func (a *recordingApprovals) Withdraw(string) bool                   { return true }
func (a *recordingApprovals) Pending() []ctl_svc.DesktopApprovalItem { return nil }

// cardCounts 交出登记过的审批卡与桌面端入队请求的份数。
func (a *recordingApprovals) cardCounts() (cards, queued int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.begun), len(a.queue)
}

// realRunExecutor 起一个真正的 ctl_svc，资源读网关保留最小件，运行换成 e2eRuns。
func realRunExecutor(t *testing.T, allow bool) (*httptest.Server, *e2eRuns, *recordingApprovals) {
	t.Helper()
	org := e2eOrg{}
	runs := &e2eRuns{result: &automation_svc.TriggerResult{
		Outcome: automation_svc.TriggerOutcomeStarted, RunID: 12, Status: "running",
	}}
	approvals := &recordingApprovals{allow: allow}
	svc := ctl_svc.Default()
	svc.RegisterResources(ctl_svc.Resources{
		Org: org, Projects: org, Providers: org, Engines: org,
		Automations: e2eRunList{items: []*agentrewire.CtlAutomation{
			{Id: 5, Name: "每早审查", Enabled: true, AgentId: 12, ExecutionDeviceName: "build-box"},
		}},
		Runs: runs,
	})
	svc.RegisterSessionApprovals(approvals)
	svc.RegisterExternalApprovals(approvals)
	t.Cleanup(func() {
		svc.RegisterResources(ctl_svc.ProductionResources())
		svc.RegisterSessionApprovals(answeringApprovals{allow: true})
		svc.RegisterExternalApprovals(answeringApprovals{allow: true})
	})
	srv := httptest.NewServer(svc.ControlHandler())
	t.Cleanup(srv.Close)
	return srv, runs, approvals
}

func TestE2E_RunGivenSessionCallerThenApprovalInThatSessionThenTheRun(t *testing.T) {
	srv, runs, approvals := realRunExecutor(t, true)
	r := runWith([]string{"run", "automation", "每早审查"}, envFor(srv, ctl_svc.Default().SessionToken(7, 42)), term{})
	wantCode(t, r, 0)
	if r.stderr != "waiting for approval in session #42 …\n" {
		t.Fatalf("stderr = %q, want the waiting line", r.stderr)
	}
	if r.stdout != "run 12 started\n" {
		t.Fatalf("stdout = %q", r.stdout)
	}
	assertRuns(t, runs, 1, 0)
	if cards, _ := approvals.cardCounts(); cards != 1 {
		t.Fatalf("session approval cards = %d, want 1", cards)
	}
}

func TestE2E_RunGivenExternalCallerThenDesktopPopupCarriesTheReportedProcess(t *testing.T) {
	srv, runs, approvals := realRunExecutor(t, true)
	r := runWith([]string{"run", "automation", "每早审查"}, desktopHandshake(t, srv), term{tty: false})
	wantCode(t, r, 0)
	if r.stderr != "waiting for approval in the Agentre desktop …\n" {
		t.Fatalf("stderr = %q, want the desktop waiting line", r.stderr)
	}
	if r.stdout != "run 12 started\n" {
		t.Fatalf("stdout = %q", r.stdout)
	}
	assertRuns(t, runs, 1, 0)
	if _, queued := approvals.cardCounts(); queued != 1 {
		t.Fatalf("desktop approvals = %d, want 1", queued)
	}
	got := approvals.queue[0]
	if got.Input.Command != "agrctl run automation 每早审查" {
		t.Fatalf("command = %q", got.Input.Command)
	}
	if got.Caller == nil || got.Caller.Pid == 0 || got.Caller.WorkingDir == "" {
		t.Fatalf("caller = %+v, want the calling process (camelCase callerInfo decoded on the desktop)", got.Caller)
	}
}

// 非执行设备上的试运行：桌面端以 422 拒绝，agrctl 以用法错误退出并原样说出原因。
func TestE2E_RunGivenDryRunRefusedThenUsageExitWithTheReason(t *testing.T) {
	srv, runs, _ := realRunExecutor(t, true)
	runs.dryErr = i18n.NewError(t.Context(), code.AutomationDryRunNotExecutionDevice)
	r := runWith([]string{"run", "automation", "每早审查", "--dry-run"}, desktopHandshake(t, srv), term{tty: true})
	wantCode(t, r, exitUsage)
	if !strings.Contains(r.stderr, "只能在这条自动化的执行设备上试运行") {
		t.Fatalf("stderr = %q, want the executor's reason", r.stderr)
	}
	assertRuns(t, runs, 0, 1)
}

func assertRuns(t *testing.T, runs *e2eRuns, wantRuns, wantDry int) {
	t.Helper()
	gotRuns, gotDry := runs.counts()
	if gotRuns != wantRuns || gotDry != wantDry {
		t.Fatalf("runs = %d, dry runs = %d, want %d / %d", gotRuns, gotDry, wantRuns, wantDry)
	}
}
