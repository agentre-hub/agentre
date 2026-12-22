// Package scriptexec 按声明的解释器执行用户脚本（自动化的数据源）：写临时文件后起子进程，
// 注入 env 与 stdin、限时限输出。新增解释器 = 往 registry 加一条（OCP）。
package scriptexec

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/clienv"
)

var (
	errUnknownInterpreter      = errors.New("scriptexec: unknown interpreter")
	errInterpreterNotInstalled = errors.New("scriptexec: interpreter not installed")
)

// ScriptRunner 执行一段脚本并返回采集到的输出。
type ScriptRunner interface {
	Run(ctx context.Context, spec RunSpec) (*RunResult, error)
}

// RunSpec 描述一次脚本执行所需的全部输入。
//
// Stdin 为空 = 与既往一致（子进程读到 EOF）；非空时整份交给脚本的标准输入。
// 数据源脚本用 stdin 收本次合并的远程触发事件数组。
//
// 实现上 stdin 落成临时文件而不是管道：脚本不读 stdin 时（定时 / 手动触发里的
// 大多数脚本）管道写端会拿到 EPIPE，os/exec 在 Unix 上会把它当成 Wait 的错误，
// 让本来成功的一次执行变红。
type RunSpec struct {
	Interpreter     string
	InterpreterPath string
	Command         string
	Env             map[string]string
	Stdin           []byte
	Timeout         time.Duration
	MaxOutputBytes  int
}

// RunResult 是一次脚本执行的采集结果。
//
// StdoutTruncated / StderrTruncated 报告对应输出是否撞上了 MaxOutputBytes 上限：
// 撞上时手里这份内容是被截断的，调用方不能把它当成完整结果解析。
type RunResult struct {
	Stdout          []byte
	Stderr          []byte
	ExitCode        int
	Duration        time.Duration
	TimedOut        bool
	StdoutTruncated bool
	StderrTruncated bool
}

// interp 描述一个解释器如何被调用。
type interp struct {
	Bin  string   // 已按补全后的 PATH 解析出的路径
	Args []string // 脚本文件路径之前的固定参数
	Ext  string   // 临时脚本文件扩展名
}

type interpDef struct {
	candidates []string // 按序探测的二进制名
	args       []string
	ext        string
	goos       []string // 空=全平台;仅 cmd/powershell 标 {"windows"}
}

var registry = map[string]interpDef{
	"bash":   {candidates: []string{"bash"}, ext: ".sh"},
	"sh":     {candidates: []string{"sh"}, ext: ".sh"},
	"node":   {candidates: []string{"node"}, ext: ".mjs"},
	"python": {candidates: []string{"python3", "python"}, ext: ".py"},
	"pwsh":   {candidates: []string{"pwsh"}, args: []string{"-NoProfile", "-File"}, ext: ".ps1"},
	// Windows PowerShell 的系统默认执行策略不让运行任何脚本文件，只对这一次执行放开。
	"powershell": {candidates: []string{"powershell"}, args: []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File"}, ext: ".ps1", goos: []string{"windows"}},
	"cmd":        {candidates: []string{"cmd"}, args: []string{"/c"}, ext: ".bat", goos: []string{"windows"}},
}

// interpOrder 决定 Probe 输出顺序(map 无序)。
var interpOrder = []string{"bash", "sh", "node", "python", "pwsh", "powershell", "cmd"}

// Available 是一个解释器在当前机器上的可用性。
type Available struct {
	Key       string `json:"key"`
	Path      string `json:"path"`
	Installed bool   `json:"installed"`
}

func appliesTo(def interpDef, goos string) bool {
	if len(def.goos) == 0 {
		return true
	}
	return slices.Contains(def.goos, goos)
}

// Probe 列出在 goos 平台下适用的解释器及其安装情况。
func Probe(goos string) []Available {
	out := make([]Available, 0, len(interpOrder))
	for _, key := range interpOrder {
		def := registry[key]
		if !appliesTo(def, goos) {
			continue
		}
		a := Available{Key: key}
		for _, name := range def.candidates {
			if bin, ok := clienv.ResolveBinary(name); ok {
				a.Path, a.Installed = bin, true
				break
			}
		}
		out = append(out, a)
	}
	return out
}

// Resolve 校验解释器并解析其二进制路径;interpreterPath 非空时覆盖二进制(args/ext 仍取预设)。
func resolve(interpreter, interpreterPath string) (*interp, error) {
	def, ok := registry[interpreter]
	if !ok {
		return nil, fmt.Errorf("%w: %q", errUnknownInterpreter, interpreter)
	}
	if p := strings.TrimSpace(interpreterPath); p != "" {
		if info, err := os.Stat(p); err != nil || info.IsDir() {
			return nil, fmt.Errorf("%w: %q", errInterpreterNotInstalled, p)
		}
		return &interp{Bin: p, Args: def.args, Ext: def.ext}, nil
	}
	for _, name := range def.candidates {
		if bin, ok := clienv.ResolveBinary(name); ok {
			return &interp{Bin: bin, Args: def.args, Ext: def.ext}, nil
		}
	}
	return nil, fmt.Errorf("%w: %q", errInterpreterNotInstalled, interpreter)
}
