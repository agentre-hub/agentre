package codex

import (
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
)

var _ agentruntime.BackgroundWorkSource = (*Runtime)(nil)

// backgroundWorker 是 codex.Session 的后台工作清单口。
type backgroundWorker interface {
	ObserveBackgroundWork(fn func([]bgwork.Item))
	HasBackgroundWork() bool
}

// ObserveBackgroundWork 见 agentruntime.BackgroundWorkSource。
func (r *Runtime) ObserveBackgroundWork(sessionID int64, onChange func(agentruntime.BackgroundWork)) bool {
	v, ok := r.pool.Get(sessionKey(sessionID))
	if !ok {
		return false
	}
	a, ok := v.(*cxClientAdapter)
	if !ok {
		return false
	}
	work, pid := a.backgroundWorker()
	if work == nil {
		return false
	}
	work.ObserveBackgroundWork(func(items []bgwork.Item) {
		onChange(agentruntime.BackgroundWork{ProcessID: pid, Counts: bgwork.CountOf(items)})
	})
	return true
}

// Busy 实现池的 sessionBusyReporter:主轮结束后子代理还在跑时,回收 app-server 等于连它们
// 一起杀掉。
func (a *cxClientAdapter) Busy() bool {
	work, _ := a.backgroundWorker()
	return work != nil && work.HasBackgroundWork()
}

func (a *cxClientAdapter) backgroundWorker() (backgroundWorker, agentruntime.ProcessID) {
	a.streamMu.Lock()
	defer a.streamMu.Unlock()
	return a.work, a.pid
}
