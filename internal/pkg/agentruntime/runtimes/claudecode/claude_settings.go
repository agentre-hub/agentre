package claudecode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// settingsAutoCompactWindow 读 Claude Code 自己的设置里的 autoCompactWindow —— Agentre
// 没下发 CLAUDE_CODE_MAX_CONTEXT_TOKENS 时,CLI 就按它自动压缩,展示也该报它,而不是按
// 模型名查目录(claude-opus-5-5 会报 1M)。层级与 CLI 一致,先命中先用:
// <cwd>/.claude/settings.local.json > <cwd>/.claude/settings.json >
// <CLAUDE_CONFIG_DIR 或 ~/.claude>/settings.json。缺文件、坏 JSON、非正整数都跳到下一层;
// 全部没有 → 0。env 是子进程的最终 env:用户在 env_json 里改了 CLAUDE_CONFIG_DIR,CLI
// 读的就是那个目录。
func settingsAutoCompactWindow(env map[string]string, cwd string) int {
	var paths []string
	if cwd != "" {
		paths = append(paths,
			filepath.Join(cwd, ".claude", "settings.local.json"),
			filepath.Join(cwd, ".claude", "settings.json"))
	}
	if dir := claudeConfigDir(env); dir != "" {
		paths = append(paths, filepath.Join(dir, "settings.json"))
	}
	for _, p := range paths {
		if n := readAutoCompactWindow(p); n > 0 {
			return n
		}
	}
	return 0
}

func claudeConfigDir(env map[string]string) string {
	if dir := strings.TrimSpace(env["CLAUDE_CONFIG_DIR"]); dir != "" {
		return dir
	}
	if dir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude")
}

// sessionLogRoot 是以 env 启动的 CLI 写会话日志的根目录;AGENTRE_CLAUDE_PROJECTS_DIR 可覆盖,
// 与 projectsRoot 相同。
func sessionLogRoot(env map[string]string) string {
	if root := strings.TrimSpace(os.Getenv("AGENTRE_CLAUDE_PROJECTS_DIR")); root != "" {
		return root
	}
	if dir := claudeConfigDir(env); dir != "" {
		return filepath.Join(dir, "projects")
	}
	return ""
}

func readAutoCompactWindow(path string) int {
	//nolint:gosec // G304: path is one of Claude Code's own settings files (cwd / CLAUDE_CONFIG_DIR / ~/.claude)
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	var s struct {
		AutoCompactWindow int `json:"autoCompactWindow"`
	}
	if err := json.Unmarshal(raw, &s); err != nil || s.AutoCompactWindow <= 0 {
		return 0
	}
	return s.AutoCompactWindow
}
