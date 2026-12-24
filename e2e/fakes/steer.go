package fakes

import (
	"context"
	"errors"
	"sync"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	fakert "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/fake"
)

// steerableFake 包装确定性 fake runtime，在活跃用户轮期间支持排队与撤回（Steerer / SteerCanceler），
// 供审阅侧边窗「agent 运行中写评论显示排队中并可撤回」等端到端场景使用；无活跃轮时仍透传
// ErrNoActiveTurn，不改变自主续轮分支。
type steerableFake struct {
	*fakert.Runtime
	mu     sync.Mutex
	queued map[int64][]agentruntime.ConsumedSteer
}

func newSteerableFake(base *fakert.Runtime) *steerableFake {
	return &steerableFake{
		Runtime: base,
		queued:  make(map[int64][]agentruntime.ConsumedSteer),
	}
}

func (r *steerableFake) Steer(ctx context.Context, sessionID int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	if _, err := r.DeliveryProfile(sessionID).Resolve(req); err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	_, err := r.Runtime.Steer(ctx, sessionID, req)
	if errors.Is(err, agentruntime.ErrNoActiveTurn) {
		return agentruntime.SteerReceipt{}, agentruntime.ErrNoActiveTurn
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queued[sessionID] = append(r.queued[sessionID], req.Consumed())
	return agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverInsert, State: agentruntime.SteerWaitingStep, Cancellable: true,
	}, nil
}

// DeliveryProfile：只排得进、撤得回，从不读走（也就没有回执）。
func (r *steerableFake) DeliveryProfile(int64) agentruntime.DeliveryProfile {
	return agentruntime.DeliveryProfile{
		Modes:            []agentruntime.DeliveryMode{agentruntime.DeliverInsert},
		WithdrawInserted: true,
	}
}

func (r *steerableFake) CancelSteer(_ context.Context, sessionID int64, queuedID string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	items := r.queued[sessionID]
	if queuedID == "" {
		if len(items) == 0 {
			return nil, nil
		}
		removed := make([]string, 0, len(items))
		for _, it := range items {
			removed = append(removed, it.QueuedID)
		}
		delete(r.queued, sessionID)
		return removed, nil
	}
	for i, it := range items {
		if it.QueuedID == queuedID {
			r.queued[sessionID] = append(items[:i], items[i+1:]...)
			return []string{queuedID}, nil
		}
	}
	return nil, agentruntime.ErrSteerNotFound
}
