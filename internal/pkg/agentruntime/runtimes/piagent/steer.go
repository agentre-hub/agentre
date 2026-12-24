package piagent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	pkgpi "github.com/agentre-hub/agentre/pkg/piagent"
)

var (
	_ agentruntime.Steerer          = (*Runtime)(nil)
	_ agentruntime.SteerModeChanger = (*Runtime)(nil)
	_ agentruntime.SteerCanceler    = (*Runtime)(nil)
	_ agentruntime.SteerDrainer     = (*Runtime)(nil)
	_ agentruntime.DeliveryProfiler = (*Runtime)(nil)
)

// 运行中的消息有两个去处：插进当前轮的交给 pi 的 steering 队列，在这一轮的 ledger 里记账，凭
// 回显划掉；进不了当前轮的扣在 Runtime.held 里，轮末由 DrainPending 交回宿主开下一轮：
//
//   - 选了「完成后发送」的，以及轮中切了模型之后排的（宿主以 DeliverAfterTurn 送来）：送进去就
//     永远跑在旧模型上，开轮前的 applyPendingCLIModel 根本没机会介入。
//   - 压缩期间排的：pi 收进自己的队列后压完并不发，要等下一句才一起带出去。
//   - /compact 以及排在它后面的：压缩要自己占一轮，后面的等它压完。
//
// pi 的队列只能整个清空，所以撤回一条是清空之后把其余的按原顺序放回去。队列随进程走：一轮结束时
// 还有没读到的，进程就不再复用，消息归进 held 作为下一轮发出。

var (
	// errTurnOver 在消息还没交到 pi 手上、这一轮就被停止或出错时返回：不能照 ErrNoActiveTurn
	// 说，那会让宿主替用户另开一轮。
	errTurnOver = errors.New("agentruntime/runtimes/piagent: the turn was stopped before it took the message")
	// errQueueBusy：pi 迟迟不应答上一条队列命令。
	errQueueBusy = fmt.Errorf("%w: pi is still answering the previous queue command", agentruntime.ErrUnsupported)
)

// defaultSteerWait 是等 pi 接下这一轮、或等上一条队列命令做完的上限；过后先把消息扣在这边。
const defaultSteerWait = 2 * time.Second

// stopWriteLimit 是把停止写给 pi 的上限。
const stopWriteLimit = 5 * time.Second

// steering 是一轮里插话的状态。除 ops 外由 Runtime.mu 保护。
type steering struct {
	// ops 让「动 pi 队列」的操作一个做完再做下一个：撤回要清空再放回，期间新来的得排在后面。
	ops chan struct{}
	// ledger 记着交给 pi、还没读到的。
	ledger *agentruntime.SteerLedger
	// sending 是 pi 还没应答的那一条。
	sending *sendingSteer
	// sendNow 是撤不回来、又被点了「立即」的几条（见 ChangeSteerMode）。
	sendNow map[string]bool
	// parked：有插话没能放回 pi，扣在 held 里；后来的不能越过它们。
	parked bool
	// makingWay：正在为一条「立即」的消息停下；stopped：用户点过停止。
	makingWay, stopped bool
	// over：这一轮已经收场；discarded：没有正常结束，没送到的都作废了。
	over, discarded bool
	// tainted：pi 进程里可能还有没读走的消息，或者这一轮不是正常结束的，进程不能再用。
	tainted bool
}

type sendingSteer struct {
	id string
	// read：应答还没到，AI 已经读到了。
	read bool
}

func newSteering() steering {
	return steering{ops: make(chan struct{}, 1), ledger: agentruntime.NewSteerLedger()}
}

// DeliveryProfile 实现 agentruntime.DeliveryProfiler。停止会中止正在跑的命令；0.84.4 之前的 pi
// 没有 clear_queue，插进去就撤不回来，这要试过一次才知道。
func (r *Runtime) DeliveryProfile(sessionID int64) agentruntime.DeliveryProfile {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := r.active[sessionID]
	return agentruntime.DeliveryProfile{
		Modes: []agentruntime.DeliveryMode{
			agentruntime.DeliverInsert, agentruntime.DeliverAfterTurn, agentruntime.DeliverNow,
		},
		WithdrawInserted: a == nil || a.stream == nil || a.stream.CanClearQueue(),
		Receipts:         true,
		ImagesMidTurn:    true,
	}
}

var nowReceipt = agentruntime.SteerReceipt{
	Mode: agentruntime.DeliverNow, State: agentruntime.SteerWaitingStep, Cancellable: true,
}

func (a *activeSession) insertedReceipt() agentruntime.SteerReceipt {
	receipt := agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverInsert, State: agentruntime.SteerWaitingStep, Cancellable: true, CanSendNow: true,
	}
	if !a.stream.CanClearQueue() {
		receipt.State, receipt.Cancellable = agentruntime.SteerSent, false
	}
	return receipt
}

// heldReceipt 描述扣在 held 里的一条；持 r.mu 调用。
func (r *Runtime) heldReceipt(sessionID int64, req agentruntime.SteerRequest) agentruntime.SteerReceipt {
	return agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true,
		CanSendNow: (r.active[sessionID].stoppable() || r.starting(sessionID)) && !isCompact(req),
	}
}

// starting 报告这一轮是不是正要开始：已经登记，pi 还没接下。持 r.mu 调用。
func (r *Runtime) starting(sessionID int64) bool {
	p := r.prepared[sessionID]
	return p != nil && r.active[sessionID] == nil && !p.hasBegun()
}

func isCompact(req agentruntime.SteerRequest) bool {
	return agentruntime.IsCompactCommand(string(engine_profile_entity.TypePiAgent), req.Text)
}

func (a *activeSession) stoppable() bool {
	return a != nil && a.interrupter != nil && !a.steers.stopped
}

// insertable 报告一条消息此刻能不能插进 a 这一轮。
func (r *Runtime) insertable(sessionID int64, a *activeSession, req agentruntime.SteerRequest) bool {
	return a != nil && a.stream != nil && !a.compact &&
		!a.steers.makingWay && !a.steers.stopped && !a.steers.parked &&
		!r.held.Blocked(sessionID) && !isCompact(req)
}

// awaitStart 在这一轮正要开始时等 pi 接下它：在那之前既插不进去，也没有步骤可停。
func (r *Runtime) awaitStart(ctx context.Context, sessionID int64) {
	r.mu.Lock()
	p, waiting := r.prepared[sessionID], r.starting(sessionID)
	r.mu.Unlock()
	if !waiting {
		return
	}
	timer := time.NewTimer(r.steerWait)
	defer timer.Stop()
	select {
	case <-p.begun:
	case <-timer.C:
	case <-ctx.Done():
	}
}

// takeQueue 取得动 pi 队列的权利，交回此刻在飞的那一轮；没有时 a 为 nil。
func (r *Runtime) takeQueue(ctx context.Context, sessionID int64) (a *activeSession, release func(), err error) {
	timer := time.NewTimer(r.steerWait)
	defer timer.Stop()
	for {
		r.mu.Lock()
		a = r.active[sessionID]
		r.mu.Unlock()
		if a == nil {
			return nil, func() {}, nil
		}
		select {
		case a.steers.ops <- struct{}{}:
		case <-timer.C:
			return nil, nil, errQueueBusy
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
		r.mu.Lock()
		current := r.active[sessionID] == a
		r.mu.Unlock()
		if current {
			return a, func() { <-a.steers.ops }, nil
		}
		<-a.steers.ops
	}
}

// Steer 收下一条消息。此刻进不了当前轮的留到这一轮结束，照实说。
func (r *Runtime) Steer(ctx context.Context, sessionID int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	mode, err := r.DeliveryProfile(sessionID).Resolve(req)
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	req.Mode = mode
	// mine 是我们占着队列的那一轮：只有它插得进去。
	var mine *activeSession
	if mode != agentruntime.DeliverAfterTurn && !isCompact(req) {
		r.awaitStart(ctx, sessionID)
	}
	if mode == agentruntime.DeliverInsert && !isCompact(req) {
		a, release, takeErr := r.takeQueue(ctx, sessionID)
		if takeErr == nil {
			defer release()
			mine = a
		}
	}
	var receipt agentruntime.SteerReceipt
	inserting := false
	err = r.stopAndResend(ctx, sessionID, func(a *activeSession) (undo func(), err error) {
		switch {
		case mode == agentruntime.DeliverInsert && a == mine && r.insertable(sessionID, a, req):
			a.startSending(sessionID, req)
			inserting = true
			return nil, nil
		case mode == agentruntime.DeliverNow && a.stoppable() && !isCompact(req):
			r.held.HoldNow(sessionID, req)
			receipt = nowReceipt
			return func() { r.held.Withdraw(sessionID, req.QueuedID) }, nil
		}
		receipt, err = r.hold(sessionID, a, req)
		return nil, err
	})
	if err == nil && inserting {
		receipt, err = r.finishSending(ctx, sessionID, mine, req, nil)
	}
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	logger.Ctx(ctx).Debug("piagent.Runtime.Steer: message queued", zap.Int64("sessionId", sessionID),
		zap.String("queuedId", req.QueuedID), zap.String("mode", string(receipt.Mode)))
	return receipt, nil
}

// hold 把一条消息扣下留给下一轮；没有在飞的一轮、也不在两轮交接之间时返回 ErrNoActiveTurn。
// 持 r.mu 调用。
func (r *Runtime) hold(sessionID int64, a *activeSession, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	p := r.prepared[sessionID]
	if a == nil && (p == nil || p.discarded) && !r.held.HandedOff(sessionID) {
		return agentruntime.SteerReceipt{}, agentruntime.ErrNoActiveTurn
	}
	req.Mode = agentruntime.DeliverAfterTurn
	r.held.Hold(sessionID, req)
	return r.heldReceipt(sessionID, req), nil
}

// ChangeSteerMode 给一条还没读到的消息改送达方式。已经为它停下当前轮的收不回去。
func (r *Runtime) ChangeSteerMode(ctx context.Context, sessionID int64, queuedID string, mode agentruntime.DeliveryMode) (agentruntime.SteerReceipt, error) {
	if !r.DeliveryProfile(sessionID).Supports(mode) {
		return agentruntime.SteerReceipt{}, agentruntime.ErrUnsupported
	}
	r.awaitStart(ctx, sessionID)
	mine, release, err := r.takeQueue(ctx, sessionID)
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	defer release()

	r.mu.Lock()
	inserted := false
	if mine != nil {
		_, _, inserted = mine.steers.ledger.Find(sessionID, queuedID)
	}
	r.mu.Unlock()
	if inserted {
		return r.changeInserted(ctx, sessionID, mine, queuedID, mode)
	}

	var receipt agentruntime.SteerReceipt
	var req agentruntime.SteerRequest
	var restore func()
	err = r.stopAndResend(ctx, sessionID, func(a *activeSession) (undo func(), err error) {
		var held bool
		req, held = r.held.Find(sessionID, queuedID)
		switch {
		case !held:
			return nil, agentruntime.ErrSteerNotFound
		case req.Mode == agentruntime.DeliverNow && mode == agentruntime.DeliverNow:
			receipt = nowReceipt
			return nil, nil
		case req.Mode == agentruntime.DeliverNow:
			return nil, agentruntime.ErrUnsupported
		case mode == agentruntime.DeliverNow && a.stoppable() && !isCompact(req):
			receipt = nowReceipt
			undo, _ = r.held.Promote(sessionID, queuedID)
			return undo, nil
		case mode == agentruntime.DeliverNow:
			return nil, agentruntime.ErrUnsupported
		case mode == agentruntime.DeliverAfterTurn || req.Mode == agentruntime.DeliverInsert:
			receipt = r.heldReceipt(sessionID, req)
			return nil, nil
		case a != mine || !r.insertable(sessionID, a, req):
			return nil, agentruntime.ErrUnsupported
		}
		restore = r.takeHeld(sessionID, req)
		req.Mode = agentruntime.DeliverInsert
		a.startSending(sessionID, req)
		return nil, nil
	})
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	if restore != nil {
		return r.finishSending(ctx, sessionID, mine, req, restore)
	}
	return receipt, nil
}

// takeHeld 从 held 里取出一条；restore 把它放回原位。持 r.mu 调用。
func (r *Runtime) takeHeld(sessionID int64, req agentruntime.SteerRequest) (restore func()) {
	// Promote 的 undo 认得原来的位置，再排进去之后由它归位。
	reposition, _ := r.held.Promote(sessionID, req.QueuedID)
	r.held.Withdraw(sessionID, req.QueuedID)
	return func() {
		r.held.Hold(sessionID, req)
		reposition()
	}
}

// changeInserted 改一条已经交给 pi 的：先从 pi 那里收回来，被读走了就不改。占着 a 的队列调用。
func (r *Runtime) changeInserted(ctx context.Context, sessionID int64, a *activeSession, queuedID string, mode agentruntime.DeliveryMode) (agentruntime.SteerReceipt, error) {
	if mode == agentruntime.DeliverInsert {
		return a.insertedReceipt(), nil
	}
	var receipt agentruntime.SteerReceipt
	found := false
	removed, err := r.reclaim(ctx, a)
	r.mu.Lock()
	if err == nil && slices.ContainsFunc(removed, func(m pkgpi.QueuedMessage) bool { return m.ID == queuedID }) {
		var req agentruntime.SteerRequest
		if req, found = r.takeInserted(sessionID, a, queuedID); found {
			if mode == agentruntime.DeliverNow {
				r.held.HoldNow(sessionID, req)
				receipt = nowReceipt
			} else {
				req.Mode = agentruntime.DeliverAfterTurn
				r.held.Hold(sessionID, req)
				receipt = r.heldReceipt(sessionID, req)
			}
		}
	}
	r.mu.Unlock()
	switch {
	case errors.Is(err, pkgpi.ErrClearQueueUnsupported) && mode == agentruntime.DeliverNow:
		return r.stopForSent(ctx, sessionID, a, queuedID)
	case err != nil:
		return agentruntime.SteerReceipt{}, fmt.Errorf("%w: %w", agentruntime.ErrUnsupported, err)
	case !found:
		r.putBack(ctx, sessionID, a, removed)
		return agentruntime.SteerReceipt{}, agentruntime.ErrSteerNotFound
	case mode == agentruntime.DeliverAfterTurn:
		r.putBack(ctx, sessionID, a, removed)
		return receipt, nil
	}
	// 其余的不必放回去了：它们还在账上，这一轮停下后一起重发。
	err = r.stopAndResend(ctx, sessionID, func(cur *activeSession) (undo func(), err error) {
		req, held := r.held.Find(sessionID, queuedID)
		if cur != a || !held {
			return nil, nil // 这一轮自己先结束了
		}
		return func() {
			r.held.Withdraw(sessionID, queuedID)
			a.steers.ledger.Add(sessionID, req)
			a.steers.ledger.Sent(sessionID, queuedID)
		}, nil
	})
	if err != nil {
		r.putBack(ctx, sessionID, a, removed)
		return agentruntime.SteerReceipt{}, err
	}
	return receipt, nil
}

// stopForSent 为一条撤不回来的消息停下当前轮：等它停下、确认没有回执才重发。
func (r *Runtime) stopForSent(ctx context.Context, sessionID int64, a *activeSession, queuedID string) (agentruntime.SteerReceipt, error) {
	err := r.stopAndResend(ctx, sessionID, func(cur *activeSession) (undo func(), err error) {
		if _, _, ok := a.steers.ledger.Find(sessionID, queuedID); !ok {
			return nil, agentruntime.ErrSteerNotFound
		}
		if cur != a || !a.stoppable() {
			return nil, agentruntime.ErrUnsupported
		}
		if a.steers.sendNow == nil {
			a.steers.sendNow = map[string]bool{}
		}
		a.steers.sendNow[queuedID] = true
		return func() { delete(a.steers.sendNow, queuedID) }, nil
	})
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	return agentruntime.SteerReceipt{Mode: agentruntime.DeliverNow, State: agentruntime.SteerWaitingStep}, nil
}

// CancelSteer 撤回还没读到的消息；空 queuedID = 全部。
func (r *Runtime) CancelSteer(ctx context.Context, sessionID int64, queuedID string) ([]string, error) {
	a, release, err := r.takeQueue(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	defer release()
	wanted := func(id string) bool { return id != "" && (queuedID == "" || id == queuedID) }

	r.mu.Lock()
	inserted := a != nil && slices.ContainsFunc(a.steers.ledger.Unread(sessionID),
		func(req agentruntime.SteerRequest) bool { return wanted(req.QueuedID) })
	r.mu.Unlock()
	var taken []string
	if inserted {
		removed, clearErr := r.reclaim(ctx, a)
		if clearErr != nil && queuedID != "" {
			return nil, fmt.Errorf("%w: %w", agentruntime.ErrUnsupported, clearErr)
		}
		r.mu.Lock()
		for _, m := range removed {
			if !wanted(m.ID) {
				continue
			}
			if _, ok := r.takeInserted(sessionID, a, m.ID); ok {
				taken = append(taken, m.ID)
			}
		}
		r.mu.Unlock()
		r.putBack(ctx, sessionID, a, removed)
	}
	r.mu.Lock()
	held, _ := r.held.Withdraw(sessionID, queuedID)
	r.mu.Unlock()
	taken = append(taken, held...)
	if queuedID != "" && len(taken) == 0 {
		return nil, agentruntime.ErrSteerNotFound
	}
	return taken, nil
}

// reclaim 清空 pi 的队列，交回 pi 确认不会再读的那些；调用方用 putBack 放回不该撤的。清空一旦
// 发出就不再理会 ctx，否则其余的没人放回去。
func (r *Runtime) reclaim(ctx context.Context, a *activeSession) ([]pkgpi.QueuedMessage, error) {
	removed, err := a.stream.ClearQueue(context.WithoutCancel(ctx))
	if err != nil {
		logger.Ctx(ctx).Info("piagent.Runtime: pi queue not cleared", zap.Error(err))
	}
	return removed, err
}

// takeInserted 从账上划掉一条 pi 已经移除的。期间这一轮结束了的话，它已归进 held。持 r.mu 调用。
func (r *Runtime) takeInserted(sessionID int64, a *activeSession, queuedID string) (agentruntime.SteerRequest, bool) {
	if req, _, ok := a.steers.ledger.Find(sessionID, queuedID); ok {
		return req, a.steers.ledger.Withdraw(sessionID, queuedID)
	}
	req, ok := r.held.Find(sessionID, queuedID)
	if ok {
		r.held.Withdraw(sessionID, queuedID)
	}
	return req, ok
}

// putBack 把清出来的消息按原顺序放回 pi，已经不在账上的除外。pi 拒收一条时，它和它后面的改扣在
// held 里；这一轮已经结束或正在停下时不用管，它们还在账上，收场时一并处理。
func (r *Runtime) putBack(ctx context.Context, sessionID int64, a *activeSession, messages []pkgpi.QueuedMessage) {
	ctx = context.WithoutCancel(ctx)
	var parked []string
	for _, m := range messages {
		msg := pkgpi.SteerMessage{ID: m.ID, Text: m.Text, FollowUp: m.FollowUp}
		if m.ID != "" {
			r.mu.Lock()
			req, _, ok := a.steers.ledger.Find(sessionID, m.ID)
			r.mu.Unlock()
			if !ok {
				continue
			}
			if len(parked) > 0 {
				parked = append(parked, m.ID)
				continue
			}
			msg = steerMessage(req)
		}
		err := a.stream.Steer(ctx, msg)
		if err == nil {
			continue
		}
		logger.Ctx(ctx).Warn("piagent.Runtime: message not returned to the pi queue",
			zap.Int64("sessionId", sessionID), zap.String("queuedId", m.ID), zap.Error(err))
		if m.ID != "" && errors.Is(err, pkgpi.ErrSteerRejected) {
			parked = append(parked, m.ID)
		}
	}
	if len(parked) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	reqs := make([]agentruntime.SteerRequest, 0, len(parked))
	for _, id := range parked {
		if req, _, ok := a.steers.ledger.Find(sessionID, id); ok {
			a.steers.ledger.Withdraw(sessionID, id)
			reqs = append(reqs, req)
		}
	}
	r.held.HoldFront(sessionID, reqs...)
	a.steers.parked = len(reqs) > 0
}

func steerMessage(req agentruntime.SteerRequest) pkgpi.SteerMessage {
	return pkgpi.SteerMessage{ID: req.QueuedID, Text: req.Text, Images: extractImages(req.Blocks)}
}

// startSending 在交给 pi 之前记账：回显可能比应答先到。持 r.mu 调用。
func (a *activeSession) startSending(sessionID int64, req agentruntime.SteerRequest) {
	a.steers.ledger.Add(sessionID, req)
	a.steers.sending = &sendingSteer{id: req.QueuedID}
}

// finishSending 把记过账的一条交给 pi，并按应答定下它的去处。restore 非 nil 时它是从 held 里取
// 出来的，没交成就放回原位。
func (r *Runtime) finishSending(ctx context.Context, sessionID int64, a *activeSession, req agentruntime.SteerRequest, restore func()) (agentruntime.SteerReceipt, error) {
	err := a.stream.Steer(context.WithoutCancel(ctx), steerMessage(req))

	r.mu.Lock()
	defer r.mu.Unlock()
	sending := a.steers.sending
	a.steers.sending = nil
	switch {
	case sending.read:
		return a.insertedReceipt(), nil
	case r.held.Holds(sessionID, req.QueuedID):
		return r.heldReceipt(sessionID, req), nil // 这一轮已经收场，它等着下一轮
	case a.steers.discarded:
		return agentruntime.SteerReceipt{}, errTurnOver
	case a.steers.over:
		return a.insertedReceipt(), nil // 已经作为下一轮发出
	case errors.Is(err, pkgpi.ErrSteerRejected), errors.Is(err, pkgpi.ErrTurnOver):
		// pi 手上没有它。拒收的（扩展命令）和没赶上的，都等下一轮单独发。
		a.steers.ledger.Withdraw(sessionID, req.QueuedID)
		if restore != nil {
			restore()
			return r.heldReceipt(sessionID, req), nil
		}
		return r.hold(sessionID, a, req)
	}
	// 没等到应答不等于没收下：当作已送出，没读到的话这一轮收场时会重发。
	a.steers.ledger.Sent(sessionID, req.QueuedID)
	return a.insertedReceipt(), nil
}

// readSteer 凭回显划掉一条插话。用户停止之后才回显的只是写进了对话，这一轮不会再回答它。
func (a *activeSession) readSteer(ctx context.Context, queuedID string) (agentruntime.ConsumedSteer, bool) {
	if a == nil || a.rt == nil || queuedID == "" {
		return agentruntime.ConsumedSteer{}, false
	}
	a.rt.mu.Lock()
	defer a.rt.mu.Unlock()
	st, ok := a.steers.ledger.Consume(a.sessionID, queuedID)
	if ok && a.steers.sending != nil && a.steers.sending.id == queuedID {
		a.steers.sending.read = true
	}
	if a.steers.stopped || ctx.Err() != nil {
		st.Note = agentruntime.SteerNoteSentBeforeStop
	}
	return st, ok
}

// settle 摘掉这一轮并定下它怎么收场（见 agentruntime.TurnPreempt.Settle）。正常结束时没读到的归进
// held 的队首；没有正常结束的，没送到的全部作废，由宿主交还给用户。
func (a *activeSession) settle(ctx context.Context, result *agentruntime.RunResult) {
	if a == nil || a.rt == nil {
		return
	}
	r, sessionID := a.rt, a.sessionID
	failed := result.StopErr != nil
	r.unregister(sessionID, a)
	stopped := a.wasAbortRequested() || ctx.Err() != nil
	a.preempt.Settle(result, stopped)

	r.mu.Lock()
	defer r.mu.Unlock()
	a.steers.over = true
	if a.steers.sending != nil {
		// 还没等到应答的也算没读到：进程随后就收掉，它不会再被读。
		a.steers.ledger.Sent(sessionID, a.steers.sending.id)
	}
	unread := a.steers.ledger.TakeUnread(sessionID)
	for i := range unread {
		if a.steers.sendNow[unread[i].QueuedID] {
			unread[i].Mode = agentruntime.DeliverNow
		}
	}
	a.steers.tainted = failed || stopped || result.Preempted || len(unread) > 0 || len(a.steers.ops) > 0
	a.prepared.settled = true
	if r.prepared[sessionID] != a.prepared {
		a.steers.discarded = true // 会话已被放掉或换了新的一轮,held 不归这一轮管
		return
	}
	if result.StopErr != nil || stopped || a.prepared.discarded {
		a.steers.discarded, a.prepared.discarded = true, true
		r.held.Withdraw(sessionID, "")
		return
	}
	r.held.HoldFront(sessionID, unread...)
}

// stopAndResend 把 agentruntime.StopAndResend 接到这个 runtime 上：place 在 r.mu 里执行，a 是此刻
// 在飞的那一轮（没有为 nil）；交回 undo 才停下它。
func (r *Runtime) stopAndResend(ctx context.Context, sessionID int64, place func(a *activeSession) (undo func(), err error)) error {
	var interrupter interruptable
	return agentruntime.StopAndResend(&r.mu, func() (*agentruntime.TurnPreempt, func(), error) {
		a := r.active[sessionID]
		undo, err := place(a)
		if err != nil || undo == nil {
			return nil, nil, err
		}
		interrupter = a.interrupter
		before := a.steers.makingWay
		a.steers.makingWay = true
		return a.preempt, func() { undo(); a.steers.makingWay = before }, nil
	}, func() error {
		logger.Ctx(ctx).Info("piagent.Runtime: stopping the turn to send a queued message", zap.Int64("sessionId", sessionID))
		// 这一轮的收场在等这次停止落地,所以写不出去也得有个头。
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopWriteLimit)
		defer cancel()
		return interrupter.Interrupt(ctx)
	})
}

// DrainPending 交回扣下的下一批排队消息；非空时进入交接态，直到下一轮登记。
func (r *Runtime) DrainPending(ctx context.Context, sessionID int64) []agentruntime.ConsumedSteer {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.held.Take(sessionID)
	if len(out) > 0 {
		logger.Ctx(ctx).Debug("piagent.Runtime.DrainPending: held steers handed to next turn",
			zap.Int64("sessionId", sessionID), zap.Int("count", len(out)))
	}
	return out
}
