//go:build !windows

package devicefacts_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/devicefacts"
	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
)

func resetShutdown(t *testing.T) {
	t.Helper()
	cliprocess.ResetShutdownForTest()
	t.Cleanup(cliprocess.ResetShutdownForTest)
}

// fakeCLI 写一个假的 agent CLI(shell 脚本);它被执行过就会创建 marker 文件。
func fakeCLI(t *testing.T, body string) (path, marker string) {
	t.Helper()
	dir := t.TempDir()
	marker = filepath.Join(dir, "started")
	path = filepath.Join(dir, "fake-agent")
	script := "#!/bin/sh\ntouch '" + marker + "'\n" + body + "\n"
	require.NoError(t, os.WriteFile(path, []byte(script), 0o700))
	return path, marker
}

// Given 假 CLI 与未收尾的状态, When 读版本, Then 返回它的输出(门不影响平时)。
func TestReadVersion_GivenNotShuttingDown_WhenReading_ThenReturnsOutput(t *testing.T) {
	resetShutdown(t)
	path, _ := fakeCLI(t, "echo 'fake 1.2.3'")
	out, err := devicefacts.ReadVersion(context.Background(), path)
	require.NoError(t, err)
	require.Contains(t, out, "1.2.3")
}

// Given 收尾已经开始, When 读版本, Then 拒绝启动、进程根本没起来。
func TestReadVersion_GivenShutdownBegun_WhenReading_ThenRefusedWithoutStartingProcess(t *testing.T) {
	resetShutdown(t)
	path, marker := fakeCLI(t, "echo 'fake 1.2.3'")
	cliprocess.BeginShutdown()

	_, err := devicefacts.ReadVersion(context.Background(), path)
	require.ErrorIs(t, err, cliprocess.ErrShuttingDown)
	_, statErr := os.Stat(marker)
	require.True(t, os.IsNotExist(statErr), "收尾后不该再起 CLI 进程")
}

// Given 一个正在跑的版本探测, When 收尾, Then 它被纳入收尾:探测被终止,TerminateAll 在时限内返回。
func TestReadVersion_GivenProbeRunning_WhenShuttingDown_ThenProbeIsTerminated(t *testing.T) {
	resetShutdown(t)
	path, marker := fakeCLI(t, "exec sleep 30")
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = devicefacts.ReadVersion(context.Background(), path)
	}()
	require.Eventually(t, func() bool { _, err := os.Stat(marker); return err == nil },
		5*time.Second, 10*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	cliprocess.TerminateAll(ctx)

	select {
	case <-done: // 被终止的探测怎么报错由 cliprocess 决定,这里只要求它没跑满 30 秒。
	case <-time.After(5 * time.Second):
		t.Fatal("收尾没有终止正在跑的版本探测")
	}
	require.Less(t, time.Since(start), 8*time.Second)
}
