package openclaw

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/openclawgateway"
)

var (
	_ agentruntime.Steerer          = (*Runtime)(nil)
	_ agentruntime.SteerModeChanger = (*Runtime)(nil)
	_ agentruntime.SteerCanceler    = (*Runtime)(nil)
	_ agentruntime.SteerDrainer     = (*Runtime)(nil)
	_ agentruntime.DeliveryProfiler = (*Runtime)(nil)
)

// 运行中的消息有两处落脚：插入当前轮的交给网关（queueMode steer），记在 Runtime.sent 上；
// 其余的扣在 Runtime.held 里，这一轮结束后由宿主取走。一条消息任何时候只归一处。
//
// 当前轮一结束，网关会自己拿没赶上的插话另开一轮，所以每一轮收场前都先把它们撤回来，
// 见 reclaimInserted。

// insertedSteer 是交给网关的一条插话，按它的 runId 记在 activeTurn.inserted 里；由 Runtime.mu
// 护着。送达或撤回之后仍留着，好认出它迟到的帧。
type insertedSteer struct {
	runID    string
	queuedID string
	// unsure：没等到网关的应答，不知道它收下没有。
	unsure bool
	// gone：网关已经不再持有它，而它没有被读到。
	gone bool
	// withdrawn：撤回来了；同一条消息可能换个 runId 重新插入。
	withdrawn bool
	// answered：网关拿它自己开了一轮，并且已经有输出。
	answered bool
}

// gatewayStopTimeout 给宿主取消一轮之后替它向网关下发停止留的时间。
const gatewayStopTimeout = 5 * time.Second

var (
	fullProfile = agentruntime.DeliveryProfile{
		Modes:            []agentruntime.DeliveryMode{agentruntime.DeliverInsert, agentruntime.DeliverAfterTurn, agentruntime.DeliverNow},
		WithdrawInserted: true, Receipts: true, ImagesMidTurn: true,
	}
	// agentMethodProfile 用于 agent 方法开的轮次：queueMode 只在 chat.send 上有。
	agentMethodProfile = agentruntime.DeliveryProfile{
		Modes: []agentruntime.DeliveryMode{agentruntime.DeliverAfterTurn, agentruntime.DeliverNow},
	}

	insertedReceipt = agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverInsert, State: agentruntime.SteerWaitingStep, Cancellable: true, CanSendNow: true,
	}
	nowReceipt = agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverNow, State: agentruntime.SteerWaitingStep, Cancellable: true,
	}
)

// DeliveryProfile 实现 agentruntime.DeliveryProfiler：看在跑的这一轮是用哪个方法开的。
func (r *Runtime) DeliveryProfile(sessionID int64) agentruntime.DeliveryProfile {
	if turn := r.activeTurnOf(sessionID); turn != nil && !turn.viaChatSend {
		return agentMethodProfile
	}
	return fullProfile
}

func (r *Runtime) activeTurnOf(sessionID int64) *activeTurn {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.active[sessionID]
}

// stoppable 报告「立即」有没有一个 run 可停。
func (a *activeTurn) stoppable() bool { return a != nil && !a.closing }

// takesInsert 报告网关此刻收不收得下插话。让出之后网关上没有在跑的 run，插话会自己开成一轮。
// 由 Runtime.mu 护着。
func (a *activeTurn) takesInsert() bool {
	if a == nil || !a.viaChatSend || a.closing || a.aborted || a.stopSent {
		return false
	}
	_, awaiting := a.currentRun()
	return !awaiting
}

func heldReceipt(turn *activeTurn) agentruntime.SteerReceipt {
	return agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true,
		CanSendNow: turn.stoppable(),
	}
}

// Steer 实现 agentruntime.Steerer。插不进当前轮的插入（轮次还在启动、已经让出或正在停下，
// 连接断着，或者网关不收）按完成后发送收下。
func (r *Runtime) Steer(ctx context.Context, sessionID int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	mode, err := r.DeliveryProfile(sessionID).Resolve(req)
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	req.Mode = mode
	turn := r.activeTurnOf(sessionID)
	if turn != nil && !turn.viaChatSend && len(imageAttachments(req.Blocks)) > 0 {
		// 排进去只会让下一轮整轮失败。
		return agentruntime.SteerReceipt{}, agentruntime.ErrUnsupported
	}
	if mode == agentruntime.DeliverInsert && turn != nil {
		receipt, err := turn.insert(ctx, req)
		if !errors.Is(err, errNotInsertable) {
			return receipt, err
		}
	}
	var receipt agentruntime.SteerReceipt
	err = r.stopAndResend(ctx, sessionID, func(turn *activeTurn) (stop bool, undo func(), err error) {
		if turn == nil && !r.starting[sessionID] && !r.held.HandedOff(sessionID) {
			return false, nil, agentruntime.ErrNoActiveTurn
		}
		if mode == agentruntime.DeliverNow && turn.stoppable() {
			r.held.HoldNow(sessionID, req)
			receipt = nowReceipt
			return true, func() { r.held.Withdraw(sessionID, req.QueuedID) }, nil
		}
		req.Mode = agentruntime.DeliverAfterTurn
		r.held.Hold(sessionID, req)
		receipt = heldReceipt(turn)
		return false, nil, nil
	})
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	logger.Ctx(ctx).Debug("openclaw.Runtime.Steer: message held",
		zap.Int64("sessionId", sessionID), zap.String("queuedId", req.QueuedID), zap.String("mode", string(receipt.Mode)))
	return receipt, nil
}

// ChangeSteerMode 实现 agentruntime.SteerModeChanger。
func (r *Runtime) ChangeSteerMode(ctx context.Context, sessionID int64, queuedID string, mode agentruntime.DeliveryMode) (agentruntime.SteerReceipt, error) {
	if !r.DeliveryProfile(sessionID).Supports(mode) {
		return agentruntime.SteerReceipt{}, agentruntime.ErrUnsupported
	}
	switch turn := r.activeTurnOf(sessionID); {
	case mode == agentruntime.DeliverNow:
		return r.promote(ctx, sessionID, queuedID)
	case turn != nil && mode == agentruntime.DeliverInsert:
		return turn.insertHeld(ctx, queuedID)
	case turn != nil:
		return turn.holdInserted(ctx, queuedID)
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	req, held := r.held.Find(sessionID, queuedID)
	switch {
	case !held:
		return agentruntime.SteerReceipt{}, agentruntime.ErrSteerNotFound
	case req.Mode != mode:
		return agentruntime.SteerReceipt{}, agentruntime.ErrUnsupported
	}
	return heldReceipt(nil), nil
}

// promote 把一条改成「立即」。已经交给网关的不逐条撤：停下这一轮时会话级的 chat.abort 连它
// 一起清掉，没有送达回执的才在收场时放回队里重发，因此不会被处理两次。
func (r *Runtime) promote(ctx context.Context, sessionID int64, queuedID string) (agentruntime.SteerReceipt, error) {
	receipt := nowReceipt
	err := r.stopAndResend(ctx, sessionID, func(turn *activeTurn) (stop bool, undo func(), err error) {
		if _, _, inserted := r.sent.Find(sessionID, queuedID); inserted && turn.stoppable() {
			receipt.Cancellable = false
			previous := turn.promoted
			turn.promoted = append(slices.Clone(previous), queuedID)
			return true, func() { turn.promoted = previous }, nil
		}
		req, held := r.held.Find(sessionID, queuedID)
		switch {
		case !held:
			return false, nil, agentruntime.ErrSteerNotFound
		case req.Mode == agentruntime.DeliverNow:
			return false, nil, nil
		case !turn.stoppable():
			return false, nil, agentruntime.ErrUnsupported
		}
		undo, _ = r.held.Promote(sessionID, queuedID)
		return true, undo, nil
	})
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	return receipt, nil
}

// stopAndResend 把 agentruntime.StopAndResend 接到这个 runtime 上：place 在 r.mu 里执行，
// turn 是此刻在飞的那一轮（没有为 nil）；交回 stop=true 才停下它。
//
// 不用网关的 queueMode interrupt：它中止当前轮的同时就把消息跑起来，而这条连接随当前轮结束
// 关闭，新的 run 要另行接管；停下再发由下一轮照常开轮，可见的结果一样。
func (r *Runtime) stopAndResend(ctx context.Context, sessionID int64, place func(turn *activeTurn) (stop bool, undo func(), err error)) error {
	var turn *activeTurn
	return agentruntime.StopAndResend(&r.mu, func() (*agentruntime.TurnPreempt, func(), error) {
		turn = r.active[sessionID]
		stop, undo, err := place(turn)
		if err != nil || !stop {
			return nil, nil, err
		}
		return turn.preempt, undo, nil
	}, func() error {
		logger.Ctx(ctx).Info("openclaw.Runtime: stopping the turn to send a queued message", zap.Int64("sessionId", sessionID))
		ctx, cancel := turn.whileRunning(ctx)
		defer cancel()
		return turn.stopGateway(ctx)
	})
}

// CancelSteer 实现 agentruntime.SteerCanceler；空 queuedID = 全部。
func (r *Runtime) CancelSteer(ctx context.Context, sessionID int64, queuedID string) ([]string, error) {
	removed := []string{}
	if turn := r.activeTurnOf(sessionID); turn != nil {
		turn.steerMu.Lock()
		defer turn.steerMu.Unlock()
		for _, ins := range turn.unreadInserted() {
			if queuedID != "" && ins.queuedID != queuedID {
				continue
			}
			ok, err := turn.withdraw(ctx, ins)
			if err != nil {
				return removed, err
			}
			if ok {
				removed = append(removed, ins.queuedID)
			}
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	held, ok := r.held.Withdraw(sessionID, queuedID)
	if !ok && len(removed) == 0 {
		return nil, agentruntime.ErrSteerNotFound
	}
	return append(removed, held...), nil
}

// DrainPending 实现 agentruntime.SteerDrainer。
func (r *Runtime) DrainPending(_ context.Context, sessionID int64) []agentruntime.ConsumedSteer {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.held.Take(sessionID)
}

// errNotInsertable：这条消息此刻插不进当前轮，网关也确定没有收下它。
var errNotInsertable = errors.New("openclaw runtime: the gateway cannot take this message into the running turn")

// insert 把一条消息插进当前轮。
func (a *activeTurn) insert(ctx context.Context, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	return a.sendInsert(ctx, req)
}

// insertHeld 把扣着的一条改成插入当前轮。送出期间它仍留在队里，没送成就原地不动。
func (a *activeTurn) insertHeld(ctx context.Context, queuedID string) (agentruntime.SteerReceipt, error) {
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	r := a.runtime
	r.mu.RLock()
	_, _, inserted := r.sent.Find(a.sessionID, queuedID)
	req, held := r.held.Find(a.sessionID, queuedID)
	r.mu.RUnlock()
	switch {
	case inserted:
		return insertedReceipt, nil
	case !held:
		return agentruntime.SteerReceipt{}, agentruntime.ErrSteerNotFound
	}
	req.Mode = agentruntime.DeliverInsert
	receipt, err := a.sendInsert(ctx, req)
	if err == errNotInsertable { //nolint:errorlint // 只认没有包着网关错误的那一种
		return agentruntime.SteerReceipt{}, agentruntime.ErrUnsupported
	}
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	r.mu.Lock()
	r.held.Withdraw(a.sessionID, queuedID)
	r.mu.Unlock()
	return receipt, nil
}

// holdInserted 把已经插进当前轮的一条撤回来，改成完成后发送。
func (a *activeTurn) holdInserted(ctx context.Context, queuedID string) (agentruntime.SteerReceipt, error) {
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	r := a.runtime
	r.mu.RLock()
	req, _, inserted := r.sent.Find(a.sessionID, queuedID)
	heldReq, held := r.held.Find(a.sessionID, queuedID)
	r.mu.RUnlock()
	switch {
	case held && heldReq.Mode == agentruntime.DeliverNow:
		// 已经为它停下当前轮，收不回去。
		return agentruntime.SteerReceipt{}, agentruntime.ErrUnsupported
	case !held && !inserted:
		return agentruntime.SteerReceipt{}, agentruntime.ErrSteerNotFound
	case !held:
		unread := a.unreadInserted()
		i := slices.IndexFunc(unread, func(ins *insertedSteer) bool { return ins.queuedID == queuedID })
		if i < 0 {
			return agentruntime.SteerReceipt{}, agentruntime.ErrSteerNotFound
		}
		ok, err := a.withdraw(ctx, unread[i])
		if err != nil {
			return agentruntime.SteerReceipt{}, err
		}
		if !ok {
			return agentruntime.SteerReceipt{}, agentruntime.ErrSteerNotFound
		}
		req.Mode = agentruntime.DeliverAfterTurn
		r.mu.Lock()
		r.held.Hold(a.sessionID, req)
		r.mu.Unlock()
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return heldReceipt(a), nil
}

// sendInsert 在 steerMu 里把一条消息交给网关，逐条送出以保住先后。
func (a *activeTurn) sendInsert(ctx context.Context, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	r := a.runtime
	ins := &insertedSteer{runID: uuid.NewString(), queuedID: req.QueuedID}
	r.mu.Lock()
	if !a.takesInsert() {
		r.mu.Unlock()
		return agentruntime.SteerReceipt{}, errNotInsertable
	}
	// 送达回执可能比应答先到。
	r.sent.Add(a.sessionID, req)
	a.inserted[ins.runID] = ins
	r.mu.Unlock()

	callCtx, cancel := a.whileRunning(ctx)
	defer cancel()
	err := a.client.Call(callCtx, chatSendMethod, chatSendRequest{
		Message: req.Text, AgentID: a.agentID, SessionKey: a.gatewaySessionKey(),
		IdempotencyKey: ins.runID, QueueMode: queueModeSteer, Attachments: imageAttachments(req.Blocks),
	}, nil)
	var refused *openclawgateway.RPCError
	if errors.As(err, &refused) || errors.Is(err, openclawgateway.ErrNotSent) {
		r.mu.Lock()
		r.sent.Withdraw(a.sessionID, req.QueuedID)
		delete(a.inserted, ins.runID)
		r.mu.Unlock()
		logger.Ctx(ctx).Warn("openclaw.activeTurn.sendInsert: gateway did not take the message",
			zap.Int64("sessionId", a.sessionID), zap.String("queuedId", req.QueuedID), zap.Error(err))
		return agentruntime.SteerReceipt{}, fmt.Errorf("%w: %w", errNotInsertable, err)
	}
	r.mu.Lock()
	// 没等到应答不等于没收下，照收下算；收场撤它的时候再弄清楚。
	ins.unsure = err != nil
	waiting := r.sent.Sent(a.sessionID, req.QueuedID)
	r.mu.Unlock()
	logger.Ctx(ctx).Debug("openclaw.activeTurn.sendInsert: message inserted",
		zap.Int64("sessionId", a.sessionID), zap.String("queuedId", req.QueuedID),
		zap.String("runId", ins.runID), zap.Error(err))
	if !waiting {
		return agentruntime.SteerReceipt{Mode: agentruntime.DeliverInsert, State: agentruntime.SteerSent}, nil
	}
	return insertedReceipt, nil
}

// whileRunning 让一次调用随这一轮被取消而作罢，不拖住停止。
func (a *activeTurn) whileRunning(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(a.ctx, cancel)
	return ctx, func() { stop(); cancel() }
}

// unreadInserted 按先后列出网关收下了、还没说读到的插话。
func (a *activeTurn) unreadInserted() []*insertedSteer {
	a.runtime.mu.RLock()
	defer a.runtime.mu.RUnlock()
	var out []*insertedSteer
	for _, req := range a.runtime.sent.Unread(a.sessionID) {
		for _, ins := range a.inserted {
			if ins.queuedID == req.QueuedID && !ins.withdrawn {
				out = append(out, ins)
			}
		}
	}
	return out
}

// withdraw 应用户的要求向网关撤回一条插话，并从账上划掉。false = 它已经被读到了，或者这一轮
// 正在停下、归收场处理。
func (a *activeTurn) withdraw(ctx context.Context, ins *insertedSteer) (bool, error) {
	if a.stopping() {
		return false, nil
	}
	ctx, cancel := a.whileRunning(ctx)
	defer cancel()
	ok, err := a.withdrawFromGateway(ctx, ins)
	if err != nil || !ok {
		return false, err
	}
	a.runtime.mu.Lock()
	defer a.runtime.mu.Unlock()
	ins.withdrawn = true
	return a.runtime.sent.Withdraw(a.sessionID, ins.queuedID), nil
}

func (a *activeTurn) withdrawFromGateway(ctx context.Context, ins *insertedSteer) (bool, error) {
	a.runtime.mu.RLock()
	gone := ins.gone
	a.runtime.mu.RUnlock()
	if gone {
		return true, nil
	}
	return a.callAbort(ctx, ins.runID)
}

// callAbort 下发 chat.abort；runID 为空 = 清掉这条会话在网关上的一切。
func (a *activeTurn) callAbort(ctx context.Context, runID string) (aborted bool, err error) {
	params := map[string]any{"sessionKey": a.gatewaySessionKey()}
	if runID != "" {
		params["runId"] = runID
	}
	if a.agentID != "" {
		// 还没认领到规范化 key 时,agentId 让网关自己把 key 解析到正确的会话。
		params["agentId"] = a.agentID
	}
	var response struct {
		Aborted bool `json:"aborted"`
	}
	err = a.client.Call(ctx, "chat.abort", params, &response)
	return response.Aborted, err
}

// stopGateway 停下网关上的这一轮，一轮只下发一次。网关手里还有没读到的插话时停整条会话：只停
// 当前 run 的话，它会接着自己跑那几条。
func (a *activeTurn) stopGateway(ctx context.Context) error {
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	r := a.runtime
	r.mu.Lock()
	if a.stopSent || a.closing {
		closing := a.closing
		r.mu.Unlock()
		if closing {
			return agentruntime.ErrNoActiveTurn
		}
		return nil
	}
	a.stopSent = true
	inserted := len(r.sent.Unread(a.sessionID)) > 0
	r.mu.Unlock()

	// 等待后续 run 期间没有可指名的 run:不带 runId,让网关中止该会话此刻在跑的一切
	// (包括我们还没看到首帧的后续 run)。
	runID, awaiting := a.currentRun()
	if inserted || awaiting {
		runID = ""
	}
	_, err := a.callAbort(ctx, runID)
	r.mu.Lock()
	a.stopSent = err == nil
	if err == nil && inserted {
		for _, ins := range a.inserted {
			ins.gone = true
		}
	}
	r.mu.Unlock()
	if err == nil {
		a.signalStopped()
	}
	return err
}

// signalStopped 叫醒 consume：等待后续 run 期间没有终态帧会来。
func (a *activeTurn) signalStopped() { a.stopOnce.Do(func() { close(a.stopped) }) }

// stopping 报告这一轮是否已经被要求停下（用户停止，或为一条「立即」让路）。
func (a *activeTurn) stopping() bool {
	a.runtime.mu.RLock()
	defer a.runtime.mu.RUnlock()
	return a.aborted || a.stopSent
}

// reclaimInserted 在当前 run 结束后把网关手里还没读到的插话收回来，否则网关会自己拿它们各开
// 一轮。确认撤走的放回队首，随下一轮发出（没有正常结束的一轮由 closeTurn 作废）；已经读到的
// 报成送达。弄不清读没读到的也报成送达并注明：重发可能让它被处理两次。
//
// blind 表示这个 run 是在断线期间结束的：网关可能已经拿最早的那一条开了一轮而我们没看见。
func (a *activeTurn) reclaimInserted(ctx context.Context, blind bool, unconfirmed agentruntime.SteerNote) {
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	a.readSteerFrames()
	unread := a.unreadInserted()
	if len(unread) == 0 {
		return
	}
	withdrawn := make([]bool, len(unread))
	failed := make([]bool, len(unread))
	var callErr error
	// 从后往前撤：网关只会先开最早的那一条，先撤它就会轮到下一条。
	for i, ins := range slices.Backward(unread) {
		if callErr != nil {
			failed[i] = true
			continue
		}
		withdrawn[i], callErr = a.withdrawFromGateway(ctx, ins)
		failed[i] = callErr != nil
	}
	if callErr != nil {
		logger.Ctx(a.ctx).Warn("openclaw.activeTurn.reclaimInserted: cannot withdraw unread messages",
			zap.Int64("sessionId", a.sessionID), zap.Int("count", len(unread)), zap.Error(callErr))
	}
	a.readSteerFrames()

	r := a.runtime
	var resend []agentruntime.SteerRequest
	var consumed []agentruntime.ConsumedSteer
	r.mu.Lock()
	for i, ins := range unread {
		req, _, waiting := r.sent.Find(a.sessionID, ins.queuedID)
		if !waiting {
			continue
		}
		r.sent.Withdraw(a.sessionID, ins.queuedID)
		if withdrawn[i] && !ins.answered && (!blind || i > 0) {
			if slices.Contains(a.promoted, ins.queuedID) {
				req.Mode = agentruntime.DeliverNow
			}
			resend = append(resend, req)
			continue
		}
		st := req.Consumed()
		if failed[i] || ins.answered || ins.unsure || withdrawn[i] {
			st.Note = unconfirmed
		}
		consumed = append(consumed, st)
	}
	r.held.HoldFront(a.sessionID, resend...)
	r.mu.Unlock()
	for _, st := range consumed {
		a.deliver(st)
	}
}

// settleInserted 在收场时处理网关手里的插话，见 reclaimInserted。
func (a *activeTurn) settleInserted(stopErr error) {
	ctx := context.WithoutCancel(a.ctx)
	if a.ctx.Err() != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, gatewayStopTimeout)
		defer cancel()
	}
	a.runtime.mu.RLock()
	// 为一条「立即」停下的一轮照正常结束往下走，见 agentruntime.TurnPreempt。
	stoppedForMessage := a.stopSent && !a.aborted && a.ctx.Err() == nil
	a.runtime.mu.RUnlock()
	note := agentruntime.SteerNoteSentBeforeStop
	if stopErr == nil || stoppedForMessage {
		note = agentruntime.SteerNoteUnconfirmed
	}
	a.reclaimInserted(ctx, a.blind, note)
}

// deliver 报告一条插话送达。它已经从账上划掉，不能因为这一轮被取消而丢掉这一条；宿主总会把
// 事件流抽干。
func (a *activeTurn) deliver(st agentruntime.ConsumedSteer) {
	a.out <- agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{st}}
}

// readSteerFrames 处理已经收到、还没轮到的插话帧，其余的留给 consume。
func (a *activeTurn) readSteerFrames() {
	for {
		select {
		case event := <-a.client.Events():
			a.backlog = append(a.backlog, event)
			continue
		default:
		}
		a.backlog = slices.DeleteFunc(a.backlog, a.handleSteerFrame)
		return
	}
}

// handleSteerFrame 处理属于某条插话的帧，报告它是不是。这些帧不属于当前 run：被读到的插话只有
// 一条 chat final，跟着的 run 照常继续。
func (a *activeTurn) handleSteerFrame(event openclawgateway.Event) bool {
	if event.Name != "agent" && event.Name != "chat" {
		return false
	}
	r := a.runtime
	r.mu.RLock()
	none := len(a.inserted) == 0
	r.mu.RUnlock()
	if none {
		return false
	}
	var frame struct {
		RunID  string `json:"runId"`
		State  string `json:"state"`
		Stream string `json:"stream"`
	}
	if json.Unmarshal(event.Payload, &frame) != nil {
		return false
	}
	r.mu.Lock()
	ins := a.inserted[frame.RunID]
	if ins == nil {
		r.mu.Unlock()
		return false
	}
	var st agentruntime.ConsumedSteer
	read := false
	switch {
	case event.Name == "agent":
		ins.answered = ins.answered || frame.Stream != "lifecycle"
	case frame.State == "final" && !ins.answered:
		if st, read = r.sent.Consume(a.sessionID, ins.queuedID); read {
			// 改送达方式的途中它可能还占着队里的位置。
			r.held.Withdraw(a.sessionID, ins.queuedID)
		}
	case frame.State == "aborted", frame.State == "error":
		ins.gone = true
	}
	r.mu.Unlock()
	if read {
		a.deliver(st)
	}
	return true
}

func (a *activeTurn) gatewaySessionKey() string {
	a.runMu.Lock()
	defer a.runMu.Unlock()
	return a.sessionKey
}
