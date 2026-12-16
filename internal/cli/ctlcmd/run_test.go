package ctlcmd

import (
	"encoding/json"
	"strings"
	"testing"
)

// run_test.go 钉住 `agrctl run automation <name|id> [--dry-run]`：本机是执行设备就直接运行并
// 打印这次运行的状态，否则经收件箱打印「已发送给 <设备名>」；试运行只在执行设备上，账号模式
// 只排队，所以在客户端就说明原因。

func TestRun_GivenAutomationThenPostsTheResolvedIDAndPrintsTheRun(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"run", "automation", "每早审查"}, handshakeEnv(t, srv), human)
	wantCode(t, r, 0)

	if r.stdout != "run 12 started\n" {
		t.Fatalf("stdout = %q, want the run started line", r.stdout)
	}
	if r.stderr != "" {
		t.Fatalf("stderr = %q, want nothing", r.stderr)
	}
	req := f.onlyRun(t)
	if req.AutomationID != 5 {
		t.Fatalf("automationId = %d, want 5 (resolved from the name)", req.AutomationID)
	}
	if req.DryRun {
		t.Fatal("dryRun = true, want false")
	}
	if req.Caller != "human" {
		t.Fatalf("caller = %q, want human (a person at this desktop's terminal)", req.Caller)
	}
	if req.CallerInfo != nil {
		t.Fatalf("callerInfo = %+v, want none for a human", req.CallerInfo)
	}
	if req.Command != "agrctl run automation 每早审查" {
		t.Fatalf("command = %q, want the approvable command line", req.Command)
	}
}

func TestRun_GivenIDThenTheSameAutomation(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"run", "automation", "5"}, handshakeEnv(t, srv), human)
	wantCode(t, r, 0)
	if req := f.onlyRun(t); req.AutomationID != 5 {
		t.Fatalf("automationId = %d, want 5", req.AutomationID)
	}
}

// 会话里的 agent 跑它：调用方分类上报 session，执行者按 token 复核后在该会话里出审批卡。
func TestRun_GivenSessionTokenThenCallerIsSession(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"run", "automation", "每早审查"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	if req := f.onlyRun(t); req.Caller != "session" {
		t.Fatalf("caller = %q, want session", req.Caller)
	}
}

// 外部进程（没有终端）上报 external 并带上进程信息，桌面端据此弹审批窗。
func TestRun_GivenExternalProcessThenCallerInfoIsReported(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"run", "automation", "每早审查"}, handshakeEnv(t, srv), term{})
	wantCode(t, r, 0)
	req := f.onlyRun(t)
	if req.Caller != "external" {
		t.Fatalf("caller = %q, want external", req.Caller)
	}
	if req.CallerInfo == nil || req.CallerInfo.Pid == 0 || req.CallerInfo.Cwd == "" {
		t.Fatalf("callerInfo = %+v, want the calling process", req.CallerInfo)
	}
}

func TestRun_GivenQueuedThenTheReasonIsPrinted(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	f.runReply = `{"outcome":"queued","runId":12,"status":"queued","reason":"session c-1 is still running"}`
	r := runWith([]string{"run", "automation", "每早审查"}, handshakeEnv(t, srv), human)
	wantCode(t, r, 0)
	if !strings.HasPrefix(r.stdout, "queued: session c-1 is still running") {
		t.Fatalf("stdout = %q, want the queued line", r.stdout)
	}
}

func TestRun_GivenSentThenTheDeviceAndOfflineWindowArePrinted(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	f.runReply = `{"outcome":"sent","status":"queued","deviceName":"build-box","deviceOnline":false}`
	r := runWith([]string{"run", "automation", "每早审查"}, handshakeEnv(t, srv), human)
	wantCode(t, r, 0)
	want := "sent to build-box (offline, will run when it comes online within 24h)\n"
	if r.stdout != want {
		t.Fatalf("stdout = %q, want %q", r.stdout, want)
	}

	f.runReply = `{"outcome":"sent","status":"queued","deviceName":"build-box","deviceOnline":true}`
	r = runWith([]string{"run", "automation", "每早审查"}, handshakeEnv(t, srv), human)
	wantCode(t, r, 0)
	if r.stdout != "sent to build-box\n" {
		t.Fatalf("stdout = %q, want the plain sent line", r.stdout)
	}
}

func TestRun_GivenNoNewItemsThenExitZero(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	f.runReply = `{"outcome":"no_items","status":"no_items"}`
	r := runWith([]string{"run", "automation", "每早审查"}, handshakeEnv(t, srv), human)
	wantCode(t, r, 0)
	if !strings.Contains(r.stdout, "no new items") {
		t.Fatalf("stdout = %q", r.stdout)
	}
}

func TestRun_GivenFailuresThenExitOneWithTheReason(t *testing.T) {
	cases := map[string]string{
		"script_failed":   `{"outcome":"script_failed","status":"script_failed","reason":"exit 2: boom"}`,
		"dispatch_failed": `{"outcome":"dispatch_failed","status":"dispatch_failed","reason":"no device can run it"}`,
		"skipped":         `{"outcome":"skipped","status":"skipped","reason":"session c-1 is still running"}`,
	}
	for outcome, reply := range cases {
		t.Run(outcome, func(t *testing.T) {
			f, srv := newFakeExecutor(t, tok)
			f.runReply = reply
			r := runWith([]string{"run", "automation", "每早审查"}, handshakeEnv(t, srv), human)
			wantCode(t, r, exitFailed)
			if r.stdout != "" {
				t.Fatalf("stdout = %q, want the failure line on stderr only", r.stdout)
			}
			if !strings.HasPrefix(r.stderr, "Error:") {
				t.Fatalf("stderr = %q, want the reason", r.stderr)
			}
		})
	}
}

func TestRun_GivenDryRunThenTheScriptResultAndPromptArePrinted(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	f.runReply = `{"dryRun":{"exitCode":0,"durationMs":120,"newCount":2,"prompt":"审一遍\n- PR #42\n- PR #43"}}`
	r := runWith([]string{"run", "automation", "每早审查", "--dry-run"}, handshakeEnv(t, srv), human)
	wantCode(t, r, 0)

	want := "dry run: exit 0, 120 ms, 2 new items\n\n审一遍\n- PR #42\n- PR #43\n"
	if r.stdout != want {
		t.Fatalf("stdout = %q, want %q", r.stdout, want)
	}
	if req := f.onlyRun(t); !req.DryRun {
		t.Fatal("dryRun = false, want true")
	}
}

func TestRun_GivenDryRunFailedThenExitOneAndNoRunStarted(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	f.runReply = `{"dryRun":{"exitCode":2,"durationMs":80,"failed":true,"reason":"stdout is not valid JSON"}}`
	r := runWith([]string{"run", "automation", "每早审查", "--dry-run"}, handshakeEnv(t, srv), human)
	wantCode(t, r, exitFailed)
	if !strings.Contains(r.stderr, "dry run failed: stdout is not valid JSON") {
		t.Fatalf("stderr = %q", r.stderr)
	}
	if r.stdout != "" {
		t.Fatalf("stdout = %q, want nothing", r.stdout)
	}
}

// 非执行设备上要求试运行：执行者以 422 拒绝，命令行按用法错误退出并原样说出原因。
func TestRun_GivenDryRunRefusedByTheExecutorThenUsageError(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	f.runStatus = 422
	f.runReply = `{"error":"只能在这条自动化的执行设备上试运行"}`
	r := runWith([]string{"run", "automation", "每早审查", "--dry-run"}, handshakeEnv(t, srv), human)
	wantCode(t, r, exitUsage)
	if !strings.Contains(r.stderr, "只能在这条自动化的执行设备上试运行") {
		t.Fatalf("stderr = %q, want the executor's reason", r.stderr)
	}
}

// 未知自动化：定位阶段就失败，不发出运行请求。
func TestRun_GivenUnknownAutomationThenErrorAndNoRequest(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"run", "automation", "不存在"}, handshakeEnv(t, srv), human)
	wantCode(t, r, exitFailed)
	if !strings.Contains(r.stderr, `automation "不存在" not found`) {
		t.Fatalf("stderr = %q", r.stderr)
	}
	if n := f.runCount(); n != 0 {
		t.Fatalf("executor received %d run requests, want none", n)
	}
}

func TestRun_GivenJSONThenOneObject(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	f.runReply = `{"outcome":"started","runId":12,"status":"running"}`
	r := runWith([]string{"run", "automation", "每早审查", "-o", "json"}, handshakeEnv(t, srv), human)
	wantCode(t, r, 0)
	var got automationRunResultView
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v (%q)", err, r.stdout)
	}
	if got.AutomationID != 5 || got.Outcome != runOutcomeStarted || got.RunID != 12 || got.Status != "running" {
		t.Fatalf("json = %+v", got)
	}
}

func TestRun_GivenDryRunJSONThenTheFullResult(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	f.runReply = `{"dryRun":{"exitCode":0,"durationMs":120,"newCount":2,"prompt":"审一遍"}}`
	r := runWith([]string{"run", "automation", "每早审查", "--dry-run", "-o", "json"}, handshakeEnv(t, srv), human)
	wantCode(t, r, 0)
	var got automationRunResultView
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v (%q)", err, r.stdout)
	}
	var dry map[string]any
	if err := json.Unmarshal(got.DryRun, &dry); err != nil {
		t.Fatalf("dryRun is not JSON: %v (%s)", err, got.DryRun)
	}
	if got.AutomationID != 5 || dry["newCount"] != float64(2) || dry["prompt"] != "审一遍" {
		t.Fatalf("json = %+v", got)
	}
}

func TestRun_GivenUnknownResourceThenUsageError(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"run", "agent", "reviewer"}, handshakeEnv(t, srv), human)
	wantCode(t, r, exitUsage)
	if !strings.Contains(r.stderr, "run supports: automation") {
		t.Fatalf("stderr = %q", r.stderr)
	}
}

func TestRun_GivenNoReferenceThenUsageError(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"run", "automation"}, handshakeEnv(t, srv), human)
	wantCode(t, r, exitUsage)
	if !strings.Contains(r.stderr, "needs exactly one") {
		t.Fatalf("stderr = %q", r.stderr)
	}
}

// 账号执行者只把运行排进收件箱，试运行要在执行设备上同步跑脚本：在客户端就拒绝并说明去哪跑，
// 一个请求也不发。
func TestRun_GivenAccountModeThenDryRunRefusedBeforeAnyRequest(t *testing.T) {
	acct := envMap("AGENTRE_TOKEN", "pat-1", "AGENTRE_SERVER_URL", "http://127.0.0.1:1")
	r := runWith([]string{"run", "automation", "每早审查", "--dry-run"}, acct, human)
	wantCode(t, r, exitUsage)
	if !strings.Contains(r.stderr, "execution device") {
		t.Fatalf("stderr = %q, want the reason --dry-run needs the execution device", r.stderr)
	}
}

// 账号模式（个人令牌）的运行经 server 的 /v1/ctl/automation-run 发出，与资源读写同一条路径。
func TestRun_GivenAccountModeThenTheRunGoesThroughTheAccountEndpoint(t *testing.T) {
	f := newFakeServer(t)
	f.exec.runReply = `{"outcome":"sent","status":"queued","deviceName":"build-box"}`
	r := runWith([]string{"run", "automation", "每早审查"},
		envMap("AGENTRE_TOKEN", personalToken, "AGENTRE_SERVER_URL", f.srv.URL), human)
	wantCode(t, r, 0)
	if r.stdout != "sent to build-box (offline, will run when it comes online within 24h)\n" {
		t.Fatalf("stdout = %q", r.stdout)
	}
	req := f.exec.onlyRun(t)
	if req.AutomationID != 5 || req.Caller != "human" {
		t.Fatalf("request = %+v", req)
	}
}

// 登录态（不是个人令牌）+ 外部进程：与写操作同一道护栏，要人去终端或改用个人令牌。
func TestRun_GivenLoggedInAccountAndNoTerminalThenRefused(t *testing.T) {
	dir := accountDirs(t)
	srv := newFakeServer(t)
	srv.saveLogin(t, dir)
	r := runWith([]string{"run", "automation", "每早审查"}, envMap(), term{})
	wantCode(t, r, exitFailed)
	if !strings.Contains(r.stderr, "personal token") {
		t.Fatalf("stderr = %q, want the personal-token advice", r.stderr)
	}
	if hits := srv.serverHits(); hits != 0 {
		t.Fatalf("server hits = %d, want none before the guard", hits)
	}
}
