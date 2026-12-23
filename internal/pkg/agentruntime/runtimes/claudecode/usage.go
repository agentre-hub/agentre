package claudecode

import (
	"fmt"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/pkg/claudecode"
)

// UsageReporting 实现 agentruntime.UsageReporter。
func (*Runtime) UsageReporting() agentruntime.UsageReporting {
	return agentruntime.UsageReporting{
		Main: agentruntime.UsageLane{State: agentruntime.UsageLaneReported},
		// 子代理逐条消息的用量不完整,按收尾帧的累计值结算(usageOfTotals)。
		Subagent: agentruntime.UsageLane{State: agentruntime.UsageLaneReported},
	}
}

// usageOfCall 把一次主线调用翻成用量上报。
func usageOfCall(call *claudecode.ModelCall) agentruntime.UsageReported {
	return agentruntime.UsageReported{Entries: []usage.Entry{callEntry(call)}}
}

// callEntry 把一次主线调用翻成用量条目;message id 就是去重标识。
func callEntry(call *claudecode.ModelCall) usage.Entry {
	return usage.Entry{DedupeID: call.ID, Model: call.Model, Tokens: tokensOf(claudecode.TokenCounts{
		InputTokens: call.InputTokens, OutputTokens: call.OutputTokens, CacheReadTokens: call.CacheReadTokens,
		CacheCreationTokens: call.CacheCreationTokens, CacheCreation5m: call.CacheCreation5m, CacheCreation1h: call.CacheCreation1h,
	})}
}

// usageOfTotals 把收尾帧的累计用量翻成一份累计读数,差额由记账入口算。
func usageOfTotals(t *claudecode.UsageTotals) agentruntime.UsageReported {
	r := &usage.Reading{
		Process: t.Process, Seq: t.Seq, FromZero: t.Fresh, Forked: t.Forked,
		MainModel: t.RequestedModel, SwitchedFrom: t.SwitchedFrom, Subagents: t.Subagents, Running: t.Running,
	}
	for _, m := range t.Models {
		total := usage.ModelTotal{Model: m.Model, Total: tokensOf(m.Total)}
		if m.Before != nil {
			before := tokensOf(*m.Before)
			total.Before = &before
		}
		r.Models = append(r.Models, total)
	}
	for i := range t.Calls {
		r.Main = append(r.Main, callEntry(&t.Calls[i]))
	}
	id := t.ID
	if id == "" { // 新会话的起点没有收尾帧
		id = fmt.Sprintf("%s/%d", t.Process, t.Seq)
	}
	return agentruntime.UsageReported{Entries: []usage.Entry{{DedupeID: id, Reading: r}}}
}

// tokensOf 换算口径:Anthropic 的输入本就不含缓存。
func tokensOf(c claudecode.TokenCounts) usage.Tokens {
	return usage.Normalize(usage.Report{
		Input: int64(c.InputTokens), Output: int64(c.OutputTokens), CacheRead: int64(c.CacheReadTokens),
		CacheWrite: int64(c.CacheCreationTokens), CacheWrite5m: int64(c.CacheCreation5m), CacheWrite1h: int64(c.CacheCreation1h),
	})
}
