package piagent

import (
	"encoding/json"
	"fmt"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	pkgpi "github.com/agentre-hub/agentre/pkg/piagent"
)

// UsageReporting 实现 agentruntime.UsageReporter。
func (*Runtime) UsageReporting() agentruntime.UsageReporting {
	return agentruntime.UsageReporting{
		Main:     agentruntime.UsageLane{State: agentruntime.UsageLaneReported},
		Subagent: agentruntime.UsageLane{State: agentruntime.UsageLaneReported},
	}
}

// piUsage 是 pi 的 usage 对象:input 不含缓存,cacheWrite1h 是 cacheWrite 里的 1 小时档。
type piUsage struct {
	Input        int64 `json:"input"`
	Output       int64 `json:"output"`
	CacheRead    int64 `json:"cacheRead"`
	CacheWrite   int64 `json:"cacheWrite"`
	CacheWrite1h int64 `json:"cacheWrite1h"`
}

func (u piUsage) tokens() usage.Tokens {
	return usage.Normalize(usage.Report{
		Input: u.Input, Output: u.Output, CacheRead: u.CacheRead,
		CacheWrite: u.CacheWrite, CacheWrite1h: u.CacheWrite1h,
	})
}

// usageOfMainCall 把一次主线调用翻成用量条目。没有调用标识的帧(磁盘转录回放)不记账。
func usageOfMainCall(ev pkgpi.Event) (agentruntime.UsageReported, bool) {
	tokens := piUsage{
		Input: int64(ev.Usage.PromptTokens), Output: int64(ev.Usage.CompletionTokens),
		CacheRead: int64(ev.Usage.CachedTokens), CacheWrite: int64(ev.Usage.CacheCreationTokens),
		CacheWrite1h: int64(ev.CacheWrite1h),
	}.tokens()
	if ev.CallID == "" || tokens.IsZero() {
		return agentruntime.UsageReported{}, false
	}
	return agentruntime.UsageReported{Entries: []usage.Entry{{
		DedupeID: "pi:" + ev.CallID, Model: ev.Model, Tokens: tokens,
	}}}, true
}

// subagentUsage 从子代理工具的进度帧 / 结果帧里取逐条 assistant 消息的用量,只交回 seen
// 里还没有的。与卡片的 tracker 分开:认不出调用形状时卡片退回普通工具卡,用量照记;导入
// 转录只走 tracker,也就不记账。
func subagentUsage(ev pkgpi.Event, seen map[string]bool) []usage.Entry {
	if !isSubagentToolName(ev.Tool.Name) {
		return nil
	}
	details := ev.Tool.Details
	switch ev.Kind {
	case pkgpi.EventToolUseUpdate:
		var ok bool
		if details, ok = unwrapPartialDetails(ev.Tool.PartialResult); !ok {
			return nil
		}
	case pkgpi.EventPostToolUse:
	default:
		return nil
	}
	var entries []usage.Entry
	collectSubagentUsage("pi:"+ev.Tool.ID, details, seen, &entries)
	return entries
}

// collectSubagentUsage 走一份 details:单个子代理是 details.messages,并行 / 链式是
// details.results[].messages。path 带着工具调用与 run 序号,并行与嵌套的 run 不会撞标识。
func collectSubagentUsage(path string, details json.RawMessage, seen map[string]bool, out *[]usage.Entry) {
	type run struct {
		Messages []json.RawMessage `json:"messages"`
	}
	var d struct {
		run
		Results []run `json:"results"`
	}
	if json.Unmarshal(details, &d) != nil {
		return
	}
	runs := d.Results
	if len(d.Messages) > 0 {
		runs = []run{d.run}
	}
	for index, r := range runs {
		for _, raw := range r.Messages {
			var m struct {
				Role       string          `json:"role"`
				Provider   string          `json:"provider"`
				Model      string          `json:"model"`
				ResponseID string          `json:"responseId"`
				Timestamp  json.Number     `json:"timestamp"`
				Usage      *piUsage        `json:"usage"`
				ToolCallID string          `json:"toolCallId"`
				ToolName   string          `json:"toolName"`
				Details    json.RawMessage `json:"details"`
			}
			if json.Unmarshal(raw, &m) != nil {
				continue
			}
			if m.Role == "toolResult" && isSubagentToolName(m.ToolName) {
				collectSubagentUsage(fmt.Sprintf("%s/%d/%s", path, index, m.ToolCallID), m.Details, seen, out)
				continue
			}
			if m.Role != "assistant" || m.Usage == nil || m.Usage.tokens().IsZero() {
				continue
			}
			call := m.ResponseID
			if call == "" {
				u := m.Usage
				call = fmt.Sprintf("%s-%d-%d-%d-%d", m.Timestamp, u.Input, u.Output, u.CacheRead, u.CacheWrite)
			}
			id := fmt.Sprintf("%s/%d/%s", path, index, call)
			if seen[id] {
				continue
			}
			seen[id] = true
			source := usage.SourceBackend
			if m.Provider != "" && !agentruntime.IsPiAgentProviderName(m.Provider) {
				source = usage.SourceDirect // 子代理用了 pi 自己配置的供应商,没经过本机代理
			}
			*out = append(*out, usage.Entry{DedupeID: id, Model: m.Model, Subagent: true, Source: source, Tokens: m.Usage.tokens()})
		}
	}
}
