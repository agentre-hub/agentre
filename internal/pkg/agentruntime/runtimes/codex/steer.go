package codex

import (
	"context"
	"errors"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/pkg/codex"
)

var (
	_ agentruntime.Steerer          = (*Runtime)(nil)
	_ agentruntime.SteerModeChanger = (*Runtime)(nil)
	_ agentruntime.SteerCanceler    = (*Runtime)(nil)
	_ agentruntime.SteerDrainer     = (*Runtime)(nil)
	_ agentruntime.DeliveryProfiler = (*Runtime)(nil)
)

// 运行中的消息有两个去处：插进当前轮的经 turn/steer 交给 codex，在 Runtime.steers 里记账，
// 凭 userMessage 带回的 clientId 认送达，交出去就撤不回来；进不了当前轮的扣在 Runtime.held 里。
// 一轮结束时还没读到的已经被 codex 丢掉，归进 held 作为下一轮重发。

// errTurnOver 在消息还没交到 codex 手上、这一轮就被停止或出错时返回：不能照 ErrNoActiveTurn
// 说，那会让宿主替用户另开一轮。
var errTurnOver = errors.New("agentruntime/runtimes/codex: the turn was stopped before it took the message")

// steering 是一轮里插话的记录，由 Runtime.mu 保护。
type steering struct {
	// inflight 是 turn/steer 还没应答的几条。
	inflight map[string]*outgoing
	// sendNow 是交给 codex 之后又被点了「立即」的几条。
	sendNow map[string]bool
	// makingWay：正在为一条「立即」的消息停下，再插进来的只会被丢掉。
	makingWay bool
	// stopped：用户点过停止。
	stopped bool
	// discarded：这一轮没有正常结束，没送到的都作废了。
	discarded bool
}

// outgoing 是正在交给 codex 的一条。
type outgoing struct {
	turn *codexActive
	req  agentruntime.SteerRequest
	// restore 非 nil 时这一条是从队里取出来的，没交成就放回原位。
	restore func()
	// read：应答还没到，AI 已经读到了。由 Runtime.mu 保护。
	read bool
}

// DeliveryProfile 实现 agentruntime.DeliveryProfiler。turn/interrupt 会中止正在跑的命令。
func (r *Runtime) DeliveryProfile(int64) agentruntime.DeliveryProfile {
	return agentruntime.DeliveryProfile{
		Modes: []agentruntime.DeliveryMode{
			agentruntime.DeliverInsert, agentruntime.DeliverAfterTurn, agentruntime.DeliverNow,
		},
		Receipts:      true,
		ImagesMidTurn: true,
	}
}

var (
	sentReceipt = agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverInsert, State: agentruntime.SteerSent, CanSendNow: true,
	}
	nowReceipt = agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverNow, State: agentruntime.SteerWaitingStep, Cancellable: true,
	}
	// sentNowReceipt 是已经交给 codex 的一条改成「立即」：停下之前它仍可能被读到，撤不回来。
	sentNowReceipt = agentruntime.SteerReceipt{Mode: agentruntime.DeliverNow, State: agentruntime.SteerWaitingStep}
)

func heldReceipt(a *codexActive, req agentruntime.SteerRequest) agentruntime.SteerReceipt {
	return agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true,
		CanSendNow: a.stoppable() && !isCompact(req),
	}
}

func isCompact(req agentruntime.SteerRequest) bool {
	return agentruntime.IsCompactCommand(string(engine_profile_entity.TypeCodex), req.Text)
}

// stoppable 报告这一轮有没有步骤可停：app-server 接下这一轮之前没有。
func (a *codexActive) stoppable() bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.interrupter != nil
}

// insertable 报告一条消息此刻能不能插进 a 这一轮。压缩期间 codex 一律拒收（cannot steer a
// compact turn）；/compact 要自己占一轮，排在它后面的等它压完。
func (r *Runtime) insertable(sessionID int64, a *codexActive, req agentruntime.SteerRequest) bool {
	if a == nil || a.compact || a.steering.makingWay || a.steering.stopped || r.held.Blocked(sessionID) || isCompact(req) {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stream != nil
}

// Steer 收下一条消息。此刻进不了当前轮的留到这一轮结束，照实说。
func (r *Runtime) Steer(ctx context.Context, sessionID int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	mode, err := r.DeliveryProfile(sessionID).Resolve(req)
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	req.Mode = mode
	var receipt agentruntime.SteerReceipt
	var out *outgoing
	err = r.stopAndResend(ctx, sessionID, func(a *codexActive) (undo func(), err error) {
		switch {
		case a == nil && !r.held.HandedOff(sessionID):
			return nil, agentruntime.ErrNoActiveTurn
		case mode == agentruntime.DeliverInsert && r.insertable(sessionID, a, req):
			out = r.startSteer(sessionID, &outgoing{turn: a, req: req})
			return nil, nil
		case mode == agentruntime.DeliverNow && a.stoppable() && !isCompact(req):
			r.held.HoldNow(sessionID, req)
			receipt = nowReceipt
			return func() { r.held.Withdraw(sessionID, req.QueuedID) }, nil
		}
		receipt = r.hold(sessionID, a, req)
		return nil, nil
	})
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	if out != nil {
		receipt, err = r.finishSteer(ctx, sessionID, out)
		if err != nil {
			return agentruntime.SteerReceipt{}, err
		}
	}
	logger.Ctx(ctx).Debug("codex.Runtime.Steer: message queued", zap.Int64("sessionId", sessionID),
		zap.String("queuedId", req.QueuedID), zap.String("mode", string(receipt.Mode)))
	return receipt, nil
}

func (r *Runtime) hold(sessionID int64, a *codexActive, req agentruntime.SteerRequest) agentruntime.SteerReceipt {
	req.Mode = agentruntime.DeliverAfterTurn
	r.held.Hold(sessionID, req)
	return heldReceipt(a, req)
}

// ChangeSteerMode 给一条还没读到的消息改送达方式。已经交给 codex 的只能改成「立即」；已经为它
// 停下当前轮的收不回去。
func (r *Runtime) ChangeSteerMode(ctx context.Context, sessionID int64, queuedID string, mode agentruntime.DeliveryMode) (agentruntime.SteerReceipt, error) {
	if !r.DeliveryProfile(sessionID).Supports(mode) {
		return agentruntime.SteerReceipt{}, agentruntime.ErrUnsupported
	}
	var receipt agentruntime.SteerReceipt
	var out *outgoing
	err := r.stopAndResend(ctx, sessionID, func(a *codexActive) (undo func(), err error) {
		if _, _, sent := r.steers.Find(sessionID, queuedID); sent {
			receipt, undo, err = changeSent(a, queuedID, mode)
			return undo, err
		}
		req, held := r.held.Find(sessionID, queuedID)
		switch {
		case !held:
			return nil, agentruntime.ErrSteerNotFound
		case req.Mode == mode && mode == agentruntime.DeliverNow:
			receipt = nowReceipt
			return nil, nil
		case req.Mode == mode:
			receipt = heldReceipt(a, req)
			return nil, nil
		case mode == agentruntime.DeliverNow && a.stoppable() && !isCompact(req):
			receipt = nowReceipt
			undo, _ = r.held.Promote(sessionID, queuedID)
			return undo, nil
		case mode == agentruntime.DeliverInsert && req.Mode == agentruntime.DeliverAfterTurn && r.insertable(sessionID, a, req):
			next := &outgoing{turn: a, req: req, restore: r.takeHeld(sessionID, req)}
			next.req.Mode = agentruntime.DeliverInsert
			out = r.startSteer(sessionID, next)
			return nil, nil
		}
		return nil, agentruntime.ErrUnsupported
	})
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	if out != nil {
		return r.finishSteer(ctx, sessionID, out)
	}
	return receipt, nil
}

// changeSent 改一条已经交给 codex 的：「立即」只记下来，等这一轮停下、确认没有回执才重发。
func changeSent(a *codexActive, queuedID string, mode agentruntime.DeliveryMode) (agentruntime.SteerReceipt, func(), error) {
	switch {
	case a == nil:
		return agentruntime.SteerReceipt{}, nil, agentruntime.ErrUnsupported
	case a.steering.sendNow[queuedID]:
		if mode == agentruntime.DeliverNow {
			return sentNowReceipt, nil, nil
		}
	case mode == agentruntime.DeliverInsert:
		return sentReceipt, nil, nil
	case mode == agentruntime.DeliverNow && a.stoppable():
		if a.steering.sendNow == nil {
			a.steering.sendNow = map[string]bool{}
		}
		a.steering.sendNow[queuedID] = true
		return sentNowReceipt, func() { delete(a.steering.sendNow, queuedID) }, nil
	}
	return agentruntime.SteerReceipt{}, nil, agentruntime.ErrUnsupported
}

// takeHeld 从队里取出一条「完成后发送」的；restore 把它放回原位。
func (r *Runtime) takeHeld(sessionID int64, req agentruntime.SteerRequest) (restore func()) {
	// Promote 的 undo 认得原来的位置，再排进去之后由它归位。
	reposition, _ := r.held.Promote(sessionID, req.QueuedID)
	r.held.Withdraw(sessionID, req.QueuedID)
	return func() {
		r.held.Hold(sessionID, req)
		reposition()
	}
}

// stopAndResend 把 agentruntime.StopAndResend 接到这个 runtime 上：place 在 r.mu 里执行，a 是
// 此刻在飞的那一轮（没有为 nil）；交回 undo 才停下它。
func (r *Runtime) stopAndResend(ctx context.Context, sessionID int64, place func(a *codexActive) (undo func(), err error)) error {
	var interrupter cxInterruptable
	return agentruntime.StopAndResend(&r.mu, func() (*agentruntime.TurnPreempt, func(), error) {
		a := r.active[sessionID]
		undo, err := place(a)
		if err != nil || undo == nil {
			return nil, nil, err
		}
		a.mu.Lock()
		interrupter = a.interrupter
		a.mu.Unlock()
		before := a.steering.makingWay
		a.steering.makingWay = true
		return a.preempt, func() { undo(); a.steering.makingWay = before }, nil
	}, func() error {
		logger.Ctx(ctx).Info("codex.Runtime: stopping the turn to send a queued message", zap.Int64("sessionId", sessionID))
		return mapNoActiveTurn(interrupter.RequestInterrupt())
	})
}

func mapNoActiveTurn(err error) error {
	if errors.Is(err, codex.ErrNoActiveTurn) {
		return agentruntime.ErrNoActiveTurn
	}
	return err
}

// startSteer 在交给 codex 之前记账；持 r.mu 调用。
func (r *Runtime) startSteer(sessionID int64, out *outgoing) *outgoing {
	r.steers.Add(sessionID, out.req)
	st := &out.turn.steering
	if st.inflight == nil {
		st.inflight = map[string]*outgoing{}
	}
	st.inflight[out.req.QueuedID] = out
	return out
}

// finishSteer 把记过账的一条交给 codex，并按应答定下它的去处。
func (r *Runtime) finishSteer(ctx context.Context, sessionID int64, out *outgoing) (agentruntime.SteerReceipt, error) {
	a, req := out.turn, out.req
	err := a.steer(ctx, req)

	r.mu.Lock()
	defer r.mu.Unlock()
	delete(a.steering.inflight, req.QueuedID)
	if _, _, pending := r.steers.Find(sessionID, req.QueuedID); !pending {
		// 应答之前就有了结果：AI 读到了，或者这一轮已经结束。
		switch {
		case r.held.Holds(sessionID, req.QueuedID):
			return heldReceipt(r.active[sessionID], req), nil
		case !out.read && a.steering.discarded:
			return agentruntime.SteerReceipt{}, errTurnOver
		}
		return sentReceipt, nil
	}
	// 没等到应答不等于没收下：当作已送出，没读到的话这一轮结束时会重发。
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		r.steers.Sent(sessionID, req.QueuedID)
		return sentReceipt, nil
	}
	r.steers.Withdraw(sessionID, req.QueuedID)
	if out.restore != nil {
		out.restore()
	}
	if !errors.Is(err, codex.ErrNoActiveTurn) {
		return agentruntime.SteerReceipt{}, err
	}
	// codex 说这一轮已经结束，只是收尾还没走到我们这里：等它走完作为下一轮发出。
	if out.restore != nil {
		return heldReceipt(a, req), nil
	}
	return r.hold(sessionID, a, req), nil
}

func (a *codexActive) steer(ctx context.Context, req agentruntime.SteerRequest) error {
	a.mu.Lock()
	stream := a.stream
	a.mu.Unlock()
	input := []codex.UserInput{codex.TextInput(req.Text)}
	if len(req.Blocks) > 0 {
		blockInput, cleanup, err := userInputsFromBlocks(req.Blocks)
		if err != nil {
			return err
		}
		if cleanup != nil {
			// codex 读到这一条时才打开图片文件，最晚到这一轮结束。
			go func() { <-a.done; cleanup() }()
		}
		input = blockInput
	}
	return stream.Steer(ctx, req.QueuedID, input)
}

// readSteer 凭回执划掉一条插话。编号不在账上的（开这一轮的那句、别的客户端发的）不算。
func (r *Runtime) readSteer(sessionID int64, a *codexActive, clientID string) (agentruntime.ConsumedSteer, bool) {
	if clientID == "" {
		return agentruntime.ConsumedSteer{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.steers.Consume(sessionID, clientID)
	if out := a.steering.inflight[clientID]; ok && out != nil {
		out.read = true
	}
	return st, ok
}

// holdUnread 把一轮结束时 AI 还没读到的插话归进 held 的队首；持 r.mu 调用。还没等到应答的也
// 算：turn/steer 指名了是哪一轮，这一轮结束后 codex 不会再收。
func (r *Runtime) holdUnread(sessionID int64, a *codexActive) {
	for id := range a.steering.inflight {
		r.steers.Sent(sessionID, id)
	}
	unread := r.steers.TakeUnread(sessionID)
	for i := range unread {
		if a.steering.sendNow[unread[i].QueuedID] {
			unread[i].Mode = agentruntime.DeliverNow
		}
	}
	r.held.HoldFront(sessionID, unread...)
}

// closeTurn 摘掉这一轮并定下它怎么收场（见 agentruntime.TurnPreempt.Settle）。没有正常结束的
// 一轮，没送到的消息全部作废，由宿主交还给用户。
func (r *Runtime) closeTurn(ctx context.Context, sessionID int64, a *codexActive, result *agentruntime.RunResult) {
	r.unregister(sessionID, a)
	r.mu.Lock()
	stopped := a.steering.stopped || ctx.Err() != nil
	r.mu.Unlock()
	a.preempt.Settle(result, stopped)
	if sessionID > 0 && (result.StopErr != nil || stopped) {
		r.mu.Lock()
		a.steering.discarded = true
		r.held.Withdraw(sessionID, "")
		r.mu.Unlock()
	}
	close(a.done)
}

// DrainPending 交回扣下的下一批排队消息;非空时进入交接态,直到下一轮登记。
func (r *Runtime) DrainPending(ctx context.Context, sessionID int64) []agentruntime.ConsumedSteer {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.held.Take(sessionID)
	if len(out) > 0 {
		logger.Ctx(ctx).Debug("codex.Runtime.DrainPending: held steers handed to next turn",
			zap.Int64("sessionId", sessionID), zap.Int("count", len(out)))
	}
	return out
}

// CancelSteer 撤回还扣在 agentre 这边的排队消息;已经送进 codex 的撤不回来。
func (r *Runtime) CancelSteer(_ context.Context, sessionID int64, queuedID string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	removed, ok := r.held.Withdraw(sessionID, queuedID)
	if !ok {
		return nil, agentruntime.ErrSteerNotFound
	}
	return removed, nil
}
