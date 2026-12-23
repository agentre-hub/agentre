package claudecode

import (
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
)

var _ agentruntime.BackgroundWorkSource = (*Runtime)(nil)

// backgroundWorkHandle 是会话句柄可选实现的后台工作清单口。
type backgroundWorkHandle interface {
	ObserveBackgroundWork(fn func([]bgwork.Item))
}

// ObserveBackgroundWork 见 agentruntime.BackgroundWorkSource。
func (r *Runtime) ObserveBackgroundWork(sessionID int64, onChange func(agentruntime.BackgroundWork)) bool {
	v, ok := r.cache.Get(sessionKey(sessionID))
	if !ok {
		return false
	}
	a, ok := v.(*claudeActive)
	if !ok {
		return false
	}
	h, ok := a.handle.(backgroundWorkHandle)
	if !ok {
		return false
	}
	pid := a.pid
	h.ObserveBackgroundWork(func(items []bgwork.Item) {
		onChange(agentruntime.BackgroundWork{ProcessID: pid, Counts: bgwork.CountOf(items)})
	})
	return true
}
