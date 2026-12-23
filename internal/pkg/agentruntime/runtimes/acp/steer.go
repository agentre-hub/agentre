package acp

import (
	"context"
	"fmt"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	acpsdk "github.com/coder/acp-go-sdk"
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

// ACP 没有往在跑的 prompt 里插话的通道，运行中的消息因此都扣在 Runtime.held 里：完成后发送的
// 等这一轮结束；立即的先 session/cancel 停下这一轮，再作为下一轮发出。

// activeTurn 是一条会话在飞的一轮：从 Run 开始起 agent 进程，到关掉事件流之前。
type activeTurn struct {
	preempt *agentruntime.TurnPreempt
	// session 在 agent 就绪、prompt 即将发出时填上；之前没有可停的步骤。由 Runtime.mu 护着。
	session *agentSession
}

// openTurn 登记一条会话的新一轮。
func (r *Runtime) openTurn(sessionID int64) *activeTurn {
	turn := &activeTurn{preempt: agentruntime.NewTurnPreempt()}
	if sessionID > 0 {
		r.mu.Lock()
		r.turns[sessionID] = turn
		r.held.EndHandoff(sessionID)
		r.mu.Unlock()
	}
	return turn
}

func (r *Runtime) turnReady(turn *activeTurn, s *agentSession) {
	r.mu.Lock()
	turn.session = s
	r.mu.Unlock()
}

// closeTurn 摘掉这一轮并定下它怎么收场（见 agentruntime.TurnPreempt.Settle）；没有正常结束的
// 一轮连同还扣着的消息一起作废，由宿主交还给用户。
func (r *Runtime) closeTurn(sessionID int64, turn *activeTurn, result *agentruntime.RunResult, userStopped bool) {
	r.mu.Lock()
	if r.turns[sessionID] == turn {
		delete(r.turns, sessionID)
	}
	r.mu.Unlock()
	turn.preempt.Settle(result, userStopped)
	if result.StopErr != nil || userStopped {
		r.dropHeld(sessionID)
	}
}

func (r *Runtime) dropHeld(sessionID int64) {
	r.mu.Lock()
	r.held.Withdraw(sessionID, "")
	r.mu.Unlock()
}

// DeliveryProfile 实现 agentruntime.DeliveryProfiler。每条消息都自己开一轮，没有「插进去之后
// 读到了没有」这回事。
func (r *Runtime) DeliveryProfile(int64) agentruntime.DeliveryProfile {
	return agentruntime.DeliveryProfile{
		Modes: []agentruntime.DeliveryMode{agentruntime.DeliverAfterTurn, agentruntime.DeliverNow},
	}
}

func heldReceipt(turn *activeTurn) agentruntime.SteerReceipt {
	return agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true,
		CanSendNow: turn != nil && turn.session != nil,
	}
}

var nowReceipt = agentruntime.SteerReceipt{
	Mode: agentruntime.DeliverNow, State: agentruntime.SteerWaitingStep, Cancellable: true,
}

// Steer 收下一条消息。agent 还没就绪时没有步骤可停，「立即」按完成后发送收下并照实说。
func (r *Runtime) Steer(ctx context.Context, sessionID int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	mode, err := r.DeliveryProfile(sessionID).Resolve(req)
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	var receipt agentruntime.SteerReceipt
	err = r.stopAndResend(ctx, sessionID, func(turn *activeTurn) (stop bool, undo func(), err error) {
		if turn == nil && !r.held.HandedOff(sessionID) {
			return false, nil, agentruntime.ErrNoActiveTurn
		}
		if turn != nil && turn.session != nil && !turn.session.caps.promptImage && hasImageBlock(req.Blocks) {
			return false, nil, fmt.Errorf("%w: %w", agentruntime.ErrUnsupported, errImageNotNegotiated)
		}
		if mode == agentruntime.DeliverNow && turn != nil && turn.session != nil {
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
	logger.Ctx(ctx).Debug("acp.Runtime.Steer: message queued",
		zap.Int64("sessionId", sessionID), zap.String("queuedId", req.QueuedID), zap.String("mode", string(receipt.Mode)))
	return receipt, nil
}

// ChangeSteerMode 给还扣着的一条改送达方式。已经为它停下当前轮的收不回去。
func (r *Runtime) ChangeSteerMode(ctx context.Context, sessionID int64, queuedID string, mode agentruntime.DeliveryMode) (agentruntime.SteerReceipt, error) {
	if !r.DeliveryProfile(sessionID).Supports(mode) {
		return agentruntime.SteerReceipt{}, agentruntime.ErrUnsupported
	}
	var receipt agentruntime.SteerReceipt
	err := r.stopAndResend(ctx, sessionID, func(turn *activeTurn) (stop bool, undo func(), err error) {
		req, held := r.held.Find(sessionID, queuedID)
		switch {
		case !held:
			return false, nil, agentruntime.ErrSteerNotFound
		case mode == req.Mode && mode == agentruntime.DeliverNow:
			receipt = nowReceipt
			return false, nil, nil
		case mode == req.Mode:
			receipt = heldReceipt(turn)
			return false, nil, nil
		case mode != agentruntime.DeliverNow || turn == nil || turn.session == nil:
			return false, nil, agentruntime.ErrUnsupported
		}
		undo, _ = r.held.Promote(sessionID, queuedID)
		receipt = nowReceipt
		return true, undo, nil
	})
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	return receipt, nil
}

// stopAndResend 把 agentruntime.StopAndResend 接到这个 runtime 上：place 在 r.mu 里执行，
// turn 是此刻在飞的那一轮（没有为 nil）；交回 stop=true 才停下它。
func (r *Runtime) stopAndResend(ctx context.Context, sessionID int64, place func(turn *activeTurn) (stop bool, undo func(), err error)) error {
	var session *agentSession
	return agentruntime.StopAndResend(&r.mu, func() (*agentruntime.TurnPreempt, func(), error) {
		turn := r.turns[sessionID]
		stop, undo, err := place(turn)
		if err != nil || !stop {
			return nil, nil, err
		}
		session = turn.session
		return turn.preempt, undo, nil
	}, func() error {
		logger.Ctx(ctx).Info("acp.Runtime: stopping the turn to send a queued message", zap.Int64("sessionId", sessionID))
		return r.cancelPrompt(ctx, sessionID, session)
	})
}

// CancelSteer 撤回还扣着的消息；空 queuedID = 全部。
func (r *Runtime) CancelSteer(_ context.Context, sessionID int64, queuedID string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	removed, ok := r.held.Withdraw(sessionID, queuedID)
	if !ok {
		return nil, agentruntime.ErrSteerNotFound
	}
	return removed, nil
}

// DrainPending 交回扣着的下一批；非空时进入交接态，直到下一轮登记。
func (r *Runtime) DrainPending(_ context.Context, sessionID int64) []agentruntime.ConsumedSteer {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.held.Take(sessionID)
}

// cancelPrompt 停下在跑的 prompt：把挂着的审批全部答成取消应答（协议硬要求），再发
// session/cancel 通知。宽限期内这一轮没有收尾就整进程收掉。
func (r *Runtime) cancelPrompt(ctx context.Context, sessionID int64, s *agentSession) error {
	// 先记下是哪一轮：取消写出去之后，它可能已经结束、换成了别的一轮。
	done := s.currentTurnDone()
	s.cancelPendingPermissions()
	if err := s.conn.Cancel(ctx, acpsdk.CancelNotification{SessionId: acpsdk.SessionId(s.acpSessionID())}); err != nil {
		if s.dead() {
			return agentruntime.ErrNoActiveTurn
		}
		return err
	}
	if done == nil {
		return nil
	}
	grace := r.abortGrace
	go func() {
		select {
		case <-done:
		case <-time.After(grace):
			logger.Default().Warn("acp runtime: abort grace elapsed without prompt response, tearing down agent process",
				zap.Int64("sessionID", sessionID))
			r.cache.Remove(r.sessionKey(sessionID))
		}
	}()
	return nil
}

// stoppedByUser 报告这一轮是不是用户停的：Abort，或宿主取消了这一轮的 context。
func stoppedByUser(ctx context.Context, s *agentSession) bool {
	return s.wasAborting() || ctx.Err() != nil
}
