package builtin

import (
	"context"
	"sync"
	"time"

	"github.com/cago-frame/agents/agent"
	"github.com/cago-frame/agents/app/coding"
	"github.com/cago-frame/agents/provider"
	"github.com/google/uuid"

	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

// usageTailGrace 是 runner 不再读一次调用的流之后,还等它多久把用量交完。上游通常立刻就
// 结束;这只是不让一个不关流的上游拖住这一轮。测试覆写成毫秒级。
var usageTailGrace = 2 * time.Second

// callMeter 包住一轮共用的 provider,给每次模型调用报一笔用量。
//
// 主线与子代理都从这里报,runner 的事件一概不用于记账:子代理的事件不冒泡,而 OpenAI Chat
// 的用量排在 finish_reason 之后,runner 那时已经不读了 —— 两个来源混着用还会重复。
type callMeter struct {
	provider.Provider
	// anthropic 表示输入不含缓存,且缓存写入全是 1 小时档:agentprovider.Build 给每个缓存点
	// 都声明了 1h,而 provider.Usage 只交回写入总量、不带档位。
	anthropic bool
	// report 收下一笔;它可能阻塞到有人读走为止。
	report func(usage.Entry)

	mu       sync.Mutex
	finished bool
	calls    sync.WaitGroup
}

func newCallMeter(p provider.Provider, providerType string, report func(usage.Entry)) *callMeter {
	return &callMeter{
		Provider: p, anthropic: providerType == string(llm_provider_entity.TypeAnthropic), report: report,
	}
}

type subagentKey struct{}

func asSubagent(ctx context.Context) context.Context {
	return context.WithValue(ctx, subagentKey{}, true)
}

// markSubagentCalls 让派发子代理的那次工具调用带上记号,它里面的模型调用据此计入子代理。
func markSubagentCalls() coding.Option {
	return coding.WithAgentOpts(agent.Use("^subagent$", func(c *agent.ToolContext) {
		c.WithContext(asSubagent(c.Context()))
		c.Next()
	}))
}

// begin 登记一次调用;false 表示这一轮已经收尾,不再计量。
func (m *callMeter) begin() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.finished {
		return false
	}
	m.calls.Add(1)
	return true
}

// finish 等在途的调用报完,此后不会再调用 report。调用方先取消这一轮的 ctx:还没说完的调用
// 随之中断,已经说完的最多再等 usageTailGrace。
func (m *callMeter) finish() {
	m.mu.Lock()
	m.finished = true
	m.mu.Unlock()
	m.calls.Wait()
}

// ChatCompletion 实现 provider.Provider。
func (m *callMeter) ChatCompletion(ctx context.Context, req *provider.CompletionRequest) (*provider.CompletionResponse, error) {
	if !m.begin() {
		return m.Provider.ChatCompletion(ctx, req)
	}
	defer m.calls.Done()
	resp, err := m.Provider.ChatCompletion(ctx, req)
	if resp != nil {
		m.record(ctx, req.Model, &resp.Usage)
	}
	return resp, err
}

// ChatStream 实现 provider.Provider:原样转发每一块,流结束后报一笔。
//
// runner 读到 finish_reason 就不再读,一轮结束又会取消 ctx;这两件都不能让排在后面的用量
// 丢掉,所以上游用一个自己的 ctx:说完之前随 ctx 取消,说完之后改由 usageTailGrace 兜底。
func (m *callMeter) ChatStream(ctx context.Context, req *provider.CompletionRequest) (<-chan provider.StreamChunk, error) {
	if !m.begin() {
		return m.Provider.ChatStream(ctx, req)
	}
	callCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	detach := context.AfterFunc(ctx, cancel)
	upstream, err := m.Provider.ChatStream(callCtx, req)
	if err != nil {
		detach()
		cancel()
		m.calls.Done()
		return nil, err
	}
	forwarded := make(chan provider.StreamChunk, cap(upstream))
	go func() {
		defer m.calls.Done()
		defer cancel()
		defer close(forwarded)
		m.record(ctx, req.Model, relay(ctx, upstream, forwarded, detach))
	}()
	return forwarded, nil
}

// relay 把 upstream 转发给 runner,交回其中最后一份用量(累计快照,不相加)。runner 不再读
// (说完了,或 ctx 取消)之后只收用量,直到上游关流或 usageTailGrace 用完。detach 让上游不再
// 随 ctx 取消。
func relay(
	ctx context.Context, upstream <-chan provider.StreamChunk, forwarded chan<- provider.StreamChunk, detach func() bool,
) *provider.Usage {
	var last *provider.Usage
	var tail <-chan time.Time // 非 nil 表示 runner 已经不读了
	abandoned := ctx.Done()
	stopForwarding := func() { abandoned, tail = nil, time.After(usageTailGrace) }
	for {
		select {
		case chunk, ok := <-upstream:
			if !ok {
				return last
			}
			if chunk.Usage != nil {
				last = chunk.Usage
			}
			if tail != nil {
				continue
			}
			if chunk.FinishReason != "" {
				// 必须先于转发:runner 一拿到它就可能结束这一轮、取消 ctx。
				detach()
			}
			select {
			case forwarded <- chunk:
				if chunk.FinishReason != "" {
					stopForwarding()
				}
			case <-abandoned:
				stopForwarding()
			}
		case <-abandoned:
			stopForwarding()
		case <-tail:
			return last
		}
	}
}

// record 报一笔。模型记请求里的那个 —— 子代理可以用与主线不同的模型。
func (m *callMeter) record(ctx context.Context, model string, u *provider.Usage) {
	if u == nil {
		return
	}
	report := usage.Report{
		Input: int64(u.PromptTokens), Output: int64(u.CompletionTokens), CacheRead: int64(u.CachedTokens),
		CacheWrite: int64(u.CacheCreationTokens), InputIncludesCache: !m.anthropic,
	}
	if m.anthropic {
		report.CacheWrite1h = report.CacheWrite
	}
	tokens := usage.Normalize(report)
	if tokens.IsZero() {
		return
	}
	subagent, _ := ctx.Value(subagentKey{}).(bool)
	// 请求由本进程发出,每次调用只经过这里一次,没有重放;provider 也不交回响应 id。
	m.report(usage.Entry{DedupeID: uuid.NewString(), Model: model, Subagent: subagent, Tokens: tokens})
}
