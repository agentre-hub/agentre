package remote

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func observeWork(rt *Runtime, sid int64) <-chan bgwork.Counts {
	seen := make(chan bgwork.Counts, 16)
	rt.ObserveBackgroundWork(sid, func(w agentruntime.BackgroundWork) { seen <- w.Counts })
	return seen
}

func nextWork(t *testing.T, seen <-chan bgwork.Counts) bgwork.Counts {
	t.Helper()
	select {
	case c := <-seen:
		return c
	case <-time.After(2 * time.Second):
		t.Fatal("没有收到后台工作")
		return bgwork.Counts{}
	}
}

func workFrame(sid int64, agents, commands int) wire.BackgroundWorkFrame {
	return wire.BackgroundWorkFrame{ConversationID: convOf(sid), Work: wire.BackgroundWork{Agents: agents, Commands: commands}}
}

func idleSummary(sid, seq int64, work *wire.BackgroundWork) wire.SessionSummary {
	return wire.SessionSummary{ConversationID: convOf(sid), LifecycleState: wire.SessionLifecycleIdle, LatestSeq: seq, BackgroundWork: work}
}

// Given 登记了观察者 When agentred 推来后台工作
// Then 观察者先收到当前值,之后收到每次推来的完整值;没有进程身份(由执行端合计)。
func TestBackgroundWork_WhenTheDaemonPushesIt_ThenTheObserverGetsEveryFullValue(t *testing.T) {
	conn := restartConn([]wire.SessionSummary{idleSummary(rigSessionID, 3, nil)}, nil)
	rt, _, _ := newRestartRuntime(t, conn, 3)
	_, err := rt.CatchUpSessions(context.Background(), []int64{rigSessionID})
	require.NoError(t, err)
	seen := observeWork(rt, rigSessionID)
	assert.Equal(t, bgwork.Counts{}, nextWork(t, seen))

	conn.deliver(t, wire.NotifyBackgroundWork, workFrame(rigSessionID, 1, 2))
	assert.Equal(t, bgwork.Counts{Agents: 1, Commands: 2}, nextWork(t, seen))
	conn.deliver(t, wire.NotifyBackgroundWork, workFrame(rigSessionID, 0, 0))
	assert.Equal(t, bgwork.Counts{}, nextWork(t, seen))
	assert.True(t, rt.ObserveBackgroundWork(rigSessionID, func(w agentruntime.BackgroundWork) {
		assert.Zero(t, w.ProcessID)
	}))
}

// Given App 刚启动,清单说一条闲置且已追平的会话还有子代理在跑 When 补齐
// Then 照样接管它的推送流、报出计数,但不算进 live —— live 说的是「主对话那一轮还在跑」,
// 上层据它收尾本地残留的 running 行。轮次流也留着:子代理跑完后的自主续轮要落在上面。
func TestBackgroundWork_WhenCatchingUpAnIdleSessionWithWork_ThenItsPushStreamIsClaimedAndKept(t *testing.T) {
	conn := restartConn([]wire.SessionSummary{idleSummary(rigSessionID, 3, &wire.BackgroundWork{Agents: 1})}, nil)
	rt, _, _ := newRestartRuntime(t, conn, 3)
	turns := rt.AutonomousTurns(rigSessionID)
	seen := observeWork(rt, rigSessionID)
	assert.Equal(t, bgwork.Counts{}, nextWork(t, seen))

	live, err := rt.CatchUpSessions(context.Background(), []int64{rigSessionID})

	require.NoError(t, err)
	assert.Empty(t, live)
	assert.Equal(t, bgwork.Counts{Agents: 1}, nextWork(t, seen))
	assert.Len(t, conn.methodCalls(wire.MethodSessionAttach), 1)
	select {
	case _, ok := <-turns:
		t.Fatalf("轮次流不能动(closed=%v)", !ok)
	case <-time.After(50 * time.Millisecond):
	}
	assert.True(t, rt.hasLiveRun(), "断线后要重连:子代理还在跑")

	conn.deliver(t, wire.NotifyBackgroundWork, workFrame(rigSessionID, 0, 0))
	assert.Equal(t, bgwork.Counts{}, nextWork(t, seen))
	assert.False(t, rt.hasLiveRun(), "都跑完了,断线不必重连")
}

// Given 桌面端记着一条会话有后台工作 When 清单说已经没有了(或这台 agentred 上没有它)
// Then 归零。
func TestBackgroundWork_WhenTheListNoLongerReportsIt_ThenItClears(t *testing.T) {
	for name, summaries := range map[string][]wire.SessionSummary{
		"finished meanwhile": {idleSummary(rigSessionID, 3, nil)},
		"no longer there":    {},
	} {
		t.Run(name, func(t *testing.T) {
			rt, _, _ := newRestartRuntime(t, restartConn(summaries, nil), 3)
			rt.setBackgroundWork(rigSessionID, bgwork.Counts{Agents: 1})
			seen := observeWork(rt, rigSessionID)
			assert.Equal(t, bgwork.Counts{Agents: 1}, nextWork(t, seen))

			_, err := rt.CatchUpSessions(context.Background(), []int64{rigSessionID})

			require.NoError(t, err)
			assert.Equal(t, bgwork.Counts{}, nextWork(t, seen))
		})
	}
}

// Given 问清单的同时 agentred 推来了新值 When 清单的答案后到
// Then 以推来的为准:清单是更早的一眼。
func TestBackgroundWork_WhenAPushArrivesWhileListing_ThenThePushWins(t *testing.T) {
	conn := restartConn([]wire.SessionSummary{idleSummary(rigSessionID, 3, &wire.BackgroundWork{Agents: 1})}, nil)
	rt, _, _ := newRestartRuntime(t, conn, 3)
	rt.conversationID(rigSessionID)
	seen := observeWork(rt, rigSessionID)
	assert.Equal(t, bgwork.Counts{}, nextWork(t, seen))
	conn.mu.Lock()
	inner := conn.onCall
	conn.onCall = func(method string, params, result any) error {
		if method == wire.MethodSessionList {
			conn.deliver(t, wire.NotifyBackgroundWork, workFrame(rigSessionID, 0, 1))
		}
		return inner(method, params, result)
	}
	conn.mu.Unlock()

	_, err := rt.CatchUpSessions(context.Background(), []int64{rigSessionID})

	require.NoError(t, err)
	assert.Equal(t, bgwork.Counts{Commands: 1}, nextWork(t, seen))
	assert.Empty(t, seen)
}

// Given 只剩后台工作、没有轮次在跑 When 断线后重连成功 / 彻底连不上
// Then 重连期间保留计数并重新接管;连不上时归零。
func TestBackgroundWork_WhenTheConnectionDrops(t *testing.T) {
	summaries := []wire.SessionSummary{idleSummary(rigSessionID, 3, &wire.BackgroundWork{Agents: 1})}
	start := func(t *testing.T, reconnect ReconnectFunc) (*fakeConn, *Runtime, <-chan bgwork.Counts) {
		conn := restartConn(summaries, nil)
		cursor := &fakeCursorPort{}
		cursor.setLoad(func(int64, devicefp.Carrier) (int64, bool, error) { return 3, true, nil })
		rt := New(conn, WithConversationIDResolver(convOf), WithReconnect(reconnect),
			WithDaemonFingerprint(rigFingerprint), WithSessionCursor(cursor),
			WithReconnectBackoff([]time.Duration{time.Millisecond}), WithCursorFlushInterval(0))
		t.Cleanup(func() { _ = rt.Close() })
		_, err := rt.CatchUpSessions(context.Background(), []int64{rigSessionID})
		require.NoError(t, err)
		seen := observeWork(rt, rigSessionID)
		require.Equal(t, bgwork.Counts{Agents: 1}, nextWork(t, seen))
		return conn, rt, seen
	}

	t.Run("reconnected", func(t *testing.T) {
		second := restartConn(summaries, nil)
		conn, _, seen := start(t, func(context.Context) (client.ProtobufConnection, devicefp.Carrier, error) {
			return second, rigFingerprint, nil
		})
		_ = conn.Close()
		require.Eventually(t, func() bool { return len(second.methodCalls(wire.MethodSessionAttach)) == 1 }, 2*time.Second, time.Millisecond)
		assert.Empty(t, seen, "重连期间不清零")
	})

	t.Run("gave up", func(t *testing.T) {
		conn, _, seen := start(t, func(context.Context) (client.ProtobufConnection, devicefp.Carrier, error) {
			return nil, "", ErrReconnectAbandoned
		})
		_ = conn.Close()
		assert.Equal(t, bgwork.Counts{}, nextWork(t, seen))
	})
}
