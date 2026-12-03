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
// msg 是按 tool_call_id 找到的最新那张卡所在的消息,status 是那张卡此刻的状态。帧不带块的
// 归属,同一会话里几张卡共用这个 tool_call_id 时由 routeSharedCard 挑出能合法接住它的那张。
func (c *durableCards) writeBackNativeCard(ctx context.Context, msg *chat_entity.Message, status string, done agentruntime.SubagentDone) {
	ctx = context.WithoutCancel(ctx) // 已经流出去的内容必须落库
	w := cardWriteBack{
		sessionID: c.sessionID, launchMsgID: msg.ID, toolCallID: done.ToolCallID, liveStream: c.liveStream,
		apply: applyDurableCardFrame,
	}
	if !isInFlightStatus(status) {
		target, shared, ok := c.routeSharedCard(ctx, done)
		if !ok {
			return
		}
		if shared {
			msg = target
			w.launchMsgID, w.inLaunchMsg = target.ID, true
			w.apply = func(sb *blocks.SubagentStateBlock, ev agentruntime.Event) map[string]any {
				// 挑选之后、加锁之前那张卡可能刚被改过:锁里再判一次。
				if !cardTakesUpdate(sb.Status, done.Info.Status) {
					return nil
				}
				return applyDurableCardFrame(sb, ev)
			}
		}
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

// routeSharedCard 在最新那张卡已有结果时,看同一会话里还有没有别的卡共用 done 的 tool_call_id,
// 交回快照该落到的那张卡所在的消息(整条正文,作为改写之前的那一份)。shared=false 表示只有一张
// 卡,照旧按 tool_call_id 写;ok=false 表示没有一张能合法接住它(或读库失败),这一帧不写。
func (c *durableCards) routeSharedCard(ctx context.Context, done agentruntime.SubagentDone) (target *chat_entity.Message, shared, ok bool) {
	cards, err := cardsSharingToolCallID(ctx, c.sessionID, done.ToolCallID)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.writeBackNativeCard: list cards sharing the tool call failed; snapshot dropped",
			zap.Int64("sessionId", c.sessionID), zap.String("toolCallId", done.ToolCallID), zap.Error(err))
		return nil, false, false
	}
	if len(cards) < 2 {
		return nil, false, true
	}
	statuses := make([]string, len(cards))
	for i, card := range cards {
		statuses[i] = card.status
	}
	i := routeCardUpdate(statuses, done.Info.Status)
	if i < 0 {
		logger.Ctx(ctx).Info("chat_svc.writeBackNativeCard: no card sharing the tool call can take the snapshot; dropped",
			zap.Int64("sessionId", c.sessionID), zap.String("toolCallId", done.ToolCallID),
			zap.String("status", done.Info.Status), zap.Int("cards", len(cards)))
		return nil, false, false
	}
	target, err = transcript_repo.Message().Find(ctx, cards[i].messageID)
	if err != nil || target == nil {
		logger.Ctx(ctx).Warn("chat_svc.writeBackNativeCard: read the chosen card's message failed; snapshot dropped",
			zap.Int64("sessionId", c.sessionID), zap.String("toolCallId", done.ToolCallID),
			zap.Int64("messageId", cards[i].messageID), zap.Error(err))
		return nil, false, false
	}
	return target, true, true
}

// sharedCard 共用一个 tool_call_id 的卡之一:它所在的消息与此刻的状态。
type sharedCard struct {
	messageID int64
	status    string
}

// cardsSharingToolCallID 列出本会话里 tool_call_id 为 toolCallID 的卡,新消息在前。元数据全量、
// 块只按类型补 subagent_state 一类,与 earlierOpenCardsOfTask 同一种读法。
func cardsSharingToolCallID(ctx context.Context, sessionID int64, toolCallID string) ([]sharedCard, error) {
	metas, err := transcript_repo.Message().ListMeta(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	assistants := make([]*chat_entity.Message, 0, len(metas))
	for _, m := range metas {
		if m.Role == "assistant" {
			assistants = append(assistants, m)
		}
	}
	if len(assistants) == 0 {
		return nil, nil
	}
	if err := transcript_repo.Message().FillBlocksByType(ctx, assistants, []string{"subagent_state"}); err != nil {
		return nil, err
	}
	var cards []sharedCard
	for i := len(assistants) - 1; i >= 0; i-- { // ListMeta 按 seq 升序
		var stored []cagoblocks.StoredBlock
		if err := json.Unmarshal([]byte(assistants[i].BlocksJSON), &stored); err != nil {
			return nil, err
		}
		for _, b := range stored {
			var sb blocks.SubagentStateBlock
			if b.Type == "subagent_state" && json.Unmarshal(b.Data, &sb) == nil && sb.ParentToolCallID == toolCallID {
				cards = append(cards, sharedCard{messageID: assistants[i].ID, status: sb.Status})
			}
		}
	}
	return cards, nil
}

// routeCardUpdate 在共用一个 tool_call_id 的几张卡里(statuses 新卡在前)挑出状态为 update 的
// 一次改写该落到的那张,交回下标;没有一张能合法接住它时交回 -1。只有一张卡时总是它(规则不变)。
// 优先最新的还没有结果的卡;否则最新的一张 cardTakesUpdate 的卡。
//
// 前端 background-tasks/flip-subagent-status.ts 的 pickSharedCard 按同一规则挑:界面与库改的是
// 同一张。
func routeCardUpdate(statuses []string, update string) int {
	if len(statuses) == 1 {
		return 0
	}
	for i, s := range statuses {
		if isInFlightStatus(s) {
			return i
		}
	}
	for i, s := range statuses {
		if cardTakesUpdate(s, update) {
			return i
		}
	}
	return -1
}

// cardTakesUpdate 报告一张状态为 card 的卡(它与别的卡共用 tool_call_id)能否接住状态为 update
// 的改写(规格 2026-12-01「之后又收到消息」):没有结果的卡什么都接;不带结果的改写(进度、
// 重新叫起)哪张都能接;已有结果的卡只让明确的结果(已完成、失败)替换「已停止」「结果未知」——
// 收尾一类的结果不改写已有结果的卡。
func cardTakesUpdate(card, update string) bool {
	switch {
	case isInFlightStatus(card), update == "", isInFlightStatus(update):
		return true
	case update == "completed" || update == "failed":
		return card == "canceled" || card == "unknown"
	}
	return false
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
		before := cardHost(ctx, c.sessionID, id, "")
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
