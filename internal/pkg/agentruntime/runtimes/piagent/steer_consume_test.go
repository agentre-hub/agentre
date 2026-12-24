package piagent

import (
	"context"
	"testing"

	"github.com/cago-frame/agents/provider"
	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	pkgpi "github.com/agentre-hub/agentre/pkg/piagent"
)

// Pi 在 usage 事件里上报真实模型 id（如 gpt-5.6-sol）。runtime 必须把它写进
// RunResult.Model，但上下文窗口只能采用 Pi RPC 返回值：自定义 provider 可能复用
// 公共模型名，却配置了不同的 contextWindow，不能先按 Agentre catalog 猜一个值。
func TestDrainStream_PiContextWindowIsAuthoritative(t *testing.T) {
	result := &agentruntime.RunResult{}
	out := make(chan agentruntime.Event, 16)
	drainStream(context.Background(), agentruntime.RunRequest{}, nil, &scriptStream{events: []pkgpi.Event{
		{Kind: pkgpi.EventUsage, Usage: provider.Usage{PromptTokens: 10, CompletionTokens: 2}, Model: "gpt-5.6-sol"},
		{Kind: pkgpi.EventContextWindow, ContextWindow: 258000},
		{Kind: pkgpi.EventDone},
	}}, out, result, nil)
	close(out)

	assert.Equal(t, "gpt-5.6-sol", result.Model)
	assert.Equal(t, 258000, result.ContextWindow)

	var cws []int
	for ev := range out {
		if cw, ok := ev.(agentruntime.ContextWindowUpdated); ok {
			cws = append(cws, cw.Tokens)
		}
	}
	assert.Equal(t, []int{258000}, cws)
}

func TestDrainStream_RetainsContextWindowCarriedByUsage(t *testing.T) {
	result := &agentruntime.RunResult{}
	out := make(chan agentruntime.Event, 16)
	drainStream(context.Background(), agentruntime.RunRequest{}, nil, &scriptStream{events: []pkgpi.Event{
		{
			Kind:          pkgpi.EventUsage,
			Usage:         provider.Usage{PromptTokens: 10, CompletionTokens: 2},
			Model:         "gpt-5.6-sol",
			ContextWindow: 258000,
		},
		{Kind: pkgpi.EventDone},
	}}, out, result, nil)
	close(out)

	assert.Equal(t, 258000, result.ContextWindow)
	var usage agentruntime.UsageUpdate
	for ev := range out {
		if u, ok := ev.(agentruntime.UsageUpdate); ok {
			usage = u
		}
	}
	assert.Equal(t, 258000, usage.ContextWindow)
}

// 绑了供应商时窗口是 Agentre 写进 Pi 的模型配置的,Pi 原样报回来不算它自己的数字:存成实测值,
// 之后改配置、改模型资料就跟不上了。此前存下的也要作废。Pi 报的与下发的不同才是它自己的。
func TestDrainStream_GivenPiEchoesTheWindowItWasLaunchedWith_ThenItIsNotReportedAsPisOwn(t *testing.T) {
	bound := &agentruntime.EffectiveLLMConfig{ProviderKey: "pk", ModelID: "glm-5.4", ContextWindow: 1_000_000}
	for name, tc := range map[string]struct {
		effective *agentruntime.EffectiveLLMConfig
		reported  int
		want      []agentruntime.ContextWindowUpdated
		wantUsage int
	}{
		"回显":     {bound, 1_000_000, []agentruntime.ContextWindowUpdated{{Model: "glm-5.4"}}, 0},
		"Pi 自己的": {bound, 200_000, []agentruntime.ContextWindowUpdated{{Tokens: 200_000}}, 200_000},
		"没绑供应商": {
			&agentruntime.EffectiveLLMConfig{ContextWindow: 1_000_000}, 1_000_000,
			[]agentruntime.ContextWindowUpdated{{Tokens: 1_000_000}}, 1_000_000,
		},
	} {
		t.Run(name, func(t *testing.T) {
			result := &agentruntime.RunResult{}
			out := make(chan agentruntime.Event, 16)
			drainStream(context.Background(), agentruntime.RunRequest{Effective: tc.effective}, nil, &scriptStream{events: []pkgpi.Event{
				{Kind: pkgpi.EventContextWindow, ContextWindow: tc.reported},
				{Kind: pkgpi.EventUsage, Usage: provider.Usage{PromptTokens: 10}, Model: "agentre-pk/glm-5.4", ContextWindow: tc.reported},
				{Kind: pkgpi.EventContextWindow, ContextWindow: tc.reported},
				{Kind: pkgpi.EventDone},
			}}, out, result, nil)
			close(out)
			var got []agentruntime.ContextWindowUpdated
			for ev := range out {
				switch e := ev.(type) {
				case agentruntime.ContextWindowUpdated:
					got = append(got, e)
				case agentruntime.UsageUpdate:
					assert.Equal(t, tc.wantUsage, e.ContextWindow)
				}
			}
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.want[0].Tokens, result.ContextWindow)
		})
	}
}

func TestDrainStream_DoesNotGuessContextWindowFromModelName(t *testing.T) {
	result := &agentruntime.RunResult{}
	out := make(chan agentruntime.Event, 16)
	drainStream(context.Background(), agentruntime.RunRequest{}, nil, &scriptStream{events: []pkgpi.Event{
		{Kind: pkgpi.EventUsage, Usage: provider.Usage{PromptTokens: 10, CompletionTokens: 2}, Model: "gpt-5.6-sol"},
		{Kind: pkgpi.EventDone},
	}}, out, result, nil)
	close(out)

	assert.Equal(t, "gpt-5.6-sol", result.Model)
	assert.Zero(t, result.ContextWindow)

	var cws []agentruntime.ContextWindowUpdated
	for ev := range out {
		if cw, ok := ev.(agentruntime.ContextWindowUpdated); ok {
			cws = append(cws, cw)
		}
	}
	assert.Empty(t, cws)
}

// scriptStream 把一串预置 pkgpi.Event 当成 Pi 流回放，用于驱动 drainStream。
type scriptStream struct {
	events []pkgpi.Event
	i      int
	err    error
}

func (s *scriptStream) Next() bool {
	if s.i >= len(s.events) {
		return false
	}
	s.i++
	return true
}
func (s *scriptStream) Event() pkgpi.Event { return s.events[s.i-1] }
func (s *scriptStream) SessionID() string  { return "" }
func (s *scriptStream) Err() error         { return s.err }

func collectSteerConsumed(events []pkgpi.Event, ids ...string) (consumed []agentruntime.SteerConsumed, left []agentruntime.SteerRequest) {
	r := NewWithPool(agentruntime.NewCLISessionPool(8))
	active := &activeSession{rt: r, sessionID: 1, prepared: &preparedRun{}, preempt: agentruntime.NewTurnPreempt(), steers: newSteering()}
	r.active[1], r.prepared[1] = active, active.prepared
	for _, id := range ids {
		active.steers.ledger.Add(1, agentruntime.SteerRequest{QueuedID: id, Text: "text-" + id})
		active.steers.ledger.Sent(1, id)
	}
	out := make(chan agentruntime.Event, 64)
	drainStream(context.Background(), agentruntime.RunRequest{}, nil, &scriptStream{events: events}, out, &agentruntime.RunResult{}, active)
	close(out)
	for ev := range out {
		if sc, ok := ev.(agentruntime.SteerConsumed); ok {
			consumed = append(consumed, sc)
		}
	}
	for _, st := range r.DrainPending(context.Background(), 1) {
		left = append(left, agentruntime.SteerRequest{QueuedID: st.QueuedID, Text: st.Text})
	}
	return consumed, left
}

// 只有 Pi 真正把 steer 注入进对话（回显成 user message → EventUserMessage）才算
// consumed。助手输出的 text delta 哪怕文字恰好等于 steer 文本，也不能误判为已消费；
// 没认出是哪一条的回显（例如首条 prompt）同样不算。没读到的留给下一轮。
func TestDrainStream_OnlyARecognizedEchoConsumes(t *testing.T) {
	consumed, left := collectSteerConsumed([]pkgpi.Event{
		{Kind: pkgpi.EventUserMessage, Text: "text-q1"},
		{Kind: pkgpi.EventTextDelta, Text: "text-q1"},
		{Kind: pkgpi.EventDone},
	}, "q1")

	assert.Empty(t, consumed)
	assert.Equal(t, []agentruntime.SteerRequest{{QueuedID: "q1", Text: "text-q1"}}, left)
}

func TestDrainStream_UserEchoConsumesTheSteerOnce(t *testing.T) {
	consumed, left := collectSteerConsumed([]pkgpi.Event{
		{Kind: pkgpi.EventUserMessage, Text: "expanded by pi", QueuedID: "q1"},
		{Kind: pkgpi.EventUserMessage, Text: "expanded by pi", QueuedID: "q1"},
		{Kind: pkgpi.EventDone},
	}, "q1", "q2")

	assert.Equal(t, []agentruntime.SteerConsumed{{Steers: []agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "text-q1"}}}}, consumed)
	assert.Equal(t, []agentruntime.SteerRequest{{QueuedID: "q2", Text: "text-q2"}}, left)
}
