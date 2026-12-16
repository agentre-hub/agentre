//go:build !windows

package supervise

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Given 一个自己又派生了孙进程的子进程, When 停止, Then 两个进程都不在了。
//
// 这是「不留孤儿」的那条底线:孙进程握着 stdout 的写端,只杀父进程的话读端永远等不到
// EOF,而它会一直活到机器重启 —— 每跑一次测试就多一个。
func TestProcess_GivenAChildThatSpawnsAGrandchild_WhenStopping_ThenBothAreGone(t *testing.T) {
	dir := t.TempDir()
	states := &stateLog{}
	spec := helperSpec("spawn")
	spec.Env = append(spec.Env, helperPIDEnv+"="+dir)
	spec.OnState = states.on
	p := New(spec)

	require.NoError(t, p.Start(context.Background()))
	childPID := readHelperPID(t, filepath.Join(dir, "child.pid"))
	grandchildPID := readHelperPID(t, filepath.Join(dir, "grandchild.pid"))
	require.True(t, processAlive(childPID), "子进程应当活着")
	require.True(t, processAlive(grandchildPID), "孙进程应当活着")

	require.NoError(t, p.Stop(context.Background()))

	assert.Equal(t, StateStopped, p.State().Kind)
	assertProcessGone(t, childPID)
	assertProcessGone(t, grandchildPID)
}

// Given 子进程派生出孙进程(且孙进程握着日志管道)后自己意外退出, When 不启用 Restart,
// Then cmd.Wait 不会永久挂死,且孙进程在退出后被整组清掉。
func TestProcess_GivenAChildThatSpawnsAGrandchildAndExits_WhenWithoutRestart_ThenGrandchildIsGone(t *testing.T) {
	dir := t.TempDir()
	states := &stateLog{}
	spec := helperSpec(roleSpawnExit)
	spec.Env = append(spec.Env, helperPIDEnv+"="+dir)
	spec.OnState = states.on
	p := New(spec)
	t.Cleanup(func() { _ = p.Stop(context.Background()) })

	require.NoError(t, p.Start(context.Background()))
	failed := states.waitFor(t, StateFailed)
	assert.Equal(t, CauseExited, failed.Cause)

	pids := readHelperPIDs(t, filepath.Join(dir, "grandchild.pids"))
	require.NotEmpty(t, pids)
	for _, pid := range pids {
		assertProcessGone(t, pid)
	}
}

// Given 子进程派生出孙进程后自己意外退出, When 启用 Restart, Then 每次重启前上一代的孙进程
// 都被清掉,不会累积孤儿。
func TestProcess_GivenAChildThatSpawnsAGrandchildAndExits_WhenWithRestart_ThenGrandchildIsGone(t *testing.T) {
	dir := t.TempDir()
	clock := newFakeClock(t)
	states := &stateLog{}
	spec := helperSpec(roleSpawnExit)
	spec.Env = append(spec.Env, helperPIDEnv+"="+dir)
	spec.Restart = true
	spec.Clock = clock
	spec.Backoff = func(int) time.Duration { return time.Minute }
	spec.OnState = states.on
	p := New(spec)
	t.Cleanup(func() { _ = p.Stop(context.Background()) })

	require.NoError(t, p.Start(context.Background()))
	states.waitRunning(t, 1)
	// 等到第一代退出并进入退避:此时第一代的孙进程必须已经被清掉。
	clock.waitTimer(t)

	pids := readHelperPIDs(t, filepath.Join(dir, "grandchild.pids"))
	require.Len(t, pids, 1)
	assertProcessGone(t, pids[0])

	// 放行一次重启,再停掉整个守护进程,确认第二代孙进程也被清掉。
	clock.release(t)
	states.waitRunning(t, 2)
	clock.waitTimer(t)
	require.NoError(t, p.Stop(context.Background()))

	pids = readHelperPIDs(t, filepath.Join(dir, "grandchild.pids"))
	require.Len(t, pids, 2)
	for _, pid := range pids {
		assertProcessGone(t, pid)
	}
}

func readHelperPIDs(t *testing.T, path string) []int {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // G304: 路径是测试自有的临时目录。
	require.NoError(t, err)
	var pids []int
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		pid, convErr := strconv.Atoi(strings.TrimSpace(line))
		require.NoError(t, convErr)
		pids = append(pids, pid)
	}
	return pids
}

func readHelperPID(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path) //nolint:gosec // G304: 路径是测试自有的临时目录。
		if err == nil {
			pid, convErr := strconv.Atoi(strings.TrimSpace(string(data)))
			if convErr == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("pid 文件 %s 一直没写出来", path)
	return 0
}

func assertProcessGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("进程 %d 在停止之后仍然活着", pid)
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	// kill -0 对「已经死了但还没被回收」的僵尸同样成功;用 ps 才能把还在跑的活儿和一条
	// 已终止的进程表条目区分开。
	output, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output() //nolint:gosec // G204: 固定可执行文件 + 测试自有的 PID。
	if err != nil {
		return false
	}
	state := strings.TrimSpace(string(output))
	return state != "" && !strings.HasPrefix(state, "Z")
}
