//go:build !windows

package cliprocess

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingHandle 记录收到的信号 / Kill,不碰真实进程。
type recordingHandle struct {
	mu      sync.Mutex
	signals []os.Signal
	kills   int
	onSig   func()
}

func (h *recordingHandle) record(sig os.Signal) {
	h.mu.Lock()
	h.signals = append(h.signals, sig)
	cb := h.onSig
	h.mu.Unlock()
	if cb != nil {
		cb()
	}
}

func (h *recordingHandle) snapshot() ([]os.Signal, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]os.Signal(nil), h.signals...), h.kills
}

type fakeTermHandle struct {
	Handle
	rec *recordingHandle
}

func (h fakeTermHandle) Signal(sig os.Signal) error { h.rec.record(sig); return nil }
func (h fakeTermHandle) Kill() error {
	h.rec.mu.Lock()
	h.rec.kills++
	h.rec.mu.Unlock()
	return nil
}

func startShell(t *testing.T, script string, args ...string) (Handle, <-chan struct{}) {
	t.Helper()
	return startScript(t, "/bin/sh", script, args...)
}

// startJobControlShell 用 bash 跑要 `set -m` 的脚本:dash(Linux 的 /bin/sh)没有终端时
// 不开作业控制,后台任务留在父进程组里,造不出「命令在另一个进程组」的场景。
func startJobControlShell(t *testing.T, script string, args ...string) (Handle, <-chan struct{}) {
	t.Helper()
	bash, err := exec.LookPath("bash")
	require.NoError(t, err, "这个用例要 bash 的作业控制")
	return startScript(t, bash, script, args...)
}

func startScript(t *testing.T, shell, script string, args ...string) (Handle, <-chan struct{}) {
	t.Helper()
	h, err := Start(context.Background(), Options{Binary: shell, Args: append([]string{"-c", script, "sh"}, args...)}, errors.New("missing"))
	require.NoError(t, err)
	exited := make(chan struct{})
	go func() { _ = h.Wait(); close(exited) }()
	t.Cleanup(func() { _ = h.Kill(); <-exited })
	return h, exited
}

// Given 一个把后台命令放进另一个进程组的子进程且 SIGTERM 时会清理它,
// When TerminateGracefully, Then 命令被清理、没有强杀、立刻返回(不等满限时)。
func TestTerminateGracefully_GivenChildCleansUpOtherGroupCommandOnTerm_WhenTerminating_ThenCommandIsCleanedWithoutKill(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "cmd.pid")
	// set -m 让后台任务自成进程组,模拟 agent 启动的命令。
	script := `set -m; sleep 60 & echo $! > "$1"; trap 'kill %1; exit 0' TERM; while :; do wait; done`
	h, exited := startJobControlShell(t, script, pidFile)
	command := readPIDEventually(t, pidFile)
	t.Cleanup(func() { _ = syscall.Kill(command, syscall.SIGKILL) })
	require.NotEqual(t, h.(*execHandle).cmd.Process.Pid, pgidOf(t, command), "命令必须在另一个进程组里")

	start := time.Now()
	forced := TerminateGracefully(context.Background(), h, exited, 10*time.Second)

	assert.False(t, forced, "能处理 SIGTERM 的进程不该被强杀")
	assert.Less(t, time.Since(start), 5*time.Second, "提前退出必须立刻结束等待")
	assertProcessGoneEventually(t, command)
}

// Given 一个忽略 SIGTERM 的子进程, When 限时到, Then 强杀整组并报告 forced。
func TestTerminateGracefully_GivenChildIgnoresTerm_WhenLimitElapses_ThenForceKilled(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "kid.pid")
	h, exited := startShell(t, `trap '' TERM; sleep 60 & echo $! > "$1"; while :; do wait; done`, pidFile)
	kid := readPIDEventually(t, pidFile)
	t.Cleanup(func() { _ = syscall.Kill(kid, syscall.SIGKILL) })

	start := time.Now()
	forced := TerminateGracefully(context.Background(), h, exited, 300*time.Millisecond)

	assert.True(t, forced)
	assert.GreaterOrEqual(t, time.Since(start), 300*time.Millisecond, "限时到之前不能强杀")
	select {
	case <-exited:
	case <-time.After(3 * time.Second):
		t.Fatal("强杀后进程仍未退出")
	}
	assertProcessGoneEventually(t, kid)
}

// Given 进程已退出, When TerminateGracefully, Then 不再发任何信号;ctx 取消时直接强杀。
func TestTerminateGracefully_GivenSignalContract_ThenOnlySIGTERMAndNoSignalAfterExit(t *testing.T) {
	t.Run("sends SIGTERM and never SIGINT, then returns on exit", func(t *testing.T) {
		rec := &recordingHandle{}
		exited := make(chan struct{})
		rec.onSig = func() { close(exited) }
		forced := TerminateGracefully(context.Background(), fakeTermHandle{rec: rec}, exited, time.Second)
		signals, kills := rec.snapshot()
		assert.False(t, forced)
		assert.Equal(t, []os.Signal{syscall.SIGTERM}, signals)
		assert.Zero(t, kills)
	})
	t.Run("already exited sends nothing", func(t *testing.T) {
		rec := &recordingHandle{}
		exited := make(chan struct{})
		close(exited)
		assert.False(t, TerminateGracefully(context.Background(), fakeTermHandle{rec: rec}, exited, time.Second))
		signals, kills := rec.snapshot()
		assert.Empty(t, signals)
		assert.Zero(t, kills)
	})
	t.Run("zero limit signals then kills at once", func(t *testing.T) {
		rec := &recordingHandle{}
		assert.True(t, TerminateGracefully(context.Background(), fakeTermHandle{rec: rec}, make(chan struct{}), 0))
		signals, kills := rec.snapshot()
		assert.Equal(t, []os.Signal{syscall.SIGTERM}, signals)
		assert.Equal(t, 1, kills)
	})
	t.Run("canceled ctx kills without waiting the limit", func(t *testing.T) {
		rec := &recordingHandle{}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		start := time.Now()
		assert.True(t, TerminateGracefully(ctx, fakeTermHandle{rec: rec}, make(chan struct{}), time.Minute))
		assert.Less(t, time.Since(start), 5*time.Second)
		_, kills := rec.snapshot()
		assert.Equal(t, 1, kills)
	})
}

// Given 进程死于 SIGTERM, Then IsSIGTERMExit 认它是干净关闭;SIGKILL 和普通失败不是。
func TestIsSIGTERMExit(t *testing.T) {
	run := func(sig syscall.Signal) error {
		cmd := exec.Command("/bin/sh", "-c", `kill -"$1" $$`, "sh", strconv.Itoa(int(sig))) //nolint:gosec // G204: 固定 /bin/sh + 测试自给的信号编号(仅 SIGTERM/SIGKILL),无外部输入。
		return cmd.Run()
	}
	assert.True(t, IsSIGTERMExit(run(syscall.SIGTERM)))
	assert.False(t, IsSIGTERMExit(run(syscall.SIGKILL)))
	assert.False(t, IsSIGTERMExit(nil))
	assert.False(t, IsSIGTERMExit(errors.New("exit status 2")))
}

func pgidOf(t *testing.T, pid int) int {
	t.Helper()
	out, err := exec.Command("ps", "-o", "pgid=", "-p", strconv.Itoa(pid)).Output() //nolint:gosec // G204: 固定可执行文件 + 测试自起的 PID。
	require.NoError(t, err)
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	require.NoError(t, err)
	return n
}
