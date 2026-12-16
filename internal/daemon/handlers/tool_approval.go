package handlers

import (
	"context"

	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// AnswerToolApproval 答 toolApproval.answer:控制台按 (对话, requestId) 回答一张挂起的
// 审批卡,唤醒等着它的 agrctl 写入或插件工具调用。卡不在(答过、超时、从没有过)或不属于
// 点名的那条会话时,如实答 NoPendingToolApprovalError —— 与桌面端对过期 requestId 的
// 答复逐字相同,而不是空成功让控制台以为批准生效了。
//
// 作答会让 agentred 用自己的设备凭据提交写入或放行插件工具,所以先过 answerAuth(已登录
// 账号的调用方);没接闸时一律拒绝。
func (c *CtlSessions) AnswerToolApproval(ctx context.Context, request *agentrewire.ToolApprovalAnswerRequest) (*agentrewire.ToolApprovalAnswerResponse, error) {
	if c.answerAuth == nil {
		return nil, rpcerror.ErrUnauthorized
	}
	if err := c.answerAuth(ctx); err != nil {
		return nil, err
	}
	kind, err := agenttool.ParseDecision(request.GetDecision(), request.GetAllow())
	if err != nil {
		return nil, &protorpc.Error{Code: protorpc.CodeInvalidParams, Message: err.Error()}
	}
	answeredBy := agenttool.SanitizeAnsweredBy(request.GetAnsweredBy())
	if answeredBy == "" {
		answeredBy = peerName(ctx)
	}
	if err := c.AnswerApproval(request.GetConversationId(), request.GetRequestId(), agenttool.Decision{
		Kind:       kind,
		AnsweredBy: answeredBy,
	}); err != nil {
		return nil, err
	}
	return &agentrewire.ToolApprovalAnswerResponse{}, nil
}

// isClosed 报告 ch 是否已经关上(nil 视为没关)。
func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
