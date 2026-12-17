// Package ctlcmd implements agrctl's top-level control verbs — list / get /
// create / update / delete / help for Agentre's resources, and send — used to
// control a running desktop without booting the Wails app.
//
// It talks to an executor's control API (on the desktop: ctl_svc, mounted on the
// httpgateway under /ctl/). The endpoint URL + token come from
// AGENTRE_CTL_ENDPOINT/AGENTRE_CTL_TOKEN (injected into Agentre sessions) or
// from the ctlendpoint handshake file the desktop writes into AppDataDir.
//
// Everything that has meaning to a user — flag parsing, name/path resolution,
// output formats and the help contract — lives here; executors only take
// id-based operations (the agentrewire Ctl* contract).
package ctlcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/ctlclient"
)

// Main is the process entry point; runs the command and exits. Never returns.
func Main(args []string) {
	os.Exit(run(args, osSys()))
}

// sys 是一次调用能接触到的进程环境；测试注入假的 TTY、取消上下文与密钥读取。
type sys struct {
	ctx            context.Context
	stdin          io.Reader
	stdout, stderr io.Writer
	lookupEnv      func(string) (string, bool)
	// stdinIsTTY 决定调用方分类（人 / 外部程序）以及能否无回显读取密钥。
	stdinIsTTY bool
	// readSecret 在终端上无回显地读一行；只在 stdinIsTTY 时调用。
	readSecret func(prompt string) (string, error)
	// desktop 是全局 flag --desktop：强制本机桌面为执行者（run 在分派前从参数里取出）。
	desktop bool
}

func (s *sys) baseCtx() context.Context {
	if s != nil && s.ctx != nil {
		return s.ctx
	}
	return context.Background()
}

func osSys() *sys {
	return &sys{
		stdin:      os.Stdin,
		stdout:     os.Stdout,
		stderr:     os.Stderr,
		lookupEnv:  os.LookupEnv,
		stdinIsTTY: stdinIsTerminal(),
		readSecret: func(prompt string) (string, error) { return readHidden(os.Stderr, prompt) },
	}
}

// 退出码（spec「退出码」表）。
const (
	exitOK       = 0
	exitFailed   = 1 // 执行失败、被拒绝、审批超时、连接不上执行者
	exitUsage    = 2 // 未知子命令或 flag、缺必填项、定位有歧义
	exitNeedsTTY = 3 // 没有 TTY 却要输入密钥
	exitNotBound = 3 // 插件未绑定或缺少 --as
	exitWaiting  = 4 // 会话在等待输入(stdout 为待处理项 JSON)
	exitTimeout  = 5 // 等待超时,会话仍在运行
)

// cliError 是带退出码的错误；其它错误一律按执行失败（1）处理。
type cliError struct {
	code     int
	errCode  string
	asJSON   bool
	needsTTY bool
	msg      string
}

func (e *cliError) Error() string { return e.msg }

func usageErrorf(format string, a ...any) error {
	return &cliError{code: exitUsage, msg: fmt.Sprintf(format, a...)}
}

// needsTTY 是「要人来操作」：裸密钥 flag 却没有终端可读。
func needsTTY(flagName string) error {
	return &cliError{code: exitNeedsTTY, needsTTY: true, msg: fmt.Sprintf(
		"--%s reads the value from an interactive terminal.\nAsk the user to run this command in their own terminal.", flagName)}
}

// codedErr 将包含稳定错误码的 ServerError 转换为带退出码和 JSON 输出标记的 cliError。
func codedErr(err error, asJSON bool) error {
	var se *ctlclient.ServerError
	if !errors.As(err, &se) {
		return err
	}
	if se.Code == "not_bound" {
		return &cliError{code: exitNotBound, errCode: se.Code, asJSON: asJSON, msg: se.Message}
	}
	if se.Code != "" {
		return &cliError{code: exitFailed, errCode: se.Code, asJSON: asJSON, msg: se.Message}
	}
	return errors.New(se.Message)
}

// run is the testable core; returns the exit code.
func run(args []string, s *sys) int {
	args, desktop, err := extractDesktopFlag(args)
	if err != nil {
		return report(s, err)
	}
	s.desktop = desktop
	if len(args) == 0 {
		_, _ = fmt.Fprintln(s.stderr, usageText)
		return exitUsage
	}
	return report(s, dispatch(args, s))
}

func dispatch(args []string, s *sys) error {
	verb, rest := args[0], args[1:]
	if (verb == "list" || verb == "get") && len(rest) > 0 && isSessionResource(rest[0]) && wantsHelp(rest[1:]) {
		_, _ = fmt.Fprintln(s.stdout, sessionResourceUsage(verb))
		return nil
	}
	if (verb == "list" || verb == "get" || verb == "create" || verb == "update") && len(rest) > 0 &&
		(isReviewResource(rest[0]) || isAttachmentResource(rest[0])) && wantsHelp(rest[1:]) {
		_, _ = fmt.Fprintln(s.stdout, reviewHelpText)
		return nil
	}
	if (verb == "list" || verb == "get" || verb == "create" || verb == "update" || verb == "delete") &&
		len(rest) > 0 && wantsHelp(rest[1:]) {
		if spec := lookupKind(rest[0]); spec != nil {
			writeKindHelp(s.stdout, spec)
			return nil
		}
	}
	if u := verbUsage(verb); u != "" && wantsHelp(rest) {
		_, _ = fmt.Fprintln(s.stdout, u)
		return nil
	}
	if deviceVerb(verb, rest) {
		return runDevice(verb, rest[1:], s)
	}
	if providerOp(verb, rest) {
		return runProviderOp(verb, rest, s)
	}
	if action, ok := tokenVerb(verb, rest); ok {
		return runToken(action, rest[1:], s)
	}
	switch verb {
	case "help", "-h", "--help":
		return runHelp(rest, s.stdout)
	case "login":
		return runLogin(rest, s)
	case "logout":
		return runLogout(rest, s)
	case "whoami":
		return runWhoami(rest, s)
	case "bind":
		return runBind(rest, s)
	case "run":
		return runRun(args, s)
	case "send":
		return runSend(rest, s)
	case "wait":
		return runWait(rest, s)
	case "tail":
		return runTail(rest, s)
	case "stop":
		return runStop(rest, s)
	case "messages":
		return runMessages(rest, s)
	case "pending":
		return runPending(rest, s)
	case "answer":
		return runAnswer(rest, s)
	case "list":
		return runList(rest, s)
	case "get":
		return runGet(rest, s)
	case "create", "update", "delete":
		return runWrite(verb, args, s)
	case "upgrade":
		return usageErrorf("upgrade supports: device (agrctl upgrade device <device>)")
	case "git-credential":
		return runGitCredential(rest, s)
	default:
		return usageErrorf("unknown command %q (run 'agrctl help')", verb)
	}
}

// report 把错误写到 stderr 并换算成退出码。
func report(s *sys, err error) int {
	if err == nil {
		return exitOK
	}
	err = accountErr(err)
	var ce *cliError
	if errors.As(err, &ce) {
		if ce.asJSON && ce.errCode != "" {
			raw, _ := json.Marshal(map[string]string{"code": ce.errCode, "error": ce.msg})
			_, _ = fmt.Fprintln(s.stderr, string(raw))
			return ce.code
		}
		prefix := "Error: "
		switch {
		case ce.needsTTY:
			prefix = "NEEDS TTY: "
		case ce.code == exitWaiting || ce.code == exitTimeout:
			prefix = "" // 不是失败:会话在等输入 / 还在跑
		}
		_, _ = fmt.Fprintln(s.stderr, prefix+ce.msg)
		return ce.code
	}
	_, _ = fmt.Fprintln(s.stderr, "Error: "+err.Error())
	return exitFailed
}

// commandLine 还原本次调用的命令行，密钥 flag 的值替换为 …，供审批卡展示。
func commandLine(args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, "agrctl")
	for _, a := range args {
		parts = append(parts, shellQuote(redactSecret(a)))
	}
	return strings.Join(parts, " ")
}

// exampleLine 还原一条给人照抄的命令：密钥 flag 写成裸 flag（在终端里无回显地再问一次），
// 不能带审批卡上那个 …，否则照抄就把「…」存成了密钥。
func exampleLine(args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, "agrctl")
	for _, a := range args {
		parts = append(parts, shellQuote(bareSecret(a)))
	}
	return strings.Join(parts, " ")
}

func bareSecret(arg string) string {
	for _, name := range secretFlagNames {
		for _, dashes := range []string{"--", "-"} {
			// 空值（--token= 表示清空）不含密钥，原样保留。
			if prefix := dashes + name + "="; strings.HasPrefix(arg, prefix) && arg != prefix {
				return dashes + name
			}
		}
	}
	return arg
}

func redactSecret(arg string) string {
	for _, name := range secretFlagNames {
		for _, dashes := range []string{"--", "-"} {
			if prefix := dashes + name + "="; strings.HasPrefix(arg, prefix) {
				return prefix + "…"
			}
		}
	}
	return arg
}

func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"\\$`") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
