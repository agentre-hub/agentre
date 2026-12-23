package acp

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/agents/provider"
	"github.com/cago-frame/cago/pkg/consts"
	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/usagetest"
	"github.com/agentre-hub/agentre/internal/pkg/httpgateway"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

func intPtr(n int) *int { return &n }

func usageUpdate(used int) acpsdk.SessionUpdate {
	return acpsdk.SessionUpdate{UsageUpdate: &acpsdk.SessionUsageUpdate{Used: used, Size: 200000}}
}

// acpTurn 跑一轮通用 ACP:先推几次上下文占用,再应答 prompt;每一帧都重复 times 遍。
func acpTurn(stop acpsdk.StopReason, u *acpsdk.Usage) func(t *testing.T, times int) []agentruntime.Event {
	return func(t *testing.T, times int) []agentruntime.Event {
		t.Helper()
		fa := installFakeAgent(t, fakeAgentOptions{})
		events, _, err := New().Run(context.Background(), agentruntime.RunRequest{
			Backend: acpTestBackend(), SessionID: 42, UserText: "hi", Cwd: t.TempDir(),
		})
		require.NoError(t, err)
		fa.waitPrompt(2 * time.Second)
		for _, used := range []int{5000, 9000} {
			for range times {
				fa.sendUpdate(usageUpdate(used))
			}
		}
		for range times {
			fa.respondPrompt(stop, u)
		}
		return drainEvents(t, events)
	}
}

func TestUsageContract_GenericACP(t *testing.T) {
	usagetest.Run(t, New(),
		usagetest.Case{
			Name: "本轮用量:输入含缓存,思考已含在输出里,模型不报就留空",
			Report: acpTurn(acpsdk.StopReasonEndTurn, &acpsdk.Usage{
				InputTokens: 1000, CachedReadTokens: intPtr(700), CachedWriteTokens: intPtr(100),
				OutputTokens: 50, ThoughtTokens: intPtr(20), TotalTokens: 1050,
			}),
			Want: []usagetest.Call{{Tokens: usage.Tokens{Input: 200, Output: 50, CacheRead: 700, CacheWrite5m: 100}}},
		},
		// claude-agent-acp 照搬 Anthropic 的口径:输入不含缓存,四项相加才是合计。
		usagetest.Case{
			Name: "合计等于各项相加:输入本就不含缓存",
			Report: acpTurn(acpsdk.StopReasonEndTurn, &acpsdk.Usage{
				InputTokens: 5000, CachedReadTokens: intPtr(3000), CachedWriteTokens: intPtr(100),
				OutputTokens: 50, TotalTokens: 8150,
			}),
			Want: []usagetest.Call{{Tokens: usage.Tokens{Input: 5000, Output: 50, CacheRead: 3000, CacheWrite5m: 100}}},
		},
		usagetest.Case{
			Name: "缓存比输入还多:输入不可能含着它",
			Report: acpTurn(acpsdk.StopReasonEndTurn, &acpsdk.Usage{
				InputTokens: 10, CachedReadTokens: intPtr(1000), OutputTokens: 5,
			}),
			Want: []usagetest.Call{{Tokens: usage.Tokens{Input: 10, Output: 5, CacheRead: 1000}}},
		},
		usagetest.Case{
			Name:   "被取消的一轮,上报了就照记",
			Report: acpTurn(acpsdk.StopReasonCancelled, &acpsdk.Usage{InputTokens: 10, OutputTokens: 1, TotalTokens: 11}),
			Want:   []usagetest.Call{{Tokens: usage.Tokens{Input: 10, Output: 1}}},
		},
		usagetest.Case{Name: "没上报:上下文占用的增长不是用量", Report: acpTurn(acpsdk.StopReasonEndTurn, nil)},
		usagetest.Case{Name: "报了全零", Report: acpTurn(acpsdk.StopReasonEndTurn, &acpsdk.Usage{})},
	)
}

// 同一条会话的两轮各是一笔,不因为标识相同而被当成重复。
func TestUsage_GenericACP_EachTurnIsItsOwnEntry(t *testing.T) {
	fa := installFakeAgent(t, fakeAgentOptions{})
	r := New()
	req := agentruntime.RunRequest{Backend: acpTestBackend(), SessionID: 42, UserText: "hi", Cwd: t.TempDir()}
	ids := map[string]bool{}
	for range 2 {
		events, _, err := r.Run(context.Background(), req)
		require.NoError(t, err)
		fa.waitPrompt(2 * time.Second)
		fa.respondPrompt(acpsdk.StopReasonEndTurn, &acpsdk.Usage{InputTokens: 10, TotalTokens: 10})
		for _, ev := range drainEvents(t, events) {
			if report, ok := ev.(agentruntime.UsageReported); ok {
				ids[report.Entries[0].DedupeID] = true
			}
		}
	}
	assert.Len(t, ids, 2)
}

type geminiLookup struct{ baseURL string }

func (l geminiLookup) FindByKey(_ context.Context, key string) (*llm_provider_entity.LLMProvider, error) {
	return &llm_provider_entity.LLMProvider{
		ProviderKey: key, Type: string(llm_provider_entity.TypeGemini), DefaultModelKey: "mk", APIKey: "test", BaseURL: l.baseURL, Status: consts.ACTIVE,
	}, nil
}

func (geminiLookup) FindModelByKey(_ context.Context, key string) (*llm_provider_model_entity.LLMProviderModel, error) {
	return &llm_provider_model_entity.LLMProviderModel{ModelKey: key, ModelID: "gemini-bound", Enabled: llm_provider_model_entity.EnabledOn, Status: consts.ACTIVE}, nil
}

// antigravityTurn 跑一轮 Antigravity:agy 的两次模型调用经真的网关打到上游,每次流里的累计
// 用量重复 times 遍;agy 自己又在 ACP 应答里报了一份 —— 那份不能再记。
func antigravityTurn(t *testing.T, times int) []agentruntime.Event {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"usageMetadata\":{\"promptTokenCount\":100}}\n\n"))
		_, _ = w.Write([]byte(strings.Repeat("data: {\"usageMetadata\":{\"promptTokenCount\":100,\"cachedContentTokenCount\":60,\"candidatesTokenCount\":5,\"thoughtsTokenCount\":3}}\n\n", times)))
	}))
	defer upstream.Close()
	gw := httpgateway.New("127.0.0.1", 0, geminiLookup{baseURL: upstream.URL})
	require.NoError(t, gw.Start(context.Background()))
	defer func() { _ = gw.Stop(context.Background()) }()

	req := antigravityRequest(t, 42)
	token, err := gw.IssueTokenFor(context.Background(), req.Backend, "gem-1", "", 0)
	require.NoError(t, err)
	req.GatewayURL, req.GatewayToken = gw.URL(), token
	var mu sync.Mutex
	var metered []agentruntime.Event
	require.True(t, gw.MeterUsage(token, func(_ context.Context, _ string, e usage.Entry) {
		mu.Lock()
		defer mu.Unlock()
		metered = append(metered, agentruntime.UsageReported{Entries: []usage.Entry{e}})
	}))

	fa := installFakeAgent(t, fakeAgentOptions{authMethods: agyAuthMethods})
	events, _, err := newAntigravityTestRuntime().Run(context.Background(), req)
	require.NoError(t, err)
	fa.waitPrompt(2 * time.Second)
	for range 2 {
		call, err := http.NewRequest(http.MethodPost, gw.URL()+"/v1beta/models/whatever:streamGenerateContent?alt=sse", strings.NewReader(`{}`))
		require.NoError(t, err)
		call.Header.Set("x-goog-api-key", token)
		resp, err := http.DefaultClient.Do(call)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	fa.sendUpdate(usageUpdate(9000))
	fa.respondPrompt(acpsdk.StopReasonEndTurn, &acpsdk.Usage{InputTokens: 200, OutputTokens: 16, TotalTokens: 216})
	got := drainEvents(t, events)
	require.NoError(t, gw.Stop(context.Background()))
	mu.Lock()
	defer mu.Unlock()
	return append(got, metered...)
}

func TestUsageContract_Antigravity(t *testing.T) {
	call := usagetest.Call{Model: "gemini-bound", Tokens: usage.Tokens{Input: 40, Output: 8, CacheRead: 60}}
	usagetest.Run(t, newAntigravityTestRuntime(), usagetest.Case{
		Name: "只从网关记,不从 ACP 应答记", Report: antigravityTurn, Want: []usagetest.Call{call, call},
	})
}

// 消息与上下文条上的数字:占用的增长逐帧累加,变小(压缩)那一次不算,之后从新的占用重新算起,
// 且跨轮接着上一轮的占用。
func TestUsage_ContextOccupancyDisplayIsUnchanged(t *testing.T) {
	fa := installFakeAgent(t, fakeAgentOptions{})
	r := New()
	req := agentruntime.RunRequest{Backend: acpTestBackend(), SessionID: 42, UserText: "hi", Cwd: t.TempDir()}
	turn := func(used ...int) ([]int, *provider.Usage) {
		events, result, err := r.Run(context.Background(), req)
		require.NoError(t, err)
		fa.waitPrompt(2 * time.Second)
		for _, n := range used {
			fa.sendUpdate(usageUpdate(n))
		}
		fa.respondPrompt(acpsdk.StopReasonEndTurn, nil)
		var shown []int
		for _, ev := range drainEvents(t, events) {
			if u, ok := ev.(agentruntime.UsageUpdate); ok {
				assert.Equal(t, u.TotalInputTokens, u.Usage.PromptTokens)
				assert.Equal(t, 200000, u.ContextWindow)
				shown = append(shown, u.TotalInputTokens)
			}
		}
		return shown, result.Usage
	}

	shown, total := turn(500, 700, 700, 300, 350)
	assert.Equal(t, []int{500, 200, 50}, shown)
	assert.Equal(t, &provider.Usage{PromptTokens: 750, TotalTokens: 750}, total)
	shown, total = turn(400)
	assert.Equal(t, []int{50}, shown)
	assert.Equal(t, &provider.Usage{PromptTokens: 50, TotalTokens: 50}, total)
	shown, total = turn(100)
	assert.Empty(t, shown)
	assert.Nil(t, total)
}
