package usage_view_svc

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
)

// Observe 包住账本仓储,新的用量落库之后调用 changed。挂在仓储上而不是各个记账入口:用户轮、
// 自主续轮、网关与从 agentred 补来的用量都从这里写进去,一处就齐。
func Observe(repo usage_repo.UsageRepo, changed func()) usage_repo.UsageRepo {
	return &observedRepo{UsageRepo: repo, changed: changed}
}

type observedRepo struct {
	usage_repo.UsageRepo
	changed func()
}

// pendingKey 在事务的 ctx 里带一个 *atomic.Bool:提交之前读不到新行,通知要等到提交。
type pendingKey struct{}

func (r *observedRepo) Append(ctx context.Context, rows []*usage_entity.Record) error {
	if err := r.UsageRepo.Append(ctx, rows); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	if pending, ok := ctx.Value(pendingKey{}).(*atomic.Bool); ok {
		pending.Store(true)
		return nil
	}
	r.changed()
	return nil
}

func (r *observedRepo) Atomically(ctx context.Context, fn func(ctx context.Context) error) error {
	var pending atomic.Bool
	if err := r.UsageRepo.Atomically(context.WithValue(ctx, pendingKey{}, &pending), fn); err != nil {
		return err
	}
	if pending.Load() {
		r.changed()
	}
	return nil
}

var (
	changeMu   sync.Mutex
	changeEmit func()
)

// SetChangeEmitter 由 App.Startup 在 wails ctx 就绪后绑定;装配之前静默。
func SetChangeEmitter(emit func()) {
	changeMu.Lock()
	defer changeMu.Unlock()
	changeEmit = emit
}

// NotifyChanged 告诉前端账本有变化。
func NotifyChanged() {
	changeMu.Lock()
	emit := changeEmit
	changeMu.Unlock()
	if emit != nil {
		emit()
	}
}
