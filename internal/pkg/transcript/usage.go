package transcript

import (
	"github.com/cago-frame/agents/provider"

	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// 消息上的 token 列回答「这条回复显示什么数字」,规则只有这一份,用户轮、自主续轮、导入与
// agentred 收口共用。它与记账(usage_svc)无关:输入与缓存三列始终是**最后一次调用**的,
// 上下文用量条要靠它们,因此不能拿来统计花了多少。

// ApplyCallUsage 把轮内一次调用的用量写进消息(只改内存实体):输入与缓存取这一次的,
// 输出与推理逐次累加。
func ApplyCallUsage(m *transcript_entity.Message, u *agentruntime.UsageUpdate) {
	if m == nil || u == nil || u.Usage == nil {
		return
	}
	applyInputUsage(m, u.Usage)
	m.CompletionTokens += u.Usage.CompletionTokens
	m.ReasoningTokens += u.Usage.ReasoningTokens
	if u.TotalInputTokens > 0 {
		m.TotalInputTokens = u.TotalInputTokens
	}
}

// FinalUsage 是收尾那份用量怎么落到消息上,零值即整份照写。各路径的差别只在这两格。
type FinalUsage struct {
	// KeepSummedOutput 保留 ApplyCallUsage 逐次累加出的输出与推理,没有累加过才用收尾那份。
	// 收尾那份通常是最后一次调用的值,不是合计。
	KeepSummedOutput bool
	// DeriveTotalInput 按输入 + 缓存读写重算 TotalInputTokens。
	DeriveTotalInput bool
}

// ApplyFinalUsage 把一轮收尾的用量写进消息(只改内存实体);u 为 nil 时不动。
func ApplyFinalUsage(m *transcript_entity.Message, u *provider.Usage, how FinalUsage) {
	if m == nil || u == nil {
		return
	}
	applyInputUsage(m, u)
	if !how.KeepSummedOutput || m.CompletionTokens == 0 {
		m.CompletionTokens = u.CompletionTokens
	}
	if !how.KeepSummedOutput || m.ReasoningTokens == 0 {
		m.ReasoningTokens = u.ReasoningTokens
	}
	if how.DeriveTotalInput {
		m.TotalInputTokens = u.PromptTokens + u.CachedTokens + u.CacheCreationTokens
	}
}

func applyInputUsage(m *transcript_entity.Message, u *provider.Usage) {
	m.PromptTokens = u.PromptTokens
	m.CachedTokens = u.CachedTokens
	m.CacheCreationTokens = u.CacheCreationTokens
}
