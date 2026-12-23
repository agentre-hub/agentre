package openclaw

import (
	"context"
	"strings"
	"time"

	"github.com/cago-frame/agents/provider"
)

// sessionUsageTimeout 给收轮补数留的时间。这是一次本地 WS 往返,给足余量即可 ——
// 超时只是少几个数字,绝不拖住收轮。
const sessionUsageTimeout = 3 * time.Second

// sessionDescribeMethod 是可选方法:它不在 requiredRuntimeMethods 里,必须按 hello
// 广播的方法表来判断能不能调。
const sessionDescribeMethod = "sessions.describe"

// 收轮时网关未必已经把本轮 usage 落进会话记录 —— 直接读会拿到上一轮的数字。
// 用开轮前的 endedAt 作基线轮询等它刷新;等不到就不报 usage(宁可空着,也不能
// 把上一轮的 token 数安在这一轮头上)。变量而非常量,便于测试压缩等待。
var (
	sessionUsagePollInterval = 200 * time.Millisecond
	sessionUsagePollAttempts = 6
)

// sessionRecord 是 sessions.describe 里我们关心的字段。
type sessionRecord struct {
	InputTokens  int `json:"inputTokens"`
	OutputTokens int `json:"outputTokens"`
	// CacheRead / CacheWrite 在网关的会话记录里有,但 63778185 的会话行还没把它们发出来;
	// 发了就记,没发按 0。inputTokens 本就不含缓存。
	CacheRead     int    `json:"cacheRead"`
	CacheWrite    int    `json:"cacheWrite"`
	TotalTokens   int    `json:"totalTokens"`
	EndedAt       int64  `json:"endedAt"`
	Model         string `json:"model"`
	ModelProvider string `json:"modelProvider"`
	// ChildSessions 是子会话的 key;SpawnedBy 只有被派生出来的会话才有。
	ChildSessions []string `json:"childSessions"`
	// BackgroundProcesses 是还在跑的后台命令数,没有时网关不带这一格。
	BackgroundProcesses int `json:"backgroundProcessCount"`
	// LastRunID 是最近结束的 run;HasActiveRun 也算网关自己开的。
	LastRunID    string `json:"lastRunId"`
	HasActiveRun bool   `json:"hasActiveRun"`
	SpawnedBy    string `json:"spawnedBy"`
}

// describeSession 读一次会话记录;方法未广播或调用失败都返回 nil。
func describeSession(ctx context.Context, client interface {
	Call(context.Context, string, any, any) error
}, sessionKey string) *sessionRecord {
	var response struct {
		Session sessionRecord `json:"session"`
	}
	if err := client.Call(ctx, sessionDescribeMethod, map[string]any{"key": sessionKey}, &response); err != nil {
		return nil
	}
	return &response.Session
}

// publishSessionUsage 在收轮时补齐网关没在流式帧里给出的 usage 与 model。
//
// 实测 OpenClaw 2026.7.1-2 一整轮的 agent/chat 事件既不带 usage 也不带 model,助手
// 消息因此永远是「模型空 + ↑0 ↓0」。但网关自己按会话记着这些数:sessions.describe
// 会返回本会话最近一次运行的 inputTokens / outputTokens / totalTokens,以及实际使用
// 的 modelProvider + model,AgentRE 申请的 operator.read 就够读。
//
// 账本的退路也从这里(与让出时)读会话记录,见 usage.go。它要求记录里的数字已经换过,
// 所以读到终态时间刷新、数字还没变时接着等;消息上的数字仍取第一份刷新的记录。
//
// 尽力而为:方法没广播、调用失败都直接跳过。
//
// 交回读到的最新会话记录(没读到为 nil),记账要它的子会话列表。
func (a *activeTurn) publishSessionUsage(ctx context.Context) *sessionRecord {
	if !a.sessionDescribe {
		return nil
	}

	var latest, fresh *sessionRecord
	for attempt := 0; attempt < sessionUsagePollAttempts; attempt++ {
		if record := describeSession(ctx, a.client, a.sessionKey); record != nil {
			latest = record
			if record.EndedAt > a.row.endedAt {
				if fresh == nil {
					fresh = record
				}
				if !a.row.known || record.runTokens() != a.row.booked {
					break
				}
			}
		}
		select {
		case <-time.After(sessionUsagePollInterval):
		case <-ctx.Done():
			attempt = sessionUsagePollAttempts
		}
	}
	if latest == nil {
		return nil
	}
	if fresh != nil {
		a.bookRun(latest)
	}
	shown := latest
	if fresh != nil {
		shown = fresh
	}
	if model := qualifiedModel(shown.ModelProvider, shown.Model); model != "" {
		a.result.Model = model
	}
	if a.result.Usage != nil || fresh == nil {
		// 网关已在帧里报过 usage(那份更贴近本次 API call),或者记录始终没刷新 ——
		// 后者宁可不报,也不能把上一轮的数字安在这一轮头上。
		return latest
	}
	a.applyUsage(sessionUsage(fresh.InputTokens, fresh.OutputTokens, fresh.TotalTokens))
	return latest
}

// sessionUsage 把会话记录里的 token 数换成 provider.Usage;全是 0 时返回 nil,
// 让 UI 保持「没有用量」而不是显示一组假的零。
func sessionUsage(input, output, total int) *provider.Usage {
	if input <= 0 && output <= 0 && total <= 0 {
		return nil
	}
	usage := &provider.Usage{
		PromptTokens:     max(input, 0),
		CompletionTokens: max(output, 0),
		TotalTokens:      max(total, 0),
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	return usage
}

// qualifiedModel 与探测里的模型 ID 约定一致:provider 前缀只在模型本身没带时补。
func qualifiedModel(providerID, model string) string {
	model = strings.TrimSpace(model)
	providerID = strings.TrimSpace(providerID)
	if model == "" || providerID == "" || strings.Contains(model, "/") {
		return model
	}
	return providerID + "/" + model
}
