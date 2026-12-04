package claudecode

import (
	"os"
	"testing"
)

// TestMain 把 CLAUDE_CONFIG_DIR 指到空目录:launchContextWindow 会读用户级 Claude 设置里的
// autoCompactWindow,不隔离的话跑测试那台机器的 ~/.claude/settings.json 会改变上报的窗口。
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "claudecode-config-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("CLAUDE_CONFIG_DIR", dir); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
