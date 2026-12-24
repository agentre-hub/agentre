//go:build !windows

package claudecode

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
)

func resetAgentShutdown(t *testing.T) {
	t.Helper()
	cliprocess.ResetShutdownForTest()
	t.Cleanup(cliprocess.ResetShutdownForTest)
}

// Given 一个 Claude 进程(不在池里也一样:一次性调用、查模型、取消的启动都走 startProcess),
// When agent 收尾, Then 不经「关 stdin、等 3 秒」直接收到 SIGTERM,退出后收尾立刻结束,
// 死于这次 SIGTERM 不算失败。
func TestStartProcess_GivenRunningClaude_WhenAgentShutdown_ThenTermSentDirectlyAndCountsAsCleanExit(t *testing.T) {
	resetAgentShutdown(t)
	setCloseWaitsForTest(t, neverElapses, neverElapses)
	p, events := startFakeCLI(t, cliExitsOnTerm)

	ctx, cancel := context.WithTimeout(context.Background(), processBackstop)
	defer cancel()
	cliprocess.TerminateAll(ctx)

	require.NoError(t, ctx.Err(), "收尾不该先等 stdin 那一段")
	waitExited(t, p)
	assert.Equal(t, []string{"term"}, readEvents(t, events), "直接 SIGTERM,不先关 stdin")
	assert.NoError(t, p.exitErr)
}

// Given 收尾已经开始, When 再起 Claude 进程, Then 拒绝,进程不会被起来。
func TestStartProcess_GivenAgentShutdownBegun_ThenRefusesToStartClaude(t *testing.T) {
	resetAgentShutdown(t)
	cliprocess.BeginShutdown()
	marker := filepath.Join(t.TempDir(), "started")

	_, err := startProcess(context.Background(), processSpec{binary: "/bin/sh", args: []string{"-c", `: > "$1"`, "sh", marker}})

	require.ErrorIs(t, err, cliprocess.ErrShuttingDown)
	time.Sleep(50 * time.Millisecond)
	assert.NoFileExists(t, marker)
}
