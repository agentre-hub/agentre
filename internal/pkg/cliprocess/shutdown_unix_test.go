//go:build !windows

package cliprocess

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// startWaited 用 Start 起一个 shell 子进程并在后台 Wait(模拟协议包的读循环),
// 交回 Wait 的结果。
func startWaited(t *testing.T, script string, args ...string) (Handle, <-chan error) {
	t.Helper()
	h, err := Start(context.Background(), Options{Binary: "/bin/sh", Args: append([]string{"-c", script, "sh"}, args...)}, errors.New("missing"))
	require.NoError(t, err)
	waited := make(chan error, 1)
	go func() { waited <- h.Wait() }()
	t.Cleanup(func() { _ = h.Kill() })
	return h, waited
}

// waitReady 等子进程把就绪标记写进 path(trap 已经装好)。
func waitReady(t *testing.T, path string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, err := os.Stat(path)
		return err == nil
	}, 5*time.Second, 5*time.Millisecond)
}

// Given 两个由 Start 起的 agent 进程,收到 SIGTERM 后各自挂起等待放行, When 收尾,
// Then 两个同时收到 SIGTERM(谁也不等谁退出),放行后都不被强杀、算干净退出。
func TestTerminateAll_GivenStartedProcessesHandlingTerm_WhenShuttingDown_ThenBothGetTermAtOnceAndExitCleanly(t *testing.T) {
	resetShutdown(t)
	dir := t.TempDir()
	release := filepath.Join(dir, "go")
	termA, termB := filepath.Join(dir, "term-a"), filepath.Join(dir, "term-b")
	script := `trap ': > "$2"; while [ ! -f "$3" ]; do sleep 0.02; done; exit 0' TERM; : > "$1"; while :; do sleep 0.05; done`
	_, waitA := startWaited(t, script, filepath.Join(dir, "a"), termA, release)
	_, waitB := startWaited(t, script, filepath.Join(dir, "b"), termB, release)
	waitReady(t, filepath.Join(dir, "a"))
	waitReady(t, filepath.Join(dir, "b"))

	done := make(chan struct{})
	go func() {
		TerminateAll(context.Background())
		close(done)
	}()

	// 两个进程都在等 release 才退出:两者同时写出 term 标记,才能证明 SIGTERM 是并发发出的。
	waitReady(t, termA)
	waitReady(t, termB)
	require.NoError(t, os.WriteFile(release, nil, 0o600))
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("全部进程干净退出后收尾没有返回")
	}

	assert.NoError(t, waitResult(t, waitA), "死于我们发的 SIGTERM 不算失败")
	assert.NoError(t, waitResult(t, waitB))
}

// waitResult 取 Wait 的结果,进程迟迟不退出时判失败而不是挂住。
func waitResult(t *testing.T, waited <-chan error) error {
	t.Helper()
	select {
	case err := <-waited:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("进程没有退出")
		return nil
	}
}

// Given 两个忽略 SIGTERM(不退出)的进程, When 共用的时限到, Then 时限前不强杀,到期后两个都被强杀。
func TestTerminateAll_GivenStartedProcessesIgnoringTerm_WhenSharedDeadlinePasses_ThenAllForceKilled(t *testing.T) {
	resetShutdown(t)
	dir := t.TempDir()
	termA, termB := filepath.Join(dir, "term-a"), filepath.Join(dir, "term-b")
	script := `trap ': > "$2"' TERM; : > "$1"; while :; do sleep 0.05; done`
	_, waitA := startWaited(t, script, filepath.Join(dir, "a"), termA)
	_, waitB := startWaited(t, script, filepath.Join(dir, "b"), termB)
	waitReady(t, filepath.Join(dir, "a"))
	waitReady(t, filepath.Join(dir, "b"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	go func() {
		TerminateAll(ctx)
		close(done)
	}()

	// 两个进程都收到了 SIGTERM 但仍活着,证明时限到之前不会强杀。
	waitReady(t, termA)
	waitReady(t, termB)
	select {
	case <-done:
		t.Fatal("时限到之前不强杀")
	default:
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("时限到期后没有强杀全部进程")
	}
	for _, waited := range []<-chan error{waitA, waitB} {
		err := waitResult(t, waited)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "killed")
	}
}

// Given 收尾已经开始, When Start 一个 agent 进程, Then 拒绝,进程不会被起来。
func TestStart_GivenShutdownBegun_ThenRefusesToStartAProcess(t *testing.T) {
	resetShutdown(t)
	marker := filepath.Join(t.TempDir(), "started")
	BeginShutdown()

	_, err := Start(context.Background(), Options{Binary: "/bin/sh", Args: []string{"-c", `: > "$1"`, "sh", marker}}, errors.New("missing"))

	require.ErrorIs(t, err, ErrShuttingDown)
	time.Sleep(50 * time.Millisecond)
	assert.NoFileExists(t, marker)
}

// Given 平时关闭已经发过 SIGTERM, When 收尾又来, Then 不再发第二次 SIGTERM。
func TestTerminateAll_GivenProcessAlreadyGotTerm_WhenShuttingDown_ThenTermIsNotSentAgain(t *testing.T) {
	resetShutdown(t)
	dir := t.TempDir()
	count := filepath.Join(dir, "terms")
	// 每收到一次 SIGTERM 记一笔,第二笔之后才退出 —— 只收到一次时靠时限收场。
	script := `n=0; trap 'n=$((n+1)); echo x >> "$2"; [ $n -ge 2 ] && exit 0' TERM; : > "$1"; while :; do sleep 0.05; done`
	h, waited := startWaited(t, script, filepath.Join(dir, "ready"), count)
	waitReady(t, filepath.Join(dir, "ready"))
	require.NoError(t, h.Signal(syscall.SIGTERM))
	waitReady(t, count)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	TerminateAll(ctx)
	_ = waitResult(t, waited)

	data, err := os.ReadFile(count) //nolint:gosec // G304: 测试自己的临时文件。
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(data), "x"), "同一个进程只收到一次 SIGTERM")
}

// Given 一个由 Run 跑的短命命令(探测、插件列表), When 收尾, Then 它同样收到 SIGTERM 并结束;
// 收尾开始后 Run 拒绝再跑。
func TestRun_GivenShortLivedCommand_WhenShuttingDown_ThenTerminatedAndLaterRunsRefused(t *testing.T) {
	resetShutdown(t)
	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	ran := make(chan error, 1)
	go func() {
		//nolint:gosec // G204: 固定的 /bin/sh 脚本,参数是本测试的临时路径。
		ran <- Run(context.Background(), exec.Command("/bin/sh", "-c", `trap 'exit 0' TERM; : > "$1"; while :; do sleep 0.05; done`, "sh", ready))
	}()
	waitReady(t, ready)

	TerminateAll(context.Background())
	select {
	case err := <-ran:
		assert.NoError(t, err, "死于收尾发的 SIGTERM 不算失败")
	case <-time.After(5 * time.Second):
		t.Fatal("收尾后命令仍在跑")
	}

	marker := filepath.Join(dir, "late")
	err := Run(context.Background(), exec.Command("/bin/sh", "-c", `: > "$1"`, "sh", marker)) //nolint:gosec // G204: 固定的 /bin/sh 脚本,参数是本测试的临时路径。
	require.ErrorIs(t, err, ErrShuttingDown)
	assert.NoFileExists(t, marker)
}

// Run 与 exec.CommandContext 一样:调用方 ctx 取消时强杀整棵进程树并返回。
func TestRun_GivenCallerContextCancelled_ThenCommandIsKilled(t *testing.T) {
	resetShutdown(t)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := Run(ctx, exec.Command("/bin/sh", "-c", `trap '' TERM; while :; do sleep 0.05; done`))
	require.Error(t, err)
	assert.Less(t, time.Since(start), 3*time.Second)
}
