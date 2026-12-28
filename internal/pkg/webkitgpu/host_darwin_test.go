//go:build darwin && cgo

package webkitgpu

import (
	"os"
	"os/exec"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 两次检查之间 PID 可能已经换人:Kill 收到的 PID 如果不是自己名下的 GPU 进程,不能动它。
func TestDarwinHostKill_GivenPIDIsNotOwnGPUProcess_ThenLeavesItAlone(t *testing.T) {
	other := exec.Command("/bin/sleep", "30")
	require.NoError(t, other.Start())
	t.Cleanup(func() {
		_ = other.Process.Kill()
		_ = other.Wait()
	})

	h := &darwinHost{self: os.Getpid()}
	require.NoError(t, h.Kill(Process{PID: other.Process.Pid}))
	assert.NoError(t, other.Process.Signal(syscall.Signal(0)), "无关进程被杀掉了")
}
