//go:build !windows

package codex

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

// shellAppRunner 起一个真实的 /bin/sh 脚本充当 codex app-server,不碰真实 CLI。
type shellAppRunner struct {
	script string
	args   []string
}

func (r shellAppRunner) Start(ctx context.Context, _ procOptions) (processHandle, error) {
	return cliprocess.Start(ctx, cliprocess.Options{
		Binary: "/bin/sh",
		Args:   append([]string{"-c", r.script, "sh"}, r.args...),
	}, errors.New("missing"))
}

func startShellApp(t *testing.T, script string, args ...string) *appClient {
	t.Helper()
	app, err := newAppClient(context.Background(), shellAppRunner{script: script, args: args}, procOptions{}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = app.proc.Kill(); <-app.done })
	return app
}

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

func assertGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err != nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("pid %d still alive", pid)
}

// Given app-server 把命令放进另一个进程组, When 关闭, Then 发 SIGTERM 不发 SIGINT,
// 命令被清理,没有强杀,等待在退出时立即结束,SIGTERM 退出不算失败。
func TestTerminate_GivenAgentCleansUpOnSIGTERM_WhenClosing_ThenCommandCleanedAndCleanExit(t *testing.T) {
	dir := t.TempDir()
	pidFile, sigFile := filepath.Join(dir, "pid"), filepath.Join(dir, "sig")
	app := startShellApp(t, agentScript, pidFile, sigFile)
	command := waitPID(t, pidFile)
	t.Cleanup(func() { _ = syscall.Kill(command, syscall.SIGKILL) })

	start := time.Now()
	require.NoError(t, app.terminate(context.Background(), 5*time.Second))

	assert.Less(t, time.Since(start), 3*time.Second)
	sigs, _ := os.ReadFile(sigFile) //nolint:gosec // G304: 测试自有临时文件。
	assert.Equal(t, "TERM\n", string(sigs))
	assertGone(t, command)
	assert.NoError(t, app.Err())
}

// Given app-server 死于 SIGTERM, When 关闭, Then 进程错误为空(干净关闭)。
func TestTerminate_GivenProcessDiesOfSIGTERM_WhenClosing_ThenNoProcessError(t *testing.T) {
	app := startShellApp(t, `while :; do sleep 1; done`)
	require.NoError(t, app.terminate(context.Background(), 5*time.Second))
	assert.NoError(t, app.Err())
}

// Given app-server 忽略 SIGTERM, When 超过限时, Then 强杀。
func TestTerminate_GivenAgentIgnoresSIGTERM_WhenGraceElapses_ThenForceKilled(t *testing.T) {
	app := startShellApp(t, `trap '' TERM; while :; do sleep 1; done`)
	time.Sleep(200 * time.Millisecond) // 让脚本装好 trap
	start := time.Now()
	require.NoError(t, app.terminate(context.Background(), 300*time.Millisecond))
	assert.GreaterOrEqual(t, time.Since(start), 300*time.Millisecond)
	select {
	case <-app.done:
	case <-time.After(3 * time.Second):
		t.Fatal("process survived the force kill")
	}
}

// Given app-server 在 SIGTERM 之后又写出一帧通知, When 关闭且有消费方, Then 这一帧不丢。
func TestTerminate_GivenNotificationBeforeExit_WhenClosing_ThenConsumerStillGetsIt(t *testing.T) {
	app := startShellApp(t, `trap 'echo "{\"method\":\"bye\",\"params\":{}}"; exit 0' TERM; echo ready; while :; do sleep 1; done`)
	got := make(chan string, 8)
	go func() {
		for in := range app.Incoming() {
			got <- in.Method
		}
		close(got)
	}()
	time.Sleep(200 * time.Millisecond) // 让脚本装好 trap
	require.NoError(t, app.terminate(context.Background(), 5*time.Second))
	var methods []string
	for m := range got {
		methods = append(methods, m)
	}
	assert.Equal(t, []string{"bye"}, methods)
}

func TestNew_DefaultKillGraceIsFiveSeconds(t *testing.T) {
	assert.Equal(t, 5*time.Second, New().killGrace)
}

// 点「停止」的中断指令照旧:发 turn/interrupt 后等 Codex 收尾这一轮最多 10 秒;之后要结束
// 进程时才按平时关闭的规则,SIGTERM 后最多 5 秒强杀。
func TestNewStream_DefaultInterruptWaitStaysTenSecondsWhileTerminateIsFive(t *testing.T) {
	s := New().newStream(nil, "thread", "turn", "")
	assert.Equal(t, 10*time.Second, s.interruptGrace())
	assert.Equal(t, 5*time.Second, s.terminateGrace())
}

// Given 一轮还在跑, When app-server 被结束(退出应用、关会话)、没等到 turn/completed 就退出,
// Then 这一轮以错误收场,不被当成正常完成 —— 退出应用时会话据此仍按既有规则显示为出错。
func TestDrain_GivenActiveTurn_WhenProcessTerminatedBeforeCompletion_ThenTurnFails(t *testing.T) {
	app := startShellApp(t, `while :; do sleep 1; done`)
	s := newStream(app, time.Second, "thread", "turn", "")
	s.closeAppOnDrain = false
	go s.drain(context.Background())

	require.NoError(t, app.terminate(context.Background(), 5*time.Second))

	var errs []error
	for s.Next() {
		if ev := s.Event(); ev.Kind == EventError {
			errs = append(errs, ev.Err)
		}
	}
	assert.NotEmpty(t, errs, "a turn cut off by the process exit is not a completed turn")
	assert.Equal(t, TurnStateFailed, s.State())
}
