package hermes

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/cago-frame/agents/provider"
	"github.com/google/uuid"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

// UsageReporting 实现 agentruntime.UsageReporter。
func (*Runtime) UsageReporting() agentruntime.UsageReporting {
	return agentruntime.UsageReporting{
		Main:     agentruntime.UsageLane{State: agentruntime.UsageLaneReported},
		Subagent: agentruntime.UsageLane{State: agentruntime.UsageLaneReported},
	}
}

// usageMeter 把一轮里网关报的会话累计值换成增量。基线是开轮前读到的那份累计值,所以只活这
// 一轮(与同一条连接上紧跟着它的几轮,见 next):续上的历史、两轮之间别处花掉的,都不算进来,
// 也不需要落库。
//
// 记账与消息各走一条计数,规则不同:账本不把读不出的历史算到今天,累计值变小当作重新计数
// (usage.Advance);消息上的数字维持原样,只看比上一份读数多了多少(usage.Grow)。
type usageMeter struct {
	baselines usage.Baselines
	// session 是网关的 stored session key;turn 让去重标识在会话内跨轮唯一。
	session, turn string
	first         usage.First
	seq           int
	spent         provider.Usage
}

// newUsageMeter 以开轮前的累计值建基线。pre 为 nil 表示网关还没花过;unknownHistory 表示续上
// 的会话没读到,第一份读数只能当基线。
func newUsageMeter(ctx context.Context, session string, pre *usagePayload, unknownHistory bool) (*usageMeter, error) {
	m := &usageMeter{
		baselines: usage.NewMemoryBaselines(), session: session, turn: uuid.NewString(),
		first: usage.FirstFromZero,
	}
	if unknownHistory {
		m.first = usage.FirstIsBaseline
	}
	if pre != nil && hasCounters(pre) {
		if _, _, err := m.observe(ctx, pre); err != nil {
			return nil, err
		}
		// 开轮前的值只用来立基线:它算出的那一笔丢掉。
		m.seq, m.spent = 0, provider.Usage{}
	}
	return m, nil
}

func hasCounters(p *usagePayload) bool {
	return p.Prompt != 0 || p.Completion != 0 || p.Reasoning != 0 || p.Total != 0
}

// ledgerTotals 把一份累计值换成账本口径:prompt 含缓存、input 不含,差额全部是缓存读取。
func ledgerTotals(p *usagePayload) usage.Tokens {
	var cacheRead int
	if p.Input > 0 {
		cacheRead = max(p.Prompt-p.Input, 0)
	}
	return usage.Normalize(usage.Report{
		Input: int64(p.Prompt), Output: int64(p.Completion), CacheRead: int64(cacheRead), InputIncludesCache: true,
	})
}

// observe 推进累计值:delta 是这次新增、挂到消息上的用量,report 是记账的那一笔;没有新增时
// 二者皆空。全零的读数(网关那头还没有 agent)在账本上不算重新计数,跳过。
func (m *usageMeter) observe(ctx context.Context, p *usagePayload) (*provider.Usage, agentruntime.UsageReported, error) {
	var report agentruntime.UsageReported
	series := func(name string) usage.Series { return usage.Series{Session: m.session, Name: name} }
	var booked usage.Tokens
	if hasCounters(p) {
		var err error
		if booked, err = usage.Advance(ctx, m.baselines, series("ledger"), ledgerTotals(p), m.first); err != nil {
			return nil, report, fmt.Errorf("advance ledger usage: %w", err)
		}
	}
	shown, err := usage.Grow(ctx, m.baselines, series("message"), usage.Tokens{Input: int64(p.Prompt), Output: int64(p.Completion)})
	if err != nil {
		return nil, report, fmt.Errorf("advance message usage: %w", err)
	}
	// 消息上另外两个数不在账本的五格里,借一条计数走同一套差额规则。
	extra, err := usage.Grow(ctx, m.baselines, series("message-extra"), usage.Tokens{Input: int64(p.Reasoning), Output: int64(p.Total)})
	if err != nil {
		return nil, report, fmt.Errorf("advance message usage: %w", err)
	}
	if !booked.IsZero() {
		m.seq++
		report.Entries = []usage.Entry{{
			DedupeID: fmt.Sprintf("hermes:%s:main:%d", m.turn, m.seq), Model: p.Model, Tokens: booked,
		}}
	}
	if shown.IsZero() && extra.IsZero() {
		return nil, report, nil
	}
	delta := &provider.Usage{
		PromptTokens: int(shown.Input), CompletionTokens: int(shown.Output),
		ReasoningTokens: int(extra.Input), TotalTokens: int(extra.Output),
	}
	m.spent.PromptTokens += delta.PromptTokens
	m.spent.CompletionTokens += delta.CompletionTokens
	m.spent.ReasoningTokens += delta.ReasoningTokens
	m.spent.TotalTokens += delta.TotalTokens
	return delta, report, nil
}

// rebase 把别的轮次花掉的划进基线:不记账,也不算这一轮的。
func (m *usageMeter) rebase(ctx context.Context, p *usagePayload) error {
	seq, spent := m.seq, m.spent
	_, _, err := m.observe(ctx, p)
	m.seq, m.spent = seq, spent
	return err
}

// next 是同一条连接上紧接着的一轮的计数:累计值与去重序号接着走,消息上的用量从零起。
func (m *usageMeter) next() *usageMeter {
	next := *m
	next.spent = provider.Usage{}
	return &next
}

// total 是这一轮挂到消息上的用量;什么都没花时为 nil。
func (m *usageMeter) total() *provider.Usage {
	if m.spent == (provider.Usage{}) {
		return nil
	}
	spent := m.spent
	return &spent
}

// subagent 把一个子代理结束时的合计翻成一笔。它是那一次运行自己的合计(父会话的累计值里没有
// 它),给的输入含缓存且分不开,全部记为输入。失败的子代理不带 token,不记。
func (m *usageMeter) subagent(payload json.RawMessage) agentruntime.UsageReported {
	p, ok := decodePayload[subagentPayload](payload)
	tokens := usage.Normalize(usage.Report{Input: int64(p.InputTokens), Output: int64(p.OutputTokens)})
	if !ok || tokens.IsZero() {
		return agentruntime.UsageReported{}
	}
	// 一次派发(delegation)里的一个子代理只结束一次;续跑换一个 delegation_id。缺标识时
	// 用合计区分续跑,连 subagent_id 都没有时只能认本轮。
	var id string
	switch {
	case p.SubagentID == "":
		id = fmt.Sprintf("hermes:%s:sub:%d:%d/%d", m.turn, p.TaskIndex, p.InputTokens, p.OutputTokens)
	case p.DelegationID == "":
		id = fmt.Sprintf("hermes:sub:%s:%d/%d", p.SubagentID, p.InputTokens, p.OutputTokens)
	default:
		id = fmt.Sprintf("hermes:sub:%s:%s", p.SubagentID, p.DelegationID)
	}
	return agentruntime.UsageReported{Entries: []usage.Entry{{
		DedupeID: id, Model: p.Model, Subagent: true, Tokens: tokens,
	}}}
}
