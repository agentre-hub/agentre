package codex

import (
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/pkg/codex"
)

var _ agentruntime.SubagentActivitySource = (*Runtime)(nil)

// UsageReporting 实现 agentruntime.UsageReporter。
func (*Runtime) UsageReporting() agentruntime.UsageReporting {
	return agentruntime.UsageReporting{
		Main:     agentruntime.UsageLane{State: agentruntime.UsageLaneReported},
		Subagent: agentruntime.UsageLane{State: agentruntime.UsageLaneReported},
	}
}

// usageOfCalls 把模型调用翻成用量条目。口径换算与判重在 pkg/codex 读通知时已经做完。
func usageOfCalls(calls ...codex.ModelCall) agentruntime.UsageReported {
	entries := make([]usage.Entry, 0, len(calls))
	for _, c := range calls {
		entries = append(entries, usage.Entry{DedupeID: c.ID, Model: c.Model, Subagent: c.Subagent, Tokens: c.Tokens})
	}
	return agentruntime.UsageReported{Entries: entries}
}

// cxChildCallSource 是会话可选的子线程用量出口。
type cxChildCallSource interface {
	ChildCallSignal() <-chan struct{}
	TakeChildCalls() []codex.ModelCall
	Exited() <-chan struct{}
}

// SubagentActivity 实现 agentruntime.SubagentActivitySource。codex 的子线程可能比派发它
// 的那一轮活得久,轮外的用量从这里交给宿主。活动不带 ToolCallID:宿主只记账,不往任何
// 消息上挂内容,子线程的其它通知照旧丢弃。
//
// 没有驻留会话(一次性会话随这一轮关掉,子线程也随进程结束)时返回已关闭的 channel;进程
// 退出后交完剩下的就关闭。
func (r *Runtime) SubagentActivity(sessionID int64) <-chan agentruntime.SubagentActivity {
	out := make(chan agentruntime.SubagentActivity, 4)
	v, ok := r.pool.Get(sessionKey(sessionID))
	if !ok {
		close(out)
		return out
	}
	src, ok := v.(cxChildCallSource)
	if !ok || src.Exited() == nil {
		close(out)
		return out
	}
	signal, exited := src.ChildCallSignal(), src.Exited()
	go func() {
		defer close(out)
		for done := false; ; {
			if calls := src.TakeChildCalls(); len(calls) > 0 {
				events := make(chan agentruntime.Event, 1)
				events <- usageOfCalls(calls...)
				close(events)
				out <- agentruntime.SubagentActivity{Events: events}
			}
			if done {
				return
			}
			select {
			case <-signal:
			case <-exited:
				done = true
			}
		}
	}()
	return out
}
