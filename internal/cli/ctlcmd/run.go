package ctlcmd

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// `agrctl run automation <name|id> [--dry-run]`：在它的执行设备上立即跑一次（本机是执行设备
// 就直接跑，否则经 server 收件箱交给那台设备），或只跑一次数据源脚本试运行。运行会跑用户的
// 脚本并花掉一次 Agent 调用，所以调用方分流与写操作相同（终端里的人直接跑；会话里的 agent 走
// 会话内审批卡；外部进程走桌面端弹窗；账号登录态下的非人调用拒绝）。

const (
	// automationRunPath / accountAutomationRunPath 是桌面端与 server 上的运行接口；两处是
	// 同一份 JSON 契约（server 侧另行实现）。
	automationRunPath        = "/ctl/v1/automation-run"
	accountAutomationRunPath = "/v1/ctl/automation-run"
)

// 运行结果里的 outcome 词表（与 automation_svc 的执行设备 / 收件箱两路一致）。
const (
	runOutcomeStarted        = "started"
	runOutcomeQueued         = "queued"
	runOutcomeMerged         = "merged"
	runOutcomeNoItems        = "no_items"
	runOutcomeSkipped        = "skipped"
	runOutcomeScriptFailed   = "script_failed"
	runOutcomeDispatchFailed = "dispatch_failed"
	runOutcomeSent           = "sent"
)

var automationRunFlags = append([]*flagDef{
	{name: "dry-run", usage: "only run the data-source script once on the execution device: prints the items and the rendered prompt, starts no agent"},
	outputFlag, outputFlagLong,
}, connFlags...)

const automationRunUsage = `agrctl run automation <name|id> [--dry-run] [-o json]

Runs the automation now. On its execution device it runs straight away and prints what this run
did: "run <id> started", "queued: …" (the previous session is still running; triggers that arrive
meantime merge into it), "merged into the queued run <id>", or "no new items — the agent was not
called". Everywhere else the trigger goes to the server inbox and it prints
"sent to <device>" — when that device is offline, "(offline, will run when it comes online
within 24h)".
--dry-run runs only the data-source script, on the execution device: it prints the exit code, the
new items and the rendered prompt, writes no state, de-duplication or run record and starts no
agent. It is a usage error (exit 2) anywhere but the execution device — the account executor only
queues runs, so run it on that device (or in an Agentre session on it).
Exit codes: 0 run started, queued, merged, sent, or no new items; 1 anything that failed
(script failure, dispatch failure, skipped, or the executor refused); 2 usage.
JSON: {automationId, outcome, runId, status, reason, deviceName, deviceOnline} or, for a dry run,
the same object with {dryRun: {exitCode, durationMs, timedOut, failed, reason, stdout, stderr,
parseError, truncated, items, newCount, prompt}}.

` + shellTimeoutNote

// automationRunRequest 是运行接口的请求体（桌面端 /ctl/v1/automation-run 与 server 的
// /v1/ctl/automation-run 同一份）。
type automationRunRequest struct {
	AutomationID int64                    `json:"automationId"`
	DryRun       bool                     `json:"dryRun"`
	Caller       string                   `json:"caller"`
	CallerInfo   *automationRunCallerInfo `json:"callerInfo,omitempty"`
	Command      string                   `json:"command"`
}

// automationRunCallerInfo 是外部调用方上报的进程信息，只作桌面弹窗上的提示（与 ctl 契约同义，
// 这里是普通 JSON，所以字段名是 camelCase）。
type automationRunCallerInfo struct {
	ParentProcess string `json:"parentProcess"`
	Pid           int64  `json:"pid"`
	Cwd           string `json:"cwd"`
}

// automationRunReply 是执行者的应答。
type automationRunReply struct {
	Outcome      string `json:"outcome"`
	RunID        int64  `json:"runId"`
	Status       string `json:"status"`
	Reason       string `json:"reason"`
	DeviceName   string `json:"deviceName"`
	DeviceOnline bool   `json:"deviceOnline"`
	// DryRun 原样保留一份：它的字段比这里读的那几项多（stdout / stderr / items / 解析错误），
	// -o json 要原样交付，文本模式只取读得懂的那几项。
	DryRun json.RawMessage `json:"dryRun"`
}

// automationDryRun 是试运行的结果里命令行要读的那几项（其余字段只在 -o json 里原样交付）。
type automationDryRun struct {
	ExitCode   int    `json:"exitCode"`
	DurationMs int64  `json:"durationMs"`
	Failed     bool   `json:"failed"`
	Reason     string `json:"reason"`
	NewCount   int    `json:"newCount"`
	Prompt     string `json:"prompt"`
}

// automationRunResultView 是 -o json 的形状：执行者的应答加上解析出来的 automationId。
type automationRunResultView struct {
	AutomationID int64           `json:"automationId"`
	Outcome      string          `json:"outcome,omitempty"`
	RunID        int64           `json:"runId,omitempty"`
	Status       string          `json:"status,omitempty"`
	Reason       string          `json:"reason,omitempty"`
	DeviceName   string          `json:"deviceName,omitempty"`
	DeviceOnline bool            `json:"deviceOnline,omitempty"`
	DryRun       json.RawMessage `json:"dryRun,omitempty"`
}

// runRun 处理 `run <resource> <ref>`：目前只有 automation。args 含动词本身（还原审批卡上的
// 命令行）。
func runRun(args []string, s *sys) error {
	rest := args[1:]
	if len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
		return usageErrorf("run needs a resource: automation")
	}
	spec := lookupKind(rest[0])
	if spec != kindAutomation {
		return usageErrorf("run supports: automation (agrctl run automation <name|id> [--dry-run])")
	}
	p, err := parseArgs(rest[1:], automationRunFlags)
	if err != nil {
		return err
	}
	asJSON, err := wantJSON(p)
	if err != nil {
		return err
	}
	if len(p.positional) != 1 {
		return usageErrorf("run %s needs exactly one <name|id> (got %d arguments)", spec.name, len(p.positional))
	}

	x, err := conversationExecutor(s, p, true, "running an automation")
	if err != nil {
		return err
	}
	dryRun := p.on("dry-run")
	// 试运行要在执行设备上同步跑脚本，账号模式经收件箱是异步的：在这里说清原因，别发出去。
	if dryRun && x.kind == execAccount {
		return usageErrorf("run automation: --dry-run runs the script on this automation's execution device, " +
			"and the account executor only queues the run — run it on that device (in an Agentre session on it, or with --desktop there)")
	}

	cat := newCatalog(x, args)
	it, err := cat.from(p.positionalAt[0]).locate(kindAutomation, p.positional[0])
	if err != nil {
		return err
	}
	automationID := docOf(it).id
	req := automationRunRequest{
		AutomationID: automationID,
		DryRun:       dryRun,
		Caller:       callerName(cat.caller(s)),
		Command:      commandLine(args),
	}
	if req.Caller == "external" {
		req.CallerInfo = runCallerInfo(reportCaller())
	}
	out, err := postAutomationRun(x, cat, s.stderr, req)
	if err != nil {
		// 400 / 422 是这次请求本身不对（例如在非执行设备上要求试运行）：用法错误，退出码 2，
		// 消息里原样带着执行者的原因。
		return conversationErr(err)
	}
	return printAutomationRun(s, automationID, out, asJSON)
}

// postAutomationRun 把一次运行交给执行者：桌面 / 会话走它的控制端点（挂起等审批时先打印去
// 哪里批准），账号走 server 的运行接口（账号模式的人直接执行，不挂起）。
func postAutomationRun(x *executor, cat *catalog, stderr io.Writer, req automationRunRequest) (automationRunReply, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return automationRunReply{}, err
	}
	var raw []byte
	if x.kind == execAccount {
		raw, err = x.acct.PostRaw(context.Background(), accountAutomationRunPath, body)
	} else {
		raw, err = cat.postTraced(automationRunPath, body, stderr)
	}
	if err != nil {
		return automationRunReply{}, err
	}
	var out automationRunReply
	if err := json.Unmarshal(raw, &out); err != nil {
		return automationRunReply{}, fmt.Errorf("decode response: %w", err)
	}
	return out, nil
}

// callerName 把调用方分类写成运行请求里的字符串（执行者照样按 token 复核）。
func callerName(c agentrewire.CtlCaller) string {
	switch c {
	case agentrewire.CtlCaller_CTL_CALLER_HUMAN:
		return "human"
	case agentrewire.CtlCaller_CTL_CALLER_SESSION:
		return "session"
	default:
		return "external"
	}
}

// runCallerInfo 把上报的进程信息改成运行接口的 camelCase 形状。
func runCallerInfo(info *agentrewire.CtlCallerInfo) *automationRunCallerInfo {
	if info == nil {
		return nil
	}
	return &automationRunCallerInfo{ParentProcess: info.GetParentProcess(), Pid: info.GetPid(), Cwd: info.GetCwd()}
}

// printAutomationRun 输出一次运行的结果并换算退出码：-o json 交出一份对象；文本模式一次运行
// 一行（失败的那行写 stderr，退出码 1）。
func printAutomationRun(s *sys, automationID int64, out automationRunReply, asJSON bool) error {
	if len(out.DryRun) > 0 {
		return printAutomationDryRun(s, automationID, out, asJSON)
	}
	if asJSON {
		if err := printJSON(s.stdout, automationRunResultViewOf(automationID, out)); err != nil {
			return err
		}
		if !runOutcomeSucceeded(out.Outcome) {
			return &cliError{code: exitFailed, msg: automationRunLine(out)}
		}
		return nil
	}
	line := automationRunLine(out)
	if !runOutcomeSucceeded(out.Outcome) {
		return &cliError{code: exitFailed, msg: line}
	}
	_, _ = fmt.Fprintln(s.stdout, line)
	return nil
}

// printAutomationDryRun 输出一次试运行：一行摘要 + 渲染出的提示词；脚本失败是执行失败（退出
// 码 1），原样带上原因。
func printAutomationDryRun(s *sys, automationID int64, out automationRunReply, asJSON bool) error {
	var dry automationDryRun
	if err := json.Unmarshal(out.DryRun, &dry); err != nil {
		return fmt.Errorf("decode dry run: %w", err)
	}
	if asJSON {
		if err := printJSON(s.stdout, automationRunResultViewOf(automationID, out)); err != nil {
			return err
		}
	}
	if dry.Failed {
		reason := cmp.Or(strings.TrimSpace(dry.Reason), fmt.Sprintf("script exit %d", dry.ExitCode))
		return &cliError{code: exitFailed, msg: "dry run failed: " + reason}
	}
	if asJSON {
		return nil
	}
	_, _ = fmt.Fprintf(s.stdout, "dry run: exit %d, %d ms, %d new items\n", dry.ExitCode, dry.DurationMs, dry.NewCount)
	if prompt := strings.TrimSpace(dry.Prompt); prompt != "" {
		_, _ = fmt.Fprintln(s.stdout)
		_, _ = fmt.Fprintln(s.stdout, prompt)
	}
	return nil
}

// automationRunLine 是一次运行的单行结果（与 send 的输出风格一致）。
func automationRunLine(out automationRunReply) string {
	switch out.Outcome {
	case runOutcomeStarted:
		return fmt.Sprintf("run %d started", out.RunID)
	case runOutcomeQueued:
		return "queued: " + cmp.Or(strings.TrimSpace(out.Reason),
			fmt.Sprintf("run %d waits for the session still running", out.RunID))
	case runOutcomeMerged:
		return fmt.Sprintf("merged into the queued run %d", out.RunID)
	case runOutcomeNoItems:
		return "no new items — the agent was not called"
	case runOutcomeSent:
		device := cmp.Or(strings.TrimSpace(out.DeviceName), "the execution device")
		if out.DeviceOnline {
			return "sent to " + device
		}
		return "sent to " + device + " (offline, will run when it comes online within 24h)"
	case runOutcomeSkipped:
		return "skipped: " + out.Reason
	case runOutcomeScriptFailed:
		return "script failed: " + out.Reason
	case runOutcomeDispatchFailed:
		return "dispatch failed: " + out.Reason
	default:
		if reason := strings.TrimSpace(out.Reason); reason != "" {
			return out.Outcome + ": " + reason
		}
		return fmt.Sprintf("run %d: %s", out.RunID, cmp.Or(out.Status, out.Outcome))
	}
}

// runOutcomeSucceeded 报告这次运行的退出码该是 0：真的跑起来了、排上了队、发出去了，或者本来
// 就没有新条目可跑。其余（跳过 / 脚本失败 / 派发失败 / 未知）都是失败。
func runOutcomeSucceeded(outcome string) bool {
	switch outcome {
	case runOutcomeStarted, runOutcomeQueued, runOutcomeMerged, runOutcomeNoItems, runOutcomeSent:
		return true
	default:
		return false
	}
}

// automationRunResultViewOf 是 -o json 的对象：执行者的应答加上解析出来的 automationId。
func automationRunResultViewOf(automationID int64, out automationRunReply) automationRunResultView {
	return automationRunResultView{
		AutomationID: automationID,
		Outcome:      out.Outcome, RunID: out.RunID, Status: out.Status, Reason: out.Reason,
		DeviceName: out.DeviceName, DeviceOnline: out.DeviceOnline, DryRun: out.DryRun,
	}
}
