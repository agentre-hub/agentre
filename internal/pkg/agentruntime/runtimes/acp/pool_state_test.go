package acp

import (
	"context"
	"testing"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

func newIdleACPSession(t *testing.T) (*fakeAgent, *Runtime, *agentruntime.CLISessionPool, agentruntime.RunRequest) {
	t.Helper()
	fa := installFakeAgent(t, fakeAgentOptions{loadSession: true, loadFails: true})
	pool := agentruntime.NewCLISessionPool(8)
	r := NewWithPool(pool)
	req := agentruntime.RunRequest{Backend: acpTestBackend(), SessionID: 73, UserText: "hi", Cwd: t.TempDir()}
	events, _, err := r.Run(context.Background(), req)
	require.NoError(t, err)
	fa.waitPrompt(2 * time.Second)
	fa.respondPrompt(acpsdk.StopReasonEndTurn, nil)
	drainEvents(t, events)
	require.Equal(t, 1, pool.IdleLen())
	return fa, r, pool, req
}

// Given 取出常驻进程后恢复不了原来的会话, When 这一轮没能开始, Then 进程还给池:一直算在用
// 的话没有人会再标回闲置,它再也不会被回收。
func TestRun_WhenAReusedProcessCannotResume_ThenItIsReturned(t *testing.T) {
	_, r, pool, req := newIdleACPSession(t)
	req.ProviderSessionID = "gone-session"

	_, _, err := r.Run(context.Background(), req)

	require.ErrorIs(t, err, agentruntime.ErrSessionNotFound)
	assert.Equal(t, 1, pool.Len())
	assert.Equal(t, 1, pool.IdleLen())
}

// Given 一轮已经收尾、会话回到闲置, When 审批请求的收尾才迟到, Then 会话仍是闲置。审批在
// 它自己的 goroutine 里收尾,轮末并不等它。
func TestPermission_GivenIdleSession_WhenItsWaiterIsDroppedLate_ThenTheSessionStaysIdle(t *testing.T) {
	_, r, pool, req := newIdleACPSession(t)
	v, ok := pool.Get(r.sessionKey(req.SessionID))
	require.True(t, ok)
	s := v.(*agentSession)

	s.dropPermWaiter("gone")
	assert.Equal(t, 1, pool.IdleLen())

	s.registerPermWaiter("late", &permWaiter{reply: make(chan permDecision, 1)})
	pool.MarkIdle(r.sessionKey(req.SessionID))
	s.cancelPendingPermissions()
	assert.Equal(t, 1, pool.IdleLen())
}
