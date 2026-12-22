package chat_svc

import (
	"context"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/handlers"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
)

// ctlSendResumePollInterval 是重启后跟一张异步卡时复查子会话行的间隔。信号只是提前唤醒,
// 状态一律以会话行为准(同 agrctl wait)。
var ctlSendResumePollInterval = time.Second

// SettleOrphanedAgrctlCards 桌面启动清理的一步:本机父会话里仍是 running / waiting 的
// `--wait` agrctl 卡收成已取消;异步卡跟着子会话的真实状态处理(spec 2026-12-04 决策 7、
// 「重启与重载」)。
//
// 承载 `--wait` 的进程(shell 里的 `agrctl send --wait`)与它背后的子会话都随上一个桌面
// 进程死掉,进程内没有任何东西能再给这些卡写终态;不收,卡永远 running,后台面板只读
// 持久状态,会一直列着它(spec「卡片状态不说谎」「取消」)。
//
// 异步卡没有这样的进程:子会话可能在 agentred 上还跑着。子会话已删除 → 收成已取消;
// 那一轮已结束 → 按子会话行收尾(idle = 完成 + 最终文本,error = 失败 + 最后错误);
// 还在跑 / 等待输入 → 登记跟进,等它收口。远端父会话的卡也在其列(仓储只放行异步卡),
// 终态经注入 RPC 推给 agentred,与本机父会话写回原消息同一条写入分工。
//
// 状态走与运行期同一条写入分工(handlers.ApplyAgrctlInfo),单运行快照 runs[0] 跟着翻;
// 单张卡写失败只记 warn,不挡住其余卡。只收宿主消息建于 cutoff 之前的卡(见 orphanHost)。
func SettleOrphanedAgrctlCards(ctx context.Context, cutoff time.Time) (int, error) {
	repo := transcript_repo.Message()
	cards, err := repo.ListOpenAgrctlCards(ctx)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.SettleOrphanedAgrctlCards: list open agrctl cards failed", zap.Error(err))
		return 0, err
	}
	svc, _ := Chat().(*chatSvc)
	settled := 0
	for _, c := range cards {
		host, ok := orphanHost(ctx, repo, c, cutoff)
		if !ok {
			continue
		}
		if c.Kind == agentruntime.SubagentKindAgrctlAsync && svc != nil {
			if resumeOrSettleAsyncCard(ctx, svc, repo, c, host) {
				settled++
			}
			continue
		}
		changed := false
		_, err := repo.PatchSubagentState(ctx, c.SessionID, c.ToolCallID, func(b *blocks.SubagentStateBlock) bool {
			changed = cancelOrphanedAgrctlCard(b)
			return changed
		})
		if err != nil {
			logger.Ctx(ctx).Warn("chat_svc.SettleOrphanedAgrctlCards: settle card failed",
				zap.Int64("sessionId", c.SessionID), zap.String("toolUseId", c.ToolCallID), zap.Error(err))
			continue
		}
		if changed {
			settled++
		}
	}
	if settled > 0 {
		logger.Ctx(ctx).Info("chat_svc.SettleOrphanedAgrctlCards: settled orphaned agrctl cards",
			zap.Int("count", settled))
	}
	return settled, nil
}

// orphanHost 判断一张卡的宿主消息是否建于 cutoff(启动时刻)之前,是就交回它。清扫在聊天
// 服务就绪之后才在后台跑,启动之后新开的卡属于本进程里活着的运行,不是孤儿,不能收掉。
// 宿主消息查不到或查询失败时按「不是孤儿」处理:漏收一张卡可由下次启动补上,误收一张活卡
// 无法挽回。
func orphanHost(ctx context.Context, repo transcript_repo.MessageRepo, c transcript_repo.OpenAgrctlCard, cutoff time.Time) (*transcript_entity.Message, bool) {
	host, err := repo.FindAssistantBySubagentToolCallID(ctx, c.SessionID, c.ToolCallID)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.SettleOrphanedAgrctlCards: locate card host message failed",
			zap.Int64("sessionId", c.SessionID), zap.String("toolUseId", c.ToolCallID), zap.Error(err))
		return nil, false
	}
	return host, host != nil && host.Createtime < cutoff.UnixMilli()
}

// cancelOrphanedAgrctlCard 把一张未收尾的 `--wait` agrctl 卡写成已取消。后台卡的状态归 CLI、
// 前台卡归注入方,所以两种身份的帧各试一次,谁拥有状态谁生效;已收尾的卡、非 agrctl 的原生卡
// 一律不动。
func cancelOrphanedAgrctlCard(b *blocks.SubagentStateBlock) bool {
	if b.Origin != agentruntime.SubagentOriginAgrctl || (b.Status != "running" && b.Status != "waiting") {
		return false
	}
	const canceled = "canceled"
	for _, origin := range []string{"", agentruntime.SubagentOriginAgrctl} {
		handlers.ApplyAgrctlInfo(b, agentruntime.SubagentInfo{Origin: origin, Status: canceled}, canceled)
		if b.Status == canceled {
			return true
		}
	}
	return false
}

// resumeOrSettleAsyncCard 处理一张未收尾的异步卡:子会话那一轮已经结束就按它的结果收尾,
// 还在跑 / 等待输入就登记跟进。远端父会话的两种情况都走注入 RPC(卡片归 agentred)。
// 交回这次是否已收尾。
func resumeOrSettleAsyncCard(
	ctx context.Context, svc *chatSvc, repo transcript_repo.MessageRepo,
	c transcript_repo.OpenAgrctlCard, host *transcript_entity.Message,
) bool {
	child, err := chat_repo.Session().Find(ctx, c.ChildSessionID)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.SettleOrphanedAgrctlCards: read the child session failed; keeping the card open",
			zap.Int64("sessionId", c.SessionID),
			zap.Int64("childSessionId", c.ChildSessionID),
			zap.String("toolUseId", c.ToolCallID),
			zap.Error(err))
		return false
	}
	outcome, ended := ctlSendResumeOutcome(ctx, c.ChildSessionID, child)
	if c.Remote {
		sink := svc.resumeCtlSendSink(ctx, c, host)
		if ended {
			sink.finish(ctx, c.ChildSessionID, outcome)
			logger.Ctx(ctx).Info("chat_svc.SettleOrphanedAgrctlCards: settled remote async card from the child session",
				zap.Int64("sessionId", c.SessionID),
				zap.Int64("childSessionId", c.ChildSessionID),
				zap.String("toolUseId", c.ToolCallID),
				zap.String("status", string(outcome.Status)))
			return true
		}
		followCtlSendChild(ctx, svc, c, sink)
		return false
	}
	if ended {
		return patchAsyncCardOutcome(ctx, repo, c, outcome)
	}
	followCtlSendChild(ctx, svc, c, svc.resumeCtlSendSink(ctx, c, host))
	return false
}

// followCtlSendChild 登记子会话、把卡片写入端挂上,再起轮询等这一轮收口。
func followCtlSendChild(ctx context.Context, svc *chatSvc, c transcript_repo.OpenAgrctlCard, sink ctlSendSink) {
	w := svc.WatchCtlSend(c.ChildSessionID).(*ctlSendWatch)
	w.attach(ctx, c.SessionID, sink)
	logger.Ctx(ctx).Info("chat_svc.SettleOrphanedAgrctlCards: following an open async card's child",
		zap.Int64("sessionId", c.SessionID),
		zap.Int64("childSessionId", c.ChildSessionID),
		zap.String("toolUseId", c.ToolCallID),
		zap.Bool("remoteParent", c.Remote))
	go svc.followResumedCtlSend(ctx, w, c.ChildSessionID)
}

// ctlSendResumeOutcome 从子会话行判断那一轮是否已经结束,结束就给出卡片终态。子会话已删除
// (软删 / 查不到)是已取消;running / waiting 还没结束。
func ctlSendResumeOutcome(ctx context.Context, childID int64, sess *chat_entity.Session) (CtlSendOutcome, bool) {
	if sess == nil {
		return CtlSendOutcome{Status: CtlSendCanceled}, true
	}
	if sess.AgentStatus == "running" || sess.AgentStatus == "waiting" {
		return CtlSendOutcome{}, false
	}
	last, err := transcript_repo.Message().LatestAssistant(ctx, childID)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.ctlSendResumeOutcome: read the child's last message failed",
			zap.Int64("childSessionId", childID), zap.Error(err))
		last = nil
	}
	switch sess.AgentStatus {
	case "error":
		out := CtlSendOutcome{Status: CtlSendFailed}
		if last != nil {
			out.AssistantMessageID, out.FinalText = last.ID, last.ErrorText
		}
		if out.FinalText == "" {
			out.FinalText = "the session ended with an error"
		}
		return out, true
	}
	out := CtlSendOutcome{Status: CtlSendCompleted}
	if last != nil {
		out.AssistantMessageID = last.ID
		text, err := finalAssistantText(ctx, last.ID)
		if err != nil {
			logger.Ctx(ctx).Warn("chat_svc.ctlSendResumeOutcome: read the child's final text failed",
				zap.Int64("childSessionId", childID), zap.Int64("messageId", last.ID), zap.Error(err))
		}
		out.FinalText = text
	}
	return out, true
}

// patchAsyncCardOutcome 把异步卡的终态按注入方的写入分工落进原消息;已收尾 / 非异步卡不动。
func patchAsyncCardOutcome(ctx context.Context, repo transcript_repo.MessageRepo, c transcript_repo.OpenAgrctlCard, out CtlSendOutcome) bool {
	changed := false
	_, err := repo.PatchSubagentState(ctx, c.SessionID, c.ToolCallID, func(b *blocks.SubagentStateBlock) bool {
		if b.Origin != agentruntime.SubagentOriginAgrctl || b.Kind != agentruntime.SubagentKindAgrctlAsync ||
			(b.Status != "running" && b.Status != "waiting") {
			return false
		}
		_, _, applied := handlers.ApplyAgrctlInfo(b, agentruntime.SubagentInfo{
			Origin: agentruntime.SubagentOriginAgrctl, Status: string(out.Status), FinalText: out.FinalText,
		}, string(out.Status))
		changed = applied.Status != "" || applied.FinalText != ""
		return changed
	})
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.SettleOrphanedAgrctlCards: settle async card failed",
			zap.Int64("sessionId", c.SessionID),
			zap.Int64("childSessionId", c.ChildSessionID),
			zap.String("toolUseId", c.ToolCallID),
			zap.Error(err))
		return false
	}
	if changed {
		logger.Ctx(ctx).Info("chat_svc.SettleOrphanedAgrctlCards: settled async card from the child session",
			zap.Int64("sessionId", c.SessionID),
			zap.Int64("childSessionId", c.ChildSessionID),
			zap.String("toolUseId", c.ToolCallID),
			zap.String("status", string(out.Status)))
	}
	return changed
}

// followResumedCtlSend 重启后继续跟一张异步卡的子会话:状态以子会话行为准、反复复查
// (同 agrctl wait),轮次事件只是提前唤醒。那一轮收口时把卡片收成它的真实结果。
func (s *chatSvc) followResumedCtlSend(ctx context.Context, w *ctlSendWatch, childID int64) {
	events, cancelEvents := s.SubscribeSessionEvents(childID)
	defer cancelEvents()
	tick := time.NewTicker(ctlSendResumePollInterval)
	defer tick.Stop()
	for {
		sess, err := chat_repo.Session().Find(ctx, childID)
		if err == nil {
			if out, ended := ctlSendResumeOutcome(ctx, childID, sess); ended {
				if w.stopRequested.Load() {
					// 会话行只说这一轮结束了;被用户停掉的那一轮收成已停止,不说成完成或失败。
					out.Status = CtlSendCanceled
				}
				w.Finish(ctx, out)
				s.ctlSendWatches.CompareAndDelete(childID, w)
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case _, ok := <-events:
			if !ok {
				events = nil
			}
		case <-tick.C:
		}
	}
}
