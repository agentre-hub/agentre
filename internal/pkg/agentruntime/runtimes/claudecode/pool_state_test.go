package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_backend_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// switchingHandle 在切换模型的控制请求途中插进一次动作。
type switchingHandle struct {
	modelSwitchHandle
	onSwitch func() error
}

func (h *switchingHandle) SetModel(context.Context, string) error { return h.onSwitch() }

func newIdleClaudeSession(t *testing.T, h ccSessionHandle) (*Runtime, *agentruntime.CLISessionPool, agentruntime.RunRequest) {
	t.Helper()
	t.Cleanup(SetSessionFactoryForTest(func(ccLaunchSpec) (ccSessionHandle, error) { return h, nil }))
	pool := agentruntime.NewCLISessionPool(8)
	r := NewWithPool(pool)
	req := agentruntime.RunRequest{
		Backend: &agent_backend_entity.AgentBackend{
			EngineProfile: agent_backend_entity.EngineProfile{
				Type: string(agent_backend_entity.TypeClaudeCode),
			},
		},
		SessionID: 71, Cwd: t.TempDir(), UserText: "hi",
	}
	events, _, err := r.Run(context.Background(), req)
	require.NoError(t, err)
	for range events { //nolint:revive // drain
	}
	require.Equal(t, 1, pool.IdleLen())
	return r, pool, req
}

// Given 会话闲置在池里, When 下一轮取出它、正在等 CLI 切换模型时来了一次闲置清扫, Then 清扫
// 不碰它。切换要等 CLI 应答(最长 5 秒),这期间它已经归这一轮用。
func TestRun_GivenModelSwitchInProgress_WhenIdleSweepRuns_ThenTheSessionIsKept(t *testing.T) {
	h := &switchingHandle{}
	r, pool, req := newIdleClaudeSession(t, h)
	swept := -1
	h.onSwitch = func() error { swept = pool.PruneIdleOlderThan(0); return nil }
	req.CLIModelMode, req.CLIModel = agentruntime.CLIModelModeFixed, "sonnet"

	events, _, err := r.Run(context.Background(), req)
	require.NoError(t, err)
	for range events { //nolint:revive // drain
	}

	assert.Zero(t, swept, "正要开轮的会话被闲置清扫关掉了")
	assert.Equal(t, 1, pool.Len())
}

// Given 取出会话后模型切换失败, When 这一轮没能开始, Then 会话还给池:留在「在用」里的话
// 没有人会再标回闲置,它的进程再也不会被回收。
func TestRun_WhenTheModelSwitchFails_ThenTheSessionIsReturned(t *testing.T) {
	h := &switchingHandle{}
	r, pool, req := newIdleClaudeSession(t, h)
	v, ok := pool.Get(sessionKey(req.SessionID))
	require.True(t, ok)
	active := v.(*claudeActive)
	active.inTurn.Store(true) // 上一轮末 DrainPending 取走排队消息时留下的标记
	h.onSwitch = func() error { return errors.New("Model 'bad' not found") }
	req.CLIModelMode, req.CLIModel = agentruntime.CLIModelModeFixed, "bad"

	_, _, err := r.Run(context.Background(), req)

	require.ErrorContains(t, err, "not found")
	assert.Equal(t, 1, pool.IdleLen())
	assert.False(t, active.inTurn.Load(), "没开始的一轮不该让后来的消息排进去")
}

// Given 会话已经闲置, When 回答了一个已经不在等的请求, Then 它仍是闲置。
func TestSubmit_GivenIdleSession_WhenTheRequestIsGone_ThenTheSessionStaysIdle(t *testing.T) {
	r, pool, req := newIdleClaudeSession(t, &modelSwitchHandle{})
	ctx := context.Background()

	require.ErrorIs(t, r.SubmitToolPermission(ctx, req.SessionID, "gone", true, false, ""), agentruntime.ErrWaiterNotFound)
	assert.Equal(t, 1, pool.IdleLen(), "迟到的审批把闲置会话标成了在用")
	require.ErrorIs(t, r.SubmitAnswer(ctx, req.SessionID, "gone", nil, nil, true), agentruntime.ErrWaiterNotFound)
	assert.Equal(t, 1, pool.IdleLen(), "迟到的答案把闲置会话标成了在用")
}

// Given CLI 自己续的一轮在等用户, When 用户回答, Then 会话回到闲置:这种轮不经过
// acquireSession,收尾时也没有人替它标回闲置。
func TestSubmit_GivenTheCLIContinuedByItself_WhenAnswered_ThenTheSessionIsIdleAgain(t *testing.T) {
	r, pool, req := newIdleClaudeSession(t, &modelSwitchHandle{})
	ctx := context.Background()
	v, ok := pool.Get(sessionKey(req.SessionID))
	require.True(t, ok)
	active := v.(*claudeActive)
	out := make(chan agentruntime.Event, 4)

	active.registerPermWaiter("perm", "Bash", json.RawMessage(`{}`), out)
	require.Zero(t, pool.IdleLen())
	require.NoError(t, r.SubmitToolPermission(ctx, req.SessionID, "perm", true, false, ""))
	assert.Equal(t, 1, pool.IdleLen())

	active.registerAskWaiter("ask", nil, json.RawMessage(`{}`), out)
	require.Zero(t, pool.IdleLen())
	require.NoError(t, r.SubmitAnswer(ctx, req.SessionID, "ask", nil, nil, true))
	assert.Equal(t, 1, pool.IdleLen())
}
