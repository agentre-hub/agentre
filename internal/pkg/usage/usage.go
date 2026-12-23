// Package usage 是所有后端共用的用量口径:一条用量条目长什么样、各后端的原始口径怎么
// 换算成它、累计值怎么取差额。纯规则 —— 不认识数据库、界面,也不认识任何一个后端。
//
// 分工(spec 2026-12-22-token-usage「复用边界」):后端只把自己的上报翻译成 Entry;判重、
// 时间、归属与落库归 usage_svc。
package usage

// Tokens 是一笔用量的五格。Input 一律是**未命中缓存**的部分,五格因此可以直接相加;
// 推理 token 已含在 Output 里,不另加。
type Tokens struct {
	Input        int64
	Output       int64
	CacheRead    int64
	CacheWrite5m int64
	CacheWrite1h int64
}

// Total 是五格之和。
func (t Tokens) Total() int64 {
	return t.Input + t.Output + t.CacheRead + t.CacheWrite5m + t.CacheWrite1h
}

// IsZero 报这一笔什么都没花。
func (t Tokens) IsZero() bool { return t == Tokens{} }

// Plus 逐格相加。
func (t Tokens) Plus(o Tokens) Tokens {
	return Tokens{
		Input: t.Input + o.Input, Output: t.Output + o.Output, CacheRead: t.CacheRead + o.CacheRead,
		CacheWrite5m: t.CacheWrite5m + o.CacheWrite5m, CacheWrite1h: t.CacheWrite1h + o.CacheWrite1h,
	}
}

// minus 逐格相减,可能为负。
func (t Tokens) minus(o Tokens) Tokens {
	return Tokens{
		Input: t.Input - o.Input, Output: t.Output - o.Output, CacheRead: t.CacheRead - o.CacheRead,
		CacheWrite5m: t.CacheWrite5m - o.CacheWrite5m, CacheWrite1h: t.CacheWrite1h - o.CacheWrite1h,
	}
}

// clamp 把负的格子归 0。两档缓存写入先互相抵扣:一边报了档位、另一边没报(全在 5 分钟格)时,
// 只有总和可比。
func (t Tokens) clamp() Tokens {
	w5, w1 := t.CacheWrite5m, t.CacheWrite1h
	if w5 < 0 {
		w5, w1 = 0, w1+w5
	}
	if w1 < 0 {
		w5, w1 = w5+w1, 0
	}
	return Tokens{
		Input: max(t.Input, 0), Output: max(t.Output, 0), CacheRead: max(t.CacheRead, 0),
		CacheWrite5m: max(w5, 0), CacheWrite1h: w1,
	}
}

// Entry 是一次模型调用(或一次结算)花掉的 token,也是后端与记账之间唯一的交接物。
type Entry struct {
	// DedupeID 在一条会话内标识这一笔:同一笔重复上报、重放或重连后重发都带同一个值。必填。
	DedupeID string
	// Model 是这次调用实际使用的模型;后端没报时为空,不猜。
	Model string
	// Subagent 为真表示花在子代理里,否则是主线。
	Subagent bool
	Tokens   Tokens
	// Source 说明这一笔是从哪里读到的,记账入口据此保证同一次调用只认一个来源。
	Source Source
	// Reading 非空时,这一条不是花掉的 token,而是一份累计读数,上面三格都不填:后端只给得出
	// 会话累计值、又要扣掉已记的主线才知道花了多少(Claude Code 的收尾帧)。记账入口用 Settle
	// 换算,DedupeID 标识这份读数。
	Reading *Reading
}

// Source 是一笔用量的来源。
type Source int

const (
	// SourceBackend 后端自己报的。会话的模型流量经本机代理时,代理已经逐次记过,这一笔不再入账。
	SourceBackend Source = iota
	// SourceDirect 后端自己报的,并且确知这次调用没有经过本机代理。
	SourceDirect
	// SourceProxy 本机代理从上游响应里读到的。
	SourceProxy
)

// SubagentHeader 是 Agentre 让后端给子代理的模型请求带上的标识,供本机代理分开主线与子代理;
// 只用于自己不带标识的后端(Pi)。代理不把它转给上游。
const SubagentHeader = "X-Agentre-Subagent"

// Report 是后端的原始口径,由 Normalize 换算。
type Report struct {
	Input     int64
	Output    int64
	CacheRead int64
	// CacheWrite 是缓存写入总量;CacheWrite5m / CacheWrite1h 是其中报得出档位的部分。
	// 只报档位、不报总量的后端可以只填后两格。
	CacheWrite   int64
	CacheWrite5m int64
	CacheWrite1h int64
	// InputIncludesCache 表示 Input 已含缓存读写(OpenAI 口径);Anthropic 口径不含。
	InputIncludesCache bool
}

// Normalize 把原始口径换算成五格:输入去掉缓存部分,分不清档位的缓存写入记为 5 分钟,
// 任何一格都不为负。
func Normalize(r Report) Tokens {
	read := max(r.CacheRead, 0)
	write5m, write1h := max(r.CacheWrite5m, 0), max(r.CacheWrite1h, 0)
	if untiered := r.CacheWrite - write5m - write1h; untiered > 0 {
		write5m += untiered
	}
	input := r.Input
	if r.InputIncludesCache {
		input -= read + write5m + write1h
	}
	return Tokens{
		Input: max(input, 0), Output: max(r.Output, 0), CacheRead: read,
		CacheWrite5m: write5m, CacheWrite1h: write1h,
	}
}
