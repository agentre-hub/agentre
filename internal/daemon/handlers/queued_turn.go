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

// turnHandovers 的作用域同 liveTurnStops:收下插话的与跑着那一轮的不一定是同一条连接。
var turnHandovers = &turnhandover.Table[*queuedHandover]{}

func steerIDs(steers []agentruntime.ConsumedSteer) []string {
	ids := make([]string, 0, len(steers))
	for _, st := range steers {
		if st.QueuedID != "" {
			ids = append(ids, st.QueuedID)
		}
	}
	return ids
}

func owedIDs(msgs []turnhandover.Message) []string {
	ids := make([]string, 0, len(msgs))
	for _, m := range msgs {
		ids = append(ids, m.ID)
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
	owed := turnHandovers.Owed(em.rid)
	next, outcome := seat.Next(context.Background(), false)
	switch outcome {
	case turnhandover.Opened:
		next.stop, _ = liveTurnStops.succeed(em.rid, stop)
		return true, false
	case turnhandover.EngineGone:
		turnHandovers.Clear(em.rid)
		logger.Ctx(em.ctx).Warn("handlers.RuntimeHandlers.awaitQueuedTurn: engine will not answer the messages it accepted",
			zap.String("conversationId", em.conversationID), zap.Strings("queuedIds", owedIDs(owed)))
		return false, true
	}
	return false, stop.requested()
}

// awaitsQueuedTurn 报一轮收尾时还要不要等引擎开下一轮。出错、被停止或不能再续跑(canReplaySteers)
// 时不等,并撤回引擎里排着的:界面会把它们交还给用户,留着的话下一轮一结束它们又会自己跑起来。
// undelivered 见 reportUndelivered。
func (h *RuntimeHandlers) awaitsQueuedTurn(em *sessionEmitter, origin *turnOrigin, result *agentruntime.RunResult, stop *turnStop, frame wire.RunResultDoneFrame) (awaits, undelivered bool) {
	if len(turnHandovers.Owed(em.rid)) == 0 {
		return false, false
	}
	if frame.StopErrMsg != "" || stop.requested() || !h.canReplaySteers(em, origin, result) {
		h.abandonOwed(em.ctx, origin.rt, em.conversationID, em.rid)
		return false, true
	}
	return true, false
}

// reportUndelivered 让正常跑完的一轮的终态帧也说明有插话没送出去:客户端见到正常结束会以为排着的
// 都有了去处,把它们悄悄收掉;见到停止才交还给用户。桌面端对自己的对端同样这么报。
func reportUndelivered(frame *wire.RunResultDoneFrame) {
	if frame.StopErrMsg == "" {
		frame.StopErrMsg, frame.StopErrCode = agentruntime.ErrAborted.Error(), turnstate.AbortedCode
	}
}

// abandonOwed 撤回引擎里排着的插话,并划掉它还没交代下落的,与桌面端 chat_svc.abandonOwed 同一口径:
// 排着的随出错或停下的一轮作废,只有问不到引擎时才警告。
func (h *RuntimeHandlers) abandonOwed(ctx context.Context, rt any, conversationID string, rid int64) {
	var err error
	if canceler, ok := rt.(agentruntime.SteerCanceler); ok {
		var removed []string
		removed, err = canceler.CancelSteer(ctx, rid, "")
		h.forgetSteers(rid, removed)
	}
	left := owedIDs(turnHandovers.Clear(rid))
	h.forgetSteers(rid, left)
	if err != nil && !errors.Is(err, agentruntime.ErrNoActiveTurn) {
		logger.Ctx(ctx).Warn("handlers.RuntimeHandlers.abandonOwed: withdraw failed; the engine may still run queued messages",
			zap.String("conversationId", conversationID), zap.Strings("queuedIds", left), zap.Error(err))
	}
}

// forgetSteers 忘掉不会再送达的几条:不再等它们,来源也不留。
func (h *RuntimeHandlers) forgetSteers(rid int64, ids []string) {
	turnHandovers.Settle(rid, ids...)
	for _, id := range ids {
		h.deps.SteerSource.Forget(id)
	}
}

// consumedSteers 记下引擎报告读走的几条已经有了下落,并盖上提交方来源(R17)。
func (h *RuntimeHandlers) consumedSteers(rid int64, sc agentruntime.SteerConsumed) agentruntime.SteerConsumed {
	turnHandovers.Settle(rid, steerIDs(sc.Steers)...)
	return stampSteerSources(h.deps.SteerSource, sc)
}

// stopHandover 停掉正等着引擎开下一轮的会话。交回 false 表示没有在等的,按在跑的一轮中断。
//
// 引擎此刻多半没有在跑的一轮,中断会说「没有可停的」;它若恰好刚开了一轮,这一次中断打在那一轮上。
func (h *RuntimeHandlers) stopHandover(ctx context.Context, req *agentrewire.RuntimeAbortRequest, rid int64, stop *turnStop) bool {
	if !turnHandovers.Waiting(rid) {
		return false
	}
	stop.markDelivered()
	rt, err := h.resolveSession(rid)
	if err != nil {
		logger.Ctx(ctx).Warn("handlers.RuntimeHandlers.stopHandover: no runtime to withdraw from",
			zap.String("conversationId", req.GetConversationId()), zap.Error(err))
	}
	h.abandonOwed(ctx, rt, req.GetConversationId(), rid)
	_, _ = h.abortNonPi(ctx, req)
	return true
}

// forwardQueuedTurn 转发引擎为排队的插话开的一轮。占着会话的那一轮还没收完时等它发完终态:两轮的
// 帧交错着到,对端分不清哪一帧是谁的。用户的下一轮已经占着会话、正在引擎里排在它后面时不等。
func (h *RuntimeHandlers) forwardQueuedTurn(em *sessionEmitter, at agentruntime.AutonomousTurn) {
	hand := &queuedHandover{}
	if _, done := turnHandovers.Offer(em.rid, hand, steerIDs(at.Queued)...); done != nil {
		<-done
	}
	h.forwardAutonomousTurn(em, at, hand.stop)
}

// openQueuedTurn 为回答插话的一轮起手转录,并把它登记成会话此刻在跑的一轮:插话、停止照常找得到它。
// 用户自己的一轮占着会话(stop 为 nil)时不顶掉它的登记。
func (h *RuntimeHandlers) openQueuedTurn(em *sessionEmitter, at agentruntime.AutonomousTurn, stop *turnStop) (*turnTranscript, *runtimeSession) {
	text, content, source := steersPrompt(at.Queued)
	scribe, _, _ := h.beginTranscript(em, text, content, source, at.ProcessID)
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
	joined, rows, err := joinSteers(t.opening, steers)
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
	return true
}

func joinSteers(user *transcript_entity.Message, steers []agentruntime.ConsumedSteer) (string, []*transcript_entity.MessageBlock, error) {
	text, content, source := steersPrompt(steers)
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
	return transcript.AppendToUserRow(user.ID, user.BlocksJSON, stamped)
}
