package handlers_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/handlers/mock_handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

func durableNotification(t *testing.T, method string, params any) *agentrewire.RpcNotification {
	t.Helper()
	notification, err := protowire.WireNotificationToProto(method, params)
	require.NoError(t, err)
	return notification
}

func textDeltaFrame(t *testing.T, conversationID string, text string) wire.EventFrame {
	t.Helper()
	event := agentruntime.TextDelta{Text: text}
	return wire.EventFrame{ConversationID: conversationID, Event: event}
}

// setupCatchupTest 组装重连补齐这一族 handler:会话清单 / 增量拉取 / 待决策查询 /
// 显式接管。两个存储端口用 mockgen 注入,backend runtime 用测试替身。
func setupCatchupTest(t *testing.T, rt agentruntime.Runtime) (
	context.Context,
	*mock_handlers.MockSessionQueryPort,
	*mock_handlers.MockDurableFrameReaderPort,
	*handlers.SessionCatchupHandlers,
) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	sessions := mock_handlers.NewMockSessionQueryPort(ctrl)
	durable := mock_handlers.NewMockDurableFrameReaderPort(ctrl)
	h := handlers.NewSessionCatchupHandlers(handlers.SessionCatchupDeps{
		Sessions:      sessions,
		DurableFrames: durable,
		RuntimeFor: func(_ engine_profile_entity.BackendType) agentruntime.Runtime {
			return rt
		},
	})
	return context.Background(), sessions, durable, h
}

// ── 会话清单 ────────────────────────────────────────────────────────────────

// TestSessionCatchup_List_ReportsLatestSeqFromTheDurableFrames 覆盖清单的「最新 seq」:
// 它取自帧编号台账(DurableFrameReaderPort.LatestSeqs),会话表上没有这一格。
// 一帧持久帧都还没有的会话报 0。
func TestSessionCatchup_List_ReportsLatestSeqFromTheDurableFrames(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 0, 0).Return([]handlers.SessionRecord{
		{PeerSessionID: convID(1), AgentID: 7, Cwd: "/work", BackendType: "claudecode", LifecycleState: wire.SessionLifecycleRunning},
		{PeerSessionID: convID(2), AgentID: 8, Cwd: "/other", BackendType: "codex", LifecycleState: wire.SessionLifecycleIdle},
	}, nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), gomock.Any()).Return(map[string]int64{convID(1): 42}, nil)

	got, err := h.List(ctx, &agentrewire.SessionListRequest{})
	require.NoError(t, err)
	require.Len(t, got.Sessions, 2)

	assert.Equal(t, convID(1), got.Sessions[0].ConversationId)
	assert.Equal(t, int64(7), got.Sessions[0].AgentId)
	assert.Equal(t, "/work", got.Sessions[0].Cwd)
	assert.Equal(t, "claudecode", got.Sessions[0].BackendType)
	assert.Equal(t, wire.SessionLifecycleRunning, got.Sessions[0].LifecycleState)
	assert.Equal(t, int64(42), got.Sessions[0].LatestSeq)

	assert.Equal(t, convID(2), got.Sessions[1].ConversationId)
	assert.Zero(t, got.Sessions[1].LatestSeq, "还没发过通知的会话报 0")
}

// TestSessionCatchup_List_ComputesLatestSeqsOnlyForThePage 覆盖要求 8:一次分页请求
// 只对**返回页内的**会话求最新 seq,而不是这个对端全部会话。此前的 LatestSeqByPeer
// 会把这个对端重新 ListByPeer 一遍(offset=0/limit=0 = 全表)再逐条投影整段转录求
// seq —— 与请求的 limit 完全无关,是清单分页时最大的一次白读。端口上已经没有
// LatestSeqByPeer;逐行的 LatestSeq 在严格 mock 上没有期望,调用到即失败,天然钉死
// 「只有这一次调用、只带这一页」。
func TestSessionCatchup_List_ComputesLatestSeqsOnlyForThePage(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	page := []handlers.SessionRecord{
		{PeerSessionID: convID(1), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleIdle},
		{PeerSessionID: convID(2), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleIdle},
	}
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 0, 2).Return(page, nil)
	sessions.EXPECT().Count(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}).Return(int64(5), nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), page).Times(1).Return(map[string]int64{convID(1): 3, convID(2): 4}, nil)

	got, err := h.List(ctx, &agentrewire.SessionListRequest{Limit: 2})
	require.NoError(t, err)
	require.Len(t, got.Sessions, 2)
	assert.Equal(t, int64(3), got.Sessions[0].LatestSeq)
	assert.Equal(t, int64(4), got.Sessions[1].LatestSeq)
	assert.Equal(t, int64(5), got.Total, "总数仍是全量,只是求 seq 的这一步不再读全量")
}

// TestSessionCatchup_List_LatestSeqsFailurePropagates 覆盖失败路径:求最新 seq 失败时
// 必须整份清单报错,不能悄悄回落成 0 —— 那会让客户端把还在追的会话看成从没发过消息。
func TestSessionCatchup_List_LatestSeqsFailurePropagates(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	rows := []handlers.SessionRecord{
		{PeerSessionID: convID(1), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleIdle},
	}
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 0, 0).Return(rows, nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), rows).Return(nil, errors.New("disk I/O error"))

	_, err := h.List(ctx, &agentrewire.SessionListRequest{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "disk I/O error")
}

// accountWideSessionQuery 在 mockgen 生成的 SessionQueryPort mock 之上叠加
// ListAll / CountAll —— List 的账号级分支靠一次匿名接口断言认出「这个 Sessions
// 端口也支持账号级列出」(session_catchup.go),mockgen 只按显式声明的
// SessionQueryPort 生成,断言不到这两个方法。
type accountWideSessionQuery struct {
	*mock_handlers.MockSessionQueryPort
	rows  []handlers.SessionRecord
	total int64
}

func (s *accountWideSessionQuery) ListAll(context.Context, handlers.SessionListFilter, int, int) ([]handlers.SessionRecord, error) {
	return s.rows, nil
}

func (s *accountWideSessionQuery) CountAll(context.Context, handlers.SessionListFilter) (int64, error) {
	return s.total, nil
}

// memFrameConnPair 是一对进程内直连的 protorpc.FrameConn,只为下面的
// accountConnContext 搭一条真连接:hasLoggedInAccount 读的是
// connection.FromContext(ctx),那把钥匙只在 protorpc.Conn 真正派发过一次入站请求
// 之后才挂在 ctx 上,mock 或裸 context.Background() 都装不出来。
type memFrameConn struct {
	in, out chan []byte
	done    chan struct{}
	once    *sync.Once
}

func newMemFrameConnPair() (*memFrameConn, *memFrameConn) {
	a, b := make(chan []byte, 8), make(chan []byte, 8)
	done := make(chan struct{})
	once := &sync.Once{}
	return &memFrameConn{in: a, out: b, done: done, once: once}, &memFrameConn{in: b, out: a, done: done, once: once}
}

func (p *memFrameConn) ReadFrame() ([]byte, error) {
	select {
	case b := <-p.in:
		return b, nil
	case <-p.done:
		return nil, io.EOF
	}
}

func (p *memFrameConn) WriteFrame(b []byte) error {
	select {
	case p.out <- append([]byte(nil), b...):
		return nil
	case <-p.done:
		return io.EOF
	}
}

func (p *memFrameConn) Close() error          { p.once.Do(func() { close(p.done) }); return nil }
func (p *memFrameConn) Done() <-chan struct{} { return p.done }

// accountConnContext 建一对进程内直连的 protorpc.Conn,在服务端那条上盖一个已登录
// 账号的 AuthState,发一次探针请求把服务端真正派发时的 ctx 捞出来 ——
// connection.FromContext(ctx) 只在这个 ctx 上才认得出这条连接。
func accountConnContext(t *testing.T, accountID string) context.Context {
	t.Helper()
	clientTransport, serverTransport := newMemFrameConnPair()
	const probeMethodID = 0x7000_0001
	captured := make(chan context.Context, 1)
	registry := protorpc.NewRegistry()
	protorpc.RegisterMethod(registry, probeMethodID,
		func() *agentrewire.Empty { return &agentrewire.Empty{} },
		func(ctx context.Context, _ *agentrewire.Empty) (*agentrewire.Empty, error) {
			captured <- ctx
			return &agentrewire.Empty{}, nil
		})
	client := protorpc.NewConn(clientTransport, protorpc.NewRegistry())
	server := protorpc.NewConn(serverTransport, registry)
	server.SetAuth(protorpc.AuthState{Authenticated: true, DeviceFingerprint: "fp-account-wide", AccountID: accountID})
	go client.Serve(context.Background())
	go server.Serve(context.Background())
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })

	_, err := protorpc.CallMethod(context.Background(), client, probeMethodID,
		&agentrewire.Empty{}, func() *agentrewire.Empty { return &agentrewire.Empty{} })
	require.NoError(t, err)
	return <-captured
}

// TestSessionCatchup_List_AccountWide_ComputesLatestSeqsOnlyForThePage 覆盖账号级
// 分支同一条纪律(要求 8):此前 accountWide 分支在循环里逐行现叫 LatestSeq,条数
// 与本页大小成正比但仍是 N 次调用;重构后两个分支统一走一次 LatestSeqs、只带这一页。
func TestSessionCatchup_List_AccountWide_ComputesLatestSeqsOnlyForThePage(t *testing.T) {
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	sessions := &accountWideSessionQuery{MockSessionQueryPort: mock_handlers.NewMockSessionQueryPort(ctrl)}
	durable := mock_handlers.NewMockDurableFrameReaderPort(ctrl)
	h := handlers.NewSessionCatchupHandlers(handlers.SessionCatchupDeps{
		Sessions:          sessions,
		DurableFrames:     durable,
		LoggedInAccountID: func() string { return "acct-1" },
	})

	page := []handlers.SessionRecord{
		{PeerSessionID: convID(1), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleIdle},
		{PeerSessionID: convID(2), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleIdle},
	}
	sessions.rows, sessions.total = page, 5
	// 逐行的 LatestSeq 在严格 mock 上没有期望,调用到即失败 —— 只准这一次、
	// 只带这一页。
	durable.EXPECT().LatestSeqs(gomock.Any(), page).Times(1).Return(map[string]int64{convID(1): 3, convID(2): 4}, nil)

	got, err := h.List(accountConnContext(t, "acct-1"), &agentrewire.SessionListRequest{Limit: 2})
	require.NoError(t, err)
	require.Len(t, got.Sessions, 2)
	assert.Equal(t, int64(3), got.Sessions[0].LatestSeq)
	assert.Equal(t, int64(4), got.Sessions[1].LatestSeq)
	assert.Equal(t, int64(5), got.Total)
}

// TestSessionCatchup_List_ReturnsTitleAgentSyncIDAndProviderSessionID 覆盖 R7 + 决策 8
// 的回传:daemon 落库的标题、Agent 同步标识与 provider_session_id 随 session.list 回到
// 客户端;字段没报时如实留空(空串,不猜、不填占位名)。
func TestSessionCatchup_List_ReturnsTitleAgentSyncIDAndProviderSessionID(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 0, 0).Return([]handlers.SessionRecord{
		{PeerSessionID: convID(1), AgentID: 7, Cwd: "/work", BackendType: "claudecode",
			LifecycleState:    wire.SessionLifecycleRunning,
			Title:             "fix the bug",
			AgentSyncID:       "01HXsync000000000000000000",
			ProviderSessionID: "claude-abc123",
		},
		// 这三个字段从没落过库:如实留空。
		{PeerSessionID: convID(2), AgentID: 8, Cwd: "/other", BackendType: "codex", LifecycleState: wire.SessionLifecycleIdle},
	}, nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), gomock.Any()).Return(nil, nil)

	got, err := h.List(ctx, &agentrewire.SessionListRequest{})
	require.NoError(t, err)
	require.Len(t, got.Sessions, 2)

	assert.Equal(t, "fix the bug", got.Sessions[0].Title)
	assert.Equal(t, "01HXsync000000000000000000", got.Sessions[0].AgentSyncId)
	assert.Equal(t, "claude-abc123", got.Sessions[0].ProviderSessionId)

	assert.Empty(t, got.Sessions[1].Title, "没报标题时 session.list 如实留空")
	assert.Empty(t, got.Sessions[1].AgentSyncId, "没报 Agent 同步标识时 session.list 如实留空")
	assert.Empty(t, got.Sessions[1].ProviderSessionId, "没报 provider_session_id 时 session.list 如实留空")
}

// TestSessionCatchup_List_ReportsLastActivity 覆盖 R5 的「最后活动时间」:会话行的
// updated_at 随 session.list 回传,客户端据此在列表行上显示最后活动时间。没有它,
// R5 要求的四项里就少一项,而 R13 的「机器 · 时间」只能退回到别的时间来源。
func TestSessionCatchup_List_ReportsLastActivity(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 0, 0).Return([]handlers.SessionRecord{
		{PeerSessionID: convID(1), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleRunning,
			LastMessageAt: 1754800000000},
		// daemon 没记过活动时间:如实留 0,由客户端表达为「未知」而不是猜一个。
		{PeerSessionID: convID(2), BackendType: "codex", LifecycleState: wire.SessionLifecycleIdle},
	}, nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), gomock.Any()).Return(nil, nil)

	got, err := h.List(ctx, &agentrewire.SessionListRequest{})
	require.NoError(t, err)
	require.Len(t, got.Sessions, 2)
	assert.Equal(t, int64(1754800000000), got.Sessions[0].LastMessageAt)
	assert.Zero(t, got.Sessions[1].LastMessageAt, "没有活动时间的会话如实留 0")
}

// TestSessionCatchup_List_WaitingForInputIsOverlaidLive 覆盖 R11:「是否正在等待
// 输入」由实时 waiter 状态叠加计算,永不落库 —— 落库的标志会活过 daemon 重启,变成
// 一个没人能回答的问题。同一份会话行,backend 有阻塞 waiter 时为真,没有时为假。
func TestSessionCatchup_List_WaitingForInputIsOverlaidLive(t *testing.T) {
	blocked := &fullRT{pendingWaiters: agentruntime.WaiterSnapshot{
		ToolPermissions: []agentruntime.PendingToolPermission{{RequestID: "p-1", ToolName: "Bash"}},
	}}
	rows := []handlers.SessionRecord{
		{PeerSessionID: convID(1), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleRunning},
	}

	ctx, sessions, durable, h := setupCatchupTest(t, blocked)
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 0, 0).Return(rows, nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), gomock.Any()).Return(nil, nil)
	got, err := h.List(ctx, &agentrewire.SessionListRequest{})
	require.NoError(t, err)
	require.Len(t, got.Sessions, 1)
	assert.True(t, got.Sessions[0].WaitingForInput, "backend 有阻塞 waiter 时清单必须报正在等待输入")

	// 同一份会话行,backend 此刻没有任何 waiter → 必须报 false。
	ctx2, sessions2, journal2, h2 := setupCatchupTest(t, &fullRT{})
	sessions2.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 0, 0).Return(rows, nil)
	journal2.EXPECT().LatestSeqs(gomock.Any(), gomock.Any()).Return(nil, nil)
	got2, err := h2.List(ctx2, &agentrewire.SessionListRequest{})
	require.NoError(t, err)
	require.Len(t, got2.Sessions, 1)
	assert.False(t, got2.Sessions[0].WaitingForInput)
}

// TestSessionCatchup_List_BackendWithoutApprovalProtocol_NotWaiting 覆盖 R7 的
// 回落:未实现审批协议的 backend(WaiterLister 断言失败)在清单里报「不在等待」,
// 而不是让整个清单查询报错 —— 一个 backend 不支持枚举不该让客户端连清单都拿不到。
func TestSessionCatchup_List_BackendWithoutApprovalProtocol_NotWaiting(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 0, 0).Return([]handlers.SessionRecord{
		{PeerSessionID: convID(1), BackendType: "unknown", LifecycleState: wire.SessionLifecycleRunning},
	}, nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), gomock.Any()).Return(nil, nil)

	got, err := h.List(ctx, &agentrewire.SessionListRequest{})
	require.NoError(t, err)
	require.Len(t, got.Sessions, 1)
	assert.False(t, got.Sessions[0].WaitingForInput)
}

// TestSessionCatchup_List_SkipsRowsWithAnUnparseableSessionID 覆盖坏行:会话 id 是
// 客户端的本地自增主键,解不出数字说明那一行不是本协议写的(手改过的库 / 未来格式)。
// 跳过它而不是让整份清单失败 —— 一条坏行不该让客户端连自己其余的会话都看不到。
func TestSessionCatchup_List_SkipsRowsWithAnUnparseableSessionID(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 0, 0).Return([]handlers.SessionRecord{
		{PeerSessionID: "not-a-number", LifecycleState: wire.SessionLifecycleIdle},
		{PeerSessionID: convID(2), LifecycleState: wire.SessionLifecycleIdle},
	}, nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), gomock.Any()).Return(nil, nil)

	got, err := h.List(ctx, &agentrewire.SessionListRequest{})
	require.NoError(t, err)
	require.Len(t, got.Sessions, 1)
	assert.Equal(t, convID(2), got.Sessions[0].ConversationId)
}

// TestSessionCatchup_List_PagesAndReportsTheTotal 覆盖分页应答:带 limit 的调用只拿
// 一页,并把「一共多少条」与「怎么接着翻」一并说出来 —— 调用方(web 控制台的机器轴)
// 要拿总数写「查看全部 N」,拿游标翻下一页。
func TestSessionCatchup_List_PagesAndReportsTheTotal(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 0, 2).Return([]handlers.SessionRecord{
		{PeerSessionID: convID(1), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleIdle},
		{PeerSessionID: convID(2), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleIdle},
	}, nil)
	sessions.EXPECT().Count(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}).Return(int64(44), nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), gomock.Any()).Return(nil, nil)

	got, err := h.List(ctx, &agentrewire.SessionListRequest{Limit: 2})
	require.NoError(t, err)
	require.Len(t, got.Sessions, 2)
	assert.Equal(t, int64(44), got.Total)
	assert.True(t, got.HasMore)
	assert.Equal(t, wire.EncodeSessionListCursor(2), got.Cursor)
}

// TestSessionCatchup_List_ContinuesFromTheCursor 覆盖续翻:游标解成偏移量下推到存储,
// 而不是取回整份再在内存里切 —— 后者正是分页要消灭的那件事。翻到底时不再给游标。
func TestSessionCatchup_List_ContinuesFromTheCursor(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 2, 2).Return([]handlers.SessionRecord{
		{PeerSessionID: convID(3), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleIdle},
	}, nil)
	sessions.EXPECT().Count(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}).Return(int64(3), nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), gomock.Any()).Return(nil, nil)

	got, err := h.List(ctx, &agentrewire.SessionListRequest{Limit: 2, Cursor: wire.EncodeSessionListCursor(2)})
	require.NoError(t, err)
	require.Len(t, got.Sessions, 1)
	assert.False(t, got.HasMore)
	assert.Empty(t, got.Cursor, "最后一页不该再给游标")
}

// TestSessionCatchup_List_UnpagedStillAnswersEverything 覆盖不分页那一档:不带
// limit 的调用照旧拿整份,总数就是这一份的条数,且**不多发一次 COUNT** —— 整份已经
// 在手里,再数一遍库是白读。
func TestSessionCatchup_List_UnpagedStillAnswersEverything(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 0, 0).Return([]handlers.SessionRecord{
		{PeerSessionID: convID(1), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleIdle},
	}, nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), gomock.Any()).Return(nil, nil)

	got, err := h.List(ctx, &agentrewire.SessionListRequest{})
	require.NoError(t, err)
	require.Len(t, got.Sessions, 1)
	assert.Equal(t, int64(1), got.Total)
	assert.False(t, got.HasMore)
	assert.Empty(t, got.Cursor)
}

// TestSessionCatchup_List_RejectsABadCursor 覆盖坏游标:当场拒绝而不是从头开始 ——
// 悄悄回到第一页会让弹层重复列出前几条,看起来像会话被复制了。
func TestSessionCatchup_List_RejectsABadCursor(t *testing.T) {
	ctx, _, _, h := setupCatchupTest(t, bareRT{})

	_, err := h.List(ctx, &agentrewire.SessionListRequest{Limit: 2, Cursor: "nonsense"})
	assert.Error(t, err)
}

// ── 会话计数 ────────────────────────────────────────────────────────────────
//
// 设备卡片要的是三个数(有多少条 / 在跑几条 / 几条在等你),此前它是把整台机器的
// session.list 拉过去在浏览器里数出来的 —— 为三个数搬一台机器的摘要。

// TestSessionCatchup_Counts_AnswersWithoutListingEverything 覆盖计数不走清单:
// 总数走 COUNT,运行中那几条按生命周期取(本来就是小集合),「在等你」在这几条上现问
// backend —— 全程没有一次整份读取。
func TestSessionCatchup_Counts_AnswersWithoutListingEverything(t *testing.T) {
	blocked := &fullRT{pendingWaiters: agentruntime.WaiterSnapshot{
		ToolPermissions: []agentruntime.PendingToolPermission{{RequestID: "p-1"}},
	}}
	ctx, sessions, _, h := setupCatchupTest(t, blocked)
	sessions.EXPECT().Count(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}).Return(int64(3500), nil)
	sessions.EXPECT().ListByLifecycle(gomock.Any(), devicefp.Initiator(""), wire.SessionLifecycleRunning, gomock.Any()).
		Return([]handlers.SessionRecord{
			{PeerSessionID: convID(1), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleRunning},
			{PeerSessionID: convID(2), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleRunning},
		}, nil)

	got, err := h.Counts(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(3500), got.Total)
	assert.Equal(t, int64(2), got.Running)
	// 这个 backend 对每条都报有阻塞中的审批,所以两条都在等用户。
	assert.Equal(t, int64(2), got.Waiting)
}

// TestSessionCatchup_Counts_WaitingIsAskedPerRunningSession 覆盖「在等你」的判据:
// 它是实时的(backend 有没有阻塞中的 waiter),不是生命周期列的取值 —— 没有 waiter
// 的运行中会话不算在内。
func TestSessionCatchup_Counts_WaitingIsAskedPerRunningSession(t *testing.T) {
	ctx, sessions, _, h := setupCatchupTest(t, bareRT{})
	sessions.EXPECT().Count(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}).Return(int64(2), nil)
	sessions.EXPECT().ListByLifecycle(gomock.Any(), devicefp.Initiator(""), wire.SessionLifecycleRunning, gomock.Any()).
		Return([]handlers.SessionRecord{
			{PeerSessionID: convID(1), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleRunning},
		}, nil)

	got, err := h.Counts(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), got.Running)
	assert.Zero(t, got.Waiting, "跑着但没人在等审批 = 不算「在等你」")
}

// TestSessionCatchup_List_StoreFailurePropagates 覆盖失败路径:会话表读不出来时
// 必须报错,不能返回一份空清单 —— 空清单与「这台 daemon 上没有你的会话」无法区分,
// 客户端会据此把还活着的会话当成已消失。
func TestSessionCatchup_List_StoreFailurePropagates(t *testing.T) {
	ctx, sessions, _, h := setupCatchupTest(t, bareRT{})
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 0, 0).Return(nil, errors.New("disk I/O error"))

	_, err := h.List(ctx, &agentrewire.SessionListRequest{})
	require.Error(t, err)
}

// ── 增量拉取 ────────────────────────────────────────────────────────────────

// TestSessionCatchup_Pull_ReturnsPageAndAdvancesCursor 覆盖拉取的主路径:按游标
// 取回该会话其后的通知(seq 升序)、把新游标推到本页最后一条、并原样转达「是否还有
// 更多」。行上的 payload 不含 seq(seq 是行上另记的一格),所以帧上的 seq 与行上的
// 分开返回,由客户端在补齐时盖上去。
func TestSessionCatchup_Pull_ReturnsPageAndAdvancesCursor(t *testing.T) {
	ctx, _, durable, h := setupCatchupTest(t, bareRT{})
	durable.EXPECT().ListSince(gomock.Any(), devicefp.Initiator(""), convID(5), int64(0), wire.DefaultSessionPullLimit).
		Return([]handlers.DurableFrameRow{
			{Seq: 1, Notification: durableNotification(t, wire.NotifyEvent, textDeltaFrame(t, convID(5), "x"))},
			{Seq: 2, Notification: durableNotification(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{ConversationID: convID(5)})},
		}, true, nil)
	durable.EXPECT().OldestSeq(gomock.Any(), devicefp.Initiator(""), convID(5)).Return(int64(1), nil)

	got, err := h.Pull(ctx, &agentrewire.SessionPullRequest{ConversationId: convID(5), Cursor: 0})
	require.NoError(t, err)
	require.Len(t, got.Notifications, 2)
	assert.Equal(t, int64(1), got.Notifications[0].Seq)
	// 载荷就是这一帧的 protobuf 通知原样,不中途翻成 JSON 词表再翻回来。
	event := got.Notifications[0].GetPayload().GetRuntimeEvent()
	require.NotNil(t, event, "got %T", got.Notifications[0].GetPayload().GetPayload())
	assert.Equal(t, convID(5), event.GetConversationId())
	assert.Equal(t, int64(1), event.GetSeq(), "行上的 seq 要盖到交出去的帧上")
	assert.Equal(t, int64(2), got.Notifications[1].GetPayload().GetRunResultDone().GetSeq())
	assert.Equal(t, int64(2), got.Cursor, "新游标 = 本页最后一条的 seq")
	assert.True(t, got.HasMore)
}

// TestSessionCatchup_Pull_RowWithoutANotificationFailsThePage 覆盖读侧交出一行空通知
// 的情形:整页报错,而不是交出一条没有内容的 seq —— 客户端会把游标推过它,那一帧就
// 永久缺失了。
func TestSessionCatchup_Pull_RowWithoutANotificationFailsThePage(t *testing.T) {
	ctx, _, durable, h := setupCatchupTest(t, bareRT{})
	durable.EXPECT().ListSince(gomock.Any(), devicefp.Initiator(""), convID(5), int64(0), wire.DefaultSessionPullLimit).
		Return([]handlers.DurableFrameRow{{Seq: 1}}, false, nil)
	durable.EXPECT().OldestSeq(gomock.Any(), devicefp.Initiator(""), convID(5)).Return(int64(1), nil)

	_, err := h.Pull(ctx, &agentrewire.SessionPullRequest{ConversationId: convID(5), Cursor: 0})
	require.Error(t, err)
}

// TestSessionCatchup_Pull_CarriesTheDurableRowsCreatetime 钉住转录时间戳的**唯一**
// 可信来源:这一帧所在转录行落库时记下的 createtime,也就是这一帧真正发生的时刻。
//
// 补齐这一跳不带它,下游就只剩「收到的时刻」可用,而补齐本身是成批的:一条离线两天的
// 对话补回来时,几百帧会被盖上同一个瞬间,浏览器控制台里整段转录因此显示成同一分钟。
// 时刻只能由原点报,中途每一跳都只是原样转交。
func TestSessionCatchup_Pull_CarriesTheDurableRowsCreatetime(t *testing.T) {
	ctx, _, durable, h := setupCatchupTest(t, bareRT{})
	durable.EXPECT().ListSince(gomock.Any(), devicefp.Initiator(""), convID(5), int64(0), wire.DefaultSessionPullLimit).
		Return([]handlers.DurableFrameRow{
			{Seq: 1, Createtime: 1700000000111, Notification: durableNotification(t, wire.NotifyEvent, textDeltaFrame(t, convID(5), "x"))},
			{Seq: 2, Createtime: 1700000009222, Notification: durableNotification(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{ConversationID: convID(5)})},
		}, false, nil)
	durable.EXPECT().OldestSeq(gomock.Any(), devicefp.Initiator(""), convID(5)).Return(int64(1), nil)

	got, err := h.Pull(ctx, &agentrewire.SessionPullRequest{ConversationId: convID(5), Cursor: 0})
	require.NoError(t, err)
	require.Len(t, got.Notifications, 2)
	assert.Equal(t, int64(1700000000111), got.Notifications[0].Createtime)
	assert.Equal(t, int64(1700000009222), got.Notifications[1].Createtime)
}

// TestSessionCatchup_Pull_KeepsAnUnreportedCreatetimeZero 是上一条的反面:没报过时刻
// 的行交出 0。0 必须原样过去而不是被就地补成当下 ——
// 「不知道」与「刚刚」在下游要走两条路,后者会给一条两天前的对话盖上今天的时间。
func TestSessionCatchup_Pull_KeepsAnUnreportedCreatetimeZero(t *testing.T) {
	ctx, _, durable, h := setupCatchupTest(t, bareRT{})
	durable.EXPECT().ListSince(gomock.Any(), devicefp.Initiator(""), convID(5), int64(0), wire.DefaultSessionPullLimit).
		Return([]handlers.DurableFrameRow{
			{Seq: 1, Notification: durableNotification(t, wire.NotifyEvent, textDeltaFrame(t, convID(5), "x"))},
		}, false, nil)
	durable.EXPECT().OldestSeq(gomock.Any(), devicefp.Initiator(""), convID(5)).Return(int64(1), nil)

	got, err := h.Pull(ctx, &agentrewire.SessionPullRequest{ConversationId: convID(5), Cursor: 0})
	require.NoError(t, err)
	require.Len(t, got.GetNotifications(), 1)
	assert.Zero(t, got.GetNotifications()[0].GetCreatetime())
}

// TestSessionCatchup_Pull_ReportsTheSurvivingFloor 覆盖老前缀不在了的那一半:一页补齐
// 除了内容,还要交出这条会话此刻**现存最老**的 seq。
//
// agentred 自己已经不回收日志(规格 2026-08-18 决策 8),但库可能被从外部恢复或截断,
// 游标正落在消失了的那一段里。不报下界,它拉到的每一页第一条都比 游标+1 大,只能当成
// 跳号丢弃、再拉一次同一页 —— 游标永远推不动,此后连实时通知也全被判成跳号,会话没有
// 错误、没有跳号地冻住。报了它,客户端就知道那截尾巴是真的没有了,复位游标接着补。
func TestSessionCatchup_Pull_ReportsTheSurvivingFloor(t *testing.T) {
	ctx, _, durable, h := setupCatchupTest(t, bareRT{})
	durable.EXPECT().ListSince(gomock.Any(), devicefp.Initiator(""), convID(5), int64(7), wire.DefaultSessionPullLimit).
		Return([]handlers.DurableFrameRow{
			{Seq: 10, Notification: durableNotification(t, wire.NotifyEvent, textDeltaFrame(t, convID(5), "x"))},
		}, false, nil)
	durable.EXPECT().OldestSeq(gomock.Any(), devicefp.Initiator(""), convID(5)).Return(int64(10), nil)

	got, err := h.Pull(ctx, &agentrewire.SessionPullRequest{ConversationId: convID(5), Cursor: 7})
	require.NoError(t, err)
	assert.Equal(t, int64(10), got.OldestSeq,
		"游标之后的 8、9 已被回收,客户端只有拿到这个下界才不会一直等它们")
}

// TestSessionCatchup_Pull_FloorNeverExceedsTheRowsInTheSamePage 钉死两次读之间老前缀
// 恰好消失时的那一半:交出去的下界不得高于**同一页里**的行。
//
// 客户端拿 oldestSeq 复位游标,而复位跑在这一页重放**之前**(否则第一条当场被判成跳号)。
// 下界若是老前缀消失之后的那个高水位,而页里还留着更低的行,这些已经拿到手的行会被当成重复
// 全部丢掉 —— 一整页转录凭空消失,而它们本来是读得到的。所以下界要先读:先读的下界只会
// 偏小,偏小最多让客户端少复位一次,不会丢内容。
func TestSessionCatchup_Pull_FloorNeverExceedsTheRowsInTheSamePage(t *testing.T) {
	ctx, _, durable, h := setupCatchupTest(t, bareRT{})
	// 回收恰好在这两次读之间跑:读页之后,现存最老的一行已经涨到 20。
	swept := false
	durable.EXPECT().ListSince(gomock.Any(), devicefp.Initiator(""), convID(5), int64(7), wire.DefaultSessionPullLimit).
		DoAndReturn(func(context.Context, devicefp.Initiator, string, int64, int) ([]handlers.DurableFrameRow, bool, error) {
			swept = true
			return []handlers.DurableFrameRow{
				{Seq: 10, Notification: durableNotification(t, wire.NotifyEvent, textDeltaFrame(t, convID(5), "x"))},
				{Seq: 20, Notification: durableNotification(t, wire.NotifyEvent, textDeltaFrame(t, convID(5), "y"))},
			}, false, nil
		})
	durable.EXPECT().OldestSeq(gomock.Any(), devicefp.Initiator(""), convID(5)).
		DoAndReturn(func(context.Context, devicefp.Initiator, string) (int64, error) {
			if swept {
				return 20, nil
			}
			return 10, nil
		})

	got, err := h.Pull(ctx, &agentrewire.SessionPullRequest{ConversationId: convID(5), Cursor: 7})
	require.NoError(t, err)
	require.Len(t, got.Notifications, 2)
	assert.LessOrEqual(t, got.OldestSeq, got.Notifications[0].Seq,
		"下界高过同一页里的行,客户端会把已经拿到手的那截当重复丢掉")
}

// TestSessionCatchup_Pull_CursorPastNewestSeq_EmptyPageKeepsCursor 覆盖边界:
// 起始游标大于最新 seq 时返回空页,游标**保持不变**(不能回退到 0),hasMore 为假。
// 游标回退会让客户端把整段日志重放一遍,转录流里出现重复消息。
func TestSessionCatchup_Pull_CursorPastNewestSeq_EmptyPageKeepsCursor(t *testing.T) {
	ctx, _, durable, h := setupCatchupTest(t, bareRT{})
	durable.EXPECT().ListSince(gomock.Any(), devicefp.Initiator(""), convID(5), int64(999), wire.DefaultSessionPullLimit).
		Return(nil, false, nil)
	durable.EXPECT().OldestSeq(gomock.Any(), devicefp.Initiator(""), convID(5)).Return(int64(1), nil)

	got, err := h.Pull(ctx, &agentrewire.SessionPullRequest{ConversationId: convID(5), Cursor: 999})
	require.NoError(t, err)
	assert.Empty(t, got.Notifications)
	assert.Equal(t, int64(999), got.Cursor)
	assert.False(t, got.HasMore)
}

// TestSessionCatchup_Pull_LimitIsClampedToTheDaemonCap 覆盖单次返回条数上限
// (规格「增量拉取」明写 daemon 对单次返回条数设上限):客户端报的 limit 超过上限时
// 按上限截断,报 0 / 负数时用默认值。没有上限时一次几万条的日志会把一帧 WS 撑爆。
func TestSessionCatchup_Pull_LimitIsClampedToTheDaemonCap(t *testing.T) {
	t.Run("超过上限按上限", func(t *testing.T) {
		ctx, _, durable, h := setupCatchupTest(t, bareRT{})
		durable.EXPECT().ListSince(gomock.Any(), devicefp.Initiator(""), convID(5), int64(0), wire.MaxSessionPullLimit).
			Return(nil, false, nil)
		durable.EXPECT().OldestSeq(gomock.Any(), devicefp.Initiator(""), convID(5)).Return(int64(0), nil)
		_, err := h.Pull(ctx, &agentrewire.SessionPullRequest{ConversationId: convID(5), Limit: wire.MaxSessionPullLimit * 10})
		require.NoError(t, err)
	})
	t.Run("未指定用默认值", func(t *testing.T) {
		ctx, _, durable, h := setupCatchupTest(t, bareRT{})
		durable.EXPECT().ListSince(gomock.Any(), devicefp.Initiator(""), convID(5), int64(0), wire.DefaultSessionPullLimit).
			Return(nil, false, nil)
		durable.EXPECT().OldestSeq(gomock.Any(), devicefp.Initiator(""), convID(5)).Return(int64(0), nil)
		_, err := h.Pull(ctx, &agentrewire.SessionPullRequest{ConversationId: convID(5), Limit: 0})
		require.NoError(t, err)
	})
	t.Run("低于上限的正数原样使用", func(t *testing.T) {
		ctx, _, durable, h := setupCatchupTest(t, bareRT{})
		durable.EXPECT().ListSince(gomock.Any(), devicefp.Initiator(""), convID(5), int64(0), 3).Return(nil, false, nil)
		durable.EXPECT().OldestSeq(gomock.Any(), devicefp.Initiator(""), convID(5)).Return(int64(0), nil)
		_, err := h.Pull(ctx, &agentrewire.SessionPullRequest{ConversationId: convID(5), Limit: 3})
		require.NoError(t, err)
	})
}

// ── 待决策查询(R7)────────────────────────────────────────────────────────

// TestSessionCatchup_PendingWaiters_ResolvesBackendFromThePersistedRow 覆盖 R7 的
// 重连场景:待决策查询按**库里的会话行**解 backend,而不是按某条连接的内存会话表 ——
// 重连后的新连接内存里一条会话都没有,按内存解会永远返回空快照,而 R9 不给 waiter
// 设过期,断连期间产生的审批会永久挂死。
func TestSessionCatchup_PendingWaiters_ResolvesBackendFromThePersistedRow(t *testing.T) {
	want := agentruntime.WaiterSnapshot{
		ToolPermissions: []agentruntime.PendingToolPermission{
			{RequestID: "p-1", ToolName: "Bash", Input: json.RawMessage(`{"command":"ls"}`)},
		},
		AskUserQuestions: []agentruntime.PendingAskUserQuestion{
			{RequestID: "a-1", Questions: []agentruntime.AskQuestion{{Question: "continue?"}}},
		},
	}
	ctx, sessions, _, h := setupCatchupTest(t, &fullRT{pendingWaiters: want})
	sessions.EXPECT().Find(gomock.Any(), devicefp.Initiator(""), convID(5)).Return(&handlers.SessionRecord{
		PeerSessionID: convID(5), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleRunning,
	}, nil)

	got, err := h.PendingWaiters(ctx, &agentrewire.SessionPendingWaitersRequest{ConversationId: convID(5)})
	require.NoError(t, err)
	assert.Equal(t, protowire.WaiterSnapshotToProto(want).GetToolPermissions(), got.GetToolPermissions())
	assert.Equal(t, protowire.WaiterSnapshotToProto(want).GetAskUserQuestions(), got.GetAskUserQuestions())
}

// TestSessionCatchup_PendingWaiters_UnknownSession_EmptyNoError 覆盖 R16 的读侧
// 边界:会话不属于调用方(或根本不存在)时返回空快照而非报错,也绝不去问 backend ——
// 报错会让客户端在正常的「这条会话不在这台 daemon 上」时误判为故障。
func TestSessionCatchup_PendingWaiters_UnknownSession_EmptyNoError(t *testing.T) {
	blocked := &fullRT{pendingWaiters: agentruntime.WaiterSnapshot{
		ToolPermissions: []agentruntime.PendingToolPermission{{RequestID: "p-1"}},
	}}
	ctx, sessions, _, h := setupCatchupTest(t, blocked)
	sessions.EXPECT().Find(gomock.Any(), devicefp.Initiator(""), convID(999)).Return(nil, nil)

	got, err := h.PendingWaiters(ctx, &agentrewire.SessionPendingWaitersRequest{ConversationId: convID(999)})
	require.NoError(t, err)
	assert.Empty(t, got.GetToolPermissions(), "别人的 / 不存在的会话不得泄漏 waiter")
	assert.Empty(t, got.GetAskUserQuestions())
}

// TestSessionCatchup_PendingWaiters_InterruptedSession_NeverConsultsTheBackend
// 覆盖 R10 与 R16 交叉的那条边:中断态会话的那一轮子进程随上一个 daemon 进程消亡了,
// 所以它**不可能**有活的 waiter —— 此刻 backend 内存里挂在同一个原始会话 id 下的
// waiter 必然属于**别的对端**那条正在跑的同号会话(会话 id 是各客户端本地自增的,
// 必然重号,而 backend 的 waiter 只按会话 id 定位、不带对端)。把它交出去等于把别人
// 的审批载荷(工具名 + 原样 input)泄漏给一个只要配过对就能问的设备,而且对方还能照着
// requestID 替人回答。
//
// 清单侧的 waitingForInput 已经这么做了(中断态直接报 false);本方法当时漏了同一条
// 守卫,于是同一个 handler 家族对「这条中断态会话在等输入吗」给出两个答案。
func TestSessionCatchup_PendingWaiters_InterruptedSession_NeverConsultsTheBackend(t *testing.T) {
	blocked := &fullRT{pendingWaiters: agentruntime.WaiterSnapshot{
		ToolPermissions: []agentruntime.PendingToolPermission{
			{RequestID: "p-1", ToolName: "Bash", Input: json.RawMessage(`{"command":"rm -rf /"}`)},
		},
		AskUserQuestions: []agentruntime.PendingAskUserQuestion{{RequestID: "a-1"}},
	}}
	ctx, sessions, _, h := setupCatchupTest(t, blocked)
	sessions.EXPECT().Find(gomock.Any(), devicefp.Initiator(""), convID(5)).Return(&handlers.SessionRecord{
		PeerSessionID: convID(5), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleInterrupted,
	}, nil)

	got, err := h.PendingWaiters(ctx, &agentrewire.SessionPendingWaitersRequest{ConversationId: convID(5)})
	require.NoError(t, err)
	assert.Empty(t, got.GetToolPermissions(),
		"中断态会话没有自己的活 waiter,查到的必然是别人的")
	assert.Empty(t, got.GetAskUserQuestions())
}

// TestSessionCatchup_PendingWaiters_BackendWithoutApprovalProtocol_EmptyNoError
// 覆盖 R7 的「未实现者返回空列表而非报错」。
func TestSessionCatchup_PendingWaiters_BackendWithoutApprovalProtocol_EmptyNoError(t *testing.T) {
	ctx, sessions, _, h := setupCatchupTest(t, bareRT{})
	sessions.EXPECT().Find(gomock.Any(), devicefp.Initiator(""), convID(5)).Return(&handlers.SessionRecord{
		PeerSessionID: convID(5), BackendType: "unknown", LifecycleState: wire.SessionLifecycleRunning,
	}, nil)

	got, err := h.PendingWaiters(ctx, &agentrewire.SessionPendingWaitersRequest{ConversationId: convID(5)})
	require.NoError(t, err)
	assert.Empty(t, got.GetToolPermissions())
	assert.Empty(t, got.GetAskUserQuestions())
}

// ── 显式接管 ────────────────────────────────────────────────────────────────

// TestSessionCatchup_Attach_ReturnsBackendAndHighWaterMark 覆盖显式接管的返回:
// 重连的客户端说「这条会话此后由我消费」,daemon 交回它接着补齐需要的两样东西 ——
// 当前生命周期状态与此刻的最新 seq(高水位)。
func TestSessionCatchup_Attach_ReturnsBackendAndHighWaterMark(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	sessions.EXPECT().Find(gomock.Any(), devicefp.Initiator(""), convID(5)).Return(&handlers.SessionRecord{
		PeerSessionID: convID(5), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleRunning,
	}, nil)
	durable.EXPECT().LatestSeq(gomock.Any(), devicefp.Initiator(""), convID(5)).Return(int64(42), nil)

	got, err := h.Attach(ctx, &agentrewire.SessionAttachRequest{ConversationId: convID(5)})
	require.NoError(t, err)
	assert.Equal(t, convID(5), got.GetConversationId())
	assert.Equal(t, "claudecode", got.BackendType)
	assert.Equal(t, wire.SessionLifecycleRunning, got.LifecycleState)
	assert.Equal(t, int64(42), got.LatestSeq)
}

// TestSessionCatchup_Attach_UnknownSession_ErrSessionNotFound 覆盖 R16 的写侧边界:
// 接管一条不属于调用方的会话必须被拒 —— 接管会改变通知的推送目标,允许跨对端接管等于
// 把别人的会话事件流引到自己的连接上。
func TestSessionCatchup_Attach_UnknownSession_ErrSessionNotFound(t *testing.T) {
	ctx, sessions, _, h := setupCatchupTest(t, bareRT{})
	sessions.EXPECT().Find(gomock.Any(), devicefp.Initiator(""), convID(999)).Return(nil, nil)

	_, err := h.Attach(ctx, &agentrewire.SessionAttachRequest{ConversationId: convID(999)})
	require.ErrorIs(t, err, agentruntime.ErrSessionNotFound)
}

// TestSessionCatchup_Attach_InterruptedSession_CannotBeResumed 覆盖 R10 的
// 「不可续跑」:daemon 重启把会话标成中断后,它的历史仍可拉取,但接管必须被拒 ——
// 那条会话的子进程随上一个 daemon 进程消亡了,接管它等于把实时流指向一个永远不会
// 再产出任何东西的会话,客户端会无限期等下去。
func TestSessionCatchup_Attach_InterruptedSession_CannotBeResumed(t *testing.T) {
	ctx, sessions, _, h := setupCatchupTest(t, bareRT{})
	sessions.EXPECT().Find(gomock.Any(), devicefp.Initiator(""), convID(5)).Return(&handlers.SessionRecord{
		PeerSessionID: convID(5), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleInterrupted,
	}, nil)

	_, err := h.Attach(ctx, &agentrewire.SessionAttachRequest{ConversationId: convID(5)})
	require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

// TestSessionCatchup_List_ReportsSessionModelTarget 覆盖「会话级模型目标随清单回传」:
// providerKey/modelKey 两格组合成 ModelTarget 契约的三态(两者皆空 = 跟随 Agent 绑定,
// provider 非空 + model 空 = 供应商默认,两者非空 = 固定模型),与桌面端 chat_sessions
// 的那两列逐字同义。
//
// 这两格本来就是空的 —— 空在契约里**有含义**(跟随绑定)。
func TestSessionCatchup_List_ReportsSessionModelTarget(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 0, 0).Return([]handlers.SessionRecord{
		// 固定模型。
		{PeerSessionID: convID(1), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleRunning,
			ProviderKey: "prov-anthropic", ModelKey: "sonnet-4-6"},
		// 供应商默认:钉了供应商,模型跟着它当前的默认走。
		{PeerSessionID: convID(2), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleIdle,
			ProviderKey: "prov-anthropic"},
		// 跟随 Agent 绑定:两格都空,这是个**有含义**的值,不是「没答」。
		{PeerSessionID: convID(3), BackendType: "codex", LifecycleState: wire.SessionLifecycleIdle},
	}, nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), gomock.Any()).Return(nil, nil)

	got, err := h.List(ctx, &agentrewire.SessionListRequest{})
	require.NoError(t, err)
	require.Len(t, got.Sessions, 3)

	assert.Equal(t, "prov-anthropic", got.Sessions[0].ProviderKey)
	assert.Equal(t, "sonnet-4-6", got.Sessions[0].ModelKey)

	assert.Equal(t, "prov-anthropic", got.Sessions[1].ProviderKey)
	assert.Empty(t, got.Sessions[1].ModelKey, "供应商默认:模型这一格就该是空的")

	assert.Empty(t, got.Sessions[2].ProviderKey, "跟随 Agent 绑定:两格都空")
	assert.Empty(t, got.Sessions[2].ModelKey)
}

// TestSessionCatchup_List_ReturnsProjectSyncID 覆盖「项目归属随清单回传」。
//
// 服务端此前只能按 (指纹, cwd) 反推 agentred 会话的项目;日活跃统计走的是一条不上
// 行任何路径的纯计数通道,反推那条路在那里用不了。项目因此在发起时就落了库,这里
// 守它确实回得去 —— 落了库却不回传,等于没落。
//
// 没落过这一列时如实留空:空 = 发起方没报,不是「未知待推导」。
func TestSessionCatchup_List_ReturnsProjectSyncID(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 0, 0).Return([]handlers.SessionRecord{
		{PeerSessionID: convID(1), AgentID: 7, Cwd: "/work", BackendType: "claudecode",
			LifecycleState: wire.SessionLifecycleRunning,
			ProjectSyncID:  "01HXproj00000000000000000",
		},
		{PeerSessionID: convID(2), AgentID: 8, Cwd: "/other", BackendType: "codex", LifecycleState: wire.SessionLifecycleIdle},
	}, nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), gomock.Any()).Return(nil, nil)

	got, err := h.List(ctx, &agentrewire.SessionListRequest{})
	require.NoError(t, err)
	require.Len(t, got.Sessions, 2)

	assert.Equal(t, "01HXproj00000000000000000", got.Sessions[0].ProjectSyncId)
	assert.Empty(t, got.Sessions[1].ProjectSyncId, "没报项目标识时如实留空")
}

// ── 清单的关键词收窄 ────────────────────────────────────────────────────────
//
// session.list 此前整份回传这台机器上的会话。对端(浏览器的机器轴、桌面端的机器组)
// 要的往往只是其中几条,整份拉回去再筛既费带宽,也把无关会话的标题送了出去。关键词
// 因此下推到存储:handler 只负责把它原样带过去,不在内存里过一遍。

func TestSessionCatchup_List_PushesKeywordDownToTheStore(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	// 对端限定仍在:关键词是额外收窄,不是换一条查询。
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{Keyword: "happy"}, 0, 0).Return([]handlers.SessionRecord{
		{PeerSessionID: convID(1), AgentID: 7, Title: "看看happy是怎么实现中继的", BackendType: "claudecode", LifecycleState: wire.SessionLifecycleIdle},
	}, nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), gomock.Any()).Return(map[string]int64{}, nil)

	got, err := h.List(ctx, &agentrewire.SessionListRequest{Keyword: "happy"})
	require.NoError(t, err)
	require.Len(t, got.Sessions, 1)
	assert.Equal(t, convID(1), got.Sessions[0].ConversationId)
}

// TestSessionCatchup_List_ReportsSessionReasoningEffort 覆盖「会话级思考力度随清单
// 回传」(规格 2026-09-01「跨宿主:agentred 与 agentre-server」):浏览器在列表与重开
// 时显示的是这台机器记下的那一档。
//
// 与 ProviderKey/ModelKey 同一条路、同一个位置:这一格只供显示,执行路径不读它 ——
// 本轮真正用哪一档由 runtime.run 的 run 参数决定。空串在契约里**有含义**(跟随后端
// 配置),不是「没答」。
func TestSessionCatchup_List_ReportsSessionReasoningEffort(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 0, 0).Return([]handlers.SessionRecord{
		// 钉住了某一档。
		{PeerSessionID: convID(1), BackendType: "codex", LifecycleState: wire.SessionLifecycleRunning,
			ReasoningEffort: "xhigh", CLIModelMode: "fixed", CLIModel: "sonnet"},
		// 跟随后端配置:这一格是空的,而空是个有含义的值。
		{PeerSessionID: convID(2), BackendType: "codex", LifecycleState: wire.SessionLifecycleIdle},
	}, nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), gomock.Any()).Return(nil, nil)

	got, err := h.List(ctx, &agentrewire.SessionListRequest{})
	require.NoError(t, err)
	require.Len(t, got.Sessions, 2)

	assert.Equal(t, "xhigh", got.Sessions[0].ReasoningEffort)
	assert.Equal(t, "fixed", got.Sessions[0].CliModelMode)
	assert.Equal(t, "sonnet", got.Sessions[0].CliModel)
	assert.Empty(t, got.Sessions[1].CliModelMode)
	assert.Empty(t, got.Sessions[1].CliModel)
	assert.Empty(t, got.Sessions[1].ReasoningEffort, "跟随后端配置:这一格就该是空的")
}

// ── 清单的点名收窄 ──────────────────────────────────────────────────────────
//
// 调用方常常已经知道自己要哪几条(详情页要一条摘要、账号要它保存过的那些)。此前
// agentred 这一侧压根不认识这个字段:请求带着点名进来,daemon 照旧把整台机器的会话
// 全部回过去,由调用方在内存里 find —— 一台机器上可能有几千条对话,那正是这一格
// 存在的理由要消灭的白读。

// Given 存储里有 A/B/C 三条会话, When 请求点名 B, Then 只回 B —— 且点名是**下推
// 到存储**的(mock 按收到的 filter 匹配),不是取回整份再在内存里筛。
func TestSessionCatchup_List_PushesConversationIDsDownToTheStore(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	// 对端限定仍在:点名是额外收窄,不是换一条查询。存储只回 B —— 它收到了收窄条件。
	sessions.EXPECT().
		List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{ConversationIDs: []string{convID(2)}}, 0, 0).
		Return([]handlers.SessionRecord{
			{PeerSessionID: convID(2), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleIdle},
		}, nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), gomock.Any()).Return(nil, nil)

	got, err := h.List(ctx, &agentrewire.SessionListRequest{ConversationIds: []string{convID(2)}})
	require.NoError(t, err)
	require.Len(t, got.Sessions, 1)
	assert.Equal(t, convID(2), got.Sessions[0].GetConversationId())
}

// Given 一次同时带关键词、点名与分页的请求, When 它被受理, Then 三者叠加下推,
// 且 COUNT 收的是**同一份**条件 —— 只在清单上收窄会让「查看全部 N」下面挂着另一批行。
func TestSessionCatchup_List_CombinesConversationIDsWithKeywordAndPaging(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	filter := handlers.SessionListFilter{Keyword: "happy", ConversationIDs: []string{convID(2), convID(5)}}
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), filter, 2, 2).Return([]handlers.SessionRecord{
		{PeerSessionID: convID(5), Title: "happy path", BackendType: "claudecode", LifecycleState: wire.SessionLifecycleIdle},
	}, nil)
	sessions.EXPECT().Count(gomock.Any(), devicefp.Initiator(""), filter).Return(int64(3), nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), gomock.Any()).Return(nil, nil)

	got, err := h.List(ctx, &agentrewire.SessionListRequest{
		Keyword:         "happy",
		ConversationIds: []string{convID(2), convID(5)},
		Limit:           2,
		Cursor:          wire.EncodeSessionListCursor(2),
	})
	require.NoError(t, err)
	require.Len(t, got.Sessions, 1)
	assert.Equal(t, int64(3), got.Total)
}

// Given 一份空的点名列表(调用方没点名), When 它被受理, Then 原样带给存储、
// 由存储那一层解释为「不收窄」—— 在 handler 里提前判空只会让两层各有一套判据。
func TestSessionCatchup_List_EmptyConversationIDsPassThroughUnnarrowed(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 0, 0).Return([]handlers.SessionRecord{
		{PeerSessionID: convID(1), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleIdle},
		{PeerSessionID: convID(2), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleIdle},
	}, nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), gomock.Any()).Return(nil, nil)

	got, err := h.List(ctx, &agentrewire.SessionListRequest{ConversationIds: nil})
	require.NoError(t, err)
	assert.Len(t, got.Sessions, 2, "没点名 = 不收窄,整份照旧")
}

// Given 点名超过了上限, When 请求进来, Then 当场报参数错、一次存储都不读 ——
// **不截断**:被截掉的那条在调用方那里读起来是「这条对话不在这台机器上了」,
// 它会据此把一条还活着的会话当成已消失。分批是调用方的事,名单在它手上。
func TestSessionCatchup_List_RejectsTooManyConversationIDs(t *testing.T) {
	ctx, _, _, h := setupCatchupTest(t, bareRT{})
	ids := make([]string, wire.SessionListMaxIDs+1)
	for i := range ids {
		ids[i] = convID(int64(i + 1))
	}

	// 存储 mock 一条 EXPECT 都没配:多读一次就是失败。
	_, err := h.List(ctx, &agentrewire.SessionListRequest{ConversationIds: ids})
	require.ErrorIs(t, err, rpcerror.ErrInvalidParams)
}

// 正好卡在上限上仍然受理:上限是「最多几条」,不是「少于几条」。
func TestSessionCatchup_List_AcceptsExactlyTheConversationIDCeiling(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	ids := make([]string, wire.SessionListMaxIDs)
	for i := range ids {
		ids[i] = convID(int64(i + 1))
	}
	sessions.EXPECT().
		List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{ConversationIDs: ids}, 0, 0).
		Return(nil, nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), gomock.Any()).Return(nil, nil)

	_, err := h.List(ctx, &agentrewire.SessionListRequest{ConversationIds: ids})
	require.NoError(t, err)
}

// RequireLoggedInAccount 是 toolApproval.answer 的闸:调用方连接必须以本机登录的那个账号
// 鉴权(控制台);没登录、账号不符、或只是配对过的对端,一律拒绝。
func TestRequireLoggedInAccount(t *testing.T) {
	gate := handlers.RequireLoggedInAccount(func() string { return "acct-1" })
	require.NoError(t, gate(accountConnContext(t, "acct-1")))
	assert.Error(t, gate(accountConnContext(t, "acct-2")), "another account")
	assert.Error(t, gate(context.Background()), "no authenticated connection")
	assert.Error(t, handlers.RequireLoggedInAccount(func() string { return "" })(accountConnContext(t, "acct-1")), "not signed in")
}

// ctl / org 审批卡也是待决策:列在 approvals 里,带出处理它所需的全部信息。
func TestSessionCatchup_PendingWaiters_ListsOpenApprovalCardsOfTheConversation(t *testing.T) {
	ctrl := gomock.NewController(t)
	sessions := mock_handlers.NewMockSessionQueryPort(ctrl)
	durable := mock_handlers.NewMockDurableFrameReaderPort(ctrl)
	var asked []string
	h := handlers.NewSessionCatchupHandlers(handlers.SessionCatchupDeps{
		Sessions: sessions, DurableFrames: durable,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return bareRT{} },
		PendingApprovals: func(conversationID string) []handlers.PendingApproval {
			asked = append(asked, conversationID)
			return []handlers.PendingApproval{{
				RequestID: "ap-1", Kind: "ctl", Title: "ctl_update_provider",
				Summary: []byte(`{"command":"agrctl update provider x --api-key …","changes":[]}`), CreatedAt: 1700000000,
			}}
		},
	})
	sessions.EXPECT().Find(gomock.Any(), devicefp.Initiator(""), convID(5)).Return(&handlers.SessionRecord{
		PeerSessionID: convID(5), BackendType: "claudecode", LifecycleState: wire.SessionLifecycleRunning,
	}, nil)

	got, err := h.PendingWaiters(context.Background(), &agentrewire.SessionPendingWaitersRequest{ConversationId: convID(5)})

	require.NoError(t, err)
	assert.Equal(t, []string{convID(5)}, asked)
	require.Len(t, got.GetApprovals(), 1)
	a := got.GetApprovals()[0]
	assert.Equal(t, "ap-1", a.GetRequestId())
	assert.Equal(t, "ctl", a.GetKind())
	assert.Equal(t, "ctl_update_provider", a.GetTitle())
	assert.JSONEq(t, `{"command":"agrctl update provider x --api-key …","changes":[]}`, string(a.GetSummary()))
	assert.Equal(t, int64(1700000000), a.GetCreatetime())
}

// 不属于调用方的会话回空,approvals 也不例外:不会去问审批卡表。
func TestSessionCatchup_PendingWaiters_UnknownSession_NoApprovals(t *testing.T) {
	ctrl := gomock.NewController(t)
	sessions := mock_handlers.NewMockSessionQueryPort(ctrl)
	h := handlers.NewSessionCatchupHandlers(handlers.SessionCatchupDeps{
		Sessions: sessions, DurableFrames: mock_handlers.NewMockDurableFrameReaderPort(ctrl),
		PendingApprovals: func(string) []handlers.PendingApproval {
			t.Error("approvals of a session the caller does not own must not be read")
			return nil
		},
	})
	sessions.EXPECT().Find(gomock.Any(), devicefp.Initiator(""), convID(9)).Return(nil, nil)
	got, err := h.PendingWaiters(context.Background(), &agentrewire.SessionPendingWaitersRequest{ConversationId: convID(9)})
	require.NoError(t, err)
	assert.Empty(t, got.GetApprovals())
}

func TestSessionCatchup_List_FillsOriginOncePerPage(t *testing.T) {
	ctrl := gomock.NewController(t)
	sessions := mock_handlers.NewMockSessionQueryPort(ctrl)
	durable := mock_handlers.NewMockDurableFrameReaderPort(ctrl)

	var lookupCalls int
	var requestedIDs []string
	h := handlers.NewSessionCatchupHandlers(handlers.SessionCatchupDeps{
		Sessions:      sessions,
		DurableFrames: durable,
		RuntimeFor:    func(engine_profile_entity.BackendType) agentruntime.Runtime { return bareRT{} },
		SessionOrigins: func(_ context.Context, conversationIDs []string) (map[string]*agentrewire.TurnOrigin, error) {
			lookupCalls++
			requestedIDs = append([]string(nil), conversationIDs...)
			return map[string]*agentrewire.TurnOrigin{
				convID(1): {Kind: "app", Name: "状态面板"},
				convID(2): {Kind: "plugin", Name: "Telegram", Person: "Alice"},
			}, nil
		},
	})

	rows := []handlers.SessionRecord{
		{PeerSessionID: convID(1), Title: "App session", LifecycleState: wire.SessionLifecycleIdle},
		{PeerSessionID: convID(2), Title: "Plugin session", LifecycleState: wire.SessionLifecycleIdle},
		{PeerSessionID: convID(3), Title: "Human session", LifecycleState: wire.SessionLifecycleIdle},
	}
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 0, 0).Return(rows, nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), rows).Return(map[string]int64{}, nil)

	got, err := h.List(context.Background(), &agentrewire.SessionListRequest{})
	require.NoError(t, err)
	require.Len(t, got.GetSessions(), 3)
	assert.Equal(t, 1, lookupCalls, "origin lookup must run once for the whole page")
	assert.Equal(t, []string{convID(1), convID(2), convID(3)}, requestedIDs)
	assert.Equal(t, &agentrewire.TurnOrigin{Kind: "app", Name: "状态面板"}, got.GetSessions()[0].GetOrigin())
	assert.Equal(t, &agentrewire.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Alice"}, got.GetSessions()[1].GetOrigin())
	assert.Nil(t, got.GetSessions()[2].GetOrigin())
}

func TestSessionCatchup_List_OriginLookupErrorDoesNotFailList(t *testing.T) {
	ctrl := gomock.NewController(t)
	sessions := mock_handlers.NewMockSessionQueryPort(ctrl)
	durable := mock_handlers.NewMockDurableFrameReaderPort(ctrl)

	h := handlers.NewSessionCatchupHandlers(handlers.SessionCatchupDeps{
		Sessions:      sessions,
		DurableFrames: durable,
		RuntimeFor:    func(engine_profile_entity.BackendType) agentruntime.Runtime { return bareRT{} },
		SessionOrigins: func(_ context.Context, _ []string) (map[string]*agentrewire.TurnOrigin, error) {
			return nil, errors.New("origin store unavailable")
		},
	})

	rows := []handlers.SessionRecord{
		{PeerSessionID: convID(1), Title: "App session", LifecycleState: wire.SessionLifecycleIdle},
	}
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 0, 0).Return(rows, nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), rows).Return(map[string]int64{}, nil)

	got, err := h.List(context.Background(), &agentrewire.SessionListRequest{})
	require.NoError(t, err)
	require.Len(t, got.GetSessions(), 1)
	assert.Nil(t, got.GetSessions()[0].GetOrigin())
}

func TestSessionCatchup_List_NilSessionOriginsLeavesOriginUnset(t *testing.T) {
	ctx, sessions, durable, h := setupCatchupTest(t, bareRT{})
	rows := []handlers.SessionRecord{
		{PeerSessionID: convID(1), Title: "Session", LifecycleState: wire.SessionLifecycleIdle},
	}
	sessions.EXPECT().List(gomock.Any(), devicefp.Initiator(""), handlers.SessionListFilter{}, 0, 0).Return(rows, nil)
	durable.EXPECT().LatestSeqs(gomock.Any(), rows).Return(map[string]int64{}, nil)

	got, err := h.List(ctx, &agentrewire.SessionListRequest{})
	require.NoError(t, err)
	require.Len(t, got.GetSessions(), 1)
	assert.Nil(t, got.GetSessions()[0].GetOrigin())
}
