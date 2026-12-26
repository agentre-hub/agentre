package remote

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// runConn 是握手时报过进程号的一条连接。
type runConn struct {
	*fakeConn
	run string
}

func (c runConn) HostRunID() string { return c.run }

func queueOf(run string, revision uint64, queued, undelivered []string) turnhandover.Snapshot {
	entries := func(ids []string) []turnhandover.Entry {
		out := make([]turnhandover.Entry, 0, len(ids))
		for _, id := range ids {
			out = append(out, turnhandover.Entry{ID: id, Text: "text of " + id})
		}
		return out
	}
	return turnhandover.Snapshot{HostRunID: run, Revision: revision, Queued: entries(queued), Undelivered: entries(undelivered)}
}

func queueFrame(sid int64, snap turnhandover.Snapshot) wire.MessageQueueFrame {
	messages := func(entries []turnhandover.Entry) (out []wire.QueuedMessage) {
		for _, e := range entries {
			out = append(out, wire.QueuedMessage{QueuedID: e.ID, Text: e.Text})
		}
		return out
	}
	return wire.MessageQueueFrame{
		ConversationID: convOf(sid), HostRunID: snap.HostRunID, Revision: snap.Revision,
		Queued: messages(snap.Queued), Undelivered: messages(snap.Undelivered),
	}
}

func observeQueue(rt *Runtime, sid int64, last turnhandover.Snapshot) <-chan turnhandover.Snapshot {
	seen := make(chan turnhandover.Snapshot, 16)
	rt.ObserveMessageQueue(sid, last, func(snap turnhandover.Snapshot) { seen <- snap })
	return seen
}

func nextQueue(t *testing.T, seen <-chan turnhandover.Snapshot) turnhandover.Snapshot {
	t.Helper()
	select {
	case snap := <-seen:
		return snap
	case <-time.After(2 * time.Second):
		t.Fatal("没有收到队列")
		return turnhandover.Snapshot{}
	}
}

func queuedSummary(sid int64, lifecycle string, queued int) wire.SessionSummary {
	return wire.SessionSummary{ConversationID: convOf(sid), LifecycleState: lifecycle, LatestSeq: 3, QueuedMessages: queued}
}

// newQueueRuntime 起一个能重连到 next 的 runtime;next 为 nil 时重连即放弃。
func newQueueRuntime(t *testing.T, conn client.ProtobufConnection, next client.ProtobufConnection) *Runtime {
	t.Helper()
	cursor := &fakeCursorPort{}
	cursor.setLoad(func(int64, devicefp.Carrier) (int64, bool, error) { return 3, true, nil })
	rt := New(conn, WithConversationIDResolver(convOf), WithDaemonFingerprint(rigFingerprint),
		WithSessionCursor(cursor), WithCursorFlushInterval(0),
		WithReconnectBackoff([]time.Duration{time.Millisecond}),
		WithReconnect(ReconnectFunc(func(context.Context) (client.ProtobufConnection, devicefp.Carrier, error) {
			if next == nil {
				return nil, "", ErrReconnectAbandoned
			}
			return next, rigFingerprint, nil
		})))
	t.Cleanup(func() { _ = rt.Close() })
	return rt
}

// Given 登记了观察者 When agentred 推来队列,其中有迟到的旧版本与上一个进程的
// Then 只交出更新的,一字不改。
func TestMessageQueue_OnlyNewerSnapshotsOfTheRunningHostAreHandedOver(t *testing.T) {
	conn := runConn{newFakeConn(), "run-b"}
	rt := newQueueRuntime(t, conn, nil)
	seen := observeQueue(rt, rigSessionID, turnhandover.Snapshot{})
	assert.Equal(t, queueOf("run-b", 0, nil, nil), nextQueue(t, seen), "接上时先说清是哪个进程,还没有内容")

	full := queueOf("run-b", 7, []string{"q1"}, []string{"u1"})
	conn.deliver(t, wire.NotifyMessageQueue, queueFrame(rigSessionID, full))
	conn.deliver(t, wire.NotifyMessageQueue, queueFrame(rigSessionID, queueOf("run-b", 6, nil, nil)))
	conn.deliver(t, wire.NotifyMessageQueue, queueFrame(rigSessionID, full))
	conn.deliver(t, wire.NotifyMessageQueue, queueFrame(rigSessionID, queueOf("run-a", 99, []string{"old"}, nil)))
	conn.deliver(t, wire.NotifyMessageQueue, queueFrame(rigSessionID, queueOf("run-b", 8, nil, nil)))
	assert.Equal(t, full, nextQueue(t, seen))
	assert.Equal(t, queueOf("run-b", 8, nil, nil), nextQueue(t, seen))
	assert.Empty(t, seen)
}

// Given App 刚启动,清单说一条闲置且已追平的会话还有排队或未发送的消息 When 补齐
// Then 照样接管它的推送流;断线后要重连,队列清空后不必。
func TestMessageQueue_AnIdleSessionHoldingMessagesIsReattached(t *testing.T) {
	conn := runConn{restartConn([]wire.SessionSummary{queuedSummary(rigSessionID, wire.SessionLifecycleIdle, 1)}, nil), "run-a"}
	rt := newQueueRuntime(t, conn, nil)
	seen := observeQueue(rt, rigSessionID, turnhandover.Snapshot{})
	nextQueue(t, seen)
	live, err := rt.CatchUpSessions(context.Background(), []int64{rigSessionID})
	require.NoError(t, err)
	assert.Empty(t, live)
	assert.Len(t, conn.methodCalls(wire.MethodSessionAttach), 1, "接管之后 agentred 才会补发队列")

	conn.deliver(t, wire.NotifyMessageQueue, queueFrame(rigSessionID, queueOf("run-a", 4, nil, []string{"u1"})))
	nextQueue(t, seen)
	assert.True(t, rt.hasLiveRun(), "还有没处理的消息,断线要重连")
	conn.deliver(t, wire.NotifyMessageQueue, queueFrame(rigSessionID, queueOf("run-a", 5, nil, nil)))
	nextQueue(t, seen)
	assert.False(t, rt.hasLiveRun())
}

// Given 桌面端记着的队列不空,而清单说已经没有了 When 补齐
// Then 也要接管:错过的变化只有接管时补发。
func TestMessageQueue_ALastKnownQueueIsRefreshedEvenWhenTheListSaysEmpty(t *testing.T) {
	conn := runConn{restartConn([]wire.SessionSummary{queuedSummary(rigSessionID, wire.SessionLifecycleIdle, 0)}, nil), "run-a"}
	rt := newQueueRuntime(t, conn, nil)
	seen := observeQueue(rt, rigSessionID, queueOf("run-a", 4, nil, []string{"u1"}))
	_, err := rt.CatchUpSessions(context.Background(), []int64{rigSessionID})
	require.NoError(t, err)
	assert.Len(t, conn.methodCalls(wire.MethodSessionAttach), 1)
	assert.Empty(t, seen, "同一个进程、没有更新的内容,不必重复")
}

// Given 桌面端记着一条会话的队列,而 agentred 上已经没有这条会话 When 补齐 Then 队列清空。
func TestMessageQueue_AConversationTheHostNoLongerHasHoldsNothing(t *testing.T) {
	conn := runConn{restartConn(nil, nil), "run-a"}
	rt := newQueueRuntime(t, conn, nil)
	seen := observeQueue(rt, rigSessionID, queueOf("run-a", 4, nil, []string{"u1"}))
	_, err := rt.CatchUpSessions(context.Background(), []int64{rigSessionID})
	require.NoError(t, err)
	got := nextQueue(t, seen)
	assert.Equal(t, "run-a", got.HostRunID)
	assert.Greater(t, got.Revision, uint64(4), "同一个进程里只有更新的版本才会被界面采用")
	assert.Empty(t, got.Undelivered)
	assert.False(t, rt.hasLiveRun())
}

// Given 空闲会话还有未发送的 When 断线
// Then 重连期间与彻底连不上时都留着最后看到的;重连上同一个进程时重新接管、以它为准;agentred 重启过
// (会话已中断,拒绝接管)时得到带着新进程号的空队列。
func TestMessageQueue_WhenTheConnectionDrops(t *testing.T) {
	last := queueOf("run-a", 4, nil, []string{"u1"})
	start := func(t *testing.T, next client.ProtobufConnection) (runConn, *Runtime, <-chan turnhandover.Snapshot) {
		conn := runConn{restartConn(nil, nil), "run-a"}
		rt := newQueueRuntime(t, conn, next)
		return conn, rt, observeQueue(rt, rigSessionID, last)
	}

	t.Run("同一个进程", func(t *testing.T) {
		second := runConn{restartConn([]wire.SessionSummary{queuedSummary(rigSessionID, wire.SessionLifecycleIdle, 1)}, nil), "run-a"}
		conn, _, seen := start(t, second)
		_ = conn.Close()
		require.Eventually(t, func() bool { return len(second.methodCalls(wire.MethodSessionAttach)) == 1 }, 2*time.Second, time.Millisecond)
		assert.Empty(t, seen, "重连期间不清空")
		second.deliver(t, wire.NotifyMessageQueue, queueFrame(rigSessionID, queueOf("run-a", 9, nil, []string{"u1", "u2"})))
		assert.Equal(t, queueOf("run-a", 9, nil, []string{"u1", "u2"}), nextQueue(t, seen))
	})

	t.Run("agentred 重启过", func(t *testing.T) {
		second := runConn{newFakeConn(), "run-b"}
		second.script(func(method string, _, _ any) error {
			if method == wire.MethodSessionAttach {
				return &rpcerror.Error{Code: wire.ErrCodeNoActiveTurn, Message: "interrupted"}
			}
			return nil
		})
		conn, rt, seen := start(t, second)
		_ = conn.Close()
		assert.Equal(t, queueOf("run-b", 0, nil, nil), nextQueue(t, seen))
		conn.deliver(t, wire.NotifyMessageQueue, queueFrame(rigSessionID, queueOf("run-a", 5, []string{"late"}, nil)))
		assert.Empty(t, seen, "旧进程的迟到帧不能把清空的填回来")
		require.Eventually(t, func() bool { return !rt.hasLiveRun() }, 2*time.Second, time.Millisecond)
	})

	t.Run("彻底连不上", func(t *testing.T) {
		conn, rt, seen := start(t, nil)
		_ = conn.Close()
		require.Never(t, func() bool { return len(seen) > 0 }, 50*time.Millisecond, 5*time.Millisecond)
		// 重新上线后是另一个 runtime,带着最后看到的那份接着来。
		again := newQueueRuntime(t, runConn{restartConn(nil, nil), "run-b"}, nil)
		assert.Equal(t, queueOf("run-b", 0, nil, nil), nextQueue(t, observeQueue(again, rigSessionID, last)))
		_ = rt
	})
}

// Given 会话被删除 When 忘掉它的队列 Then 界面得到空的一份,之后的推送不再交出,也不为它重连。
func TestMessageQueue_ForgottenSessionsStayForgotten(t *testing.T) {
	conn := runConn{newFakeConn(), "run-a"}
	rt := newQueueRuntime(t, conn, nil)
	seen := observeQueue(rt, rigSessionID, queueOf("run-a", 4, []string{"q1"}, nil))
	rt.ForgetMessageQueue(rigSessionID)
	got := nextQueue(t, seen)
	assert.Empty(t, got.Queued)
	assert.Greater(t, got.Revision, uint64(4))
	conn.deliver(t, wire.NotifyMessageQueue, queueFrame(rigSessionID, queueOf("run-a", 9, []string{"q2"}, nil)))
	assert.Empty(t, seen)
	assert.False(t, rt.hasLiveRun())
}

// Given 这台电脑替另一台设备或 agrctl 转交一条插话 When 交给 agentred
// Then 编号与真正的提交方原样写明。
func TestSteer_StatesTheOriginalSubmitter(t *testing.T) {
	conn := newFakeConn()
	conn.script(func(method string, params, result any) error { return nil })
	rt, _, _ := newRestartRuntime(t, conn, 3)
	rt.trackSessions([]int64{rigSessionID})
	_, err := rt.Steer(context.Background(), rigSessionID, agentruntime.SteerRequest{
		QueuedID: "q1", Text: "hi", SourcePeer: "sha256:phone", SourceName: "手机",
		Origin: &agentruntime.TurnOrigin{Kind: "agrctl"},
	})
	require.NoError(t, err)
	calls := conn.methodCalls(wire.MethodSteer)
	require.Len(t, calls, 1)
	got := calls[0].Params.(wire.SteerParams)
	assert.Equal(t, []any{"q1", devicefp.Initiator("sha256:phone"), "手机", &agentruntime.TurnOrigin{Kind: "agrctl"}},
		[]any{got.QueuedID, got.SourceDevice, got.SourceDeviceName, got.Origin})
}

// Given 一条插话交给 agentred When 等应答时断线、发之前就已经断开、或 agentred 拒绝
// Then 只有第一种是「不知道收没收到」。
func TestSteer_TellsALostAnswerFromACertainFailure(t *testing.T) {
	steer := func(rt *Runtime) error {
		_, err := rt.Steer(context.Background(), rigSessionID, agentruntime.SteerRequest{QueuedID: "q1", Text: "hi"})
		return err
	}
	runtimeOn := func(t *testing.T, script func(conn *fakeConn) error) (*fakeConn, *Runtime) {
		conn := newFakeConn()
		conn.script(func(method string, _, _ any) error {
			if method == wire.MethodSteer {
				return script(conn)
			}
			return nil
		})
		rt, _, _ := newRestartRuntime(t, conn, 3)
		rt.trackSessions([]int64{rigSessionID})
		return conn, rt
	}

	_, rt := runtimeOn(t, func(conn *fakeConn) error { return conn.Conn().Close() })
	assert.True(t, OutcomeUnknown(steer(rt)), "送出之后断了,应答没回来")

	conn, rt := runtimeOn(t, func(*fakeConn) error { return nil })
	require.NoError(t, conn.Conn().Close())
	err := steer(rt)
	require.ErrorIs(t, err, ErrDaemonDisconnected)
	assert.False(t, OutcomeUnknown(err), "根本没发出去")

	for _, refusal := range []error{
		&rpcerror.Error{Code: wire.ErrCodeUnsupported, Message: "no"}, &rpcerror.Error{Code: rpcerror.CodeInvalidParams, Message: "used"},
	} {
		_, rt = runtimeOn(t, func(*fakeConn) error { return refusal })
		assert.False(t, OutcomeUnknown(steer(rt)))
	}
	assert.False(t, OutcomeUnknown(nil))
	assert.False(t, OutcomeUnknown(agentruntime.ErrNoActiveTurn))
	assert.True(t, OutcomeUnknown(context.DeadlineExceeded))
	assert.True(t, OutcomeUnknown(errors.New("write: broken pipe")))
}
