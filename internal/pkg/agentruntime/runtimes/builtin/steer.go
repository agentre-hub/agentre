package builtin

import (
	"context"
	"errors"
	"time"

	"github.com/cago-frame/agents/agent"
	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

var (
	_ agentruntime.Steerer          = (*Runtime)(nil)
	_ agentruntime.SteerModeChanger = (*Runtime)(nil)
	_ agentruntime.SteerCanceler    = (*Runtime)(nil)
	_ agentruntime.SteerDrainer     = (*Runtime)(nil)
	_ agentruntime.DeliveryProfiler = (*Runtime)(nil)
)

// 运行中的消息分两处：进当前轮的在 cago runner 自己的队列里（原件记在 builtinActive.inserted），
// 等下一轮的扣在 Runtime.held 里。两处都只在 Runtime.mu 里动，所以一条消息恒在其中一处。

// builtinSteerable 是 *agent.Runner 的窄接口,测试可注入 fake。
type builtinSteerable interface {
	SteerBlocks(ctx context.Context, blocks []agent.ContentBlock, opts ...agent.SteerOption) error
	RemovePendingSteer(id string) bool
	ClearPendingSteers() []string
	TakeUndeliveredSteers() []agent.UndeliveredSteer
}

// yieldInterval 是「立即」的消息等着时，多久看一次有没有新起的命令要转后台。
const yieldInterval = 20 * time.Millisecond

// DeliveryProfile 实现 agentruntime.DeliveryProfiler。
func (r *Runtime) DeliveryProfile(int64) agentruntime.DeliveryProfile {
	return agentruntime.DeliveryProfile{
		Modes: []agentruntime.DeliveryMode{
			agentruntime.DeliverInsert, agentruntime.DeliverAfterTurn, agentruntime.DeliverNow,
		},
		NowKeepsCommands: true,
		WithdrawInserted: true,
		Receipts:         true,
		ImagesMidTurn:    true,
	}
}

// waitingReceipt 是等着进当前轮（或者这一轮正在收尾、排在下一轮最前）的一条的回执。
func waitingReceipt(mode agentruntime.DeliveryMode, canSendNow bool) agentruntime.SteerReceipt {
	return agentruntime.SteerReceipt{
		Mode: mode, State: agentruntime.SteerWaitingStep, Cancellable: true, CanSendNow: canSendNow,
	}
}

func heldReceipt(canSendNow bool) agentruntime.SteerReceipt {
	return agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true, CanSendNow: canSendNow,
	}
}

// Steer 收下一条消息。当前轮已经不再收（正在收尾）或两轮之间到的，留给下一轮。
func (r *Runtime) Steer(ctx context.Context, sessionID int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	mode, err := r.DeliveryProfile(sessionID).Resolve(req)
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	req.Mode = mode
	r.mu.Lock()
	defer r.mu.Unlock()
	turn := r.active[sessionID]
	if turn == nil && !r.held.HandedOff(sessionID) || turn != nil && turn.stopped {
		return agentruntime.SteerReceipt{}, agentruntime.ErrNoActiveTurn
	}
	if turn != nil && mode != agentruntime.DeliverAfterTurn {
		err := r.insertLocked(ctx, turn, req)
		switch {
		case err == nil:
			return waitingReceipt(mode, mode != agentruntime.DeliverNow), nil
		case !errors.Is(err, agent.ErrSteerNoActiveTurn):
			return agentruntime.SteerReceipt{}, err
		case mode == agentruntime.DeliverNow:
			r.held.HoldNow(sessionID, req)
			return waitingReceipt(mode, false), nil
		}
	}
	req.Mode = agentruntime.DeliverAfterTurn
	r.held.Hold(sessionID, req)
	return heldReceipt(turn != nil && mode == agentruntime.DeliverAfterTurn), nil
}

// ChangeSteerMode 给一条还没读到的消息改送达方式。
func (r *Runtime) ChangeSteerMode(ctx context.Context, sessionID int64, queuedID string, mode agentruntime.DeliveryMode) (agentruntime.SteerReceipt, error) {
	if !r.DeliveryProfile(sessionID).Supports(mode) {
		return agentruntime.SteerReceipt{}, agentruntime.ErrUnsupported
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	turn := r.active[sessionID]
	if turn != nil {
		if req, ok := turn.inserted[queuedID]; ok {
			return r.changeInsertedLocked(sessionID, turn, req, mode)
		}
	}
	req, ok := r.held.Find(sessionID, queuedID)
	switch {
	case !ok:
		return agentruntime.SteerReceipt{}, agentruntime.ErrSteerNotFound
	case mode == agentruntime.DeliverAfterTurn && req.Mode == mode:
		return heldReceipt(turn != nil), nil
	case mode == agentruntime.DeliverAfterTurn || turn == nil:
		return agentruntime.SteerReceipt{}, agentruntime.ErrUnsupported
	}
	req.Mode = mode
	if err := r.insertLocked(ctx, turn, req); err != nil {
		if errors.Is(err, agent.ErrSteerNoActiveTurn) {
			return agentruntime.SteerReceipt{}, agentruntime.ErrUnsupported
		}
		return agentruntime.SteerReceipt{}, err
	}
	r.held.Withdraw(sessionID, queuedID)
	return waitingReceipt(mode, mode != agentruntime.DeliverNow), nil
}

func (r *Runtime) changeInsertedLocked(sessionID int64, turn *builtinActive, req agentruntime.SteerRequest, mode agentruntime.DeliveryMode) (agentruntime.SteerReceipt, error) {
	req.Mode = mode
	if mode == agentruntime.DeliverAfterTurn {
		if !turn.runner.RemovePendingSteer(req.QueuedID) {
			return agentruntime.SteerReceipt{}, agentruntime.ErrSteerNotFound
		}
		delete(turn.inserted, req.QueuedID)
		r.held.Hold(sessionID, req)
		return heldReceipt(true), nil
	}
	turn.inserted[req.QueuedID] = req
	r.yieldStepLocked(turn)
	return waitingReceipt(mode, mode != agentruntime.DeliverNow), nil
}

// insertLocked 把消息放进当前轮；这一轮已经不收了时返回 agent.ErrSteerNoActiveTurn。
func (r *Runtime) insertLocked(ctx context.Context, turn *builtinActive, req agentruntime.SteerRequest) error {
	content := []blocks.ContentBlock{blocks.TextBlock{Text: req.Text}}
	if len(req.Blocks) > 0 {
		content = valueBlocks(req.Blocks)
	}
	if err := turn.runner.SteerBlocks(ctx, content, agent.WithSteerID(req.QueuedID)); err != nil {
		return err
	}
	turn.inserted[req.QueuedID] = req
	r.yieldStepLocked(turn)
	return nil
}

// yieldStepLocked 在有「立即」的消息等着时让 bash 命令让路，直到它被读到、撤回、改成别的方式
// 或这一轮结束。cago 只能转已经起来的命令，也不通知命令何时起来，所以一直看着：不看的话，
// 恰好在发消息之后才起来的命令仍会把消息挡到它跑完。
func (r *Runtime) yieldStepLocked(turn *builtinActive) {
	if turn.yielding || turn.backgroundCommands == nil || !turn.waitsNow() {
		return
	}
	turn.yielding = true
	go func() {
		tick := time.NewTicker(yieldInterval)
		defer tick.Stop()
		for {
			r.mu.Lock()
			turn.yielding = turn.waitsNow()
			waiting := turn.yielding
			r.mu.Unlock()
			if !waiting {
				return
			}
			if moved := turn.backgroundCommands(); len(moved) > 0 {
				logger.Default().Info("builtin.Runtime.yieldStep: running commands moved to the background",
					zap.Int64("sessionId", turn.sessionID), zap.Strings("shellIds", moved))
			}
			<-tick.C
		}
	}()
}

// waitsNow 报告当前轮里有没有「立即」的消息还没读到。持有 Runtime.mu 时调用。
func (a *builtinActive) waitsNow() bool {
	for _, req := range a.inserted {
		if req.Mode == agentruntime.DeliverNow {
			return true
		}
	}
	return false
}

// takeConsumed 把 cago 报告读到的一条换回宿主交来的原件。batchDone 表示当前轮里没有别的
// 消息等着了，同一批不会再来。
func (r *Runtime) takeConsumed(turn *builtinActive, st agentruntime.ConsumedSteer) (_ agentruntime.ConsumedSteer, batchDone bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if req, ok := turn.inserted[st.QueuedID]; ok {
		delete(turn.inserted, st.QueuedID)
		st = req.Consumed()
	}
	return st, len(turn.inserted) == 0
}

// CancelSteer 撤回还没读到的消息；空 queuedID = 全部。
func (r *Runtime) CancelSteer(_ context.Context, sessionID int64, queuedID string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	turn := r.active[sessionID]
	var removed []string
	if turn != nil && turn.runner != nil {
		removed = turn.withdraw(queuedID)
	}
	held, _ := r.held.Withdraw(sessionID, queuedID)
	removed = append(removed, held...)
	switch {
	case len(removed) > 0 || turn != nil && queuedID == "":
		return removed, nil
	case turn == nil:
		return nil, agentruntime.ErrNoActiveTurn
	default:
		return nil, agentruntime.ErrSteerNotFound
	}
}

// withdraw 从当前轮的队列里撤回；空 queuedID = 全部。持有 Runtime.mu 时调用。
func (a *builtinActive) withdraw(queuedID string) []string {
	var removed []string
	if queuedID == "" {
		removed = a.runner.ClearPendingSteers()
	} else if a.runner.RemovePendingSteer(queuedID) {
		removed = []string{queuedID}
	}
	// 只划掉 runner 确认撤回的：刚被读走、事件还没处理到的那条仍要报送达。
	for _, id := range removed {
		delete(a.inserted, id)
	}
	return removed
}

// DrainPending 交回扣着的下一批；非空时进入交接态，直到下一轮登记。
func (r *Runtime) DrainPending(_ context.Context, sessionID int64) []agentruntime.ConsumedSteer {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active[sessionID] != nil {
		return nil
	}
	return r.held.Take(sessionID)
}

// closeTurn 在一轮的事件抽干之后、关掉事件流之前摘掉它。正常结束时，没赶上的插话排到下一轮
// 最前面；用户停止或出错时（resend 为假）连同扣着的一起作废，由宿主交还给用户。
func (r *Runtime) closeTurn(sessionID int64, turn *builtinActive, resend bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.turns, turn)
	if sessionID <= 0 {
		return
	}
	if r.active[sessionID] == turn {
		delete(r.active, sessionID)
	}
	var missed []agentruntime.SteerRequest
	for _, st := range turn.runner.TakeUndeliveredSteers() {
		if req, ok := turn.inserted[st.ID]; ok {
			missed = append(missed, req)
		}
	}
	turn.inserted = nil
	if !resend || turn.stopped {
		r.held.Withdraw(sessionID, "")
		return
	}
	r.held.HoldFront(sessionID, missed...)
}

// dropHeld 作废没起来的一轮前面扣着的消息：没有人会来取了，不能留给以后的某一轮。
func (r *Runtime) dropHeld(sessionID int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active[sessionID] != nil {
		return
	}
	r.held.Forget(sessionID)
}

// valueBlocks 把指针形式的文字 / 图片块换成值：宿主两种都会给，cago 拼请求时只认值，指针会被
// 无声丢掉。
func valueBlocks(in []blocks.ContentBlock) []blocks.ContentBlock {
	out := make([]blocks.ContentBlock, 0, len(in))
	for _, b := range in {
		switch v := b.(type) {
		case *blocks.TextBlock:
			out = append(out, *v)
		case *blocks.ImageBlock:
			out = append(out, *v)
		default:
			out = append(out, b)
		}
	}
	return out
}
