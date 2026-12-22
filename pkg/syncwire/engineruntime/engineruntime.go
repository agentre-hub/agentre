// Package engineruntime 是引擎运行时的唯一清单:有哪些运行时、叫什么、本机要装哪个 CLI、
// 版本下限、有没有自己的登录。桌面端、agentred 与 agentre-server 都从这里读,前端那份由
// 本包的测试生成(agentre-ui 的 engine-runtimes.gen.ts)。
//
// 这里只放**事实**;怎么跑一轮、怎么探测、字段怎么校验,仍归各自的接口
// (agentruntime.Runtime / cliprober / engine_profile_entity.BackendKind)。那几张表各有
// 测试与本清单比对,新增运行时漏掉哪一处都会失败。
package engineruntime

import "slices"

// 运行时类型名,与引擎配置的 type 一致。
const (
	ACP         = "acp"
	Antigravity = "antigravity"
	Builtin     = "builtin"
	ClaudeCode  = "claudecode"
	Codex       = "codex"
	Hermes      = "hermes"
	OpenClaw    = "openclaw"
	PiAgent     = "piagent"
)

// CLI 的命令名。
const (
	AntigravityBinary = "agy"
	ClaudeCodeBinary  = "claude"
	CodexBinary       = "codex"
	PiAgentBinary     = "pi"
)

// AntigravityMinimumVersion 是 agy 开始支持 `agy acp` 的版本。
const AntigravityMinimumVersion = "1.5"

// CLI 说明一个运行时要在执行设备上装的命令行程序。
type CLI struct {
	Binary string
	// MinimumVersion 空 = 没有下限。
	MinimumVersion string
	// NativeLogin 表示 CLI 有自己的登录,设备要报登录态。
	NativeLogin bool
	// AutoCreate 表示找到 CLI 就能直接建出可用的引擎配置。Antigravity 必须先绑 Gemini
	// 供应商,所以不在内。
	AutoCreate bool
}

// Runtime 是一种引擎运行时。
type Runtime struct {
	ID string
	// Name 是产品名,不随界面语言变化。
	Name string
	// DesktopOnly 表示只能在桌面端跑,而且不需要本机装 CLI:内置引擎,或连一个用户自己
	// 启动的服务。
	DesktopOnly bool
	// CLI 是零值 = 没有约定的 CLI(ACP 的命令由每份配置自己写)。
	CLI CLI
}

// HasCLI 报告这个运行时是否对应一个约定好名字的本机 CLI。
func (r Runtime) HasCLI() bool { return r.CLI.Binary != "" }

// runtimes 的顺序就是设备上报、扫描与界面列出的顺序。
var runtimes = []Runtime{
	{ID: ClaudeCode, Name: "Claude Code", CLI: CLI{Binary: ClaudeCodeBinary, NativeLogin: true, AutoCreate: true}},
	{ID: Codex, Name: "Codex", CLI: CLI{Binary: CodexBinary, NativeLogin: true, AutoCreate: true}},
	{ID: PiAgent, Name: "Pi Agent", CLI: CLI{Binary: PiAgentBinary, AutoCreate: true}},
	{ID: Antigravity, Name: "Antigravity", CLI: CLI{Binary: AntigravityBinary, MinimumVersion: AntigravityMinimumVersion}},
	{ID: Hermes, Name: "Hermes", DesktopOnly: true},
	{ID: Builtin, Name: "Builtin", DesktopOnly: true},
	{ID: OpenClaw, Name: "OpenClaw", DesktopOnly: true},
	{ID: ACP, Name: "ACP"},
}

// All 列出全部运行时。
func All() []Runtime { return slices.Clone(runtimes) }

// WithCLI 列出对应本机 CLI 的运行时。
func WithCLI() []Runtime {
	return slices.DeleteFunc(All(), func(r Runtime) bool { return !r.HasCLI() })
}

// Lookup 按类型名查;不认识的回 false。
func Lookup(id string) (Runtime, bool) {
	for _, r := range runtimes {
		if r.ID == id {
			return r, true
		}
	}
	return Runtime{}, false
}
