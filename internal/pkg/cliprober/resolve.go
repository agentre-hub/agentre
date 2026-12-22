// Package cliprober 把「按类型在 $PATH 中找 CLI binary」与「fork CLI 子进程跑一轮 ping」
// 抽到一个无 GORM、无 cago db、无 entity 依赖的纯函数包。
// 主进程 engine_profile_svc 与 daemon handlers 共用,让远端 device 也能复用同一套 prober 逻辑。
package cliprober

import (
	"errors"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/clienv"
	"github.com/agentre-hub/agentre/pkg/syncwire/engineruntime"
)

// ErrInvalidType 调用方传了 cliprober 不识别的 type 字面量。
var ErrInvalidType = errors.New("cliprober: invalid backend type")

// CLIProbeResult 描述一次按类型在 $PATH 中查找 CLI binary 的结果。
type CLIProbeResult struct {
	BackendType string `json:"backendType"` // "claudecode" / "codex" / "piagent"
	BinaryName  string `json:"binaryName"`  // "claude" / "codex" / "pi"
	Path        string `json:"path"`        // 找到时的绝对路径
	Found       bool   `json:"found"`
}

// ScanAllCLIs 逐个查找「找到就能直接建出引擎配置」的 CLI（engineruntime 清单的 AutoCreate），
// 按清单顺序返回；未找到不报错，仅标记 Found=false。
func ScanAllCLIs() []CLIProbeResult {
	var results []CLIProbeResult
	for _, r := range engineruntime.WithCLI() {
		if !r.CLI.AutoCreate {
			continue
		}
		path, found := clienv.ResolveBinary(r.CLI.Binary)
		results = append(results, CLIProbeResult{
			BackendType: r.ID,
			BinaryName:  r.CLI.Binary,
			Path:        path,
			Found:       found,
		})
	}
	return results
}

// ResolveCLIPath 在本机 $PATH 中查找 type 对应 binary 的绝对路径。
//
// 行为:
//   - type 没有约定的本机 CLI（见 engineruntime 清单） → ErrInvalidType
//     （hermes 不在此列：它连一个已在运行的 `hermes serve`，没有 CLI 路径可探）
//   - 找到 → (path, true, nil)
//   - 找不到 → ("", false, nil)(非错误 —— 让调用方决定是否提示用户)
//
// 路径搜索委托 clienv.ResolveBinary:跳过 .app/Contents/ 里的目录、用增强 PATH 等。
func ResolveCLIPath(backendType string) (string, bool, error) {
	r, _ := engineruntime.Lookup(strings.TrimSpace(backendType))
	if !r.HasCLI() {
		return "", false, ErrInvalidType
	}
	path, found := clienv.ResolveBinary(r.CLI.Binary)
	return path, found, nil
}
