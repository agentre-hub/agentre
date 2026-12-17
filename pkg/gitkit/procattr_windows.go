//go:build windows

package gitkit

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

// applyNoConsoleWindow 阻止 Windows GUI 进程派生的后台 git 子进程闪烁控制台窗口。
func applyNoConsoleWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
}
