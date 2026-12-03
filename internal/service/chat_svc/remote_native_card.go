package chat_svc

import (
	"context"
	"encoding/json"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
)

// ── 持久帧里落在更早消息的原生卡(远端父会话)──────────────────────────────────────────
//
// agentred 改写一张原生卡(后台任务在别的轮完成、agent 退出、agentred 重启时收尾)后,把卡片
// 整份快照以新 seq 的 SubagentDone 持久帧发来。桌面端在线时随实时帧、断连重连或重启后随补齐
// 拉到它,都经 durableCards 到这里。

// writeBackNativeCard 把 agentred 发来的一张原生卡快照落到桌面端:原消息里那张卡、桌面端为
// 同一个任务重新叫起过的那张更早的卡、后台运行集合,以及打开着的界面。
//
// 原卡照快照写(与 agrctl 卡同一条写回路径与规则,applyDurableCardFrame):agentred 是这张卡
// 的执行方,它发来的就是事实。快照没落库(找不到卡、读-改-写失败)时后两步都不做,理由同
// subagentFlipperAdapter:界面与集合不能跑在库的前面。
//
// msg 是按 tool_call_id 找到的那张卡(最新的还没有结果的卡,没有时最新的那张)所在的消息,status
// 是那张卡此刻的状态。帧不带块的归属:同一会话里几张卡共用这个 tool_call_id 时,快照落到按共用规则
// (handlers.RouteSharedCard)能接住它的那张 —— 挑选与改写都在仓储的会话锁里(PatchSubagentStateFor),
// 改写之前读出的宿主消息按同一规则找(FindAssistantForSubagentUpdate)。
func (c *durableCards) writeBackNativeCard(ctx context.Context, msg *chat_entity.Message, status string, done agentruntime.SubagentDone) {
	ctx = context.WithoutCancel(ctx) // 已经流出去的内容必须落库
	if !isInFlightStatus(status) && done.Info.Status != "" {
		// 没有还没结果的卡:能接住这份快照的可能是更早的那张,也可能一张都没有。
		target, err := transcript_repo.Message().FindAssistantForSubagentUpdate(ctx, c.sessionID, done.ToolCallID, done.Info.Status)
		if err != nil {
			logger.Ctx(ctx).Warn("chat_svc.writeBackNativeCard: locate the card that takes the snapshot failed; dropped",
				zap.Int64("sessionId", c.sessionID), zap.String("toolCallId", done.ToolCallID),
				zap.String("status", done.Info.Status), zap.Error(err))
			return
		}
		if target == nil {
			logger.Ctx(ctx).Info("chat_svc.writeBackNativeCard: no card sharing the tool call can take the snapshot; dropped",
				zap.Int64("sessionId", c.sessionID), zap.String("toolCallId", done.ToolCallID),
				zap.String("status", done.Info.Status))
			return
		}
		msg = target
	}
	w := cardWriteBack{
		sessionID: c.sessionID, launchMsgID: msg.ID, toolCallID: done.ToolCallID, liveStream: c.liveStream,
		apply: applyDurableCardFrame, update: done.Info.Status,
	}
	if !c.svc.writeBackCard(ctx, w, []agentruntime.Event{done}) {
		return
	}
	// msg 是写回之前读出的那条消息:这张卡的新状态以新的持久序号发给对端(内容没变则不取号)。
	c.svc.publishCardChange(ctx, c.sessionID, msg)
	followed := c.followResumedCards(ctx, msg.Seq, done)
	if status := done.Info.Status; status == "" || isInFlightStatus(status) {
		return
	}
	for _, id := range append([]string{done.ToolCallID}, followed...) {
		c.svc.reconcileBgRunningOnComplete(ctx, c.sess, id, c.liveStream)
	}
}

// followResumedCards 让桌面端按 task_id 重新叫起过的那张更早的卡跟上快照的状态,交回改过的卡。
//
// 跨轮恢复(SendMessage)时,桌面端把更早那张卡推回运行态(ResumeSubagentByTaskID),agentred
// 却不认领跨轮恢复,恢复段的卡是后一条消息里的另一张、同一个 task_id。agentred 之后只改它
// 自己那张;桌面端那张更早的卡不跟着走,就一直停在运行中。
//
// 跟着走的只有:同一个 task_id、在快照那张卡所在消息**之前**的消息里、还没有结果的原生卡。
// 已有结果的不改写;后面消息里的卡可能属于新起的进程,不动;agrctl 卡按它自己的规则。只改
// 状态与结论(与 FlipSubagentInBlockData 同口径),恢复记录等其余字段原样保留。
func (c *durableCards) followResumedCards(ctx context.Context, beforeSeq int, done agentruntime.SubagentDone) []string {
	info := done.Info
	if info.TaskID == "" || info.Status == "" {
		return nil
	}
	ids, err := earlierOpenCardsOfTask(ctx, c.sessionID, beforeSeq, info.TaskID, done.ToolCallID)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.followResumedCards: list earlier cards failed",
			zap.Int64("sessionId", c.sessionID), zap.String("taskId", info.TaskID), zap.Error(err))
		return nil
	}
	var followed []string
	for _, id := range ids {
		changed := false
		before := cardHost(ctx, c.sessionID, id, "", "")
		_, err := transcript_repo.Message().PatchSubagentState(ctx, c.sessionID, id, func(sb *blocks.SubagentStateBlock) bool {
			changed = followsTask(sb, info.TaskID) && sb.Status != info.Status
			if !changed {
				return false
			}
			sb.Status = info.Status
			if info.Summary != "" {
				sb.Summary = info.Summary
			}
			return true
		})
		if err != nil {
			logger.Ctx(ctx).Warn("chat_svc.followResumedCards: patch resumed card failed",
				zap.Int64("sessionId", c.sessionID), zap.String("toolUseId", id), zap.Error(err))
			continue
		}
		if !changed {
			continue
		}
		c.svc.publishCardChange(ctx, c.sessionID, before)
		c.svc.emitEarlierCardStatus(ctx, c.sessionID, id, info.Status, info.Summary)
		followed = append(followed, id)
	}
	return followed
}

// followsTask 报告这张卡会不会跟着同一个任务的快照走:同一个 task_id、原生卡、还没有结果。
func followsTask(sb *blocks.SubagentStateBlock, taskID string) bool {
	return sb.TaskID == taskID && sb.Origin != agentruntime.SubagentOriginAgrctl && isInFlightStatus(sb.Status)
}

// earlierOpenCardsOfTask 列出 seq 小于 beforeSeq 的消息里会跟着 taskID 走的卡(不含 exclude)。
// 元数据全量、块只按类型补 subagent_state 一类,不读整条转录。
func earlierOpenCardsOfTask(ctx context.Context, sessionID int64, beforeSeq int, taskID, exclude string) ([]string, error) {
	metas, err := transcript_repo.Message().ListMeta(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	earlier := make([]*chat_entity.Message, 0, len(metas))
	for _, m := range metas {
		if m.Seq < beforeSeq && m.Role == "assistant" {
			earlier = append(earlier, m)
		}
	}
	if len(earlier) == 0 {
		return nil, nil
	}
	if err := transcript_repo.Message().FillBlocksByType(ctx, earlier, []string{"subagent_state"}); err != nil {
		return nil, err
	}
	var ids []string
	for _, m := range earlier {
		var stored []cagoblocks.StoredBlock
		if err := json.Unmarshal([]byte(m.BlocksJSON), &stored); err != nil {
			return nil, err
		}
		for _, b := range stored {
			var sb blocks.SubagentStateBlock
			if b.Type != "subagent_state" || json.Unmarshal(b.Data, &sb) != nil {
				continue
			}
			if sb.ParentToolCallID != exclude && followsTask(&sb, taskID) {
				ids = append(ids, sb.ParentToolCallID)
			}
		}
	}
	return ids, nil
}
