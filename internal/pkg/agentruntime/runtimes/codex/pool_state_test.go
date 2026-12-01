package codex

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_backend_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	pkgcodex "github.com/agentre-hub/agentre/pkg/codex"
)

// trackedSession 记下自己关没关,并可以让回退(RewindTo)失败。
type trackedSession struct {
	*cliModelRuntimeSession
	closed    atomic.Bool
	rewindErr error
}

func newTrackedSession() *trackedSession {
	return &trackedSession{cliModelRuntimeSession: newCLIModelRuntimeSession("thread", "gpt")}
}

func (s *trackedSession) Close(context.Context) error { s.closed.Store(true); return nil }
func (s *trackedSession) RewindTo(context.Context, string) (string, error) {
	return s.sid, s.rewindErr
}

func newCodexPoolFixture(t *testing.T, sess *trackedSession) (*Runtime, *agentruntime.CLISessionPool, agentruntime.RunRequest) {
	t.Helper()
	t.Cleanup(SetSessionFactoryForTest(func(agentruntime.RunRequest, map[string]string, string) (cxSessionHandle, error) {
		return sess, nil
	}))
	pool := agentruntime.NewCLISessionPool(8)
	return NewWithPool(pool), pool, agentruntime.RunRequest{
		Backend: &agent_backend_entity.AgentBackend{
			EngineProfile: agent_backend_entity.EngineProfile{
				Type:    string(agent_backend_entity.TypeCodex),
				EnvJSON: "{}",
			},
		},
		SessionID: 72, Cwd: t.TempDir(), UserText: "hi",
	}
}

// Given 取出会话后这一轮没能开始, When Run 返回错误, Then 会话要么还给池、要么收掉,不能一直
// 算在用 —— 那样它的进程再也不会被回收。
func TestRun_WhenTheTurnDoesNotStart_ThenThePooledSessionIsNotLeftInUse(t *testing.T) {
	t.Run("input cannot be prepared: the untouched session is returned", func(t *testing.T) {
		sess := newTrackedSession()
		r, pool, req := newCodexPoolFixture(t, sess)
		req.UserBlocks = []cagoblocks.ContentBlock{cagoblocks.ImageBlock{}}

		_, _, err := r.Run(context.Background(), req)

		require.ErrorContains(t, err, "empty image block")
		assert.Equal(t, 1, pool.IdleLen())
	})
	t.Run("rewind fails: the thread state is unknown, so the session is closed", func(t *testing.T) {
		sess := newTrackedSession()
		sess.rewindErr = errors.New("rollback failed")
		r, pool, req := newCodexPoolFixture(t, sess)
		req.ForkAnchor = "1"

		_, _, err := r.Run(context.Background(), req)

		require.ErrorContains(t, err, "rollback failed")
		assert.Zero(t, pool.Len())
		assert.Eventually(t, sess.closed.Load, 2*time.Second, 5*time.Millisecond)
	})
}

// Given 没有会话 id、不进池的一轮, When 它没能开始, Then 会话当场收掉:池里没有它,没有别人会收。
func TestRun_GivenNoSessionID_WhenTheTurnDoesNotStart_ThenTheSessionIsClosed(t *testing.T) {
	sess := newTrackedSession()
	r, pool, req := newCodexPoolFixture(t, sess)
	req.SessionID = 0
	req.UserBlocks = []cagoblocks.ContentBlock{cagoblocks.ImageBlock{}}

	_, _, err := r.Run(context.Background(), req)

	require.ErrorContains(t, err, "empty image block")
	assert.True(t, sess.closed.Load())
	assert.Zero(t, pool.Len())
}

// Given 一次性会话(带 MCP server), When 解析 CLI 默认模型失败、这一轮没开始, Then 一次性
// 会话当场收掉,同一条会话留在池里的常驻进程不受影响。
func TestRun_GivenEphemeralSession_WhenTheModelCannotBeResolved_ThenOnlyTheEphemeralOneIsClosed(t *testing.T) {
	resident := newTrackedSession()
	r, pool, req := newCodexPoolFixture(t, resident)
	pool.Put(sessionKey(req.SessionID), resident)
	pool.MarkIdle(sessionKey(req.SessionID))
	ephemeral := newTrackedSession()
	defer SetSessionFactoryForTest(func(agentruntime.RunRequest, map[string]string, string) (cxSessionHandle, error) {
		return ephemeral, nil
	})()
	r.queryModels = func(context.Context, *pkgcodex.Client) (pkgcodex.ModelCatalog, error) {
		return pkgcodex.ModelCatalog{}, errors.New("config/read failed")
	}
	req.MCPServers = []agentruntime.MCPServerSpec{{Name: "org", URL: "http://127.0.0.1:1/"}}
	req.CLIModelMode = agentruntime.CLIModelModeCLIDefault

	_, _, err := r.Run(context.Background(), req)

	require.ErrorContains(t, err, "config/read failed")
	assert.True(t, ephemeral.closed.Load(), "一次性会话没有别人会收")
	assert.Equal(t, 1, pool.IdleLen(), "不该动池里的常驻会话")
}

// Given 一轮已经收尾、会话回到闲置, When 迟到的回答才清掉等待项, Then 会话仍是闲置。
func TestActive_GivenIdleSession_WhenAWaiterIsRemovedLate_ThenTheSessionStaysIdle(t *testing.T) {
	for name, lateAnswer := range map[string]func(*codexActive){
		"permission": func(a *codexActive) { a.registerPermWaiter("id", "shell", json.RawMessage(`{}`)) },
		"question":   func(a *codexActive) { a.registerAskWaiter("id", nil) },
	} {
		t.Run(name, func(t *testing.T) {
			_, pool, req := newCodexPoolFixture(t, newTrackedSession())
			key := sessionKey(req.SessionID)
			pool.Put(key, newTrackedSession())
			a := &codexActive{pool: pool, poolKey: key}
			lateAnswer(a)
			pool.MarkIdle(key)

			a.removePermWaiter("id")
			a.removeAskWaiter("id")

			assert.Equal(t, 1, pool.IdleLen())
		})
	}
}

// poolProbe 是池里的另一条闲置会话:池在 MarkIdle 里按上限挑淘汰对象时会问它忙不忙。
type poolProbe struct{ onBusy func() }

func (*poolProbe) Close(context.Context) error { return nil }
func (p *poolProbe) Busy() bool {
	p.onBusy()
	return true
}

// Given 一次目标(goal)操作做完, When 它把会话还给池, Then 「没有在飞的轮」与「标回闲置」是
// 一步:中间放开锁的话,新一轮能在这一格里登记并取走会话,随后被标成闲置,跑久了就被清扫。
func TestGoal_WhenReturningTheSession_ThenNoTurnCanStartInBetween(t *testing.T) {
	_, _, req := newCodexPoolFixture(t, newTrackedSession())
	pool := agentruntime.NewCLISessionPool(1)
	r := NewWithPool(pool)
	var probed, unlocked atomic.Bool
	pool.Put("probe", &poolProbe{onBusy: func() {
		probed.Store(true)
		if r.mu.TryLock() {
			unlocked.Store(true)
			r.mu.Unlock()
		}
	}})
	pool.MarkIdle("probe")

	_, err := r.GetGoal(context.Background(), agentruntime.GoalRequest{
		Backend: req.Backend, SessionID: req.SessionID, Cwd: req.Cwd, ProviderSessionID: "thread",
	})

	require.NoError(t, err)
	require.True(t, probed.Load())
	assert.False(t, unlocked.Load(), "会话还没标回闲置,新一轮就已经能登记了")
}
