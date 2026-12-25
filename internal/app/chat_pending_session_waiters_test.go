package app

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// stubPendingSessionWaiters 只实现 App.PendingSessionWaiters 需要的读侧端口：其余方法由
// 内嵌的 nil 接口占位，调用到就会直接 panic，证明这条 binding 没有绕路去碰别的服务。
type stubPendingSessionWaiters struct {
	chat_svc.ChatSvc
	chat_svc.CtlConversationGateway
	gotSessionID int64
	result       wire.SessionPendingWaitersResult
	err          error
}

func (s *stubPendingSessionWaiters) PendingCtlWaiters(_ context.Context, sessionID int64) (wire.SessionPendingWaitersResult, error) {
	s.gotSessionID = sessionID
	return s.result, s.err
}

// AnswerToolApproval 同时出现在 ChatSvc 与 CtlConversationGateway 上，显式实现一次消除
// 内嵌歧义；这条 binding 不该调到它。
func (s *stubPendingSessionWaiters) AnswerToolApproval(context.Context, int64, string, agenttool.Decision) error {
	panic("unexpected AnswerToolApproval call")
}

// Given 会话有挂着的一条工具审批和一道提问 When App.PendingSessionWaiters 读取 Then
// 透传会话 ID 并返回前端形状的 DTO；空快照返回两个 []，服务报错时原样冒泡而不是空列表。
func TestAppPendingSessionWaiters_ForwardsAndMapsOrPropagatesError(t *testing.T) {
	prev := chat_svc.Chat()
	stub := &stubPendingSessionWaiters{
		result: wire.SessionPendingWaitersResult{
			ToolPermissions: []agentruntime.PendingToolPermission{{
				RequestID: "r1", ToolName: "Bash", Input: json.RawMessage(`{"command":"ls"}`),
			}},
			AskUserQuestions: []agentruntime.PendingAskUserQuestion{{
				RequestID: "q1",
				Questions: []agentruntime.AskQuestion{{Question: "Continue?", Header: "Confirm", Options: []agentruntime.AskOption{{Label: "Yes"}}}},
			}},
		},
	}
	chat_svc.RegisterChat(stub)
	t.Cleanup(func() { chat_svc.RegisterChat(prev) })

	a := &App{ctx: context.Background()}

	got, err := a.PendingSessionWaiters(42)
	require.NoError(t, err)
	assert.Equal(t, int64(42), stub.gotSessionID)
	require.NotNil(t, got)
	require.Len(t, got.ToolPermissions, 1)
	assert.Equal(t, "r1", got.ToolPermissions[0].RequestID)
	assert.Equal(t, map[string]any{"command": "ls"}, got.ToolPermissions[0].ToolInput)
	require.Len(t, got.AskUserQuestions, 1)
	assert.Equal(t, "q1", got.AskUserQuestions[0].RequestID)
	require.Len(t, got.AskUserQuestions[0].Questions, 1)
	assert.Equal(t, "Continue?", got.AskUserQuestions[0].Questions[0].Question)

	stub.result = wire.SessionPendingWaitersResult{}
	got, err = a.PendingSessionWaiters(43)
	require.NoError(t, err)
	assert.Equal(t, int64(43), stub.gotSessionID)
	require.NotNil(t, got)
	assert.NotNil(t, got.ToolPermissions)
	assert.NotNil(t, got.AskUserQuestions)
	assert.Empty(t, got.ToolPermissions)
	assert.Empty(t, got.AskUserQuestions)

	stub.err = errors.New("read waiters failed")
	got, err = a.PendingSessionWaiters(44)
	require.ErrorIs(t, err, stub.err)
	assert.Nil(t, got)
}

type stubChatSvcOnly struct {
	chat_svc.ChatSvc
}

// Given 当前注册的聊天服务不提供控制会话读取端口 When 调用 Then 返回错误而不是空列表。
func TestAppPendingSessionWaiters_UnavailableGatewayReturnsError(t *testing.T) {
	prev := chat_svc.Chat()
	chat_svc.RegisterChat(&stubChatSvcOnly{})
	t.Cleanup(func() { chat_svc.RegisterChat(prev) })

	a := &App{ctx: context.Background()}
	got, err := a.PendingSessionWaiters(1)
	require.Error(t, err)
	assert.Nil(t, got)
}
