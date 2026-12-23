package acp

import (
	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

// UsageReporting 实现 agentruntime.UsageReporter。两种后端类型共用这套 runtime,用量来源
// 不同:Antigravity 的模型流量经本机网关,由宿主从那里取(gateway_svc.MeterTurn);通用 ACP
// 只有 Agent 自己在 prompt 应答里报的本轮用量。
func (r *Runtime) UsageReporting() agentruntime.UsageReporting {
	notReported := "ACP 只报一轮的合计,子代理的部分与主线分不开,计入主线"
	if r.profile.usageFromGateway {
		notReported = "网关看到的请求分不出是主线还是子代理发的,计入主线"
	}
	return agentruntime.UsageReporting{
		Main:     agentruntime.UsageLane{State: agentruntime.UsageLaneReported},
		Subagent: agentruntime.UsageLane{State: agentruntime.UsageLaneNotReported, Reason: notReported},
	}
}

// turnUsage 把 prompt 应答里的用量翻成一笔。协议把它定义为「本轮用量」,思考
// token 已含在输出里;不报模型,所以模型留空。字段可选且未定稿:没报或全零就不记。
// 输入含不含缓存协议没写死,见 inputIncludesCache。
//
// 每一轮只有一个应答,历史重放(session/load)不带应答,所以标识由自己生成。
func (r *Runtime) turnUsage(u *acpsdk.Usage) (agentruntime.UsageReported, bool) {
	if u == nil || r.profile.usageFromGateway {
		return agentruntime.UsageReported{}, false
	}
	report := usage.Report{Input: int64(u.InputTokens), Output: int64(u.OutputTokens)}
	if u.CachedReadTokens != nil {
		report.CacheRead = int64(*u.CachedReadTokens)
	}
	if u.CachedWriteTokens != nil {
		report.CacheWrite = int64(*u.CachedWriteTokens)
	}
	report.InputIncludesCache = inputIncludesCache(u, report.CacheRead+report.CacheWrite)
	tokens := usage.Normalize(report)
	if tokens.IsZero() {
		return agentruntime.UsageReported{}, false
	}
	return agentruntime.UsageReported{Entries: []usage.Entry{{DedupeID: uuid.NewString(), Tokens: tokens}}}, true
}

// inputIncludesCache 看这一份上报的输入含不含缓存。协议没写死,Agent 各有各的口径,但合计是
// 必填的:缓存在输入之外时,合计要把它另加一遍。看不出来就按含算,不多记。
func inputIncludesCache(u *acpsdk.Usage, cache int64) bool {
	if cache > int64(u.InputTokens) {
		return false
	}
	beyond := int64(u.TotalTokens) - int64(u.InputTokens) - int64(u.OutputTokens)
	if u.ThoughtTokens != nil && beyond == cache+int64(*u.ThoughtTokens) {
		return false
	}
	return beyond != cache
}
