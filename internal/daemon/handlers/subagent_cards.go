package handlers

import (
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// followSubagentCards 接上会话当前进程的轮外卡片更新(agentruntime.SubagentCardSource),写回卡片所在
// 的消息并推给对端。runtime 没有这类更新、或这个进程的更新已有人在收时什么都不做。
//
// 子代理在轮外的步骤不写:桌面端收到的持久帧不带消息归属,原生卡只认整份快照。工具数、状态与结论
// 都在快照里;步骤在派出它的那一轮里照常记录。
func (h *RuntimeHandlers) followSubagentCards(em *sessionEmitter, rt agentruntime.Runtime) {
	src, ok := rt.(agentruntime.SubagentCardSource)
	if !ok {
		return
	}
	updates := src.SubagentCardUpdates(em.rid)
	if updates == nil {
		return
	}
	injector := SubagentCardInjector{
		NotifyFor: h.deps.NotifyFor, Ctl: h.deps.Ctl, Transcript: h.deps.Transcript, Cards: h.deps.SubagentCards,
	}
	// 订阅活着 = 会话进程活着:它还在跑的子代理要继续用桌面端附带的供应商凭据(见 holdRunLeases)。
	h.sessionProcessStarted(em.rid)
	h.background.Go(func() {
		defer h.sessionProcessEnded(em.rid)
		gone := map[string]bool{} // 找不到的卡不再找:每找一次都可能要等一轮收口
		for update := range updates {
			events := cardFrames(update.Events)
			if len(events) == 0 || gone[update.ToolCallID] || agentruntime.AdmitTurn() != nil {
				continue // 正在停止时不与停止抢库,还在跑的卡留给下次启动清理
			}
			found, err := injector.injectAfterTurn(em, update.ToolCallID, events)
			if err != nil {
				logger.Ctx(em.ctx).Warn("handlers.RuntimeHandlers.followSubagentCards: write card failed",
					zap.String("conversationId", em.conversationID), zap.String("toolUseId", update.ToolCallID), zap.Error(err))
				continue
			}
			gone[update.ToolCallID] = !found
		}
	})
}

// injectAfterTurn 同 Inject;找不到卡而有一轮在跑时,派出它的可能正是这一轮、那次调用还没处理到,
// 等它收口再找一次。
func (j SubagentCardInjector) injectAfterTurn(em *sessionEmitter, toolCallID string, events []agentruntime.Event) (bool, error) {
	// 先取那一轮再写:反过来的话,它可能恰好在两步之间收口。
	ended := j.Ctl.turnEnded(em.rid)
	found, err := j.Inject(em.ctx, em.peer, em.conversationID, toolCallID, events)
	if found || err != nil || ended == nil {
		return found, err
	}
	<-ended
	return j.Inject(em.ctx, em.peer, em.conversationID, toolCallID, events)
}

// turnEnded 交回 rid 此刻在跑的那一轮收口的信号,没有在跑的轮时为 nil。
func (c *CtlSessions) turnEnded(rid int64) <-chan struct{} {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.sessions[rid]
	if s == nil {
		return nil
	}
	if t, ok := s.turn.(interface{ ended() <-chan struct{} }); ok {
		return t.ended()
	}
	return nil
}

// cardFrames 留下写在卡片本身上的事件。
func cardFrames(events []agentruntime.Event) []agentruntime.Event {
	var out []agentruntime.Event
	for _, ev := range events {
		switch ev.(type) {
		case agentruntime.SubagentStarted, agentruntime.SubagentProgress, agentruntime.SubagentDone:
			out = append(out, ev)
		}
	}
	return out
}
