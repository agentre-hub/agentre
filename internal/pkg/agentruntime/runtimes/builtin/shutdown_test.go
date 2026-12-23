package builtin

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cago-frame/agents/provider"
	"github.com/cago-frame/agents/provider/providertest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
)

// blockingTurn 起一轮一直等取消的 Run,返回「事件通道已关(轮次已结束)」的信号。
func blockingTurn(t *testing.T, r *Runtime, sessionID int64, started *atomic.Int32) <-chan struct{} {
	t.Helper()
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	fp := providertest.New().QueueStreamFunc(func(ctx context.Context) <-chan provider.StreamChunk {
		ch := make(chan provider.StreamChunk)
		started.Add(1)
		go func() {
			defer close(ch)
			<-ctx.Done()
		}()
		return ch
	})
	SetBuiltinProviderBuilderForTest(func(_ *llm_provider_entity.LLMProvider) (provider.Provider, error) { return fp, nil })
	t.Cleanup(ResetBuiltinProviderBuilderForTest)

	events, _, err := r.Run(context.Background(), agentruntime.RunRequest{
		Backend:   &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 7, Type: "builtin", LLMProviderKey: "key-11"}},
		Provider:  &llm_provider_entity.LLMProvider{ID: 11, Type: string(llm_provider_entity.TypeAnthropic)},
		Effective: &agentruntime.EffectiveLLMConfig{ProviderKey: "key-11", ProviderType: string(llm_provider_entity.TypeAnthropic), ModelID: "claude-test"},
		AgentID:   99,
		SessionID: sessionID,
		UserText:  "ping",
	})
	require.NoError(t, err)
	closed := make(chan struct{})
	go func() {
		for range events {
		}
		close(closed)
	}()
	return closed
}

func waitStarted(t *testing.T, started *atomic.Int32, n int32) {
	t.Helper()
	require.Eventually(t, func() bool { return started.Load() >= n }, 3*time.Second, 5*time.Millisecond)
}

func TestShutdown_GivenShuttingDown_WhenRun_ThenRefusedWithoutStartingTurn(t *testing.T) {
	t.Cleanup(cliprocess.ResetShutdownForTest)
	var builderCalled atomic.Bool
	SetBuiltinProviderBuilderForTest(func(_ *llm_provider_entity.LLMProvider) (provider.Provider, error) {
		builderCalled.Store(true)
		return providertest.New(), nil
	})
	t.Cleanup(ResetBuiltinProviderBuilderForTest)
	agentruntime.BeginShutdown()

	r := New()
	events, result, err := r.Run(context.Background(), agentruntime.RunRequest{
		Backend:   &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 7, Type: "builtin"}},
		Provider:  &llm_provider_entity.LLMProvider{ID: 11},
		SessionID: 42,
		UserText:  "ping",
	})

	assert.ErrorIs(t, err, agentruntime.ErrShuttingDown)
	assert.Nil(t, events)
	assert.Nil(t, result)
	assert.False(t, builderCalled.Load())
}

func TestShutdown_GivenRunningTurns_WhenCloseAllSessions_ThenCancelsAllIncludingSessionZero(t *testing.T) {
	t.Cleanup(cliprocess.ResetShutdownForTest)
	r := New()
	var started atomic.Int32
	// 会话 42 与 SessionID<=0 的轮次(不进 active 表,Abort 够不着)都要被取消并等到结束。
	closedA := blockingTurn(t, r, 42, &started)
	closedB := blockingTurn(t, r, 0, &started)
	waitStarted(t, &started, 2)

	r.CloseAllSessions(context.Background())

	// 返回时两轮都已收尾(unregister 在 done 关闭之前)。
	r.mu.Lock()
	remaining := len(r.turns)
	r.mu.Unlock()
	assert.Zero(t, remaining, "CloseAllSessions returned before the turns ended")
	for name, c := range map[string]<-chan struct{}{"session42": closedA, "session0": closedB} {
		select {
		case <-c:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: turn was not canceled", name)
		}
	}
}

func TestShutdown_GivenTurnStillEnding_WhenCloseAllSessions_ThenWaitsUntilItEnds(t *testing.T) {
	r := New()
	var canceled atomic.Bool
	a := &builtinActive{cancel: func() { canceled.Store(true) }, done: make(chan struct{})}
	r.register(0, a)
	go func() {
		time.Sleep(150 * time.Millisecond)
		r.closeTurn(0, a, true)
		close(a.done)
	}()

	begin := time.Now()
	r.CloseAllSessions(context.Background())

	assert.True(t, canceled.Load())
	assert.GreaterOrEqual(t, time.Since(begin), 100*time.Millisecond)
}

func TestShutdown_GivenTurnThatNeverEnds_WhenCloseAllSessions_ThenReturnsAtDeadline(t *testing.T) {
	r := New()
	a := &builtinActive{cancel: func() {}, done: make(chan struct{})}
	r.register(42, a)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	begin := time.Now()
	r.CloseAllSessions(ctx)
	elapsed := time.Since(begin)

	assert.GreaterOrEqual(t, elapsed, 150*time.Millisecond)
	assert.Less(t, elapsed, time.Second)
}

func TestShutdown_GivenNoTurns_WhenCloseAllSessions_ThenReturnsImmediately(t *testing.T) {
	r := New()
	begin := time.Now()
	r.CloseAllSessions(context.Background())
	assert.Less(t, time.Since(begin), 100*time.Millisecond)
}

func TestShutdown_GivenFinishedTurn_WhenCloseAllSessions_ThenNothingToWaitFor(t *testing.T) {
	r := New()
	var started atomic.Int32
	closed := blockingTurn(t, r, 42, &started)
	waitStarted(t, &started, 1)
	_, err := r.Abort(context.Background(), 42, 0)
	require.NoError(t, err)
	<-closed

	begin := time.Now()
	r.CloseAllSessions(context.Background())
	assert.Less(t, time.Since(begin), 100*time.Millisecond)
}

func TestBuiltinRuntime_ImplementsAllSessionsCloser(t *testing.T) {
	var _ agentruntime.AllSessionsCloser = New()
}
