package scriptexec

import (
	"context"
	"testing"
)

// 报告「已安装」的解释器必须真能跑脚本。两个反例都来自全新的 Windows 11：系统默认执行策略
// 不让 Windows PowerShell 运行脚本文件；WindowsApps 里的 python3.exe 只是打开应用商店的占位。
func TestInterpreters_WhenReportedInstalled_ThenTheyRunAScript(t *testing.T) {
	scripts := map[string]string{
		"bash":       "echo ok",
		"sh":         "echo ok",
		"node":       "console.log('ok')",
		"python":     "print('ok')",
		"pwsh":       "'ok'",
		"powershell": "'ok'",
		"cmd":        "@echo ok",
	}
	for _, a := range Probe("windows") {
		if !a.Installed {
			continue
		}
		t.Run(a.Key, func(t *testing.T) {
			res, err := NewOSRunner().Run(context.Background(), RunSpec{Interpreter: a.Key, Command: scripts[a.Key]})
			if err != nil {
				t.Fatalf("%s: %v", a.Path, err)
			}
			if res.ExitCode != 0 {
				t.Errorf("%s: exit=%d stderr=%s", a.Path, res.ExitCode, res.Stderr)
			}
		})
	}
}
