package remote

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

type recordedUsage struct {
	sessionID      int64
	conversationID string
	dedupeID       string
	atMs           int64
}

func usageFrame(seq int64, id string) wire.EventFrame {
	return wire.EventFrame{ConversationID: convOf(rigSessionID), Seq: seq, Event: agentruntime.UsageRecorded{
		Entry: usage.Entry{DedupeID: id, Tokens: usage.Tokens{Output: 1}}, RecordedAtMs: 1_700_000_000_000 + seq,
	}}
}

func durableUsage(seq int64, id string) wire.DurableNotification {
	frame := usageFrame(0, id)
	frame.Event = agentruntime.UsageRecorded{Entry: usage.Entry{DedupeID: id, Tokens: usage.Tokens{Output: 1}}, RecordedAtMs: 1_700_000_000_000 + seq}
	return wire.DurableNotification{Seq: seq, Method: wire.NotifyEvent, Params: &frame}
}

func assertNoTurnOpened(t *testing.T, turns <-chan agentruntime.AutonomousTurn) {
	t.Helper()
	select {
	case at := <-turns:
		t.Fatalf("a usage frame opened a %q turn", at.Trigger)
	case <-time.After(100 * time.Millisecond):
	}
}

// Given 轮次之间到了一帧用量, When 它被重复推送、又夹着一帧更早的, Then 只交给记账出口一次,
// 游标照常推进,不开补齐轮 —— 它不是转录内容。
func TestUsageFrame_BetweenTurnsGoesToTheSinkAndOpensNoTurn(t *testing.T) {
	conn := newFakeConn()
	rt, cursor, _ := newRestartRuntime(t, conn, 0)
	var got []recordedUsage
	rt.usageSink = UsageSinkFunc(func(_ context.Context, sid int64, cid string, ev agentruntime.UsageRecorded) {
		got = append(got, recordedUsage{sid, cid, ev.Entry.DedupeID, ev.RecordedAtMs})
	})
	turns := rt.AutonomousTurns(rigSessionID)

	conn.deliver(t, wire.NotifyEvent, usageFrame(1, "m1"))
	conn.deliver(t, wire.NotifyEvent, usageFrame(2, "m2"))
	conn.deliver(t, wire.NotifyEvent, usageFrame(1, "m1"))

	assert.Equal(t, []recordedUsage{
		{rigSessionID, convOf(rigSessionID), "m1", 1_700_000_000_001},
		{rigSessionID, convOf(rigSessionID), "m2", 1_700_000_000_002},
	}, got)
	saved, ok := cursor.lastSaved()
	require.True(t, ok)
	assert.Equal(t, int64(2), saved.Seq)
	assertNoTurnOpened(t, turns)
}

// Given 断线期间错过的只有用量, When 重连补齐, Then 每一笔都带着原来的时刻交给记账出口;不开
// 补齐轮,也不算进「补上了几条」—— 用户没有错过任何内容。
func TestUsageFrame_CaughtUpWithoutCountingAsMissedContent(t *testing.T) {
	conn := restartConn([]wire.SessionSummary{{
		ConversationID: convOf(rigSessionID), LifecycleState: wire.SessionLifecycleIdle, LatestSeq: 3,
	}}, []wire.DurableNotification{durableUsage(1, "m1"), durableUsage(2, "m2"), durableUsage(3, "m3")})
	rt, _, _ := newRestartRuntime(t, conn, 1)
	var got []recordedUsage
	rt.usageSink = UsageSinkFunc(func(_ context.Context, sid int64, cid string, ev agentruntime.UsageRecorded) {
		got = append(got, recordedUsage{sid, cid, ev.Entry.DedupeID, ev.RecordedAtMs})
	})
	turns := rt.AutonomousTurns(rigSessionID)

	replayed, err := rt.pullUntilCaughtUp(context.Background(), rigSessionID, rt.syncFor(context.Background(), rigSessionID))
	require.NoError(t, err)
	assert.Zero(t, replayed)
	assert.Equal(t, []recordedUsage{
		{rigSessionID, convOf(rigSessionID), "m2", 1_700_000_000_002},
		{rigSessionID, convOf(rigSessionID), "m3", 1_700_000_000_003},
	}, got)
	assertNoTurnOpened(t, turns)
}

// Given 推来的用量属于一条本机没有的会话, When 收到, Then 不记 —— 它不是本机发起的,记了就与
// 发起它的那台重复。
func TestUsageFrame_OfAConversationUnknownHereIsNotRecorded(t *testing.T) {
	conn := newFakeConn()
	rt, _, _ := newRestartRuntime(t, conn, 0)
	calls := 0
	rt.usageSink = UsageSinkFunc(func(context.Context, int64, string, agentruntime.UsageRecorded) { calls++ })
	frame := usageFrame(1, "m1")
	frame.ConversationID = convOf(9_999)
	conn.deliver(t, wire.NotifyEvent, frame)
	assert.Zero(t, calls)
}

// Given 本机登录了账号, When 派发一轮, Then 请求带着服务器与账号;没登录时两格都空。
func TestBuildRunRequest_CarriesTheAccountThisDesktopIsLoggedIn(t *testing.T) {
	server, account := "https://app.example.com", "42"
	r := New(newFakeConn(), WithAccount(func(context.Context) (string, string) { return server, account }))
	request, err := r.buildRunRequest(context.Background(), leaseRunParams(t))
	require.NoError(t, err)
	assert.Equal(t, "https://app.example.com", request.GetOriginatorServerUrl())
	assert.Equal(t, "42", request.GetOriginatorAccountId())

	server, account = "", ""
	request, err = r.buildRunRequest(context.Background(), leaseRunParams(t))
	require.NoError(t, err)
	assert.Empty(t, request.GetOriginatorServerUrl()+request.GetOriginatorAccountId())
}
