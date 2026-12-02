package chat_svc

import (
	"context"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
)

// publishCardChange 是桌面端会话里轮外改写卡片之后的唯一出口:把 before 所在的那条消息这次
// 改动过的持久帧,以新的持久序号重新发出(规格 2026-12-01「同步到网页」,决策 11)。
//
// before 是改写**之前**读出的那条消息(卡片所在的那一条);改写之后的那一份在这里重读。没有
// 对端 attach 时号照样落进台账,有对端时马上推给它们;内容没变就不取号。卡留在原消息里。
// before 为 nil(改写前没找到卡)时什么都不做。
//
// 改写卡片的写入(翻转、恢复、停止、进度与步骤写回)都要在落库之后调它:不随任何一轮发布的
// 改动,不走这里网页与 server 的会话副本就永远停在旧状态。
func (s *chatSvc) publishCardChange(ctx context.Context, sessionID int64, before *chat_entity.Message) {
	if sessionID <= 0 || before == nil || before.ID <= 0 {
		return
	}
	after, err := transcript_repo.Message().Find(ctx, before.ID)
	if err != nil || after == nil {
		logger.Ctx(ctx).Warn("chat_svc.publishCardChange: reload the rewritten message failed; change not published",
			zap.Int64("sessionId", sessionID), zap.Int64("messageId", before.ID), zap.Error(err))
		return
	}
	s.peerStream().PublishMessageChange(ctx, sessionID, before, after)
}

// cardHost 读出 toolCallID 那张卡此刻所在的消息,作为一次改写之前的那一份(交给
// publishCardChange)。按 tool call 找不到且 taskID 非空时按 task_id 找,与仓储按 task_id
// 翻转 / 恢复认的是同一张卡。读不到时交回 nil 并记 warn:改写照做,只是这次改动不发给对端。
func cardHost(ctx context.Context, sessionID int64, toolCallID, taskID string) *chat_entity.Message {
	var msg *chat_entity.Message
	var err error
	if toolCallID != "" {
		msg, err = transcript_repo.Message().FindAssistantBySubagentToolCallID(ctx, sessionID, toolCallID)
	}
	if err == nil && msg == nil && taskID != "" {
		msg, err = transcript_repo.Message().FindAssistantBySubagentTaskID(ctx, sessionID, taskID)
	}
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.cardHost: locate the card's message failed; change will not be published",
			zap.Int64("sessionId", sessionID), zap.String("toolUseId", toolCallID), zap.String("taskId", taskID),
			zap.Error(err))
		return nil
	}
	return msg
}

// flipCard 把 toolCallID 那张卡翻成 status(summary 非空时一并写入),并把改动发给对端。
// 交回实际翻转的那张卡的 tool_call_id,口径同 MessageRepo.FlipSubagentStatus。
func (s *chatSvc) flipCard(ctx context.Context, sessionID int64, toolCallID, taskID, status, summary string) (string, error) {
	before := cardHost(ctx, sessionID, toolCallID, taskID)
	flipped, err := transcript_repo.Message().FlipSubagentStatus(ctx, sessionID, toolCallID, taskID, status, summary)
	if err != nil || flipped == "" {
		return flipped, err
	}
	s.publishCardChange(ctx, sessionID, before)
	return flipped, nil
}

// resumeCard 按 task_id 把更早那张卡推回 status,并把改动发给对端。交回那张卡的 tool_call_id,
// 口径同 MessageRepo.ResumeSubagentByTaskID。
func (s *chatSvc) resumeCard(ctx context.Context, sessionID int64, taskID, status string) (string, error) {
	before := cardHost(ctx, sessionID, "", taskID)
	owner, err := transcript_repo.Message().ResumeSubagentByTaskID(ctx, sessionID, taskID, status)
	if err != nil || owner == "" {
		return owner, err
	}
	s.publishCardChange(ctx, sessionID, before)
	return owner, nil
}
