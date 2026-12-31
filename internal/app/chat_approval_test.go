package app

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

type stubApprovalChatSvc struct {
	chat_svc.ChatSvc
	gotSessionID int64
	gotRequestID string
	gotDecision  agenttool.Decision
	err          error
}

func (s *stubApprovalChatSvc) AnswerToolApproval(_ context.Context, sessionID int64, requestID string, decision agenttool.Decision) error {
	s.gotSessionID = sessionID
	s.gotRequestID = requestID
	s.gotDecision = decision
	return s.err
}

func TestAppAnswerToolApproval_DecisionAndLegacyAllow(t *testing.T) {
	prev := chat_svc.Chat()
	stub := &stubApprovalChatSvc{}
	chat_svc.RegisterChat(stub)
	t.Cleanup(func() { chat_svc.RegisterChat(prev) })

	a := &App{ctx: context.Background()}

	t.Run("旧客户端 allow=true 映射为 once", func(t *testing.T) {
		_, err := a.AnswerToolApproval(&chat_svc.AnswerToolApprovalRequest{
			SessionID: 1, RequestID: "r1", Decision: "once",
		})
		require.NoError(t, err)
		assert.Equal(t, agenttool.Decision{Kind: agenttool.DecisionOnce}, stub.gotDecision)
	})

	t.Run("旧客户端 allow=false 映射为 deny", func(t *testing.T) {
		_, err := a.AnswerToolApproval(&chat_svc.AnswerToolApprovalRequest{
			SessionID: 1, RequestID: "r2", Decision: "deny",
		})
		require.NoError(t, err)
		assert.Equal(t, agenttool.Decision{Kind: agenttool.DecisionDeny}, stub.gotDecision)
	})

	t.Run("新客户端四选 decision 与 answeredBy 透传", func(t *testing.T) {
		_, err := a.AnswerToolApproval(&chat_svc.AnswerToolApprovalRequest{
			SessionID: 2, RequestID: "r3", Decision: "session", AnsweredBy: "桌面端",
		})
		require.NoError(t, err)
		assert.Equal(t, int64(2), stub.gotSessionID)
		assert.Equal(t, "r3", stub.gotRequestID)
		assert.Equal(t, agenttool.Decision{Kind: agenttool.DecisionSession, AnsweredBy: "桌面端"}, stub.gotDecision)
	})

	t.Run("非法 decision 返回错误", func(t *testing.T) {
		_, err := a.AnswerToolApproval(&chat_svc.AnswerToolApprovalRequest{
			SessionID: 2, RequestID: "r4", Decision: "bogus",
		})
		require.Error(t, err)
	})
}
