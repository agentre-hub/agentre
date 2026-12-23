package chat_svc

import (
	"context"
	"fmt"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
)

// followSubagentCards 接上会话当前进程的轮外卡片更新(agentruntime.SubagentCardSource),把它们写回
// 卡片所在的原消息。runner 没有这类更新、或这个进程的更新已有人在收时什么都不做。
func (s *chatSvc) followSubagentCards(sessionID int64, runner any) {
	src, ok := runner.(agentruntime.SubagentCardSource)
	if !ok || sessionID <= 0 {
		return
	}
	updates := src.SubagentCardUpdates(sessionID)
	if updates == nil {
		return
	}
	s.cardFollowers.Go(func() {
		ctx := context.Background()
		gone := map[string]bool{} // 找不到的卡不再找:每找一次都可能要等一轮收尾
		for update := range updates {
			switch {
			case gone[update.ToolCallID]:
			case agentruntime.AdmitTurn() != nil:
				// 退出应用的收尾已经开始,不与它抢数据库;还在跑的卡留给下次启动清理。
			case !s.writeBackSubagentCard(ctx, sessionID, update):
				gone[update.ToolCallID] = true
				logger.Ctx(ctx).Warn("chat_svc.followSubagentCards: card not found; its updates are dropped",
					zap.Int64("sessionId", sessionID), zap.String("toolCallId", update.ToolCallID))
			}
		}
	})
}

// writeBackSubagentCard 把一批更新写回那张卡,交回是否找到了它。
func (s *chatSvc) writeBackSubagentCard(ctx context.Context, sessionID int64, update agentruntime.SubagentCardUpdate) bool {
	msg := s.cardMessageAfterTurn(ctx, sessionID, update.ToolCallID)
	if msg == nil {
		return false
	}
	for _, ev := range update.Events {
		s.publishPeerEvent(sessionID, ev)
	}
	w := cardWriteBack{
		sessionID: sessionID, launchMsgID: msg.ID, toolCallID: update.ToolCallID, apply: s.applyRuntimeCardFrame,
	}
	if t := s.activeTurn(sessionID); t != nil {
		w.liveStream = t.stream
	}
	s.writeBackCard(ctx, w, update.Events)
	// msg 是写回之前读出的那一份。
	s.publishCardChange(ctx, sessionID, msg)
	s.trackCardUpdate(ctx, sessionID, update)
	return true
}

// cardMessageAfterTurn 找出承载 toolCallID 那张卡的消息,没有时为 nil。派出它的那一轮可能还没收完
// 尾:卡片还没落库,或者那一行还要整条保存一次,先等它收完。
func (s *chatSvc) cardMessageAfterTurn(ctx context.Context, sessionID int64, toolCallID string) *chat_entity.Message {
	// 先取那一轮再找:反过来的话,它可能恰好在两步之间收完尾。
	t := s.activeTurn(sessionID)
	msg := findCardMessage(ctx, sessionID, toolCallID)
	if t == nil || (msg != nil && t.finalSaveOf(msg.ID) == nil) {
		return msg
	}
	<-t.over()
	return findCardMessage(ctx, sessionID, toolCallID)
}

func findCardMessage(ctx context.Context, sessionID int64, toolCallID string) *chat_entity.Message {
	msg, err := transcript_repo.Message().FindAssistantBySubagentToolCallID(ctx, sessionID, toolCallID)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.findCardMessage: locate the card's message failed",
			zap.Int64("sessionId", sessionID), zap.String("toolCallId", toolCallID), zap.Error(err))
		return nil
	}
	return msg
}

// applyRuntimeCardFrame 按轮内同一套规则(dispatcher 的 handler)把一帧落到卡上,交回要发给界面的
// 实时事件(未生效为 nil)。
func (s *chatSvc) applyRuntimeCardFrame(sb *blocks.SubagentStateBlock, ev agentruntime.Event) map[string]any {
	ctx := context.Background()
	acc := turn.New()
	acc.AddBlock(sb, "subagent_state:"+sb.ParentToolCallID)
	var live lastPayload
	if err := s.dispatcher.Apply(ctx, ev, acc, &live, &turn.TurnContext{}); err != nil {
		logger.Ctx(ctx).Warn("chat_svc.applyRuntimeCardFrame: dispatcher Apply failed",
			zap.String("toolCallId", sb.ParentToolCallID),
			zap.String("eventType", fmt.Sprintf("%T", ev)), zap.Error(err))
		return nil
	}
	return live.payload
}

// lastPayload 留住 handler 发出的那一条实时事件。
type lastPayload struct{ payload map[string]any }

func (e *lastPayload) Emit(_ context.Context, _ string, raw any) { e.payload, _ = raw.(map[string]any) }

// trackCardUpdate 让会话的在跑集合跟上这批更新的最后一个状态。
func (s *chatSvc) trackCardUpdate(ctx context.Context, sessionID int64, update agentruntime.SubagentCardUpdate) {
	changed := false
	for _, ev := range update.Events {
		switch ev.(type) {
		case agentruntime.SubagentStarted:
			changed = s.addProcessBgRunning(sessionID, 0, update.ToolCallID) || changed
		case agentruntime.SubagentDone:
			changed = s.removeBgRunning(sessionID, update.ToolCallID) || changed
		}
	}
	if changed {
		s.pushSessionBgRunning(ctx, sessionID)
	}
}
