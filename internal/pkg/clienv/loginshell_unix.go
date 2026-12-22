//go:build !windows

package clienv

import (
	"os/exec"
	"syscall"
)

// detachShell gives the shell its own session, so an interactive start cannot
// touch the terminal agentred may run in, and a timeout ends everything the rc
// files started.
func detachShell(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
