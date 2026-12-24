package hermes

import (
	"context"
	"errors"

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

// Hermes takes text into a running turn through session.steer. It cannot give it
// back and says only at the end of the turn what was read, so an accepted message
// (Runtime.sent) stays locked until then; followup.go has what happens to one the
// turn did not read.
// Everything else waits in Runtime.held for the next turn; DeliverNow stops the
// current one first.

// DeliveryProfile implements agentruntime.DeliveryProfiler.
func (r *Runtime) DeliveryProfile(int64) agentruntime.DeliveryProfile {
	return agentruntime.DeliveryProfile{
		Modes: []agentruntime.DeliveryMode{agentruntime.DeliverInsert, agentruntime.DeliverAfterTurn, agentruntime.DeliverNow},
	}
}

var (
	insertedReceipt = agentruntime.SteerReceipt{Mode: agentruntime.DeliverInsert, State: agentruntime.SteerSent}
	nowReceipt      = agentruntime.SteerReceipt{Mode: agentruntime.DeliverNow, State: agentruntime.SteerWaitingStep, Cancellable: true}
)

func heldReceipt(turn *activeTurn) agentruntime.SteerReceipt {
	return agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true,
		CanSendNow: turn.stoppable(),
	}
}

// openTurn registers the session's new turn, before there is a gateway
// connection: messages arriving meanwhile are held. A turn that has read all it
// will, and one Hermes opened itself, are waited out first.
func (r *Runtime) openTurn(ctx context.Context, turn *activeTurn) error {
	if turn.sessionID <= 0 {
		return nil
	}
	for {
		r.mu.Lock()
		before := r.active[turn.sessionID]
		if before == nil || !before.followUp && !before.settling {
			break
		}
		r.mu.Unlock()
		before.nudge()
		select {
		case <-before.over:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer r.mu.Unlock()
	r.active[turn.sessionID] = turn
	turn.after = r.abandoning[turn.sessionID]
	if r.streams[turn.sessionID] == nil {
		r.streams[turn.sessionID] = newSessionStreams()
	}
	r.held.EndHandoff(turn.sessionID)
	return nil
}

// awaitAbandoned waits until nothing of the stopped turn before this one is left
// running in Hermes.
func (a *activeTurn) awaitAbandoned(ctx context.Context) error {
	if a.after == nil {
		return nil
	}
	a.after.nudge()
	select {
	case <-a.after.quiet:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// settle stops the turn from taking messages and decides how it ended (see
// agentruntime.TurnPreempt.Settle). It returns the messages Hermes had accepted,
// with those it kept from before. Only a turn that ended normally with some whose
// answer is wanted stays registered: what becomes of them is still open, and new
// messages wait for that.
//
// It waits for answers still on their way, so the caller keeps the connection
// open and its events flowing.
func (r *Runtime) settle(turn *activeTurn, result *agentruntime.RunResult) openSteers {
	r.mu.Lock()
	turn.running, turn.idling, turn.settling = false, false, true
	r.mu.Unlock()
	turn.steering.Wait()

	r.mu.Lock()
	open := r.takeOpen(turn)
	if !open.wanted() || result.StopErr != nil || turn.stoppedByUser() {
		r.unregister(turn)
	}
	r.mu.Unlock()
	turn.preempt.Settle(result, turn.stoppedByUser())
	return open
}

// takeOpen takes the messages whose fate the turn has to settle; the caller holds
// r.mu.
func (r *Runtime) takeOpen(turn *activeTurn) openSteers {
	open := turn.missed
	turn.missed = openSteers{}
	if len(open.reqs) == 0 {
		open = r.kept[turn.sessionID]
		delete(r.kept, turn.sessionID)
	}
	open.reqs = append(open.reqs, r.sent.TakeUnread(turn.sessionID)...)
	return open
}

// pause follows a message Hermes completed while background subagents still owe
// their results: the turn goes on, but nothing runs that could read a message, so
// new ones are held. What the message read is reported; the rest Hermes runs in a
// turn of its own right away, without waiting for the subagents.
func (r *Runtime) pause(turn *activeTurn, result *agentruntime.RunResult) {
	r.mu.Lock()
	turn.running, turn.idling = false, true
	r.mu.Unlock()
	turn.feed.during(turn.steering.Wait)
	r.mu.Lock()
	open := r.takeOpen(turn)
	r.mu.Unlock()
	read, _ := r.findRead(turn, open, result, false)
	turn.report(open.first(read), "")
	turn.missed = open.after(read)
	// The rows of the reported ones must not count for others.
	turn.userRows = turn.userRows[:min(len(turn.userRows), 1)]
}

// startAnswersMissed tells whose answer Hermes starts while the turn waits: that of
// the messages the turn missed, or the subagents' result. Hermes runs the messages
// first; keepUnanswered finds out where it did not.
func (a *activeTurn) startAnswersMissed() bool {
	if !a.missed.wanted() {
		return false
	}
	known := len(a.userRows) > 0
	return a.background.owed == 0 || known && !a.missed.onlyUnsure()
}

// resume follows a message Hermes started to hand a subagent's result back: the
// turn takes messages again.
func (r *Runtime) resume(turn *activeTurn) {
	turn.background.reentered()
	turn.ended, turn.failed, turn.userRows = false, false, nil
	turn.textSeen, turn.textBreak = false, turn.textBreak || turn.textSeen
	r.mu.Lock()
	defer r.mu.Unlock()
	turn.running, turn.idling = true, false
}

// unregister takes the turn out; the caller holds r.mu.
func (r *Runtime) unregister(turn *activeTurn) {
	if r.active[turn.sessionID] == turn {
		delete(r.active, turn.sessionID)
	}
}

// closeTurn takes the turn out for good and reports whether it was stopped or
// failed; then it takes the held messages with it. Otherwise requeue go first in
// the queue: they were sent before the message the turn made way for.
func (r *Runtime) closeTurn(turn *activeTurn, result *agentruntime.RunResult, requeue []agentruntime.SteerRequest) (stopped bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.unregister(turn)
	if stopped = result.StopErr != nil || turn.stoppedByUser(); stopped {
		r.held.Withdraw(turn.sessionID, "")
	} else {
		r.held.HoldFront(turn.sessionID, requeue...)
	}
	return stopped
}

// lockSteers makes changes to one turn's messages take turns: while a message is
// being offered to Hermes, nobody can withdraw it or change its mode. It first
// waits out a turn about to run; an insert overtaking its prompt would be refused.
func (r *Runtime) lockSteers(ctx context.Context, sessionID int64) (unlock func(), err error) {
	for {
		turn, err := r.lockStarted(ctx, sessionID)
		if err != nil {
			return nil, err
		}
		r.mu.Unlock()
		if turn == nil {
			return func() {}, nil
		}
		turn.steerMu.Lock()
		r.mu.Lock()
		current := r.active[sessionID] == turn
		r.mu.Unlock()
		if current {
			return turn.steerMu.Unlock, nil
		}
		turn.steerMu.Unlock()
	}
}

// Steer takes a message for the running turn.
func (r *Runtime) Steer(ctx context.Context, sessionID int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	mode, err := r.DeliveryProfile(sessionID).Resolve(req)
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	unlock, err := r.lockSteers(ctx, sessionID)
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	defer unlock()

	var receipt agentruntime.SteerReceipt
	hold := func(turn *activeTurn) error {
		if turn == nil && !r.held.HandedOff(sessionID) {
			return agentruntime.ErrNoActiveTurn
		}
		req.Mode = agentruntime.DeliverAfterTurn
		r.held.Hold(sessionID, req)
		if turn != nil {
			turn.nudge()
		}
		receipt = heldReceipt(turn)
		return nil
	}
	switch mode {
	case agentruntime.DeliverInsert:
		req.Mode = mode
		receipt = insertedReceipt
		err = r.insert(ctx, sessionID, req, hold)
	case agentruntime.DeliverNow:
		err = r.stopAndResend(ctx, sessionID, func(turn *activeTurn) (undo func(), err error) {
			if !turn.stoppable() {
				return nil, hold(turn)
			}
			r.held.HoldNow(sessionID, req)
			receipt = nowReceipt
			return func() { r.held.Withdraw(sessionID, req.QueuedID) }, nil
		})
	default:
		r.mu.Lock()
		err = hold(r.active[sessionID])
		r.mu.Unlock()
	}
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	logger.Ctx(ctx).Debug("hermes.Runtime.Steer: message taken",
		zap.Int64("sessionID", sessionID), zap.String("queuedID", req.QueuedID),
		zap.String("requested", string(mode)), zap.String("mode", string(receipt.Mode)))
	return receipt, nil
}

// ChangeSteerMode re-routes a held message. A sent one, and one the turn is
// already being stopped for, stay as they are.
func (r *Runtime) ChangeSteerMode(ctx context.Context, sessionID int64, queuedID string, mode agentruntime.DeliveryMode) (agentruntime.SteerReceipt, error) {
	refused := func(err error) (agentruntime.SteerReceipt, error) { return agentruntime.SteerReceipt{}, err }
	if !r.DeliveryProfile(sessionID).Supports(mode) {
		return refused(agentruntime.ErrUnsupported)
	}
	unlock, err := r.lockSteers(ctx, sessionID)
	if err != nil {
		return refused(err)
	}
	defer unlock()

	r.mu.Lock()
	turn := r.active[sessionID]
	_, _, sent := r.sent.Find(sessionID, queuedID)
	req, held := r.held.Find(sessionID, queuedID)
	r.mu.Unlock()
	switch {
	case sent && mode == agentruntime.DeliverInsert:
		return insertedReceipt, nil
	case sent:
		return refused(agentruntime.ErrUnsupported)
	case !held:
		return refused(agentruntime.ErrSteerNotFound)
	case req.Mode == mode && mode == agentruntime.DeliverNow:
		return nowReceipt, nil
	case req.Mode == mode:
		r.mu.Lock()
		defer r.mu.Unlock()
		return heldReceipt(turn), nil
	case req.Mode == agentruntime.DeliverNow:
		return refused(agentruntime.ErrUnsupported)
	}

	req.Mode = mode
	if mode == agentruntime.DeliverInsert {
		if got, err := r.DeliveryProfile(sessionID).Resolve(req); err != nil || got != mode {
			return refused(agentruntime.ErrUnsupported)
		}
		if err := r.insert(ctx, sessionID, req, func(*activeTurn) error { return agentruntime.ErrUnsupported }); err != nil {
			return refused(err)
		}
		return insertedReceipt, nil
	}
	err = r.stopAndResend(ctx, sessionID, func(turn *activeTurn) (undo func(), err error) {
		if !turn.stoppable() {
			return nil, agentruntime.ErrUnsupported
		}
		undo, ok := r.held.Promote(sessionID, queuedID)
		if !ok {
			return nil, agentruntime.ErrSteerNotFound
		}
		return undo, nil
	})
	if err != nil {
		return refused(err)
	}
	return nowReceipt, nil
}

// insert offers req to Hermes, which either has it for good or does not take it.
// Then refused decides, under r.mu, what becomes of it.
func (r *Runtime) insert(ctx context.Context, sessionID int64, req agentruntime.SteerRequest, refused func(turn *activeTurn) error) error {
	r.mu.Lock()
	turn := r.active[sessionID]
	if !turn.steerable() {
		defer r.mu.Unlock()
		return refused(turn)
	}
	r.sent.Add(sessionID, req)
	turn.steering.Add(1)
	r.mu.Unlock()
	defer turn.steering.Done()

	taken := turn.steer(ctx, req)
	r.mu.Lock()
	defer r.mu.Unlock()
	if !taken {
		r.sent.Withdraw(sessionID, req.QueuedID)
		return refused(turn)
	}
	r.sent.Sent(sessionID, req.QueuedID)
	if r.held.Holds(sessionID, req.QueuedID) {
		r.held.Withdraw(sessionID, req.QueuedID)
	}
	return nil
}

// steer reports whether Hermes has the message. No answer counts as yes: it went
// out, and sending it again could have it read twice.
func (a *activeTurn) steer(ctx context.Context, req agentruntime.SteerRequest) bool {
	callCtx, cancel := a.callContext(ctx)
	defer cancel()
	queued, err := a.sess.Steer(callCtx, a.liveSID, promptText(req.Text, req.Blocks))
	if err == nil {
		return queued
	}
	var unanswered *unansweredError
	taken := errors.As(err, &unanswered)
	logger.Ctx(ctx).Warn("hermes.Runtime: session.steer failed",
		zap.Int64("sessionID", a.sessionID), zap.String("queuedID", req.QueuedID),
		zap.Bool("assumedSent", taken), zap.Error(err))
	return taken
}

// stopAndResend connects agentruntime.StopAndResend to this runtime. place runs
// under r.mu; a nil undo means there is nothing to stop.
func (r *Runtime) stopAndResend(ctx context.Context, sessionID int64, place func(turn *activeTurn) (undo func(), err error)) error {
	var turn *activeTurn
	return agentruntime.StopAndResend(&r.mu, func() (*agentruntime.TurnPreempt, func(), error) {
		turn = r.active[sessionID]
		undo, err := place(turn)
		if err != nil || undo == nil {
			return nil, nil, err
		}
		return turn.preempt, undo, nil
	}, func() error {
		logger.Ctx(ctx).Info("hermes.Runtime: stopping the turn to send a queued message", zap.Int64("sessionID", sessionID))
		callCtx, cancel := turn.callContext(ctx)
		defer cancel()
		return turn.interrupt(callCtx)
	})
}

// CancelSteer withdraws held messages; an empty queuedID means all of them.
func (r *Runtime) CancelSteer(ctx context.Context, sessionID int64, queuedID string) ([]string, error) {
	unlock, err := r.lockSteers(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	removed, ok := r.held.Withdraw(sessionID, queuedID)
	if !ok {
		return nil, agentruntime.ErrSteerNotFound
	}
	return removed, nil
}

// DrainPending hands back the next held batch; messages arriving before the turn
// that carries it are held again. While Hermes runs a turn of its own they stay
// held until that one ends.
func (r *Runtime) DrainPending(_ context.Context, sessionID int64) []agentruntime.ConsumedSteer {
	r.mu.Lock()
	defer r.mu.Unlock()
	if turn := r.active[sessionID]; turn != nil && turn.followUp {
		return nil
	}
	return r.held.Take(sessionID)
}
