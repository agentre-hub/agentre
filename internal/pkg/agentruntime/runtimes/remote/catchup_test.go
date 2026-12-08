package remote

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// ── rig:App 刚启动、本进程内一轮都没有在跑 ─────────────────────────────────

// restartConn 造一条「App 刚重启后新连上」的连接:session.list 交出该 daemon 上的
// 会话清单,attach / pull / pendingWaiters 按补齐三步应答。
func restartConn(summaries []wire.SessionSummary, durable []wire.DurableNotification) *fakeConn {
	c := newFakeConn()
	latest := map[string]int64{}
	lifecycle := map[string]string{}
	for _, s := range summaries {
		latest[s.ConversationID] = s.LatestSeq
		lifecycle[s.ConversationID] = s.LifecycleState
	}
	c.script(func(method string, params, result any) error {
		switch method {
		case wire.MethodSessionList:
			*(result.(*wire.SessionListResult)) = wire.SessionListResult{Sessions: summaries}
		case wire.MethodSessionAttach:
			p := params.(wire.SessionAttachParams)
			*(result.(*wire.SessionAttachResult)) = wire.SessionAttachResult{
				ConversationID: p.ConversationID,
				LifecycleState: lifecycle[p.ConversationID],
				LatestSeq:      latest[p.ConversationID],
			}
		case wire.MethodSessionPull:
			p := params.(wire.SessionPullParams)
			out := wire.SessionPullResult{Cursor: p.Cursor}
			for _, n := range durable {
				// 现存最老的一行:真 daemon 报的是 MIN(seq),被回收掉的前缀不在里面。
				if out.OldestSeq == 0 || n.Seq < out.OldestSeq {
					out.OldestSeq = n.Seq
				}
				if n.Seq > p.Cursor {
					out.Notifications = append(out.Notifications, n)
					out.Cursor = n.Seq
				}
			}
			*(result.(*wire.SessionPullResult)) = out
		case wire.MethodSessionPendingWaiters:
			*(result.(*wire.SessionPendingWaitersResult)) = wire.SessionPendingWaitersResult{}
		}
		return nil
	})
	return c
}

// newRestartRuntime 起一个「App 刚启动」的 runtime:没有 Run 过任何一轮,只有一份
// 存活下来的游标。
func newRestartRuntime(t *testing.T, conn *fakeConn, cursorAt int64) (*Runtime, *fakeCursorPort, *connStateRecorder) {
	t.Helper()
	cursor := &fakeCursorPort{}
	cursor.setLoad(func(int64, devicefp.Carrier) (int64, bool, error) { return cursorAt, true, nil })
	obs := &connStateRecorder{}
	rt := New(conn,
		WithConversationIDResolver(convOf),
		WithReconnect(ReconnectFunc(func(context.Context) (client.ProtobufConnection, devicefp.Carrier, error) {
			return nil, "", ErrReconnectAbandoned
		})),
		WithDaemonFingerprint(rigFingerprint),
		WithSessionCursor(cursor),
		WithConnStateObserver(obs),
		WithReconnectBackoff([]time.Duration{time.Millisecond}),
		WithCursorFlushInterval(0),
	)
	t.Cleanup(func() { _ = rt.Close() })
	return rt, cursor, obs
}

// catchUpRequest 抽出一次补齐族请求的 (conversationID, peerFingerprint)。
func catchUpRequest(t *testing.T, c fakeCall) (string, devicefp.Initiator) {
	t.Helper()
	switch p := c.Params.(type) {
	case wire.SessionAttachParams:
		return p.ConversationID, p.PeerFingerprint
	case wire.SessionPullParams:
		return p.ConversationID, p.PeerFingerprint
	case wire.SessionPendingWaitersParams:
		return p.ConversationID, p.PeerFingerprint
	default:
		t.Fatalf("unexpected catch-up params type %T for %s", c.Params, c.Method)
		return "", ""
	}
}

// takeTurn 取下一轮合成/自主轮;没有就让用例失败(而不是永久阻塞)。
func takeTurn(t *testing.T, turns <-chan agentruntime.AutonomousTurn) agentruntime.AutonomousTurn {
	t.Helper()
	select {
	case at, ok := <-turns:
		require.True(t, ok, "会话的轮次流被关掉了")
		return at
	case <-time.After(2 * time.Second):
		t.Fatal("等不到轮次:补齐到的内容没有落点")
		return agentruntime.AutonomousTurn{}
	}
}

// Given 一台已登录的 daemon 交回账号级会话清单(每条都带它的发起对端 PeerFingerprint,
// 本客户端自己的会话为空),When 对它们跑补齐三步,Then attach / pull / pendingWaiters
// 请求把清单里的 PeerFingerprint 原样带过去 —— 同账号客户端因此能按 origin 操作别的对端
// 发起的会话(R12 桌面侧);origin 为空的会话则省略该字段(未登录 daemon / 自己对端,
// 行为与今天完全一致)。
func TestCatchUpSessions_PeerOrigin_CarriedIntoRequests(t *testing.T) {
	const (
		peerSession int64 = 77 // 对端 A 发起
		ownSession  int64 = 78 // 本客户端自己的会话,清单里 origin 为空
	)
	conn := restartConn([]wire.SessionSummary{
		{ConversationID: convOf(peerSession), PeerFingerprint: "peer-A",
			LifecycleState: wire.SessionLifecycleRunning},
		{ConversationID: convOf(ownSession), LifecycleState: wire.SessionLifecycleRunning},
	}, nil)
	rt, _, _ := newRestartRuntime(t, conn, 0)

	live, err := rt.CatchUpSessions(context.Background(), []int64{peerSession, ownSession})
	require.NoError(t, err)
	assert.ElementsMatch(t, []int64{peerSession, ownSession}, live)

	for _, method := range []string{
		wire.MethodSessionAttach, wire.MethodSessionPull, wire.MethodSessionPendingWaiters,
	} {
		calls := conn.methodCalls(method)
		require.Len(t, calls, 2, "每条运行中的会话都要发一次 %s", method)
		peerSid, peerFP := catchUpRequest(t, calls[0])
		ownSid, ownFP := catchUpRequest(t, calls[1])
		// 调用顺序不保证,按对话身份归位。
		if peerSid != convOf(peerSession) {
			peerSid, ownSid, peerFP, ownFP = ownSid, peerSid, ownFP, peerFP
		}
		assert.Equal(t, convOf(peerSession), peerSid)
		assert.Equal(t, convOf(ownSession), ownSid)
		assert.Equal(t, devicefp.Initiator("peer-A"), peerFP, "%s 必须把对端 origin 原样带进请求", method)
		assert.Empty(t, ownFP, "%s 对空 origin 的会话必须省略该字段(空 origin = 自己对端)", method)
	}
}

// Given 两个不同对端各在这台 daemon 上有一条会话,When 本客户端问一眼清单,Then 两条
// 各占一格、各自带回自己的 origin。
//
// 这里守的是一件**由构造消失**的事:会话号从前是各客户端本地自增的主键,两个对端的
// 42 号会话会在清单里撞成一格 —— 高水位取错会让自己的会话不报错地冻住,origin 取错会
// 把别人的持久帧重放进自己的转录。对话身份全局唯一之后,那种"同号会话"根本构造不
// 出来:同一个 (对端, 会话号) 只对应一个 uuid,两个对端算出的 uuid 必然不同。
func TestSessionSummaries_GivenTwoPeersOnTheSameDaemon_ThenNeitherConversationDisplacesTheOther(t *testing.T) {
	const (
		own  int64 = 42
		peer       = "018f4c1a-0000-7000-8000-0000000000b0" // 对端 B 发起,身份由它自己铸
	)
	conn := restartConn([]wire.SessionSummary{
		{ConversationID: convOf(own), LifecycleState: wire.SessionLifecycleRunning, LatestSeq: 3},
		{ConversationID: peer, PeerFingerprint: "peer-B",
			LifecycleState: wire.SessionLifecycleRunning, LatestSeq: 900},
	}, nil)
	rt, _, _ := newRestartRuntime(t, conn, 0)

	summaries, err := rt.sessionSummaries(context.Background(), []string{convOf(own), peer})
	require.NoError(t, err)
	require.Len(t, summaries, 2, "两条对话必须各占一格")
	assert.Equal(t, int64(3), summaries[convOf(own)].LatestSeq)
	assert.Equal(t, int64(900), summaries[peer].LatestSeq)
	assert.Empty(t, rt.originFor(own),
		"自己那条会话的 origin 必须是空,记成别的对端会让 attach/pull 点名别人的会话")
	assert.Equal(t, devicefp.Initiator("peer-B"), rt.originForConversation(peer))
}

// namingListConn 像真 daemon 那样按请求点名的对话收窄清单(其余补齐步骤交给
// restartConn),好让「哪一批点名了谁」在应答里看得出来。
func namingListConn(summaries []wire.SessionSummary) *fakeConn {
	c := restartConn(summaries, nil)
	next := c.onCall
	c.script(func(method string, params, result any) error {
		if method != wire.MethodSessionList {
			return next(method, params, result)
		}
		named := map[string]bool{}
		for _, id := range params.(wire.SessionListParams).ConversationIDs {
			named[id] = true
		}
		out := wire.SessionListResult{}
		for _, s := range summaries {
			if named[s.ConversationID] {
				out.Sessions = append(out.Sessions, s)
			}
		}
		*(result.(*wire.SessionListResult)) = out
		return nil
	})
	return c
}

// newNamingRuntime 起一个补齐用的 runtime,会话号 → 对话身份由 resolve 决定。
func newNamingRuntime(t *testing.T, conn *fakeConn, resolve func(int64) string) *Runtime {
	t.Helper()
	cursor := &fakeCursorPort{}
	cursor.setLoad(func(int64, devicefp.Carrier) (int64, bool, error) { return 0, true, nil })
	rt := New(conn,
		WithConversationIDResolver(resolve),
		WithReconnect(ReconnectFunc(func(context.Context) (client.ProtobufConnection, devicefp.Carrier, error) {
			return nil, "", ErrReconnectAbandoned
		})),
		WithDaemonFingerprint(rigFingerprint),
		WithSessionCursor(cursor),
		WithReconnectBackoff([]time.Duration{time.Millisecond}),
		WithCursorFlushInterval(0),
	)
	t.Cleanup(func() { _ = rt.Close() })
	return rt
}

// Given 补齐点名了三条会话,其中一条解不出对话身份,When 跑补齐,Then 第一步的清单
// 只点名解得出的那两条 —— 不点名时 daemon 要为这个对端(账号级时是整台机器)的**每条**
// 会话各读一遍转录、各探一次待决策;解不出的那条照旧按「不在这台 daemon 上」跳过。
func TestCatchUpSessions_ListNamesOnlyTheRequestedConversations(t *testing.T) {
	const unresolved int64 = 99
	conn := namingListConn([]wire.SessionSummary{
		{ConversationID: convOf(1), LifecycleState: wire.SessionLifecycleRunning},
		{ConversationID: convOf(2), LifecycleState: wire.SessionLifecycleIdle},
		{ConversationID: convOf(3), LifecycleState: wire.SessionLifecycleRunning},
	})
	rt := newNamingRuntime(t, conn, func(sid int64) string {
		if sid == unresolved {
			return ""
		}
		return convOf(sid)
	})

	live, err := rt.CatchUpSessions(context.Background(), []int64{1, 2, unresolved})
	require.NoError(t, err)
	assert.Equal(t, []int64{1}, live, "没点名的会话 3 不该出现在 live 里")

	calls := conn.methodCalls(wire.MethodSessionList)
	require.Len(t, calls, 1)
	assert.Equal(t, wire.SessionListParams{ConversationIDs: []string{convOf(1), convOf(2)}}, calls[0].Params)
}

// Given 点名的会话一条都解不出对话身份,When 跑补齐,Then 根本不发清单 —— 空名单在线上
// 的意思是「不收窄」,发出去等于要整台机器的清单。
func TestCatchUpSessions_NoResolvableConversation_DoesNotList(t *testing.T) {
	conn := namingListConn(nil)
	rt := newNamingRuntime(t, conn, func(int64) string { return "" })

	live, err := rt.CatchUpSessions(context.Background(), []int64{1, 2})
	require.NoError(t, err)
	assert.Empty(t, live)
	assert.Empty(t, conn.methodCalls(wire.MethodSessionList))
}

// Given 点名的会话多过一次请求的点名上限(SessionListMaxIDs,超了对端报错而不是截断),
// When 跑补齐,Then 清单分批问、每批不超上限、合起来恰好是全部名单,且后一批里的会话
// 照样被认出来。
func TestCatchUpSessions_MoreThanMaxIDs_ListsInBatches(t *testing.T) {
	n := wire.SessionListMaxIDs + 1
	sids := make([]int64, 0, n)
	for i := 1; i <= n; i++ {
		sids = append(sids, int64(i))
	}
	last := sids[n-1]
	conn := namingListConn([]wire.SessionSummary{
		{ConversationID: convOf(last), LifecycleState: wire.SessionLifecycleRunning},
	})
	rt := newNamingRuntime(t, conn, convOf)

	live, err := rt.CatchUpSessions(context.Background(), sids)
	require.NoError(t, err)
	assert.Equal(t, []int64{last}, live, "最后一批里的会话也得被认出来")

	calls := conn.methodCalls(wire.MethodSessionList)
	require.Len(t, calls, 2)
	var named []string
	for _, c := range calls {
		ids := c.Params.(wire.SessionListParams).ConversationIDs
		assert.LessOrEqual(t, len(ids), wire.SessionListMaxIDs)
		named = append(named, ids...)
	}
	want := make([]string, 0, n)
	for _, sid := range sids {
		want = append(want, convOf(sid))
	}
	assert.Equal(t, want, named)
}

// Given 一条 agentred 回传的会话摘要带着它记下的思考力度,When 客户端解清单,Then 那一格
// 原样落在 wire.SessionSummary 上 —— 浏览器端在列表与重开时显示的就是这一格(spec
// 2026-09-01「跨宿主」)。字段没带时解出来是空串(= 跟随后端配置)。
func TestSummaryFromProto_CarriesReasoningEffort(t *testing.T) {
	got := summaryFromProto(&agentrewire.SessionSummary{
		ConversationId:  "018f4c1a-0000-7000-8000-0000000000b0",
		LifecycleState:  wire.SessionLifecycleIdle,
		ReasoningEffort: "xhigh",
	})
	assert.Equal(t, "xhigh", got.ReasoningEffort)

	withoutEffort := summaryFromProto(&agentrewire.SessionSummary{
		ConversationId: "018f4c1a-0000-7000-8000-0000000000b1",
		LifecycleState: wire.SessionLifecycleIdle,
	})
	assert.Empty(t, withoutEffort.ReasoningEffort)
}

// Given 同上的清单,When 为自己那条会话跑补齐三步,Then attach / pull / pendingWaiters
// 一律点名自己那条对话、省略 origin —— 拉回来的绝不能是别的对端的持久帧。
func TestCatchUpSessions_GivenAnotherPeersConversation_ThenCatchesUpOnlyItsOwn(t *testing.T) {
	const (
		own  int64 = 42
		peer       = "018f4c1a-0000-7000-8000-0000000000b0"
	)
	conn := restartConn([]wire.SessionSummary{
		{ConversationID: convOf(own), LifecycleState: wire.SessionLifecycleRunning, LatestSeq: 3},
		{ConversationID: peer, PeerFingerprint: "peer-B",
			LifecycleState: wire.SessionLifecycleRunning, LatestSeq: 900},
	}, nil)
	rt, _, _ := newRestartRuntime(t, conn, 0)

	_, err := rt.CatchUpSessions(context.Background(), []int64{own})
	require.NoError(t, err)

	for _, method := range []string{
		wire.MethodSessionAttach, wire.MethodSessionPull, wire.MethodSessionPendingWaiters,
	} {
		calls := conn.methodCalls(method)
		require.NotEmpty(t, calls, "%s 必须发出", method)
		for _, c := range calls {
			cid, fp := catchUpRequest(t, c)
			assert.Equal(t, convOf(own), cid)
			assert.Empty(t, fp, "%s 补的是自己那条对话,不得点名别的对端", method)
		}
	}
}

// ── F6:App 重启后的补齐 ────────────────────────────────────────────────────

// Given 桌面 App 退出后重开,本进程内一轮都没有在跑,而 daemon 上这条会话在这段时间
// 里又跑完了一整轮,When 按 exec_device_id 重新连上同一台 daemon 并对它跑补齐三步,
// Then 断连期间产生的通知按序重放,并落成一条**不由用户发起**的轮次交给上层持久化。
//
// 这一条就是本轮的头号用户故事:「退出桌面 App 后下次打开看到这段时间发生的全部
// 内容」。在此之前 catchUpAll 只遍历本进程内在飞的轮次,而 App 刚启动时那个集合必然
// 是空的 —— 补齐一条都不会发起,重放上来的内容也没有任何落点。
func TestCatchUpSessions_NoLiveRun_ReplaysIntoSynthesizedTurn(t *testing.T) {
	durable := []wire.DurableNotification{
		durableEvent(4, "away-a"),
		durableEvent(5, "away-b"),
		durableDone(6, "sonnet"),
	}
	conn := restartConn([]wire.SessionSummary{{
		ConversationID: convOf(rigSessionID),
		LifecycleState: wire.SessionLifecycleIdle,
		LatestSeq:      6,
	}}, durable)
	rt, cursor, _ := newRestartRuntime(t, conn, 3)

	turns := rt.AutonomousTurns(rigSessionID)
	_, err := rt.CatchUpSessions(context.Background(), []int64{rigSessionID})
	require.NoError(t, err)

	at := takeTurn(t, turns)
	assert.Equal(t, TriggerCatchUp, at.Trigger,
		"重放上来的这一轮不是用户发起的,上层要据此把它落成纯 assistant 轮")
	assert.Equal(t, []string{"away-a", "away-b"}, drainTexts(t, at.Events, 2*time.Second))
	assert.Equal(t, "sonnet", at.Result.Model, "终态帧的结果要落在这一轮上")

	assert.Equal(t, []string{
		wire.MethodSessionAttach, wire.MethodSessionPull, wire.MethodSessionPendingWaiters,
	}, conn.catchUpOrder(), "补齐三步的顺序是硬的")
	require.Len(t, conn.methodCalls(wire.MethodSessionList), 1,
		"清单是第一步,每次补齐只问一次(不是每条会话问一次)")

	saved, ok := cursor.lastSaved()
	require.True(t, ok)
	assert.Equal(t, int64(6), saved.Seq, "补齐完游标要推到日志末尾,否则下次开 App 再重放一遍")
}

// Given 补齐把一条会话补完,而 daemon 说它已经空闲(此后不会再有推送),When 补齐返回,
// Then 补齐登记与自主轮镜像一并收摊:轮次流关掉(上层 watcher goroutine 随之退出)、
// liveSessionIDs 不再含它、hasLiveRun 归假。
//
// 不收摊的代价按会话数累加,且到进程退出都不还:
//   - tracked 只在 failSession 删,于是 hasLiveRun() 永远为真 —— 此后每次断连都要为
//     早就结束的会话跑完整退避 + 重接管;
//   - autoSessions 条目只由 closeAllAutoSessions 关,于是每条补齐过的会话留下一个
//     常驻 goroutine,还撑大 liveSessionIDs(),让之后每次重连把它们全部重新接管。
func TestCatchUpSessions_FinishedSession_ReleasesTrackingAndWatcher(t *testing.T) {
	durable := []wire.DurableNotification{
		durableEvent(4, "away-a"),
		durableDone(5, "sonnet"),
	}
	conn := restartConn([]wire.SessionSummary{{
		ConversationID: convOf(rigSessionID),
		LifecycleState: wire.SessionLifecycleIdle,
		LatestSeq:      5,
	}}, durable)
	rt, _, _ := newRestartRuntime(t, conn, 3)

	turns := rt.AutonomousTurns(rigSessionID)
	live, err := rt.CatchUpSessions(context.Background(), []int64{rigSessionID})
	require.NoError(t, err)
	require.Empty(t, live)

	at := takeTurn(t, turns)
	assert.Equal(t, []string{"away-a"}, drainTexts(t, at.Events, 2*time.Second),
		"收摊不能吃掉补齐到的内容")

	select {
	case _, ok := <-turns:
		assert.False(t, ok, "轮次流必须关掉,上层的 watcher goroutine 才收得了工")
	case <-time.After(2 * time.Second):
		t.Fatal("轮次流没关:每条补齐过的会话都留下一个常驻 goroutine")
	}
	assert.Empty(t, rt.liveSessionIDs(),
		"补完就结束的会话不该再进重连接管的名单")
	assert.False(t, rt.hasLiveRun(),
		"手上一轮都没有了:再断连不值得重连,否则会借回一条谁也不会归还的连接")
}

// Given daemon 说这条会话还在跑,When 补齐跑完,Then 登记与镜像都留着 —— 它接下来的
// 推送要落在这里,断一次线也必须重连接回去。收摊只针对已经结束的那些。
func TestCatchUpSessions_StillRunningSession_KeepsTrackingForReconnect(t *testing.T) {
	conn := restartConn([]wire.SessionSummary{{
		ConversationID: convOf(rigSessionID),
		LifecycleState: wire.SessionLifecycleRunning,
		LatestSeq:      3,
	}}, nil)
	rt, _, _ := newRestartRuntime(t, conn, 3)

	turns := rt.AutonomousTurns(rigSessionID)
	live, err := rt.CatchUpSessions(context.Background(), []int64{rigSessionID})
	require.NoError(t, err)
	assert.Equal(t, []int64{rigSessionID}, live)

	select {
	case _, ok := <-turns:
		t.Fatalf("还在跑的会话不能收摊(closed=%v):它接下来的推送就没有落点了", !ok)
	case <-time.After(50 * time.Millisecond):
	}
	assert.Equal(t, []int64{rigSessionID}, rt.liveSessionIDs())
	assert.True(t, rt.hasLiveRun())
}

// Given daemon 交回的会话清单里,一条会话的最新 seq 与本地游标相等(断连期间它什么
// 都没产生),另一条落下了一大段,而本地还认得第三条根本不在这台 daemon 上,
// When 跑补齐,Then 只有真正落下内容的那条才发起 attach + pull。
//
// 清单交回的 SessionSummary 在此之前被整个丢掉。它的用处正是这个:重启后本地可能有
// 几十条会话记着同一台 daemon,逐条 attach + pull 是几十次白跑的往返,而清单一次
// 就把「谁落下了内容」问清楚了;不在清单里的那条更是连 attach 都不该发 —— 它要么
// 已被 daemon 的重启清扫掉,要么压根属于别的对端。
func TestCatchUpSessions_SessionListDecidesWhoNeedsPulling(t *testing.T) {
	const (
		idleQuiet int64 = 42 // 空闲且已追平:一次往返都不必花
		liveQuiet int64 = 43 // 已追平,但还在跑:必须接管,否则它接下来的通知没有推送目标
		behind    int64 = 44 // 落下了一整段
		unknown   int64 = 45 // 本地还认得,daemon 上已经没有了
	)
	conn := restartConn([]wire.SessionSummary{
		{ConversationID: convOf(idleQuiet), LifecycleState: wire.SessionLifecycleIdle, LatestSeq: 3},
		{ConversationID: convOf(liveQuiet), LifecycleState: wire.SessionLifecycleRunning, LatestSeq: 3},
		{ConversationID: convOf(behind), LifecycleState: wire.SessionLifecycleIdle, LatestSeq: 9},
	}, nil)
	rt, _, _ := newRestartRuntime(t, conn, 3)

	live, err := rt.CatchUpSessions(context.Background(),
		[]int64{idleQuiet, liveQuiet, behind, unknown})
	require.NoError(t, err)
	assert.Equal(t, []int64{liveQuiet}, live,
		"交回的 live 只含 daemon 说还在跑的那条 —— 调用方据它判断本地哪些 running 行是重启遗孤")

	calls := conn.methodCalls(wire.MethodSessionAttach)
	attached := make([]string, 0, len(calls))
	for _, c := range calls {
		attached = append(attached, c.Params.(wire.SessionAttachParams).ConversationID)
	}
	assert.Equal(t, []string{convOf(liveQuiet), convOf(behind)}, attached,
		"空闲且追平的会话与不在清单里的会话都不该发 attach;还在跑的必须接管推送流")
}

// Given 一段补齐正在写进合成轮,When 重放到一条 autonomousTurn.started(daemon 在
// 那之后自主起了新的一轮),Then 先把手上这一轮收尾再开新的。
//
// 这是 F2 留下的第二个缺口:handleAutonomousTurnStarted 无条件覆盖 a.cur。旧的那轮
// events 因此永远关不掉 —— 上层 driveAutonomousTurn 卡在 `for ev := range at.Events`
// 上不返回,它那条 assistant 消息永久停在 running,界面上就是一张永远转圈的卡片,
// 旁边又多出一张新卡片。App 重启后「回放一整段历史」变成常态,这一幕随之从边角变成
// 常见路径。
func TestAutonomousTurnStarted_ClosesTheOpenTurnFirst(t *testing.T) {
	conn := newFakeConn()
	rt, _, _ := newRestartRuntime(t, conn, 0)
	turns := rt.AutonomousTurns(rigSessionID)

	// 一条带 seq、却不属于本进程任何在飞轮次的事件 —— 它开出一轮合成轮。
	conn.deliver(t, wire.NotifyEvent, wire.EventFrame{ConversationID: convOf(rigSessionID), Event: agentruntime.TextDelta{Text: "replayed"}, Seq: 1})
	first := takeTurn(t, turns)

	conn.deliver(t, wire.NotifyAutonomousTurnStarted, wire.AutonomousTurnStartedFrame{
		ConversationID: convOf(rigSessionID), Trigger: "background_task", Seq: 2,
	})
	second := takeTurn(t, turns)

	assert.Equal(t, []string{"replayed"}, drainTexts(t, first.Events, 2*time.Second),
		"手上那一轮必须被收尾,否则它的消费方永远不返回")
	assert.Equal(t, "background_task", second.Trigger)
	assert.NotEqual(t, TriggerCatchUp, second.Trigger)
}

// Given daemon 那边游标之后的那截尾巴已经不在了(agentred 自己不再回收日志 —— 规格
// 2026-08-18 决策 8 —— 但库可能被从外部恢复或截断),When 客户端回来补齐,
// Then 按 daemon 交回的「现存最老 seq」把游标复位,现存的那段照常重放进转录。
//
// 不复位的后果不是「少几条」而是这条会话就此静默冻住:每一页的第一条都比 游标+1 大,
// 被 dispatchNotification 判成跳号丢弃并触发补洞拉取,补洞又原样拉回同一页 —— 游标
// 永远停在那个已经不存在的位置,此后连实时通知也全被当成跳号,没有错误、没有跳号,
// 会话就是再也不出字(与 8496c291 修的越界冻结同类)。
func TestCatchUpSessions_ReclaimedPrefix_ResetsCursorInsteadOfFreezing(t *testing.T) {
	// 日志曾经是 seq 1..11,留存回收掉了 10 以下的前缀:现存最老的一行是 10。
	durable := []wire.DurableNotification{
		durableEvent(10, "survivor"),
		durableDone(11, "sonnet"),
	}
	conn := restartConn([]wire.SessionSummary{{
		ConversationID: convOf(rigSessionID),
		LifecycleState: wire.SessionLifecycleIdle,
		LatestSeq:      11,
	}}, durable)
	// 游标停在 7:那之后的 8、9 已经随留存窗口一起没了。
	rt, cursor, _ := newRestartRuntime(t, conn, 7)

	turns := rt.AutonomousTurns(rigSessionID)
	_, err := rt.CatchUpSessions(context.Background(), []int64{rigSessionID})
	require.NoError(t, err)

	at := takeTurn(t, turns)
	assert.Equal(t, []string{"survivor"}, drainTexts(t, at.Events, 2*time.Second),
		"回收掉的那截拿不回来了,但**现存**的那段必须照常进转录")

	saved, ok := cursor.lastSaved()
	require.True(t, ok)
	assert.Equal(t, int64(11), saved.Seq,
		"游标要推到日志末尾,否则下一条实时通知仍会被判成跳号,会话继续冻着")
}

// Given 留存回收恰好跑在 daemon 为这一页读下界与读行之间(下界还是回收前的那个,页里
// 却只剩回收之后存活的那截),When 客户端按偏低的下界复位后重放这一页,
// Then 存活的那段照常交付、游标推到页尾 —— 而不是带着 oldest-1 的游标收工、等下一条
// 实时帧再触发一次补洞。
//
// 终态会话上没有「下一条实时帧」:那一页不补回来,这段转录就要等到用户下次开新一轮才
// 露面(而开新一轮时它又会以「已结束轮次」的身份被分走)。
func TestCatchUpSessions_PageAboveAStaleFloor_StillReplaysTheSurvivors(t *testing.T) {
	// 日志此刻只剩 30、31:下界读到的却还是回收前的 10。
	durable := []wire.DurableNotification{
		durableEvent(30, "survivor"),
		durableDone(31, "sonnet"),
	}
	var pulls atomic.Int64
	conn := newFakeConn()
	conn.script(func(method string, params, result any) error {
		switch method {
		case wire.MethodSessionList:
			*(result.(*wire.SessionListResult)) = wire.SessionListResult{Sessions: []wire.SessionSummary{{
				ConversationID: convOf(rigSessionID), LifecycleState: wire.SessionLifecycleIdle, LatestSeq: 31,
			}}}
		case wire.MethodSessionAttach:
			*(result.(*wire.SessionAttachResult)) = wire.SessionAttachResult{
				ConversationID: convOf(rigSessionID), LifecycleState: wire.SessionLifecycleIdle, LatestSeq: 31,
			}
		case wire.MethodSessionPull:
			p := params.(wire.SessionPullParams)
			out := wire.SessionPullResult{Cursor: p.Cursor}
			// 第一页交出回收**之前**的下界(daemon 先读它,回收随后才跑)。
			out.OldestSeq = 30
			if pulls.Add(1) == 1 {
				out.OldestSeq = 10
			}
			for _, n := range durable {
				if n.Seq > p.Cursor {
					out.Notifications = append(out.Notifications, n)
					out.Cursor = n.Seq
				}
			}
			*(result.(*wire.SessionPullResult)) = out
		case wire.MethodSessionPendingWaiters:
			*(result.(*wire.SessionPendingWaitersResult)) = wire.SessionPendingWaitersResult{}
		}
		return nil
	})
	rt, cursor, _ := newRestartRuntime(t, conn, 7)

	turns := rt.AutonomousTurns(rigSessionID)
	_, err := rt.CatchUpSessions(context.Background(), []int64{rigSessionID})
	require.NoError(t, err)

	at := takeTurn(t, turns)
	assert.Equal(t, []string{"survivor"}, drainTexts(t, at.Events, 2*time.Second),
		"下界偏低不能让存活的那截交付不出去")

	saved, ok := cursor.lastSaved()
	require.True(t, ok)
	assert.Equal(t, int64(31), saved.Seq, "游标要推到日志末尾,否则下次还是从洞里开始")
}

// Given 桌面端离线期间 agentred 把游标之后的那个帧位置原地改写了(帧账本每个位置只留
// 最大的号、号永不复用,于是旧号 4 成了永久空洞,改写后的内容拿到 5),
// When App 重开后补齐,Then 拉回来的这一页照常按序交付,游标越过空洞停在页尾。
//
// 页里的号跳过 4 并不说明缺了什么:Pull 按序列出游标之后**全部**现存帧,4 不在页里就是
// 它已不属于任何现存帧。把它当跳号丢掉,这一页一条也交付不出去 —— agentred 的终态
// 再也写不回桌面(R6:游标停在 7,拉回来的第一条是 9)。
func TestCatchUpSessions_GivenTheFirstSeqAfterTheCursorWasRenumbered_ThenThePageIsReplayed(t *testing.T) {
	durable := []wire.DurableNotification{
		// 桌面端已经持有的那一帧:agentred 从不回收转录,现存最老的号因此在游标之下。
		durableEvent(3, "already-held"),
		durableEvent(5, "rewritten"),
		durableDone(6, "sonnet"),
	}
	conn := restartConn([]wire.SessionSummary{{
		ConversationID: convOf(rigSessionID),
		LifecycleState: wire.SessionLifecycleIdle,
		LatestSeq:      6,
	}}, durable)
	rt, cursor, _ := newRestartRuntime(t, conn, 3)

	turns := rt.AutonomousTurns(rigSessionID)
	_, err := rt.CatchUpSessions(context.Background(), []int64{rigSessionID})
	require.NoError(t, err)

	at := takeTurn(t, turns)
	assert.Equal(t, []string{"rewritten"}, drainTexts(t, at.Events, 2*time.Second),
		"空洞之后的现存帧必须交付,已持有的那一帧不得再交一次")
	assert.Equal(t, "sonnet", at.Result.Model, "终态帧同样要写回")

	saved, ok := cursor.lastSaved()
	require.True(t, ok)
	assert.Equal(t, int64(6), saved.Seq, "游标要越过空洞停在页尾,否则下次开 App 还卡在洞前")
}

// Given 游标之后的一页里只有本客户端映射不出来的通知,且号本身也跳过了一格,
// When 补齐,Then 这些通知照样各占一格,游标停在页尾。
//
// 停在页尾之前的后果是这条会话此后每次补齐都拉回同一页、一条也推不动。
func TestCatchUpSessions_GivenAPageOfOnlyUnmappableFrames_ThenTheCursorReachesItsTail(t *testing.T) {
	unknown := func(seq int64) wire.DurableNotification {
		return wire.DurableNotification{Seq: seq, Method: "runtime.somethingTheClientDoesNotKnow",
			Params: json.RawMessage(`{"sessionId":42}`)}
	}
	conn := restartConn([]wire.SessionSummary{{
		ConversationID: convOf(rigSessionID),
		LifecycleState: wire.SessionLifecycleIdle,
		LatestSeq:      6,
	}}, []wire.DurableNotification{durableEvent(3, "already-held"), unknown(4), unknown(6)})
	rt, cursor, _ := newRestartRuntime(t, conn, 3)

	_, err := rt.CatchUpSessions(context.Background(), []int64{rigSessionID})
	require.NoError(t, err)

	saved, ok := cursor.lastSaved()
	require.True(t, ok)
	assert.Equal(t, int64(6), saved.Seq, "映射不出来的通知也要占掉它那一格,连同页里跳过的号")
}

// Given daemon 进程在桌面端离线期间重启过,把这条会话按 R10 标成了中断态,
// When App 重开后补齐,Then 中断前的历史仍然补回来,但不发 attach(已经没有推送流可
// 接管),补完把会话按**被打断**收尾。
//
// 规格对中断态的要求是「历史可读、不可续跑」:只标终态而不补历史,用户丢的正是
// daemon 挂掉之前那一段——恰恰是最需要看到的那段。终止理由用 ErrRunInterrupted 而不
// 是 ErrDaemonDisconnected:连接明明是通的,说「连不上了」是错的(R15 要求这两种情形
// 由文案区分,而文案的唯一依据就是这个哨兵)。
func TestCatchUpSessions_InterruptedSession_ReadsHistoryThenEndsAsInterrupted(t *testing.T) {
	conn := restartConn([]wire.SessionSummary{{
		ConversationID: convOf(rigSessionID),
		LifecycleState: wire.SessionLifecycleInterrupted,
		LatestSeq:      5,
	}}, []wire.DurableNotification{
		durableEvent(4, "before-the-crash"),
		durableEvent(5, "and-then-nothing"),
	})
	rt, _, obs := newRestartRuntime(t, conn, 3)

	turns := rt.AutonomousTurns(rigSessionID)
	_, err := rt.CatchUpSessions(context.Background(), []int64{rigSessionID})
	require.NoError(t, err)

	assert.Empty(t, conn.methodCalls(wire.MethodSessionAttach),
		"中断态会话没有推送流可接管")
	assert.NotEmpty(t, conn.methodCalls(wire.MethodSessionPull), "中断前的历史仍要补回来")

	at := takeTurn(t, turns)
	assert.Equal(t, []string{"before-the-crash", "and-then-nothing"},
		drainTexts(t, at.Events, 2*time.Second))
	require.ErrorIs(t, at.Result.StopErr, ErrRunInterrupted,
		"「被打断」与「连不上了」必须分得开 —— 文案的唯一依据就是这个哨兵")

	states := obs.states(rigSessionID)
	require.NotEmpty(t, states)
	assert.Equal(t, ConnStateLost, states[len(states)-1].State)
}
