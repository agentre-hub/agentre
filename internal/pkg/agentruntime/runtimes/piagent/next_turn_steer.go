package piagent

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

// pi 的 steer 一送进 RPC 就由 pi 自己在这一轮里消费（轮末也会先吃完 steering 队列
// 再停）。这几种因此不能进 pi，扣在 Runtime.held 里，轮末由 DrainPending 交回 chat_svc
// 作为下一轮的 prompt，走与手动发送同一条开轮路径：
//
//   - 轮中切了模型之后排的消息（SteerNextTurn）：送进去就永远跑在旧模型上，开轮前的
//     applyPendingCLIModel 根本没机会介入。
//   - 压缩期间排的消息：pi 收进自己的队列后压完并不发，要等下一句才一起带出去。
//   - /compact 以及排在它后面的消息：压缩要自己占一轮，后面的等它压完。

// holdsForNextTurnLocked 报告这条插话是否要留给下一轮。调用方持 r.mu。
func (r *Runtime) holdsForNextTurnLocked(sessionID int64, text string) bool {
	if p := r.prepared[sessionID]; p != nil && p.req.Compact {
		return true
	}
	a := r.active[sessionID]
	if a == nil || a.stream == nil {
		// 没有流可送:只有交接空档里的接得住,其余照旧报无轮可插。
		return r.held.HandedOff(sessionID)
	}
	return a.compact || r.held.Blocked(sessionID) ||
		agentruntime.IsCompactCommand(string(engine_profile_entity.TypePiAgent), text)
}

// SteerNextTurn 把一条排队消息扣下留给下一轮（不送进 pi 当前这一轮）。没有在飞的
// 一轮时返回 ErrNoActiveTurn，调用方照常发起一轮。
func (r *Runtime) SteerNextTurn(ctx context.Context, sessionID int64, queuedID, text string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.prepared[sessionID] == nil && r.active[sessionID] == nil && !r.held.HandedOff(sessionID) {
		return agentruntime.ErrNoActiveTurn
	}
	r.held.Hold(sessionID, queuedID, text)
	logger.Ctx(ctx).Debug("piagent.Runtime.SteerNextTurn: steer held for next turn",
		zap.Int64("sessionId", sessionID), zap.String("queuedId", queuedID))
	return nil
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

// CancelSteer 撤回还扣在 agentre 这边的排队消息；已经送进 pi 的撤不回来。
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
