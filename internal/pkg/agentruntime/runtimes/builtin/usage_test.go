package builtin

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cago-frame/agents/provider"
	"github.com/cago-frame/agents/provider/providertest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/usagetest"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

const usageTestModel = "bound-model"

func usageRequest(t *testing.T, typ llm_provider_entity.ProviderType, baseURL string) agentruntime.RunRequest {
	t.Helper()
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	return agentruntime.RunRequest{
		Backend:   &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 7, Type: "builtin", LLMProviderKey: "k"}},
		Provider:  &llm_provider_entity.LLMProvider{ID: 11, ProviderKey: "k", Type: string(typ), BaseURL: baseURL, APIKey: "test"},
		Effective: &agentruntime.EffectiveLLMConfig{ProviderKey: "k", ProviderType: string(typ), ModelID: usageTestModel},
		AgentID:   99,
		SessionID: 42,
		UserText:  "go",
		Cwd:       t.TempDir(),
	}
}

func collectTurn(t *testing.T, r *Runtime, req agentruntime.RunRequest) ([]agentruntime.Event, *agentruntime.RunResult) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	events, result, err := r.Run(ctx, req)
	require.NoError(t, err)
	var out []agentruntime.Event
	for ev := range events {
		out = append(out, ev)
	}
	return out, result
}

func usageEntries(events []agentruntime.Event) []usage.Entry {
	var out []usage.Entry
	for _, ev := range events {
		if report, ok := ev.(agentruntime.UsageReported); ok {
			out = append(out, report.Entries...)
		}
	}
	return out
}

// 一轮里的三次模型调用:主线派出子代理、子代理作答、主线收尾。各协议用自己的线格式,
// 每次调用的用量帧重复 times 遍 —— 它是累计快照,重复到达仍是同一次调用。
var turnByProtocol = map[llm_provider_entity.ProviderType]func(call, times int) string{
	llm_provider_entity.TypeAnthropic: func(call, times int) string {
		blocks := []string{
			`event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"tu1","name":"subagent","input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"type\":\"explore\",\"prompt\":\"look\"}"}}

`,
			textBlockAnthropic, textBlockAnthropic,
		}
		stop := []string{"tool_use", "end_turn", "end_turn"}[call]
		starts := []string{
			`{"input_tokens":10,"cache_read_input_tokens":100,"cache_creation_input_tokens":50,"output_tokens":1}`,
			`{"input_tokens":3,"cache_read_input_tokens":0,"cache_creation_input_tokens":20,"output_tokens":1}`,
			`{"input_tokens":4,"cache_read_input_tokens":150,"cache_creation_input_tokens":0,"output_tokens":1}`,
		}
		outs := []string{"7", "8", "9"}
		return `event: message_start
data: {"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"x","content":[],"usage":` + starts[call] + `}}

` + blocks[call] + strings.Repeat(`event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"`+stop+`"},"usage":{"output_tokens":`+outs[call]+`}}

`, times) + `event: message_stop
data: {"type":"message_stop"}

`
	},
	// OpenAI Chat 的用量帧排在 finish_reason **之后**,那时 runner 已经不读这条流了。
	llm_provider_entity.TypeOpenAIChat: func(call, times int) string {
		delta := []string{
			`{"tool_calls":[{"index":0,"id":"tu1","type":"function","function":{"name":"subagent","arguments":"{\"type\":\"explore\",\"prompt\":\"look\"}"}}]}`,
			`{"content":"ok"}`, `{"content":"ok"}`,
		}[call]
		finish := []string{"tool_calls", "stop", "stop"}[call]
		used := []string{
			`{"prompt_tokens":160,"completion_tokens":7,"total_tokens":167,"prompt_tokens_details":{"cached_tokens":100},"completion_tokens_details":{"reasoning_tokens":5}}`,
			`{"prompt_tokens":23,"completion_tokens":8,"total_tokens":31}`,
			`{"prompt_tokens":154,"completion_tokens":9,"total_tokens":163,"prompt_tokens_details":{"cached_tokens":150}}`,
		}[call]
		return `data: {"id":"c","choices":[{"index":0,"delta":` + delta + `}]}

data: {"id":"c","choices":[{"index":0,"delta":{},"finish_reason":"` + finish + `"}]}

` + strings.Repeat(`data: {"id":"c","choices":[],"usage":`+used+`}

`, times) + "data: [DONE]\n\n"
	},
	llm_provider_entity.TypeOpenAIResponse: func(call, times int) string {
		item := []string{
			`event: response.output_item.added
data: {"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc","call_id":"tu1","name":"subagent","arguments":""}}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","item_id":"fc","output_index":0,"delta":"{\"type\":\"explore\",\"prompt\":\"look\"}"}

`, textItemResponses, textItemResponses}[call]
		used := []string{
			`{"input_tokens":160,"input_tokens_details":{"cached_tokens":100},"output_tokens":7,"output_tokens_details":{"reasoning_tokens":5},"total_tokens":167}`,
			`{"input_tokens":23,"output_tokens":8,"total_tokens":31}`,
			`{"input_tokens":154,"input_tokens_details":{"cached_tokens":150},"output_tokens":9,"total_tokens":163}`,
		}[call]
		return item + strings.Repeat(`event: response.completed
data: {"type":"response.completed","response":{"id":"r","status":"completed","output":[],"usage":`+used+`}}

`, times)
	},
}

const textBlockAnthropic = `event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}

`

const textItemResponses = `event: response.output_text.delta
data: {"type":"response.output_text.delta","item_id":"i","output_index":0,"content_index":0,"delta":"ok"}

`

// replayTurn 让生产用的 provider 从一个 HTTP 上游收到这三次调用,交回这一轮的事件。
func replayTurn(typ llm_provider_entity.ProviderType) func(t *testing.T, times int) []agentruntime.Event {
	return func(t *testing.T, times int) []agentruntime.Event {
		t.Helper()
		var calls atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(turnByProtocol[typ](int(calls.Add(1))-1, times)))
		}))
		defer upstream.Close()
		base := upstream.URL
		if typ != llm_provider_entity.TypeAnthropic {
			base += "/v1"
		}
		events, result := collectTurn(t, New(), usageRequest(t, typ, base))
		require.NoError(t, result.StopErr)
		require.EqualValues(t, 3, calls.Load(), "主线两次、子代理一次")
		return events
	}
}

func TestUsageContract(t *testing.T) {
	openAI := []usagetest.Call{
		{Model: usageTestModel, Tokens: usage.Tokens{Input: 60, Output: 7, CacheRead: 100}},
		{Model: usageTestModel, Subagent: true, Tokens: usage.Tokens{Input: 23, Output: 8}},
		{Model: usageTestModel, Tokens: usage.Tokens{Input: 4, Output: 9, CacheRead: 150}},
	}
	usagetest.Run(t, New(),
		usagetest.Case{Name: "Anthropic", Report: replayTurn(llm_provider_entity.TypeAnthropic), Want: []usagetest.Call{
			{Model: usageTestModel, Tokens: usage.Tokens{Input: 10, Output: 7, CacheRead: 100, CacheWrite1h: 50}},
			{Model: usageTestModel, Subagent: true, Tokens: usage.Tokens{Input: 3, Output: 8, CacheWrite1h: 20}},
			{Model: usageTestModel, Tokens: usage.Tokens{Input: 4, Output: 9, CacheRead: 150}},
		}},
		usagetest.Case{Name: "OpenAI Chat", Report: replayTurn(llm_provider_entity.TypeOpenAIChat), Want: openAI},
		usagetest.Case{Name: "OpenAI Responses", Report: replayTurn(llm_provider_entity.TypeOpenAIResponse), Want: openAI},
	)
}

// useProvider 让 Run 用脚本化的 provider。
func useProvider(t *testing.T, p provider.Provider) {
	t.Helper()
	SetBuiltinProviderBuilderForTest(func(*llm_provider_entity.LLMProvider) (provider.Provider, error) { return p, nil })
	t.Cleanup(ResetBuiltinProviderBuilderForTest)
}

// 停止:上游已经报过的那部分照记,而且在事件流关闭之前。
func TestUsage_GivenTheTurnIsStoppedMidCall_ThenWhatWasReportedIsKept(t *testing.T) {
	seen := make(chan struct{})
	useProvider(t, providertest.New().QueueStreamFunc(func(ctx context.Context) <-chan provider.StreamChunk {
		ch := make(chan provider.StreamChunk)
		go func() {
			defer close(ch)
			ch <- provider.StreamChunk{Usage: &provider.Usage{PromptTokens: 5, CompletionTokens: 1}}
			ch <- provider.StreamChunk{ContentDelta: "partial"}
			close(seen)
			<-ctx.Done()
		}()
		return ch
	}))
	r := New()
	events, _, err := r.Run(context.Background(), usageRequest(t, llm_provider_entity.TypeAnthropic, ""))
	require.NoError(t, err)
	go func() {
		<-seen
		_, _ = r.Abort(context.Background(), 42, 0)
	}()
	var got []agentruntime.Event
	for ev := range events {
		got = append(got, ev)
	}
	entries := usageEntries(got)
	require.Len(t, entries, 1)
	assert.Equal(t, usage.Tokens{Input: 5, Output: 1}, entries[0].Tokens)
}

func TestUsage_GivenACallThatFailsOrReportsNothing_ThenOnlySpentTokensAreReported(t *testing.T) {
	boom := errors.New("boom")
	cases := map[string]struct {
		provider *providertest.Mock
		want     []usage.Tokens
	}{
		"没发出去":      {providertest.New().QueueError(boom), nil},
		"报了用量之后才出错": {providertest.New().QueueStream(provider.StreamChunk{Usage: &provider.Usage{PromptTokens: 5}}, provider.StreamChunk{Err: boom}), []usage.Tokens{{Input: 5}}},
		"用量全零":      {providertest.New().QueueStream(provider.StreamChunk{FinishReason: provider.FinishStop, Usage: &provider.Usage{}}), nil},
		"没有用量":      {providertest.New().QueueStream(provider.StreamChunk{FinishReason: provider.FinishStop}), nil},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			useProvider(t, tc.provider)
			events, _ := collectTurn(t, New(), usageRequest(t, llm_provider_entity.TypeAnthropic, ""))
			entries := usageEntries(events)
			require.Len(t, entries, len(tc.want))
			for i, want := range tc.want {
				assert.Equal(t, want, entries[i].Tokens)
			}
		})
	}
}

// 上游说完了却不关流:这一轮最多多等 usageTailGrace,不会挂住。
func TestUsage_GivenAnUpstreamThatNeverClosesTheStream_ThenTheTurnStillEnds(t *testing.T) {
	old := usageTailGrace
	usageTailGrace = 50 * time.Millisecond
	t.Cleanup(func() { usageTailGrace = old })
	useProvider(t, providertest.New().QueueStreamFunc(func(context.Context) <-chan provider.StreamChunk {
		ch := make(chan provider.StreamChunk, 2)
		ch <- provider.StreamChunk{FinishReason: provider.FinishStop}
		ch <- provider.StreamChunk{Usage: &provider.Usage{PromptTokens: 5}}
		return ch
	}))
	begin := time.Now()
	events, result := collectTurn(t, New(), usageRequest(t, llm_provider_entity.TypeAnthropic, ""))
	assert.Less(t, time.Since(begin), 5*time.Second)
	assert.NoError(t, result.StopErr)
	require.Len(t, usageEntries(events), 1)
}

// 非流式调用(摘要等)同样记,模型记请求里实际用的那个,而不是会话绑定的那个。
func TestCallMeter_ChatCompletionRecordsTheRequestedModel(t *testing.T) {
	var got []usage.Entry
	m := &callMeter{
		Provider: providertest.New().Queue(&provider.CompletionResponse{Usage: provider.Usage{PromptTokens: 9, CompletionTokens: 2, CachedTokens: 4}}),
		report:   func(e usage.Entry) { got = append(got, e) },
	}
	_, err := m.ChatCompletion(asSubagent(context.Background()), &provider.CompletionRequest{Model: "small-model"})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "small-model", got[0].Model)
	assert.True(t, got[0].Subagent)
	assert.Equal(t, usage.Tokens{Input: 5, Output: 2, CacheRead: 4}, got[0].Tokens)
}

// 这一轮收尾之后才冒出来的调用照常转发,但不再报 —— 事件流已经关了。
func TestCallMeter_GivenTheTurnIsOver_ThenLateCallsPassThroughUnreported(t *testing.T) {
	m := &callMeter{
		Provider: providertest.New().Queue(&provider.CompletionResponse{Content: "hi", Usage: provider.Usage{PromptTokens: 9}}),
		report:   func(usage.Entry) { t.Error("事件流已关闭,不能再报") },
	}
	m.finish()
	resp, err := m.ChatCompletion(context.Background(), &provider.CompletionRequest{})
	require.NoError(t, err)
	assert.Equal(t, "hi", resp.Content)
}

// 记账是新增的:消息上显示的那份用量仍取自最后一步的 EventTurnEnd,与之前相同。
func TestUsage_LeavesTheDisplayedTurnUsageUntouched(t *testing.T) {
	useProvider(t, providertest.New().
		QueueStream(append(bashCallStream("b1", "true")[:2], provider.StreamChunk{FinishReason: provider.FinishToolCalls, Usage: &provider.Usage{PromptTokens: 11, CompletionTokens: 1}})...).
		QueueStream(provider.StreamChunk{FinishReason: provider.FinishStop, Usage: &provider.Usage{PromptTokens: 20, CompletionTokens: 2}}))
	events, result := collectTurn(t, New(), usageRequest(t, llm_provider_entity.TypeAnthropic, ""))
	assert.Equal(t, &provider.Usage{PromptTokens: 20, CompletionTokens: 2}, result.Usage)
	assert.Len(t, usageEntries(events), 2)
	for _, ev := range events {
		_, displayed := ev.(agentruntime.UsageUpdate)
		assert.False(t, displayed, "不多出会改变显示的事件")
	}
}
