package codex

import (
	"context"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

var (
	_ agentruntime.SteerDrainer      = (*Runtime)(nil)
	_ agentruntime.SteerCanceler     = (*Runtime)(nil)
	_ agentruntime.SteerCancelProber = (*Runtime)(nil)
)

// holdSteer 把不能进当前这一轮的插话留给下一轮,交回是否扣下了。codex 的 turn/steer
// 送出去就撤不回来,而压缩期间它一律拒收(cannot steer a compact turn);/compact 要自己
// 占一轮,排在它后面的等它压完。
func (r *Runtime) holdSteer(ctx context.Context, sessionID int64, queuedID, text string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a := r.active[sessionID]; a == nil {
		if !r.held.HandedOff(sessionID) {
			return false
		}
	} else if !a.compact && !r.held.Blocked(sessionID) &&
		!agentruntime.IsCompactCommand(string(engine_profile_entity.TypeCodex), text) {
		return false
	}
	r.held.Hold(sessionID, queuedID, text)
	logger.Ctx(ctx).Debug("codex.Runtime.Steer: steer held for next turn",
		zap.Int64("sessionId", sessionID), zap.String("queuedId", queuedID))
	return true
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

// SteerCancellable 报告这一条是否还扣着。
func (r *Runtime) SteerCancellable(sessionID int64, queuedID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.held.Holds(sessionID, queuedID)
}
