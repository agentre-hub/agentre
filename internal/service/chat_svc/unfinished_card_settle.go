package chat_svc

import (
	"context"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/taskowner"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
)

// SettleUnfinishedNativeCards 是桌面端启动清理收尾原生任务卡的那一步(规格 2026-12-01
// 「什么时候处理」→ 桌面端启动时),交回实际改了的张数。
//
// 上一个桌面进程(连同它的 agent 进程)已经不在,它留下的、没有结果的原生卡再没有谁会给它
// 写终态:按 handlers.SettleUnfinishedSubagent 收尾(子代理已停止,命令与认不出的任务结果
// 未知,旧状态 stopped 改为已停止)。只处理本机会话里、宿主消息建于 cutoff(这次启动的时刻)
// 之前的卡;远端会话的卡归 agentred,agrctl 卡按它自己的规则(SettleOrphanedAgrctlCards)。
// 这次运行里已有进程认领(开始或重新叫起)的任务一律不动,判断与写入在同一次
// taskowner.WriteIfUnclaimed 里完成。
//
// 单张卡读写失败只记 warn、继续处理其余,下次启动再试;整份清单读不出来时交回错误。
func (s *chatSvc) SettleUnfinishedNativeCards(ctx context.Context, cutoff time.Time) (int, error) {
	cards, err := transcript_repo.Message().ListUnfinishedNativeCards(ctx, cutoff)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.SettleUnfinishedNativeCards: list unfinished native cards failed", zap.Error(err))
		return 0, err
	}
	settled := 0
	for _, c := range cards {
		changed := false
		_, err := s.taskOwners.WriteIfUnclaimed(taskowner.KeyFor(c.SessionID, c.TaskID, c.ToolCallID), func() error {
			var err error
			changed, err = s.settleListedCard(ctx, c)
			return err
		})
		if err != nil {
			logger.Ctx(ctx).Warn("chat_svc.SettleUnfinishedNativeCards: settle card failed",
				zap.Int64("sessionId", c.SessionID), zap.String("toolUseId", c.ToolCallID),
				zap.String("taskId", c.TaskID), zap.Error(err))
			continue
		}
		if changed {
			settled++
		}
	}
	logger.Ctx(ctx).Info("chat_svc.SettleUnfinishedNativeCards: settled unfinished native cards",
		zap.Int("candidates", len(cards)), zap.Int("settled", settled))
	return settled, nil
}

// settleCard 把 toolCallID 那张卡按 handlers.SettleUnfinishedSubagent 收尾(它的 agent 进程已
// 不在),交回是否改了卡。点「停止」时用它:界面只认得 tool_call_id。改了之后的事见 afterCardSettled。
//
// 判断归属(这张卡此刻能不能由调用方改)是调用方的事。
func (s *chatSvc) settleCard(ctx context.Context, sessionID int64, toolCallID string) (bool, error) {
	before := cardHost(ctx, sessionID, toolCallID, "")
	card, err := transcript_repo.Message().SettleSubagentState(ctx, sessionID, toolCallID)
	if err != nil || card == nil {
		return false, err
	}
	s.afterCardSettled(ctx, sessionID, toolCallID, before, card)
	return true, nil
}

// settleListedCard 与 settleCard 相同,但收尾的是清单交出的那一块(启动清理、进程退出):同一会话里
// 几张卡可能共用一个 tool_call_id,按它找只认得最新的那张,其余的会永远停在运行中。
//
// 判断归属是调用方的事:启动清理用 WriteIfUnclaimed、进程退出用 WriteIfOwned 包住它。
func (s *chatSvc) settleListedCard(ctx context.Context, c transcript_repo.UnfinishedCard) (bool, error) {
	before, err := transcript_repo.Message().Find(ctx, c.MessageID)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.settleListedCard: read the card's message failed; change will not be published",
			zap.Int64("sessionId", c.SessionID), zap.Int64("messageId", c.MessageID),
			zap.String("toolUseId", c.ToolCallID), zap.Error(err))
	}
	card, err := transcript_repo.Message().SettleUnfinishedCard(ctx, c)
	if err != nil || card == nil {
		return false, err
	}
	s.afterCardSettled(ctx, c.SessionID, c.ToolCallID, before, card)
	return true, nil
}

// afterCardSettled 是一张卡收尾落库之后要跟上的三件事:这张卡以新的持久序号发给对端
// (publishCardChange,before 是改写前读出的它所在的消息),已打开的界面在会话级流上看到新状态,
// 卡退出后台运行集合、会话的后台运行标记随之更新。
func (s *chatSvc) afterCardSettled(
	ctx context.Context, sessionID int64, toolCallID string, before *chat_entity.Message, card *blocks.SubagentStateBlock,
) {
	s.publishCardChange(ctx, sessionID, before)
	s.emitEarlierCardInfo(ctx, sessionID, toolCallID, agentruntime.SubagentInfo{
		Status: card.Status, Mode: card.Mode, Runs: card.Runs,
	})
	if s.removeBgRunning(sessionID, toolCallID) {
		sess, err := chat_repo.Session().Find(ctx, sessionID)
		if err != nil || sess == nil {
			logger.Ctx(ctx).Warn("chat_svc.afterCardSettled: reload session failed; running flag not pushed to open UIs",
				zap.Int64("sessionId", sessionID), zap.Error(err))
			return
		}
		s.emitBgRunningStatus(ctx, sess, AutonomousStreamName(sessionID))
	}
}
