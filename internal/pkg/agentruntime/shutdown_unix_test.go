//go:build !windows

package agentruntime_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
)

// startAgentProcess 用 cliprocess.Start 起一个假 agent(不进池:按需启动的 Codex / Pi、
// 一次性轮次、查模型都是这样),后台 Wait,交回 Wait 的结果。
func startAgentProcess(t *testing.T, script string) <-chan error {
	t.Helper()
	ready := filepath.Join(t.TempDir(), "ready")
	h, err := cliprocess.Start(context.Background(), cliprocess.Options{Binary: "/bin/sh", Args: []string{"-c", script, "sh", ready}}, nil)
	require.NoError(t, err)
	waited := make(chan error, 1)
	go func() { waited <- h.Wait() }()
	t.Cleanup(func() { _ = h.Kill() })
	require.Eventually(t, func() bool {
		_, statErr := os.Stat(ready)
		return statErr == nil
	}, 5*time.Second, 5*time.Millisecond)
	return waited
}

func requireExited(t *testing.T, waited <-chan error) error {
	t.Helper()
	select {
	case err := <-waited:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("agent 进程没有退出")
		return nil
	}
}

// Given 两个不在池里的 agent 进程,收到 SIGTERM 后各要 300ms 收拾, When 收尾, Then 同时
// 收到 SIGTERM:约 300ms 就返回,不被强杀。
func TestShutdownAll_GivenUnpooledAgentsHandlingTerm_ThenTermSentAtOnceAndReturnsWhenAllExit(t *testing.T) {
	resetAgentShutdown(t)
	script := `trap 'sleep 0.3; exit 0' TERM; : > "$1"; while :; do sleep 0.05; done`
	a, b := startAgentProcess(t, script), startAgentProcess(t, script)

	start := time.Now()
	agentruntime.ShutdownAll(context.Background())

	assert.Less(t, time.Since(start), 600*time.Millisecond, "SIGTERM 同时发出,不逐个等")
	assert.NoError(t, requireExited(t, a))
	assert.NoError(t, requireExited(t, b))
}

// Given 两个忽略 SIGTERM 的 agent 进程, When 共用的时限到, Then 都被强杀,总共只等一个时限。
func TestShutdownAll_GivenAgentsIgnoringTerm_WhenSharedDeadlinePasses_ThenAllForceKilled(t *testing.T) {
	resetAgentShutdown(t)
	script := `trap '' TERM; : > "$1"; while :; do sleep 0.05; done`
	a, b := startAgentProcess(t, script), startAgentProcess(t, script)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	start := time.Now()
	agentruntime.ShutdownAll(ctx)
	elapsed := time.Since(start)

	assert.GreaterOrEqual(t, elapsed, 300*time.Millisecond)
	assert.Less(t, elapsed, 600*time.Millisecond, "5 秒由所有 agent 共用,不逐个累加")
	for _, waited := range []<-chan error{a, b} {
		err := requireExited(t, waited)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "killed")
	}
}
