package daemon

import (
	"context"

	dbpkg "github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/repository/session_repo"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
)

var _ handlers.SubagentCardSettlePort = transcriptStore{}

// SettleSubagentCard 按共用规则把这条对话里 toolCallID 那张卡收尾(原始 JSON 写入,保留未知
// 字段、推消息版本),交回是否改了卡。对话不在本机时 (false, nil)。
func (t transcriptStore) SettleSubagentCard(ctx context.Context, conversationID, toolCallID string) (bool, error) {
	if toolCallID == "" {
		return false, nil
	}
	ctx = dbpkg.WithContextDB(ctx, t.db)
	sessionID, err := session_repo.Session().LocalID(ctx, conversationID)
	if err != nil || sessionID == 0 {
		return false, err
	}
	card, err := transcript_repo.Message().SettleSubagentState(ctx, sessionID, toolCallID)
	return card != nil, err
}

var _ handlers.SubagentOpenCardPort = transcriptStore{}

// ListUnfinishedSubagentCards 列出这条对话里没有结果(或旧值 stopped)的原生卡(agrctl 卡不在其中),
// agent 进程退出时据它按归属收尾。对话不在本机时空清单。
func (t transcriptStore) ListUnfinishedSubagentCards(ctx context.Context, conversationID string) ([]handlers.UnfinishedSubagentCard, error) {
	ctx = dbpkg.WithContextDB(ctx, t.db)
	sessionID, err := session_repo.Session().LocalID(ctx, conversationID)
	if err != nil || sessionID == 0 {
		return nil, err
	}
	cards, err := transcript_repo.Message().ListSessionUnfinishedNativeCards(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	out := make([]handlers.UnfinishedSubagentCard, 0, len(cards))
	for _, c := range cards {
		out = append(out, listedCard(c))
	}
	return out, nil
}

// FindUnfinishedCardMessage 交回清单里这张卡所在的那条消息(正文齐全);对话不在本机、消息不在或
// 不属于这条对话时 (nil, nil)。
func (t transcriptStore) FindUnfinishedCardMessage(
	ctx context.Context, conversationID string, card handlers.UnfinishedSubagentCard,
) (*transcript_entity.Message, error) {
	ctx = dbpkg.WithContextDB(ctx, t.db)
	sessionID, err := session_repo.Session().LocalID(ctx, conversationID)
	if err != nil || sessionID == 0 {
		return nil, err
	}
	msg, err := transcript_repo.Message().Find(ctx, card.MessageID)
	if err != nil || msg == nil || msg.SessionID != sessionID {
		return nil, err
	}
	return msg, nil
}

// SettleUnfinishedSubagentCard 按共用规则收尾清单里的这张卡(按它的块身份,原始 JSON 写入,保留未知
// 字段、推消息版本),交回是否改了卡。对话不在本机时 (false, nil)。
func (t transcriptStore) SettleUnfinishedSubagentCard(
	ctx context.Context, conversationID string, card handlers.UnfinishedSubagentCard,
) (bool, error) {
	ctx = dbpkg.WithContextDB(ctx, t.db)
	sessionID, err := session_repo.Session().LocalID(ctx, conversationID)
	if err != nil || sessionID == 0 {
		return false, err
	}
	settled, err := transcript_repo.Message().SettleUnfinishedCard(ctx, transcript_repo.UnfinishedCard{
		SessionID: sessionID, MessageID: card.MessageID, BlockIdx: card.BlockIdx,
		ToolCallID: card.ToolCallID, TaskID: card.TaskID,
	})
	return settled != nil, err
}

// listedCard 把仓储清单里的一张卡翻成 handlers 的定位键(会话身份由调用方带着)。
func listedCard(c transcript_repo.UnfinishedCard) handlers.UnfinishedSubagentCard {
	return handlers.UnfinishedSubagentCard{
		MessageID: c.MessageID, BlockIdx: c.BlockIdx, ToolCallID: c.ToolCallID, TaskID: c.TaskID,
	}
}

// settleUnfinishedCards 是 agentred 启动清理收尾原生任务卡的那一步(规格 2026-12-01「什么时候处理」
// → agentred 启动时),交回实际改了的张数。
//
// 它在 New 里、接受连接之前跑:此刻没有任何新进程,库里没有结果的原生卡都属于上一个 agentred
// 进程(连同它的 agent 进程),再没有谁会给它们写终态。按共用规则收尾(子代理已停止,命令与认不出
// 的任务结果未知,旧状态 stopped 改为已停止);agrctl 卡不动。改动经 handlers.CardSettler 取新的
// 持久序号 —— 没有对端在线也取,重连的桌面端从台账里按游标补得到。
//
// 单张卡失败(找不到所属对话、读写出错)只记 warn、继续处理其余,下次启动再试;整份清单读不出来
// 时交回错误,由调用方让启动失败。
func settleUnfinishedCards(ctx context.Context, gormDB *gorm.DB, store transcriptStore) (int, error) {
	ctx = dbpkg.WithContextDB(ctx, gormDB)
	cards, err := transcript_repo.Message().ListAllUnfinishedNativeCards(ctx)
	if err != nil {
		return 0, err
	}
	if len(cards) == 0 {
		return 0, nil
	}
	conversations, err := conversationIDsByLocalID(ctx)
	if err != nil {
		return 0, err
	}
	settler := handlers.CardSettler{Open: store, Transcript: store}
	settled := 0
	for _, c := range cards {
		conversationID, ok := conversations[c.SessionID]
		if !ok {
			logger.Ctx(ctx).Warn("daemon.settleUnfinishedCards: card has no session; skipped",
				zap.Int64("sessionId", c.SessionID), zap.String("toolUseId", c.ToolCallID))
			continue
		}
		changed, err := settler.SettleListed(ctx, conversationID, listedCard(c))
		if err != nil {
			logger.Ctx(ctx).Warn("daemon.settleUnfinishedCards: settle card failed; skipped",
				zap.String("conversationId", conversationID), zap.String("toolUseId", c.ToolCallID),
				zap.String("taskId", c.TaskID), zap.Error(err))
			continue
		}
		if changed {
			settled++
		}
	}
	logger.Ctx(ctx).Info("daemon.settleUnfinishedCards: settled unfinished native cards",
		zap.Int("candidates", len(cards)), zap.Int("settled", settled))
	return settled, nil
}

// conversationIDsByLocalID 把本机数字主键翻成对话身份(finishedCards 按 conversation_id 工作)。
func conversationIDsByLocalID(ctx context.Context) (map[int64]string, error) {
	const page = 500
	out := map[int64]string{}
	for offset := 0; ; offset += page {
		rows, err := session_repo.Session().ListAll(ctx, session_repo.ListFilter{}, offset, page)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			out[row.ID] = row.ConversationID
		}
		if len(rows) < page {
			return out, nil
		}
	}
}
