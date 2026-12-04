//go:build !windows

package piagent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
)

// shellRunner 起一个真实的 /bin/sh 脚本充当 Pi,不碰真实 CLI。
type shellRunner struct {
	script string
	args   []string
}

func (r shellRunner) Start(ctx context.Context, _ procOptions) (processHandle, error) {
	return cliprocess.Start(ctx, cliprocess.Options{
		Binary: "/bin/sh",
		Args:   append([]string{"-c", r.script, "sh"}, r.args...),
	}, errors.New("missing"))
}

func startShellPi(t *testing.T, grace time.Duration, script string, args ...string) *rpcProcess {
	t.Helper()
	c := New(WithRPCProcessRunnerForTesting(shellRunner{script: script, args: args}), WithKillGrace(grace))
	proc, err := c.startRPC(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = proc.handle.Kill(); <-proc.done })
	return proc
}

// agentScript 模拟 agent:把命令放进另一个进程组,SIGTERM 时清理并记录收到的信号,SIGINT
// 时只记录并退出(不清理)。$1 = 命令 pid 文件,$2 = 信号记录文件。
const agentScript = `set -m; sleep 60 & echo $! > "$1"
trap 'echo TERM >> "$2"; kill %1; exit 0' TERM
trap 'echo INT >> "$2"; exit 0' INT
while :; do wait; done`

func waitPID(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil { //nolint:gosec // G304: 测试自有临时文件。
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(data))); convErr == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pid file %s never written", path)
	return 0
}

func assertGone(t *testing.T, pid int, msg string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err != nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("%s: pid %d still alive", msg, pid)
}

// Given Pi 把命令放进另一个进程组, When 平时关闭进程, Then 发的是 SIGTERM(不是 SIGINT),
// 命令被它自己清理,没有强杀,关闭成功。
func TestTerminate_GivenAgentCleansUpOnSIGTERM_WhenClosing_ThenCommandCleanedAndNoSIGINT(t *testing.T) {
	dir := t.TempDir()
	pidFile, sigFile := filepath.Join(dir, "pid"), filepath.Join(dir, "sig")
	proc := startShellPi(t, 5*time.Second, agentScript, pidFile, sigFile)
	command := waitPID(t, pidFile)
	t.Cleanup(func() { _ = syscall.Kill(command, syscall.SIGKILL) })

	start := time.Now()
	require.NoError(t, proc.terminate(context.Background(), 5*time.Second))

	assert.Less(t, time.Since(start), 3*time.Second, "提前退出必须立即结束等待")
	sigs, _ := os.ReadFile(sigFile) //nolint:gosec // G304: 测试自有临时文件。
	assert.Equal(t, "TERM\n", string(sigs))
	assertGone(t, command, "agent 收到 SIGTERM 后应清理自己的命令")
}

// Given Pi 对 SIGTERM 不设防而直接死于它, When 关闭, Then 视为干净关闭。
func TestTerminate_GivenProcessDiesOfSIGTERM_WhenClosing_ThenCleanClose(t *testing.T) {
	proc := startShellPi(t, 5*time.Second, `while :; do sleep 1; done`)
	require.NoError(t, proc.terminate(context.Background(), 5*time.Second))
}

// Given Pi 忽略 SIGTERM, When 超过限时, Then 强杀并返回退出错误。
func TestTerminate_GivenAgentIgnoresSIGTERM_WhenGraceElapses_ThenForceKilled(t *testing.T) {
	proc := startShellPi(t, 300*time.Millisecond, `trap '' TERM; while :; do sleep 1; done`)
	time.Sleep(200 * time.Millisecond) // 让脚本装好 trap
	start := time.Now()
	err := proc.terminate(context.Background(), 300*time.Millisecond)
	assert.Error(t, err)
	assert.GreaterOrEqual(t, time.Since(start), 300*time.Millisecond)
	assert.Less(t, time.Since(start), 4*time.Second)
}

// Given SIGTERM 之后 Pi 还写出了一行, When 关闭且有读取方, Then 这一行不丢。
func TestTerminate_GivenOutputBeforeExit_WhenClosing_ThenReaderStillGetsIt(t *testing.T) {
	proc := startShellPi(t, 5*time.Second, `trap 'echo "{\"type\":\"bye\"}"; exit 0' TERM; echo ready; while :; do sleep 1; done`)
	got := make(chan string, 8)
	go func() {
		for proc.lines.Scan() {
			got <- proc.lines.Text()
		}
		close(got)
	}()
	select {
	case line := <-got:
		require.Equal(t, "ready", line)
	case <-time.After(3 * time.Second):
		t.Fatal("process never started")
	}
	require.NoError(t, proc.terminate(context.Background(), 5*time.Second))
	var lines []string
	for line := range got {
		lines = append(lines, line)
	}
	assert.Equal(t, []string{`{"type":"bye"}`}, lines)
}

// Given 一个取消后的 Agentre 轮次持有自己的进程, When 收尾, Then 进程拿到 SIGTERM 的清理机会。
func TestStream_GivenCanceledOwnedTurn_WhenSettling_ThenAgentGetsSIGTERMNotSIGINT(t *testing.T) {
	dir := t.TempDir()
	pidFile, sigFile := filepath.Join(dir, "pid"), filepath.Join(dir, "sig")
	proc := startShellPi(t, 5*time.Second, agentScript, pidFile, sigFile)
	command := waitPID(t, pidFile)
	t.Cleanup(func() { _ = syscall.Kill(command, syscall.SIGKILL) })
	stream := newStream(proc, 5*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	stream.terminateCanceledProcess(ctx)

	sigs, _ := os.ReadFile(sigFile) //nolint:gosec // G304: 测试自有临时文件。
	assert.Equal(t, "TERM\n", string(sigs))
	assertGone(t, command, "停止当前一轮后 agent 应有机会清理命令")
}

func TestNew_DefaultKillGraceIsFiveSeconds(t *testing.T) {
	assert.Equal(t, 5*time.Second, New().killGrace)
}
