package handlers_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/handlers/mock_handlers"
	"github.com/agentre-hub/agentre/internal/daemon/leases"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// 桌面端随一轮附带的租约跟着这条会话在 agentred 上的进程走(规格「agentred：按需租用」):
// 这一轮的结果出来之后,后台任务 / subagent / 自主续轮还在经网关调用供应商。这一组用的是
// 真的租约缓存、没登录账号的 agentred(向 server 申请必然失败),所以网关拿不拿得到 key
// 全看附带的那一份还在不在。

// leaseClock 是可拨的时钟。
type leaseClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *leaseClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *leaseClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// sessionProcessRT 是一个会话进程跨轮常驻的运行时:每一轮的事件流由 turns 依次给出,
// 进程的自主续轮源是 process,关掉它即进程退出(被清扫、被结束或被 CloseSession)。
type sessionProcessRT struct {
	*fullRT
	process chan agentruntime.AutonomousTurn
}

func newSessionProcessRT(turns ...chan agentruntime.Event) *sessionProcessRT {
	rt := &sessionProcessRT{fullRT: &fullRT{}, process: make(chan agentruntime.AutonomousTurn)}
	var mu sync.Mutex
	rt.runFn = func(context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		mu.Lock()
		defer mu.Unlock()
		ch := turns[0]
		turns = turns[1:]
		return ch, &agentruntime.RunResult{}, nil
	}
	rt.autoFn = func(int64) <-chan agentruntime.AutonomousTurn { return rt.process }
	return rt
}

type sessionLeaseFixture struct {
	clock  *leaseClock
	leases *leases.Manager
	notif  *recordingOutbound
	h      *handlers.RuntimeHandlers
	conv   string // 最近一次 run 的会话,收尾时按它等那一轮的租约交出去
}

func newSessionLeaseFixture(t *testing.T, rt agentruntime.Runtime) *sessionLeaseFixture {
	t.Helper()
	clock := &leaseClock{now: time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)}
	// 没登录账号:没有 server 地址与凭据,向 server 申请租约必然失败。
	mgr := leases.New(leases.Options{Now: clock.Now})
	ctrl := gomock.NewController(t)
	notif := newRecordingOutbound()
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess,
		Gateway: mock_handlers.NewMockGatewayPort(ctrl), Lookup: mock_handlers.NewMockLLMProviderLookupPort(ctrl),
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		RunLeases:  mgr,
	})
	return &sessionLeaseFixture{clock: clock, leases: mgr, notif: notif, h: h}
}

func (f *sessionLeaseFixture) run(t *testing.T, conversation int64, apiKey string) {
	t.Helper()
	f.conv = convID(conversation)
	_, err := f.h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypeClaudeCode),
			},
		}),
		ConversationId: f.conv,
		ProviderLeases: []*agentrewire.ProviderLease{{
			ProviderKey: "pk-1", ApiKey: apiKey, BaseUrl: "https://desk.example",
			ExpiresAt: f.clock.Now().Add(24 * time.Hour).UnixMilli(),
		}},
	})
	require.NoError(t, err)
}

// gatewayKey 是网关此刻为这个供应商拿到的 key(拿不到时为空并带上错误)。
func (f *sessionLeaseFixture) gatewayKey() (string, error) {
	lease, err := f.leases.Get(context.Background(), "pk-1", "turn")
	return lease.APIKey, err
}

// endTurn 让这一轮收尾,并等它的 fanout 真的退出(收尾帧发出之后,那一轮认领的租约才在
// defer 里交给会话进程或丢掉)。
func (f *sessionLeaseFixture) endTurn(t *testing.T, events chan agentruntime.Event, frames int) {
	t.Helper()
	close(events)
	_ = f.notif.waitFrames(t, frames)
	require.Eventually(t, func() bool { return handlers.RunLeasesSettled(f.h, f.conv) },
		2*time.Second, time.Millisecond, "the turn's fanout has not settled its leases yet")
}

// Given 没登录账号的 agentred 上一轮带着桌面端附带的租约跑完、会话进程还在,When 这一轮
// 结果之后网关再为后台任务 / 自主续轮调用供应商,Then 拿到的仍是附带的那份 key;会话进程
// 退出后才丢掉,之后再要就是「凭据租约不可用」。
func TestRuntime_SessionLeases_GivenTheTurnEnded_WhenTheSessionProcessLives_ThenGatewayTrafficKeepsTheKey(t *testing.T) {
	turn := make(chan agentruntime.Event)
	rt := newSessionProcessRT(turn)
	f := newSessionLeaseFixture(t, rt)

	f.run(t, 401, "desk-key")
	key, err := f.gatewayKey()
	require.NoError(t, err)
	assert.Equal(t, "desk-key", key)

	f.endTurn(t, turn, 1)
	key, err = f.gatewayKey()
	require.NoError(t, err, "the session process still runs background work after the result")
	assert.Equal(t, "desk-key", key)

	close(rt.process)
	require.Eventually(t, func() bool {
		_, err := f.gatewayKey()
		return err != nil
	}, 2*time.Second, 10*time.Millisecond, "the session process ended: its leases go with it")
	_, err = f.gatewayKey()
	assert.ErrorIs(t, err, rpcerror.ErrProviderLeaseUnavailable)
}

// Given 会话进程一直活着,When 附带租约到了它的 24 小时到期时刻,Then 网关不再拿得到它。
func TestRuntime_SessionLeases_GivenTheProcessOutlivesTheLease_WhenItExpires_ThenTheKeyIsGone(t *testing.T) {
	turn := make(chan agentruntime.Event)
	rt := newSessionProcessRT(turn)
	f := newSessionLeaseFixture(t, rt)
	f.run(t, 402, "desk-key")
	f.endTurn(t, turn, 1)

	f.clock.advance(24*time.Hour - time.Minute)
	_, err := f.gatewayKey()
	require.NoError(t, err, "still inside the 24h cap")

	f.clock.advance(time.Minute)
	_, err = f.gatewayKey()
	assert.ErrorIs(t, err, rpcerror.ErrProviderLeaseUnavailable)
	close(rt.process)
}

// Given 会话进程活着、租约还在,When 账号通道发来吊销信号,Then 附带的租约立即作废。
func TestRuntime_SessionLeases_GivenTheProcessLives_WhenTheLeaseIsRevoked_ThenTheKeyIsGone(t *testing.T) {
	turn := make(chan agentruntime.Event)
	rt := newSessionProcessRT(turn)
	f := newSessionLeaseFixture(t, rt)
	f.run(t, 403, "desk-key")
	f.endTurn(t, turn, 1)

	f.leases.Revoke("pk-1")
	_, err := f.gatewayKey()
	assert.ErrorIs(t, err, rpcerror.ErrProviderLeaseUnavailable)
	close(rt.process)
}

// Given 同一会话进程上下一轮附带了同一供应商的新租约,Then 新的那份顶替旧的;上一轮收尾
// 不带走它,会话进程退出时一并丢掉。
func TestRuntime_SessionLeases_GivenTheNextTurnAttachesANewerLease_ThenItReplacesTheOlderOne(t *testing.T) {
	first, second := make(chan agentruntime.Event), make(chan agentruntime.Event)
	rt := newSessionProcessRT(first, second)
	f := newSessionLeaseFixture(t, rt)
	f.run(t, 404, "desk-key-1")
	f.endTurn(t, first, 1)

	f.run(t, 404, "desk-key-2")
	key, err := f.gatewayKey()
	require.NoError(t, err)
	assert.Equal(t, "desk-key-2", key)

	f.endTurn(t, second, 2)
	key, err = f.gatewayKey()
	require.NoError(t, err)
	assert.Equal(t, "desk-key-2", key)

	close(rt.process)
	require.Eventually(t, func() bool {
		_, err := f.gatewayKey()
		return err != nil
	}, 2*time.Second, 10*time.Millisecond)
}

// Given 运行时没有跨轮常驻的会话进程(没有轮外活动),When 这一轮收尾,Then 附带的租约随之
// 丢掉 —— 没有进程会在结果之后再用它。
func TestRuntime_SessionLeases_GivenNoSessionProcess_WhenTheTurnEnds_ThenTheKeyIsGone(t *testing.T) {
	turn := make(chan agentruntime.Event)
	rt := &fullRT{}
	rt.runFn = func(context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		return turn, &agentruntime.RunResult{}, nil
	}
	f := newSessionLeaseFixture(t, rt)
	f.run(t, 405, "desk-key")
	_, err := f.gatewayKey()
	require.NoError(t, err)

	close(turn)
	_ = f.notif.waitFrames(t, 1)
	require.Eventually(t, func() bool {
		_, err := f.gatewayKey()
		return err != nil
	}, 2*time.Second, 10*time.Millisecond)
}
