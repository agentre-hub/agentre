package ctlcmd

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// ─── list / get ─────────────────────────────────────────────────────────

// stubTimeZone 让「本机时区」在测试里是个定值。
func stubTimeZone(t *testing.T, zone string) {
	t.Helper()
	prev := localTimeZone
	localTimeZone = func() string { return zone }
	t.Cleanup(func() { localTimeZone = prev })
}

func countOf(list []string, want string) int {
	n := 0
	for _, v := range list {
		if v == want {
			n++
		}
	}
	return n
}

func TestList_GivenAutomationsThenTriggerAgentDeviceAndLastRun(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"list", "automations"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	rows := tableRows(r.stdout)
	if got := rows[0]; !slices.Equal(got, []string{"ID", "NAME", "ENABLED", "TRIGGER", "AGENT", "DEVICE", "LAST", "RUN"}) {
		t.Fatalf("header = %v", got)
	}
	// cron 里有空格，按列切不开：按整行断言触发摘要、Agent 名与设备名。
	flat := strings.Join(rows[1], " ")
	for _, want := range []string{"5 每早审查 yes", "0 9 * * 1-5 + webhook", "reviewer", "build-box", "completed"} {
		if !strings.Contains(flat, want) {
			t.Fatalf("row = %q, want %q", flat, want)
		}
	}
	if !strings.Contains(strings.Join(rows[2], " "), "manual") {
		t.Fatalf("第二条没有触发来源时应写 manual：%q", strings.Join(rows[2], " "))
	}
	if !strings.Contains(strings.Join(rows[2], " "), "architect") || !strings.Contains(strings.Join(rows[2], " "), "this device") {
		t.Fatalf("row = %q", rows[2])
	}
}

// 列表的 JSON 视图是扫一眼的摘要：没有脚本正文、提示词与环境变量的值。
func TestList_GivenAutomationsInJSONThenNoDefinitionBody(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"list", "automations", "-o", "json"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	for _, banned := range []string{"echo hi", "审一遍", "main", "********"} {
		if strings.Contains(r.stdout, banned) {
			t.Fatalf("list JSON leaks %q: %s", banned, r.stdout)
		}
	}
	var got []automationView
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatalf("stdout is not a JSON array: %v (%q)", err, r.stdout)
	}
	if len(got) != 2 || got[0].Name != "每早审查" || !got[0].WebhookEnabled || got[0].Agent != "reviewer" {
		t.Fatalf("json = %+v", got)
	}
}

func TestGet_GivenAutomationByNameThenFullDefinitionWithPlaceholderAndRecentRuns(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"get", "automation", "每早审查"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	var got automationView
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v (%q)", err, r.stdout)
	}
	if got.Script == nil || *got.Script != "echo hi\necho there" {
		t.Fatalf("script = %v", got.Script)
	}
	if got.Prompt == nil || *got.Prompt != "审一遍 {{items}}" {
		t.Fatalf("prompt = %v", got.Prompt)
	}
	if len(got.Env) != 2 || got.Env[0].Value != "********" || !got.Env[0].Secret || got.Env[1].Value != "main" {
		t.Fatalf("env = %+v", got.Env)
	}
	if !got.WebhookEnabled {
		t.Fatal("webhook on/off must be shown")
	}
	if got.Project != "agentre" || got.Engine != "claude-main" || got.Model != "openrouter/openai/gpt-5.1" || got.Provider != "openrouter" {
		t.Fatalf("refs = %+v", got)
	}
	if len(got.RecentRuns) != 1 || got.RecentRuns[0].Reason != "2 new items" || got.RecentRuns[0].SessionTitle != "每早审查 · 12-05" {
		t.Fatalf("recent runs = %+v", got.RecentRuns)
	}
}

func TestGet_GivenUnknownAutomationThenNotFound(t *testing.T) {
	_, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"get", "automation", "nope"}, envFor(srv, tok), term{})
	wantCode(t, r, 1)
	if !strings.Contains(r.stderr, `automation "nope" not found`) {
		t.Fatalf("stderr = %q", r.stderr)
	}
}

// ─── create / update / delete ──────────────────────────────────────────

func TestCreate_GivenAutomationThenFieldsSentAndRefsResolved(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "automation", "--name", "每早审查", "--agent", "reviewer",
		"--project", "agentre", "--engine", "claude-main", "--exec-device", "build-box",
		"--cron", "0 9 * * 1-5", "--timezone", "Europe/Berlin",
		"--interpreter", "python", "--env", "BRANCH=main",
		"--model", "openrouter/openai/gpt-5.1", "--permission-mode", "plan",
		"--prompt", "审一遍 {{items}}"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	a := w.GetResource().GetAutomation()
	if w.GetOp() != agentrewire.CtlOp_CTL_OP_CREATE || w.GetKind() != agentrewire.CtlKind_CTL_KIND_AUTOMATION {
		t.Fatalf("write = %v", w)
	}
	if a.GetName() != "每早审查" || a.GetAgentId() != 12 || a.GetProjectId() != 1 || a.GetEngineId() != 5 {
		t.Fatalf("doc = %v", a)
	}
	if !a.GetEnabled() {
		t.Fatal("a new automation is enabled unless --disable is given")
	}
	if a.GetExecutionDevice() != "build-box" || a.GetCron() != "0 9 * * 1-5" || !a.GetScheduleEnabled() || a.GetTimezone() != "Europe/Berlin" {
		t.Fatalf("doc = %v", a)
	}
	if a.GetInterpreter() != "python" || a.GetProviderId() != 4 || a.GetModelId() != 21 || a.GetPermissionMode() != "plan" {
		t.Fatalf("doc = %v", a)
	}
	if len(a.GetEnv()) != 1 || a.GetEnv()[0].GetKey() != "BRANCH" || a.GetEnv()[0].GetValue() != "main" || a.GetEnv()[0].GetSecret() {
		t.Fatalf("env = %v", a.GetEnv())
	}
	for _, field := range []string{"name", "enabled", "agentId", "projectId", "engineId", "executionDevice", "cron", "scheduleEnabled", "timezone", "interpreter", "providerId", "modelId", "permissionMode", "prompt", "env"} {
		if !slices.Contains(w.GetFields(), field) {
			t.Fatalf("fields = %v, want %s", w.GetFields(), field)
		}
	}
	if strings.TrimSpace(r.stdout) != "automation 每早审查 created (id 99)" {
		t.Fatalf("stdout = %q", r.stdout)
	}
}

func TestCreate_GivenAutomationWithoutPromptThenUsageErrorAndNoWrite(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "automation", "--name", "x", "--agent", "reviewer"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
	if !strings.Contains(r.stderr, "--prompt or --prompt-file is required") {
		t.Fatalf("stderr = %q", r.stderr)
	}
	if f.writeCount() != 0 {
		t.Fatal("no write must be sent")
	}
}

// --secret-env 只看变量名，值从终端无回显读；命令行里没有值可泄漏。
func TestCreate_GivenSecretEnvThenValueReadFromTheTerminalNotArgv(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "automation", "--name", "x", "--agent", "reviewer", "--prompt", "p",
		"--secret-env", "GITHUB_TOKEN"},
		envFor(srv, tok), term{tty: true, secrets: []string{"ghp_hunter2"}})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	env := w.GetResource().GetAutomation().GetEnv()
	if len(env) != 1 || env[0].GetKey() != "GITHUB_TOKEN" || env[0].GetValue() != "ghp_hunter2" || !env[0].GetSecret() {
		t.Fatalf("env = %v", env)
	}
	if strings.Contains(w.GetCommand(), "ghp_hunter2") {
		t.Fatalf("command = %q, must not carry the secret value", w.GetCommand())
	}
	if len(r.prompts) != 1 || !strings.Contains(r.prompts[0], "GITHUB_TOKEN") {
		t.Fatalf("prompts = %v", r.prompts)
	}
}

func TestCreate_GivenSecretEnvWithoutATerminalThenNeedsTTY(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "automation", "--name", "x", "--agent", "reviewer", "--prompt", "p",
		"--secret-env", "GITHUB_TOKEN"}, envFor(srv, tok), term{})
	wantCode(t, r, exitNeedsTTY)
	if f.writeCount() != 0 {
		t.Fatal("no write must be sent")
	}
}

// --secret-env 的取值不能写在命令行上。
func TestCreate_GivenSecretEnvWithAnInlineValueThenUsageError(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "automation", "--name", "x", "--agent", "reviewer", "--prompt", "p",
		"--secret-env", "GITHUB_TOKEN=ghp_hunter2"}, envFor(srv, tok), term{tty: true})
	wantCode(t, r, 2)
	if strings.Contains(r.stderr, "ghp_hunter2") || strings.Contains(r.stdout, "ghp_hunter2") {
		t.Fatalf("the value must not be echoed: %q %q", r.stdout, r.stderr)
	}
	if f.writeCount() != 0 {
		t.Fatal("no write must be sent")
	}
}

// update 只发本次字段：环境变量整份交上去，没提到的键（含密钥占位）原样带回。
func TestUpdate_GivenEnvFlagsThenWholeEnvSentWithUnmentionedKeysKept(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "automation", "每早审查", "--env", "BRANCH=dev", "--unset-env", "OLD"},
		envFor(srv, tok), term{})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	env := w.GetResource().GetAutomation().GetEnv()
	if len(env) != 2 {
		t.Fatalf("env = %v", env)
	}
	if env[0].GetKey() != "TOKEN" || env[0].GetValue() != "********" || !env[0].GetSecret() {
		t.Fatalf("the untouched secret keeps its placeholder: %v", env[0])
	}
	if env[1].GetKey() != "BRANCH" || env[1].GetValue() != "dev" {
		t.Fatalf("env = %v", env[1])
	}
	if !slices.Equal(w.GetFields(), []string{"env"}) {
		t.Fatalf("fields = %v", w.GetFields())
	}
}

func TestUpdate_GivenCronAndNoScheduleThenUsageError(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "automation", "每早审查", "--cron", "0 9 * * *", "--no-schedule"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
	if !strings.Contains(r.stderr, "cannot be combined") {
		t.Fatalf("stderr = %q", r.stderr)
	}
	if f.writeCount() != 0 {
		t.Fatal("no write must be sent")
	}
}

func TestUpdate_GivenScriptFromStdinThenDataSourceIsOn(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "automation", "每早审查", "--script-file", "-"},
		envFor(srv, tok), term{stdin: "#!/bin/sh\necho items\n"})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	a := w.GetResource().GetAutomation()
	if a.GetScript() != "#!/bin/sh\necho items\n" || !a.GetSourceEnabled() {
		t.Fatalf("doc = %v", a)
	}
	if !slices.Contains(w.GetFields(), "script") || !slices.Contains(w.GetFields(), "sourceEnabled") {
		t.Fatalf("fields = %v", w.GetFields())
	}
}

func TestUpdate_GivenModelFollowThenProviderCleared(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "automation", "每早审查", "--model", "follow"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	a := w.GetResource().GetAutomation()
	if a.GetModelId() != 0 || a.GetProviderId() != 0 {
		t.Fatalf("doc = %v", a)
	}
	if !slices.Contains(w.GetFields(), "modelId") || !slices.Contains(w.GetFields(), "providerId") {
		t.Fatalf("fields = %v", w.GetFields())
	}
}

// 设备名原样交给执行者：解析要用它手里的设备清单（第一台新设备也要能写进去），命令行不再自己
// 维护一份「自动化里出现过的设备」。
func TestUpdate_GivenDeviceNamesThenSentAsGiven(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "automation", "每早审查", "--exec-device", "studio", "--device", "ci"},
		envFor(srv, tok), term{})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	a := w.GetResource().GetAutomation()
	if a.GetExecutionDevice() != "studio" || a.GetDevice() != "ci" {
		t.Fatalf("doc = %v", a)
	}
	for _, field := range []string{"executionDevice", "device"} {
		if !slices.Contains(w.GetFields(), field) {
			t.Fatalf("fields = %v, want %s", w.GetFields(), field)
		}
	}
}

// local 也是原样交上去：执行设备写 local 就是「本机」，会话设备由执行者按派发规则认。
func TestUpdate_GivenLocalDeviceThenSentAsLocal(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "automation", "每早审查", "--exec-device", "local"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	if got := f.onlyWrite(t).GetResource().GetAutomation().GetExecutionDevice(); got != "local" {
		t.Fatalf("executionDevice = %q", got)
	}
}

// 执行者不认识这个名字时回 422：这是调用方的用法错误，退出码 2，消息原样透出（里面列着可选
// 的设备）。
func TestUpdate_GivenExecutorRejectsTheDeviceThenUsageError(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	f.writeErr = `execution device "ghost-box" is not one of this account's desktops: ` +
		`build-box (sha256:ab); use a name or a full fingerprint`
	f.writeStatus = 422
	r := runWith([]string{"update", "automation", "每早审查", "--exec-device", "ghost-box"}, envFor(srv, tok), term{})
	wantCode(t, r, 2)
	if !strings.Contains(r.stderr, `not one of this account's desktops`) || !strings.Contains(r.stderr, "build-box") {
		t.Fatalf("stderr = %q", r.stderr)
	}
}

// --script-file 打开数据源，但目标原来没有解释器且没给 --interpreter 时默认 bash（与界面新建时一样）：
// 不然服务层会因为「启用了数据源却没有解释器」拒绝，报错还看不出是哪一步。
func TestUpdate_GivenScriptFileWithoutInterpreterThenBashIsTheDefault(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "automation", "盯 PR", "--script-file", "-"},
		envFor(srv, tok), term{stdin: "echo hi\n"})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	if got := w.GetResource().GetAutomation().GetInterpreter(); got != "bash" {
		t.Fatalf("interpreter = %q, want bash", got)
	}
	if !slices.Contains(w.GetFields(), "interpreter") {
		t.Fatalf("fields = %v, want interpreter", w.GetFields())
	}
}

// 目标已经有解释器（如 python）时，只传 --script-file 更新脚本不能把解释器悄悄改回 bash。
func TestUpdate_GivenExistingInterpreterAndScriptFileOnlyThenInterpreterIsPreserved(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	f.items[agentrewire.CtlKind_CTL_KIND_AUTOMATION][0].GetAutomation().Interpreter = "python"
	r := runWith([]string{"update", "automation", "每早审查", "--script-file", "-"},
		envFor(srv, tok), term{stdin: "print('hi')\n"})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	if slices.Contains(w.GetFields(), "interpreter") {
		t.Fatalf("fields = %v, must not overwrite existing interpreter", w.GetFields())
	}
}

func TestCreate_GivenScriptFileWithoutInterpreterThenBashIsTheDefault(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "automation", "--name", "x", "--agent", "reviewer", "--prompt", "p",
		"--script-file", "-"}, envFor(srv, tok), term{stdin: "echo hi\n"})
	wantCode(t, r, 0)
	if got := f.onlyWrite(t).GetResource().GetAutomation().GetInterpreter(); got != "bash" {
		t.Fatalf("interpreter = %q, want bash", got)
	}
}

// 给了 --interpreter 就以它为准，别被默认值覆盖。
func TestUpdate_GivenScriptFileAndInterpreterThenTheGivenOneWins(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"update", "automation", "每早审查", "--script-file", "-", "--interpreter", "node"},
		envFor(srv, tok), term{stdin: "console.log(1)\n"})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	if got := w.GetResource().GetAutomation().GetInterpreter(); got != "node" {
		t.Fatalf("interpreter = %q, want node", got)
	}
	if n := countOf(w.GetFields(), "interpreter"); n != 1 {
		t.Fatalf("fields = %v, interpreter appears %d times", w.GetFields(), n)
	}
}

// 没给 --timezone 的新定时用这台电脑的 IANA 时区（与界面新建时一致）。
func TestCreate_GivenNoTimezoneThenTheLocalZone(t *testing.T) {
	stubTimeZone(t, "Europe/Berlin")
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "automation", "--name", "x", "--agent", "reviewer",
		"--cron", "0 9 * * *", "--prompt", "p"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	if got := w.GetResource().GetAutomation().GetTimezone(); got != "Europe/Berlin" {
		t.Fatalf("timezone = %q", got)
	}
	if !slices.Contains(w.GetFields(), "timezone") {
		t.Fatalf("fields = %v, want timezone", w.GetFields())
	}
}

// 本机时区读不出来时不猜：不写这个字段，由服务层退回 Asia/Shanghai。
func TestCreate_GivenNoLocalZoneThenTimezoneLeftToTheService(t *testing.T) {
	stubTimeZone(t, "")
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "automation", "--name", "x", "--agent", "reviewer", "--prompt", "p"},
		envFor(srv, tok), term{})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	if got := w.GetResource().GetAutomation().GetTimezone(); got != "" {
		t.Fatalf("timezone = %q, want unset", got)
	}
	if slices.Contains(w.GetFields(), "timezone") {
		t.Fatalf("fields = %v, timezone must not be written", w.GetFields())
	}
}

// 显式给的 --timezone 优先于本机时区，update 上也不该被默认值改写。
func TestCreate_GivenExplicitTimezoneThenItWinsOverTheLocalOne(t *testing.T) {
	stubTimeZone(t, "Europe/Berlin")
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"create", "automation", "--name", "x", "--agent", "reviewer", "--prompt", "p",
		"--timezone", "UTC"}, envFor(srv, tok), term{})
	wantCode(t, r, 0)
	if got := f.onlyWrite(t).GetResource().GetAutomation().GetTimezone(); got != "UTC" {
		t.Fatalf("timezone = %q", got)
	}
}

func TestDetectTimeZone_GivenAUsableAndAnUnusableLocation(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skipf("no tzdata here: %v", err)
	}
	if got := detectTimeZone(berlin); got != "Europe/Berlin" {
		t.Fatalf("detectTimeZone(Europe/Berlin) = %q", got)
	}
	// Go 读不到本机时区时把它叫 Local，或许可区名不存在：都不当成一个能存的名字。
	if got := detectTimeZone(time.FixedZone("Local", 0)); got != "" {
		t.Fatalf("detectTimeZone(Local) = %q, want empty", got)
	}
	if got := detectTimeZone(time.FixedZone("Nowhere/Bogus", 0)); got != "" {
		t.Fatalf("detectTimeZone(Nowhere/Bogus) = %q, want empty", got)
	}
}

func TestDelete_GivenAutomationThenConfirmedAndDeleted(t *testing.T) {
	f, srv := newFakeExecutor(t, tok)
	r := runWith([]string{"delete", "automation", "每早审查"}, envFor(srv, tok), term{tty: true, stdin: "y\n"})
	wantCode(t, r, 0)
	w := f.onlyWrite(t)
	if w.GetOp() != agentrewire.CtlOp_CTL_OP_DELETE || w.GetId() != 5 {
		t.Fatalf("write = %v", w)
	}
	if strings.TrimSpace(r.stdout) != "automation 每早审查 deleted" {
		t.Fatalf("stdout = %q", r.stdout)
	}
}

// ─── help ──────────────────────────────────────────────────────────────

func TestHelp_GivenAutomationThenEveryFlagAndTheWebhookRule(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	r := runWith([]string{"help", "automation"}, noEnv, term{})
	wantCode(t, r, 0)
	out := r.stdout
	for _, flag := range []string{"--name", "--agent", "--project", "--engine", "--device", "--exec-device",
		"--cron", "--no-schedule", "--timezone", "--script-file", "--no-source", "--interpreter",
		"--interpreter-path", "--env", "--secret-env", "--unset-env", "--prompt", "--prompt-file",
		"--permission-mode", "--model", "--enable", "--disable"} {
		if !strings.Contains(out, flag) {
			t.Fatalf("help automation does not document %s:\n%s", flag, out)
		}
	}
	for _, want := range []string{"webhook", "automation editor", "{{items}}", "list automations",
		"bash", "pwsh", "powershell", "cmd", "this computer's time zone", "Asia/Shanghai"} {
		if !strings.Contains(out, want) {
			t.Fatalf("help automation does not mention %q:\n%s", want, out)
		}
	}
	for _, banned := range []string{"python3", "zsh"} {
		if strings.Contains(out, banned) {
			t.Fatalf("help automation mentions %q, which is not an interpreter key:\n%s", banned, out)
		}
	}
	for _, want := range []string{"webhook", "automation editor", "{{items}}", "list automations"} {
		if !strings.Contains(out, want) {
			t.Fatalf("help automation does not mention %q:\n%s", want, out)
		}
	}
}
