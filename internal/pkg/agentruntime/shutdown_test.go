package agentruntime_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
)

// resetAgentShutdown 让本用例从「没有在收尾」开始,结束后复位:收尾状态是进程级的。
func resetAgentShutdown(t *testing.T) {
	t.Helper()
	cliprocess.ResetShutdownForTest()
	t.Cleanup(cliprocess.ResetShutdownForTest)
}

// gatewayRuntime 只有网关连接(Hermes 这类):收尾时只断开,记下拿到的 ctx。
// entered 在 CloseAllSessions 开始时收到一次;release 关闭前它不返回(模拟断开需要时间)。
type gatewayRuntime struct {
	agentruntime.Runtime
	entered chan context.Context
	release chan struct{}
}

func (r *gatewayRuntime) CloseAllSessions(ctx context.Context) {
	r.entered <- ctx
	select {
	case <-r.release:
	case <-ctx.Done():
	}
}

// Given 没有任何 agent, When 收尾, Then 立刻返回。
func TestShutdownAll_GivenNoAgents_ThenReturnsImmediately(t *testing.T) {
	resetAgentShutdown(t)
	start := time.Now()
	agentruntime.ShutdownAll(context.Background())
	assert.Less(t, time.Since(start), 100*time.Millisecond)
}

// Given 收尾已经开始, Then 新的轮次和新的 agent 进程都被拒绝。
func TestBeginShutdown_GivenShutdownBegun_ThenNewTurnsAndProcessesAreRefused(t *testing.T) {
	resetAgentShutdown(t)
	require.NoError(t, agentruntime.AdmitTurn(), "收尾前照常放行")

	agentruntime.BeginShutdown()

	require.ErrorIs(t, agentruntime.AdmitTurn(), agentruntime.ErrShuttingDown)
	_, err := cliprocess.Start(context.Background(), cliprocess.Options{Binary: "/bin/sh", Args: []string{"-c", "exit 0"}}, nil)
	require.ErrorIs(t, err, agentruntime.ErrShuttingDown, "进程层的拒绝与轮次层是同一个错误")
}

// Given 两个后端都要断开一会儿, When 收尾, Then 两个同时开始、拿到同一个截止时间,
// 都断开后返回。
func TestShutdownAll_GivenSeveralRuntimes_ThenAllCloseConcurrentlyWithOneDeadline(t *testing.T) {
	resetAgentShutdown(t)
	release := make(chan struct{})
	hermes := &gatewayRuntime{entered: make(chan context.Context, 1), release: release}
	openclaw := &gatewayRuntime{entered: make(chan context.Context, 1), release: release}
	defer agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeHermes, hermes)()
	defer agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeOpenClaw, openclaw)()

	done := make(chan struct{})
	go func() {
		agentruntime.ShutdownAll(context.Background())
		close(done)
	}()
	var deadlines []time.Time
	for _, rt := range []*gatewayRuntime{hermes, openclaw} {
		select {
		case ctx := <-rt.entered:
			d, ok := ctx.Deadline()
			require.True(t, ok, "收尾要带时限")
			deadlines = append(deadlines, d)
		case <-time.After(2 * time.Second):
			t.Fatal("后端要等前一个断开完才开始:收尾必须并发")
		}
	}
	assert.Equal(t, deadlines[0], deadlines[1], "所有后端共用同一个截止时间")
	assert.WithinDuration(t, time.Now().Add(agentruntime.ShutdownTimeout), deadlines[0], time.Second,
		"没给更早的时限时,共用的时限是 5 秒")
	select {
	case <-done:
		t.Fatal("还有后端没断开就返回了")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("全部断开后没有立刻返回")
	}
}

// Given 一个后端到时限也不返回, When 收尾, Then 到时限就不再等它。
func TestShutdownAll_GivenRuntimeIgnoringDeadline_ThenReturnsAtTheDeadline(t *testing.T) {
	resetAgentShutdown(t)
	stuck := &stuckRuntime{entered: make(chan struct{})}
	defer agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeHermes, stuck)()
	defer close(stuck.entered)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	agentruntime.ShutdownAll(ctx)

	assert.Less(t, time.Since(start), time.Second)
}

type stuckRuntime struct {
	agentruntime.Runtime
	entered chan struct{}
}

func (r *stuckRuntime) CloseAllSessions(context.Context) { <-r.entered }

// pooledEntry 是池里的常驻会话(Claude / ACP 那样认领 Terminate 的条目)。
type pooledEntry struct {
	mu         sync.Mutex
	terminated bool
	closed     bool
}

func (e *pooledEntry) Close(context.Context) error {
	e.mu.Lock()
	e.closed = true
	e.mu.Unlock()
	return nil
}

func (e *pooledEntry) Terminate(context.Context) error {
	e.mu.Lock()
	e.terminated = true
	e.mu.Unlock()
	return nil
}

// Given 池里有常驻会话, When 收尾, Then 走直接收尾(Terminate,不先关 stdin 等 3 秒),
// 池被摘空。
func TestShutdownAll_GivenPooledSession_ThenItIsTerminatedDirectly(t *testing.T) {
	resetAgentShutdown(t)
	pool := agentruntime.DefaultCLISessionPool()
	entry := &pooledEntry{}
	pool.Put("claudecode:shutdown-test", entry)
	t.Cleanup(pool.RemoveAll)

	agentruntime.ShutdownAll(context.Background())

	entry.mu.Lock()
	defer entry.mu.Unlock()
	assert.True(t, entry.terminated, "池里的会话要直接收尾")
	assert.False(t, entry.closed, "不走平时关闭(那条路先关 stdin 再等 3 秒)")
	assert.Zero(t, pool.Len())
}
