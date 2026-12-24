package remote

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

func nextHint(t *testing.T, hints <-chan agentruntime.SessionHint) (agentruntime.SessionHint, bool) {
	t.Helper()
	select {
	case h, ok := <-hints:
		return h, ok
	case <-time.After(2 * time.Second):
		t.Fatal("没有等到会话提示")
		return agentruntime.SessionHint{}, false
	}
}

// Given 订阅了一条远程会话的提示 When agentred 推来输入预测与改名(以及别的会话的)
// Then 只收到这条会话的,次序不变;连接彻底断开后流关闭,重新订阅得到一条新的流。
func TestSessionHints_WhenTheDaemonPushesThem_ThenOnlyThisSessionsSubscriberGetsThem(t *testing.T) {
	conn := restartConn([]wire.SessionSummary{idleSummary(rigSessionID, 3, nil)}, nil)
	rt, _, _ := newRestartRuntime(t, conn, 3)
	src, ok := any(rt).(agentruntime.SessionHintsSource)
	require.True(t, ok, "remote runtime must implement SessionHintsSource")
	hints := src.SessionHints(rigSessionID)

	conn.deliver(t, wire.NotifySessionHint, wire.SessionHintFrame{ConversationID: convOf(rigSessionID + 1), Title: "别的会话"})
	conn.deliver(t, wire.NotifySessionHint, wire.SessionHintFrame{ConversationID: convOf(rigSessionID), PromptSuggestion: "跑一下测试"})
	conn.deliver(t, wire.NotifySessionHint, wire.SessionHintFrame{ConversationID: convOf(rigSessionID), Title: "登录页白屏排查"})

	got, _ := nextHint(t, hints)
	assert.Equal(t, agentruntime.SessionHint{Kind: agentruntime.SessionHintPromptSuggestion, Text: "跑一下测试"}, got)
	got, _ = nextHint(t, hints)
	assert.Equal(t, agentruntime.SessionHint{Kind: agentruntime.SessionHintTitleChanged, Text: "登录页白屏排查"}, got)

	rt.failAllSessions()
	_, open := nextHint(t, hints)
	assert.False(t, open, "连接没了,订阅方要能退出")
	again := src.SessionHints(rigSessionID)
	conn.deliver(t, wire.NotifySessionHint, wire.SessionHintFrame{ConversationID: convOf(rigSessionID), PromptSuggestion: "继续"})
	got, _ = nextHint(t, again)
	assert.Equal(t, "继续", got.Text)
}

// Given 一轮已经结束、CLI 还活在 agentred 上 When 桌面端改名、请它起标题
// Then 请求带着会话身份过线并交回标题;执行端上没有活着的 CLI 时报 ErrNoActiveTurn。
func TestSessionTitleControls_WhenTheTurnIsOver_ThenTheyReachTheExecutor(t *testing.T) {
	a, b := budgetPipePair()
	registry := protorpc.NewRegistry()
	renames := make(chan *agentrewire.RuntimeRenameSessionRequest, 1)
	titles := make(chan *agentrewire.RuntimeGenerateSessionTitleRequest, 1)
	gone := &protorpc.Error{Code: wire.ErrCodeNoActiveTurn, Message: "no active turn"}
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RENAME_SESSION), func() *agentrewire.RuntimeRenameSessionRequest { return &agentrewire.RuntimeRenameSessionRequest{} }, func(_ context.Context, req *agentrewire.RuntimeRenameSessionRequest) (*agentrewire.Empty, error) {
		if req.GetConversationId() == convOf(99) {
			return nil, gone
		}
		renames <- req
		return &agentrewire.Empty{}, nil
	})
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_GENERATE_SESSION_TITLE), func() *agentrewire.RuntimeGenerateSessionTitleRequest {
		return &agentrewire.RuntimeGenerateSessionTitleRequest{}
	}, func(_ context.Context, req *agentrewire.RuntimeGenerateSessionTitleRequest) (*agentrewire.RuntimeGenerateSessionTitleResponse, error) {
		if req.GetConversationId() == convOf(99) {
			return nil, gone
		}
		titles <- req
		return &agentrewire.RuntimeGenerateSessionTitleResponse{Title: "登录页白屏排查"}, nil
	})
	client, server := protorpc.NewConn(a, protorpc.NewRegistry()), protorpc.NewConn(b, registry)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer func() { _ = client.Close() }()
	defer func() { _ = server.Close() }()
	go client.Serve(ctx)
	go server.Serve(ctx)
	rt := New(&budgetConnection{conn: client}, WithConversationIDResolver(convOf))
	defer func() { _ = rt.Close() }()
	syncer, ok := any(rt).(agentruntime.SessionTitleSyncer)
	require.True(t, ok, "remote runtime must implement SessionTitleSyncer")
	gen, ok := any(rt).(agentruntime.SessionTitleGenerator)
	require.True(t, ok, "remote runtime must implement SessionTitleGenerator")

	require.NoError(t, syncer.RenameSession(ctx, agentruntime.RenameSessionRequest{SessionID: 6, Title: "新名字"}))
	renamed := <-renames
	assert.Equal(t, convOf(6), renamed.GetConversationId())
	assert.Equal(t, "新名字", renamed.GetTitle())

	title, err := gen.GenerateSessionTitle(ctx, agentruntime.GenerateTitleRequest{SessionID: 6, Description: "User: 看看"})
	require.NoError(t, err)
	assert.Equal(t, "登录页白屏排查", title)
	asked := <-titles
	assert.Equal(t, convOf(6), asked.GetConversationId())
	assert.Equal(t, "User: 看看", asked.GetDescription())

	require.ErrorIs(t, syncer.RenameSession(ctx, agentruntime.RenameSessionRequest{SessionID: 99, Title: "x"}), agentruntime.ErrNoActiveTurn)
	_, err = gen.GenerateSessionTitle(ctx, agentruntime.GenerateTitleRequest{SessionID: 99})
	require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}
