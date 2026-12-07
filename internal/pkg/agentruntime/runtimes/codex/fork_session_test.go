package codex

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	pkgcodex "github.com/agentre-hub/agentre/pkg/codex"
)

// forkSession 记录 runtime 走的是派生(thread/fork)还是原地回退(thread/revert),并让
// 「这一轮开在哪个线程上」可观测。
type forkSession struct {
	*cliModelRuntimeSession

	mu    sync.Mutex
	forks []string
	// forkSources 是每次派生时「从哪条线程派生」(派生前的当前线程)。
	forkSources []string
	rewinds     []string
	turnSids    []string
	forkErr     error
	forkedSid   string
}

func newForkSession(sid string) *forkSession {
	return &forkSession{cliModelRuntimeSession: newCLIModelRuntimeSession(sid, "gpt")}
}

func (s *forkSession) ForkThread(_ context.Context, turnsAfter string) (string, error) {
	s.mu.Lock()
	s.forks = append(s.forks, turnsAfter)
	s.forkSources = append(s.forkSources, s.sid)
	err, next := s.forkErr, s.forkedSid
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	if next == "" {
		next = s.sid
	}
	s.sid = next
	return next, nil
}

func (s *forkSession) RewindTo(_ context.Context, anchor string) (string, error) {
	s.mu.Lock()
	s.rewinds = append(s.rewinds, anchor)
	s.mu.Unlock()
	return s.sid, nil
}

func (s *forkSession) Stream(_ context.Context, _ string, _ string, model string) (cxStream, error) {
	s.mu.Lock()
	s.turnSids = append(s.turnSids, s.sid)
	s.mu.Unlock()
	return s.startTurn(model)
}

func (s *forkSession) forkCalls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.forks...)
}

func (s *forkSession) rewindCalls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.rewinds...)
}

func (s *forkSession) startedThreads() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.turnSids...)
}

func newForkFixture(t *testing.T, sess *forkSession) (*Runtime, agentruntime.RunRequest) {
	t.Helper()
	t.Cleanup(SetSessionFactoryForTest(func(agentruntime.RunRequest, map[string]string, string) (cxSessionHandle, error) {
		return sess, nil
	}))
	return NewWithPool(nil), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type:    string(engine_profile_entity.TypeCodex),
				EnvJSON: "{}",
			},
		},
		SessionID: 73, Cwd: t.TempDir(), UserText: "hi",
	}
}

func drainRun(t *testing.T, out <-chan agentruntime.Event) {
	t.Helper()
	for range out {
	}
}

// Given 一条带锚点的分支首轮, When ForkSession=true, Then 走 thread/fork 派生新线程、
// 这一轮开在新线程上,绝不走原地回退。
func TestRun_GivenForkSessionWithAnchor_WhenTheTurnStarts_ThenItForksInsteadOfRewinding(t *testing.T) {
	sess := newForkSession("thread-source")
	sess.forkedSid = "thread-forked"
	r, req := newForkFixture(t, sess)
	req.ProviderSessionID = "thread-source"
	req.ForkSession = true
	req.ForkAnchor = "2"

	out, result, err := r.Run(context.Background(), req)

	require.NoError(t, err)
	drainRun(t, out)
	assert.Equal(t, []string{"2"}, sess.forkCalls())
	assert.Empty(t, sess.rewindCalls(), "分叉绝不能原地回退原线程")
	assert.Equal(t, []string{"thread-forked"}, sess.startedThreads())
	assert.Equal(t, "thread-forked", result.ProviderSessionID)
}

// Given 整段分叉(没有锚点), When ForkSession=true, Then 仍然派生,锚点按空串交下去。
func TestRun_GivenForkSessionWithoutAnchor_WhenTheTurnStarts_ThenItStillForksTheWholeThread(t *testing.T) {
	sess := newForkSession("thread-source")
	r, req := newForkFixture(t, sess)
	req.ProviderSessionID = "thread-source"
	req.ForkSession = true

	out, _, err := r.Run(context.Background(), req)

	require.NoError(t, err)
	drainRun(t, out)
	assert.Equal(t, []string{""}, sess.forkCalls())
	assert.Empty(t, sess.rewindCalls())
}

// Given 只有锚点(「重新生成 / 编辑」), When ForkSession=false, Then 行为不变,仍走 RewindTo。
func TestRun_GivenAnchorWithoutForkSession_WhenTheTurnStarts_ThenItStillRewinds(t *testing.T) {
	sess := newForkSession("thread-source")
	r, req := newForkFixture(t, sess)
	req.ProviderSessionID = "thread-source"
	req.ForkAnchor = "1"

	out, _, err := r.Run(context.Background(), req)

	require.NoError(t, err)
	drainRun(t, out)
	assert.Equal(t, []string{"1"}, sess.rewindCalls())
	assert.Empty(t, sess.forkCalls())
	assert.Equal(t, []string{"thread-source"}, sess.startedThreads())
}

// Given 派生失败, When 这一轮没能开始, Then 与回退失败同样处置:会话摘掉重开,错误原样交出。
func TestRun_GivenForkFails_WhenTheTurnCannotStart_ThenTheSessionIsAbandoned(t *testing.T) {
	sess := newForkSession("thread-source")
	sess.forkErr = errors.New("thread/fork failed")
	r, req := newForkFixture(t, sess)
	req.ProviderSessionID = "thread-source"
	req.ForkSession = true

	_, _, err := r.Run(context.Background(), req)

	require.ErrorContains(t, err, "thread/fork failed")
	assert.Empty(t, sess.startedThreads(), "派生失败时不能开轮")
	assert.Zero(t, r.pool.Len())
}

// Given 分支首轮派生成功、开轮之后失败(chat_svc 不认领新线程,待派生留着), When 下一次
// 发送再带 ForkSession 从源线程派生, Then 必须从请求里的源线程派生 —— 池里那条会话此刻
// 指着上一次派生出来的线程,从它派生会把失败那一轮(以及按它数的分叉位置)带进分支。
func TestRun_GivenPooledSessionFromAnEarlierFork_WhenForkSessionRetries_ThenItForksFromTheRequestedSource(t *testing.T) {
	var (
		mu       sync.Mutex
		sessions []*forkSession
	)
	t.Cleanup(SetSessionFactoryForTest(func(req agentruntime.RunRequest, _ map[string]string, _ string) (cxSessionHandle, error) {
		mu.Lock()
		defer mu.Unlock()
		sess := newForkSession(req.ProviderSessionID)
		sess.forkedSid = "thread-forked-" + string(rune('1'+len(sessions)))
		sessions = append(sessions, sess)
		return sess, nil
	}))
	r := NewWithPool(nil)
	req := agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type:    string(engine_profile_entity.TypeCodex),
				EnvJSON: "{}",
			},
		},
		SessionID: 74, Cwd: t.TempDir(), UserText: "hi",
		ProviderSessionID: "thread-source", ForkSession: true, ForkAnchor: "1",
	}

	out, _, err := r.Run(context.Background(), req)
	require.NoError(t, err)
	drainRun(t, out)
	out, _, err = r.Run(context.Background(), req)
	require.NoError(t, err)
	drainRun(t, out)

	mu.Lock()
	defer mu.Unlock()
	var sources []string
	for _, sess := range sessions {
		sess.mu.Lock()
		sources = append(sources, sess.forkSources...)
		sess.mu.Unlock()
	}
	assert.Equal(t, []string{"thread-source", "thread-source"}, sources,
		"每次派生都从请求里的源线程开始")
}

// 编译期确认测试替身满足 runtime 依赖的会话接口。
var _ cxSessionHandle = (*forkSession)(nil)

// Given 派生源线程在 CLI 侧已经不在了(ForkThread 把它包成 codex.ErrThreadNotFound),
// When 分支首轮派生失败, Then 交出的错误带 agentruntime.ErrSessionNotFound —— chat_svc
// 据此写「原对话的 CLI 会话已不存在,无法分叉」,而不是把英文 rpc 报文原样给用户。
func TestRun_GivenForkSourceThreadIsGone_WhenTheForkFails_ThenTheErrorIsSessionNotFound(t *testing.T) {
	sess := newForkSession("thread-source")
	sess.forkErr = fmt.Errorf("%w: %w",
		pkgcodex.ErrThreadNotFound,
		errors.New("codex app-server: rpc error -32600: no rollout found for thread id thread-source"))
	r, req := newForkFixture(t, sess)
	req.ProviderSessionID = "thread-source"
	req.ForkSession = true

	_, _, err := r.Run(context.Background(), req)

	require.Error(t, err)
	assert.ErrorIs(t, err, agentruntime.ErrSessionNotFound)
	assert.ErrorIs(t, err, pkgcodex.ErrThreadNotFound, "原错误留在链上")
	assert.ErrorContains(t, err, "no rollout found for thread id thread-source")
	assert.Zero(t, r.pool.Len())
}

// Given 派生失败但不是源线程不在(如线程忙), When 分支首轮失败, Then 不能冒充
// ErrSessionNotFound —— 否则用户会被告知原对话的 CLI 会话被删了。
func TestRun_GivenAnUnrelatedForkFailure_WhenTheForkFails_ThenItIsNotSessionNotFound(t *testing.T) {
	sess := newForkSession("thread-source")
	sess.forkErr = errors.New("codex app-server: rpc error -32603: thread is busy with an active writer")
	r, req := newForkFixture(t, sess)
	req.ProviderSessionID = "thread-source"
	req.ForkSession = true

	_, _, err := r.Run(context.Background(), req)

	require.ErrorContains(t, err, "thread is busy")
	assert.NotErrorIs(t, err, agentruntime.ErrSessionNotFound)
}
