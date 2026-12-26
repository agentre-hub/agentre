package handlers

import (
	"context"
	"errors"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/turnstate"
)

// queued_turn.go:引擎从自己的队列里取出排着的插话、自己开的一轮(AutonomousTurn.Queued)。它是
// 用户的一轮:转录以那几条起手,停得下来,收尾同 fanout。刚结束的那一轮怎么等到它见 turnhandover。

// queuedHandover 是结束的那一轮交给下一轮的东西。
type queuedHandover struct {
	// stop 是为下一轮登记好的停止记号;为 nil 时由它自己登记。
	stop *turnStop
}

type turnSeat = turnhandover.Turn[*queuedHandover]

func steerIDs(steers []agentruntime.ConsumedSteer) []string {
	ids := make([]string, 0, len(steers))
	for _, st := range steers {
		if st.QueuedID != "" {
			ids = append(ids, st.QueuedID)
		}
	}
	return ids
}

// steersPrompt 把一批插话按原顺序合成一次提问:文字、附件(含文字块)、来源(各取第一条非空的)。
func steersPrompt(steers []agentruntime.ConsumedSteer) (string, []blocks.ContentBlock, transcript.UserSource) {
	var (
		source transcript.UserSource
		images []blocks.ImageBlock
	)
	for _, st := range steers {
		images = append(images, st.Images()...)
		if source.Device == "" && source.Name == "" {
			source.Device, source.Name = st.SourcePeer, st.SourceName
		}
		source.SurfaceReplies = append(source.SurfaceReplies, st.SurfaceReplies...)
		if source.Note == "" {
			source.Note = st.Note
		}
	}
	text := joinSteerTexts(steers)
	return text, agentruntime.SteerBlocks(text, images), source
}

// awaitQueuedTurn 在一轮正常结束、转录已收口之后等引擎为还没有下落的插话开下一轮。opened 表示
// 开了:会话行留在 running,停止记号也已经交给它。undelivered 表示收下的插话不会再送达,见
// reportUndelivered。
func (h *RuntimeHandlers) awaitQueuedTurn(em *sessionEmitter, seat *turnSeat, stop *turnStop) (opened, undelivered bool) {
	next, outcome := seat.Next(context.Background(), false)
	switch outcome {
	case turnhandover.Opened:
		next.stop, _ = liveTurnStops.succeed(em.rid, stop)
		return true, false
	case turnhandover.EngineGone:
		left := turnhandover.MessageIDs(h.queue.table.AbandonAll(em.rid))
		logger.Ctx(em.ctx).Warn("handlers.RuntimeHandlers.awaitQueuedTurn: engine will not answer the messages it accepted; left to the user",
			zap.String("conversationId", em.conversationID), zap.Strings("queuedIds", left))
		return false, true
	}
	return false, stop.requested()
}

// awaitsQueuedTurn 报一轮收尾时还要不要等引擎开下一轮。出错、被停止或不能再续跑(canReplaySteers)
// 时不等,还排着的全部转成「未发送」,不论由谁开下一轮:留在引擎里的话,下一轮一结束它们又会自己跑
// 起来。undelivered 见 reportUndelivered。
func (h *RuntimeHandlers) awaitsQueuedTurn(em *sessionEmitter, origin *turnOrigin, result *agentruntime.RunResult, stop *turnStop, frame wire.RunResultDoneFrame) (awaits, undelivered bool) {
	if !h.queue.table.Queued(em.rid) {
		return false, false
	}
	if frame.StopErrMsg != "" || stop.requested() || !h.canReplaySteers(em, origin, result) {
		h.abandonQueued(em.ctx, origin.rt, em.conversationID, em.rid)
		return false, true
	}
	return len(h.queue.table.Owed(em.rid)) > 0, false
}

// reportUndelivered 让正常跑完的一轮的终态帧也说明有插话没送出去:客户端见到正常结束会以为排着的
// 都有了去处,把它们悄悄收掉;见到停止才交还给用户。桌面端对自己的对端同样这么报。
func reportUndelivered(frame *wire.RunResultDoneFrame) {
	if frame.StopErrMsg == "" {
		frame.StopErrMsg, frame.StopErrCode = agentruntime.ErrAborted.Error(), turnstate.AbortedCode
	}
}

// abandonQueued 撤回引擎里排着的插话,连同它没交代下落的一起转成「未发送」,与桌面端
// chat_svc.abandonOwed 同一口径:排着的随出错或停下的一轮作废,只有问不到引擎时才警告。
func (h *RuntimeHandlers) abandonQueued(ctx context.Context, rt any, conversationID string, rid int64) {
	var err error
	if canceler, ok := rt.(agentruntime.SteerCanceler); ok {
		_, err = canceler.CancelSteer(ctx, rid, "")
	}
	left := turnhandover.MessageIDs(h.queue.table.AbandonAll(rid))
	fields := []zap.Field{zap.String("conversationId", conversationID), zap.Strings("queuedIds", left)}
	switch {
	case err != nil && !errors.Is(err, agentruntime.ErrNoActiveTurn):
		logger.Ctx(ctx).Warn("handlers.RuntimeHandlers.abandonQueued: withdraw failed; the engine may still run queued messages",
			append(fields, zap.Error(err))...)
	case len(left) > 0:
		logger.Ctx(ctx).Info("handlers.RuntimeHandlers.abandonQueued: undelivered messages left to the user",
			append(fields, zap.Int("count", len(left)))...)
	}
}

// consumedSteers 记下引擎报告读走的几条已经有了下落,并盖上提交方来源(R17)。它们写进对话之后才移出
// 队列,见 turnTranscript.delivered。
func (h *RuntimeHandlers) consumedSteers(rid int64, sc agentruntime.SteerConsumed) agentruntime.SteerConsumed {
	h.queue.table.Settle(rid, steerIDs(sc.Steers)...)
	sc.Steers = h.queue.stamped(rid, sc.Steers)
	return sc
}

// stopHandover 停掉正等着引擎开下一轮的会话。交回 false 表示没有在等的,按在跑的一轮中断。
//
// 引擎此刻多半没有在跑的一轮,中断会说「没有可停的」;它若恰好刚开了一轮,这一次中断打在那一轮上。
func (h *RuntimeHandlers) stopHandover(ctx context.Context, req *agentrewire.RuntimeAbortRequest, rid int64, stop *turnStop) bool {
	if !h.queue.table.Waiting(rid) {
		return false
	}
	stop.markDelivered()
	rt, err := h.resolveSession(rid)
	if err != nil {
		logger.Ctx(ctx).Warn("handlers.RuntimeHandlers.stopHandover: no runtime to withdraw from",
			zap.String("conversationId", req.GetConversationId()), zap.Error(err))
	}
	h.abandonQueued(ctx, rt, req.GetConversationId(), rid)
	_, _ = h.abortNonPi(ctx, req)
	return true
}

// forwardQueuedTurn 转发引擎为排队的插话开的一轮。占着会话的那一轮还没收完时等它发完终态:两轮的
// 帧交错着到,对端分不清哪一帧是谁的。用户的下一轮已经占着会话、正在引擎里排在它后面时不等。
func (h *RuntimeHandlers) forwardQueuedTurn(em *sessionEmitter, at agentruntime.AutonomousTurn) {
	hand := &queuedHandover{}
	if _, done := h.queue.table.Offer(em.rid, hand, steerIDs(at.Queued)...); done != nil {
		<-done
	}
	h.forwardAutonomousTurn(em, at, hand.stop)
}

// openQueuedTurn 为回答插话的一轮起手转录,并把它登记成会话此刻在跑的一轮:插话、停止照常找得到它。
// 用户自己的一轮占着会话(stop 为 nil)时不顶掉它的登记。
func (h *RuntimeHandlers) openQueuedTurn(em *sessionEmitter, at agentruntime.AutonomousTurn, stop *turnStop) (*turnTranscript, *runtimeSession) {
	text, content, source := h.queue.prompt(em.rid, at.Queued)
	scribe, _, _ := h.beginTranscript(em, text, content, source, at.ProcessID)
	h.queue.taken(em.rid, at.Queued)
	scribe.keepOpening()
	origin := latestTurnOrigins.get(em.rid)
	if stop == nil || origin == nil || origin.req.Backend == nil {
		return scribe, nil
	}
	owner := newTurnOwner(engine_profile_entity.BackendType(origin.req.Backend.Type), stop)
	h.register(em.rid, owner)
	return scribe, owner
}

// keepOpening 让开口之前才报告读走的插话接到这一轮开头那一行,见 joinOpening。
func (t *turnTranscript) keepOpening() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.opening = t.user
}

// joinOpening 把开口之前就报告读走的插话接到开头那一行:它们是同一次提问。交回 false 时照常断开。
// 与桌面端 chat_svc.joinOpening 同一个判据。调用方持有 t.mu。
func (t *turnTranscript) joinOpening(ctx context.Context, steers []agentruntime.ConsumedSteer) bool {
	if t.opening == nil || !t.acc.Empty() {
		return false
	}
	joined, rows, err := t.joinSteers(steers)
	if err == nil {
		next := *t.opening
		next.BlocksJSON = joined
		if err = t.port.UpsertBlocks(ctx, &next, rows, -1); err == nil {
			*t.opening = next
		}
	}
	if err != nil {
		logger.Ctx(ctx).Warn("handlers.turnTranscript.joinOpening: persist failed; delivered messages start their own segment",
			zap.Int64("messageId", t.opening.ID), zap.Error(err))
		return false
	}
	_, _ = t.publishDurable(ctx, t.opening, true)
	t.delivered(steers)
	return true
}

func (t *turnTranscript) joinSteers(steers []agentruntime.ConsumedSteer) (string, []*transcript_entity.MessageBlock, error) {
	text, content, source := t.queue.prompt(t.rid, steers)
	if content == nil {
		content = []blocks.ContentBlock{blocks.TextBlock{Text: text}}
	}
	added := &transcript_entity.Message{Role: "user"}
	if err := added.SetBlocks(content); err != nil {
		return "", nil, err
	}
	stamped, err := transcript.StampUserMessage(added.BlocksJSON, source)
	if err != nil {
		return "", nil, err
	}
	return transcript.AppendToUserRow(t.opening.ID, t.opening.BlocksJSON, stamped)
}
