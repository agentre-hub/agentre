package httpgateway

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

// 流式响应每一块都带到此为止的累计用量;只有最后一份是这次调用的总数。
const (
	geminiChunk1 = `data: {"candidates":[{"content":{"parts":[{"text":"a"}]}}],"usageMetadata":{"promptTokenCount":1000,"cachedContentTokenCount":600,"thoughtsTokenCount":7,"totalTokenCount":1007},"modelVersion":"gemini-bound"}` + "\r\n\r\n"
	geminiChunk2 = `data: {"candidates":[{"content":{"parts":[{"text":"b"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1000,"cachedContentTokenCount":600,"candidatesTokenCount":40,"thoughtsTokenCount":10,"totalTokenCount":1050},"modelVersion":"gemini-bound"}` + "\r\n\r\n"
	geminiJSON   = `{"candidates":[{"content":{"parts":[{"text":"a"}]}}],"usageMetadata":{"promptTokenCount":30,"candidatesTokenCount":4,"toolUsePromptTokenCount":5,"totalTokenCount":39}}`
)

var geminiStreamTokens = usage.Tokens{Input: 400, Output: 50, CacheRead: 600}

type meteredCall struct {
	provider string
	entry    usage.Entry
}

// sinkRecorder 收下观察口交出的每一笔。
type sinkRecorder struct {
	mu    sync.Mutex
	calls []meteredCall
}

func (s *sinkRecorder) sink(_ context.Context, providerKey string, entry usage.Entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, meteredCall{provider: providerKey, entry: entry})
}

// settled 停掉网关(它会等在途的结算做完)后交回收到的全部。
func (s *sinkRecorder) settled(t *testing.T, g *Gateway) []meteredCall {
	t.Helper()
	require.NoError(t, g.Stop(context.Background()))
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func startMeteredGateway(t *testing.T, providers ...*llm_provider_entity.LLMProvider) *Gateway {
	t.Helper()
	lookup := newFakeLookup(providers...)
	for _, p := range providers {
		lookup.withModel(newModel(p.DefaultModelKey, "model-of-"+p.ProviderKey))
	}
	g := New("127.0.0.1", 0, lookup)
	require.NoError(t, g.Start(context.Background()))
	t.Cleanup(func() { _ = g.Stop(context.Background()) })
	return g
}

func issueSessionToken(t *testing.T, g *Gateway, providerKey string) string {
	t.Helper()
	tok, err := g.IssueTokenFor(context.Background(), &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypeAntigravity)},
	}, providerKey, "", 0)
	require.NoError(t, err)
	return tok
}

// upstreamReplying 起一个上游,把 write 写出的东西当响应。
func upstreamReplying(t *testing.T, write func(w http.ResponseWriter, flush func())) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		write(w, w.(http.Flusher).Flush)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func geminiRequest(ctx context.Context, t *testing.T, g *Gateway, token string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.URL()+geminiSessionPath+"?alt=sse", strings.NewReader(`{}`))
	require.NoError(t, err)
	req.Header.Set("x-goog-api-key", token)
	return req
}

// rawExchange 发一次请求,交回状态码与线上的原始响应字节(不替调用方解压)。
func rawExchange(t *testing.T, req *http.Request) (int, []byte) {
	t.Helper()
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, body
}

func gzipped(t *testing.T, chunks ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	for _, c := range chunks {
		_, err := zw.Write([]byte(c))
		require.NoError(t, err)
		require.NoError(t, zw.Flush())
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func TestMeterUsage_GivenAGeminiResponse_ThenItsUsageIsReportedOnceAndTheBytesAreUntouched(t *testing.T) {
	big := `{"candidates":[{"content":{"parts":[{"text":"` + strings.Repeat("x", 300<<10) + `"}]}}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2}}`
	cases := []struct {
		name        string
		contentType string
		encoding    string
		body        []byte
		want        usage.Tokens
	}{
		{"流式:只取最后一份累计", "text/event-stream", "", []byte(geminiChunk1 + geminiChunk2), geminiStreamTokens},
		{"流式:最后一份重复到达也只记一次", "text/event-stream", "", []byte(geminiChunk1 + geminiChunk2 + geminiChunk2), geminiStreamTokens},
		{"流式:末块没有用量时取它之前的那份", "text/event-stream", "", []byte(geminiChunk1 + geminiChunk2 + "data: {\"candidates\":[]}\n\n"), geminiStreamTokens},
		{"流式:一条事件分成几行 data", "text/event-stream", "", []byte("data: {\"usageMetadata\":\ndata: {\"promptTokenCount\":3}}\n\n"), usage.Tokens{Input: 3}},
		{"流式:末尾没有空行", "text/event-stream; charset=utf-8", "", []byte(strings.TrimSpace(geminiChunk2)), geminiStreamTokens},
		{"流式:gzip", "text/event-stream", "gzip", gzipped(t, geminiChunk1, geminiChunk2), geminiStreamTokens},
		{"非流式:工具提示计入输入", "application/json; charset=UTF-8", "", []byte(geminiJSON), usage.Tokens{Input: 35, Output: 4}},
		{"非流式:gzip", "application/json", "gzip", gzipped(t, geminiJSON), usage.Tokens{Input: 35, Output: 4}},
		{"非流式:大响应", "application/json", "", []byte(big), usage.Tokens{Input: 3, Output: 2}},
		{"没有 alt=sse 的流:JSON 数组", "application/json", "", []byte(`[{"usageMetadata":{"promptTokenCount":9}},` + "\r\n" + geminiJSON + `]`), usage.Tokens{Input: 35, Output: 4}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			upstream := upstreamReplying(t, func(w http.ResponseWriter, _ func()) {
				w.Header().Set("Content-Type", tc.contentType)
				if tc.encoding != "" {
					w.Header().Set("Content-Encoding", tc.encoding)
				}
				_, _ = w.Write(tc.body)
			})
			g := startMeteredGateway(t, newGeminiProvider("g1", upstream.URL))
			tok := issueSessionToken(t, g, "g1")
			rec := &sinkRecorder{}
			require.True(t, g.MeterUsage(tok, rec.sink))

			req := geminiRequest(context.Background(), t, g, tok)
			req.Header.Set("Accept-Encoding", "gzip")
			status, body := rawExchange(t, req)

			assert.Equal(t, http.StatusOK, status)
			assert.True(t, bytes.Equal(tc.body, body), "响应必须逐字节透传")
			calls := rec.settled(t, g)
			require.Len(t, calls, 1)
			assert.Equal(t, "g1", calls[0].provider)
			assert.Equal(t, "model-of-g1", calls[0].entry.Model, "记实际发给上游的模型,不是路径里的旁路模型名")
			assert.False(t, calls[0].entry.Subagent)
			assert.NotEmpty(t, calls[0].entry.DedupeID)
			assert.Equal(t, tc.want, calls[0].entry.Tokens)
		})
	}
}

func TestMeterUsage_GivenNoUsableUsage_ThenNothingIsReportedAndTheResponseStillPasses(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		encoding string
		body     string
	}{
		{"响应没有用量", http.StatusOK, "", `{"candidates":[]}`},
		{"用量全零", http.StatusOK, "", `{"usageMetadata":{"promptTokenCount":0}}`},
		{"countTokens 不是一次生成", http.StatusOK, "", `{"totalTokens":31}`},
		{"上游报错", http.StatusTooManyRequests, "", `{"error":{"code":429},"usageMetadata":{"promptTokenCount":5}}`},
		{"不是 JSON", http.StatusOK, "", `<html>usageMetadata</html>`},
		{"空响应", http.StatusOK, "", ``},
		{"声称 gzip 却不是", http.StatusOK, "gzip", geminiJSON},
		{"不认识的压缩", http.StatusOK, "br", geminiJSON},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			upstream := upstreamReplying(t, func(w http.ResponseWriter, _ func()) {
				w.Header().Set("Content-Type", "application/json")
				if tc.encoding != "" {
					w.Header().Set("Content-Encoding", tc.encoding)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			g := startMeteredGateway(t, newGeminiProvider("g1", upstream.URL))
			tok := issueSessionToken(t, g, "g1")
			rec := &sinkRecorder{}
			g.MeterUsage(tok, rec.sink)

			req := geminiRequest(context.Background(), t, g, tok)
			req.Header.Set("Accept-Encoding", "gzip, br")
			status, body := rawExchange(t, req)

			assert.Equal(t, tc.status, status)
			assert.Equal(t, tc.body, string(body))
			assert.Empty(t, rec.settled(t, g))
		})
	}
}

// 客户端中途断开(用户点了停止):已经到达的那份累计照记,后面的不猜。
func TestMeterUsage_GivenTheClientDisconnectsMidStream_ThenWhatArrivedIsReported(t *testing.T) {
	for _, encoding := range []string{"", "gzip"} {
		t.Run("encoding="+encoding, func(t *testing.T) {
			first := []byte(geminiChunk1)
			if encoding == "gzip" {
				first = gzipped(t, geminiChunk1)[:len(gzipped(t, geminiChunk1))-8] // 去掉收尾,留下已冲刷的部分
			}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				if encoding != "" {
					w.Header().Set("Content-Encoding", encoding)
				}
				_, _ = w.Write(first)
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}))
			t.Cleanup(upstream.Close)
			g := startMeteredGateway(t, newGeminiProvider("g1", upstream.URL))
			tok := issueSessionToken(t, g, "g1")
			rec := &sinkRecorder{}
			g.MeterUsage(tok, rec.sink)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req := geminiRequest(ctx, t, g, tok)
			req.Header.Set("Accept-Encoding", "gzip")
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			_, err = io.ReadFull(resp.Body, make([]byte, len(first)))
			require.NoError(t, err)
			cancel()
			_ = resp.Body.Close()

			calls := rec.settled(t, g)
			require.Len(t, calls, 1)
			assert.Equal(t, usage.Tokens{Input: 400, Output: 7, CacheRead: 600}, calls[0].entry.Tokens)
		})
	}
}

// 每一块到了就走;记账慢也不拖住响应的结束。
func TestMeterUsage_GivenASlowSink_ThenTheResponseIsNotDelayed(t *testing.T) {
	more := make(chan struct{})
	upstream := upstreamReplying(t, func(w http.ResponseWriter, flush func()) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(geminiChunk1))
		flush()
		<-more
		_, _ = w.Write([]byte(geminiChunk2))
	})
	g := startMeteredGateway(t, newGeminiProvider("g1", upstream.URL))
	tok := issueSessionToken(t, g, "g1")
	release, booked := make(chan struct{}), make(chan struct{})
	g.MeterUsage(tok, func(context.Context, string, usage.Entry) { <-release; close(booked) })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := http.DefaultClient.Do(geminiRequest(ctx, t, g, tok))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	first := make([]byte, len(geminiChunk1))
	_, err = io.ReadFull(resp.Body, first)
	require.NoError(t, err, "第一块必须在上游结束前到达")
	assert.Equal(t, geminiChunk1, string(first))
	close(more)
	rest, err := io.ReadAll(resp.Body)
	require.NoError(t, err, "sink 还没返回,响应也要能读到结尾")
	assert.Equal(t, geminiChunk2, string(rest))
	close(release)
	select {
	case <-booked:
	case <-ctx.Done():
		t.Fatal("用量没有交到 sink")
	}
}

// 大到留不住副本的响应照常完整透传,只是不记。
func TestMeterUsage_GivenAnOversizedResponse_ThenItPassesUnmetered(t *testing.T) {
	filler := bytes.Repeat([]byte("x"), meteredBodyLimit)
	upstream := upstreamReplying(t, func(w http.ResponseWriter, _ func()) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"pad":"`))
		_, _ = w.Write(filler)
		_, _ = w.Write([]byte(`","usageMetadata":{"promptTokenCount":3}}`))
	})
	g := startMeteredGateway(t, newGeminiProvider("g1", upstream.URL))
	tok := issueSessionToken(t, g, "g1")
	rec := &sinkRecorder{}
	g.MeterUsage(tok, rec.sink)
	_, body := rawExchange(t, geminiRequest(context.Background(), t, g, tok))
	assert.Greater(t, len(body), meteredBodyLimit)
	assert.True(t, bytes.HasSuffix(body, []byte(`"promptTokenCount":3}}`)))
	assert.Empty(t, rec.settled(t, g))
}

// 三种 CLI 走的协议。样本照各家公开的响应形状写;Anthropic 的流把输入放在第一帧、输出放在最后,
// GLM 一类中转反过来全放在最后。
const (
	anthropicStart = "event: message_start\ndata: " + `{"type":"message_start","message":{"id":"msg_1","usage":{"input_tokens":1000,"cache_read_input_tokens":2000,"cache_creation_input_tokens":500,"cache_creation":{"ephemeral_5m_input_tokens":300,"ephemeral_1h_input_tokens":200},"output_tokens":1}}}` + "\n\n"
	anthropicDelta = "event: message_delta\ndata: " + `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":50}}` + "\n\n"
	glmStart       = "event: message_start\ndata: " + `{"type":"message_start","message":{"usage":{"input_tokens":0,"output_tokens":0}}}` + "\n\n"
	glmDelta       = "event: message_delta\ndata: " + `{"type":"message_delta","delta":{},"usage":{"input_tokens":30,"cache_read_input_tokens":7,"output_tokens":4}}` + "\n\n"
	responsesFinal = `"usage":{"input_tokens":1000,"input_tokens_details":{"cached_tokens":600,"cache_write_tokens":100},"output_tokens":50,"output_tokens_details":{"reasoning_tokens":20},"total_tokens":1050}`
	chatFinal      = `"usage":{"prompt_tokens":1000,"prompt_tokens_details":{"cached_tokens":600},"completion_tokens":50}`
)

func routeRequest(ctx context.Context, t *testing.T, g *Gateway, route, tok string, header map[string]string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.URL()+route, strings.NewReader(`{"model":"m"}`))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+tok)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	return req
}

func TestMeterUsage_GivenTheCliProtocols_ThenEachResponseIsReportedOnce(t *testing.T) {
	const sse, plain = "text/event-stream", "application/json"
	anthropic, responses, chat := llm_provider_entity.TypeAnthropic, llm_provider_entity.TypeOpenAIResponse, llm_provider_entity.TypeOpenAIChat
	openAI := usage.Tokens{Input: 300, Output: 50, CacheRead: 600, CacheWrite5m: 100}
	cases := []struct {
		name, route string
		typ         llm_provider_entity.ProviderType
		contentType string
		body        string
		want        usage.Tokens
	}{
		{"Anthropic 流式", RouteAnthropic, anthropic, sse, anthropicStart + anthropicDelta, usage.Tokens{Input: 1000, Output: 50, CacheRead: 2000, CacheWrite5m: 300, CacheWrite1h: 200}},
		{"Anthropic 流式:用量全在最后", RouteAnthropic, anthropic, sse, glmStart + glmDelta, usage.Tokens{Input: 30, Output: 4, CacheRead: 7}},
		{"Anthropic 非流式:不分档位的写入", RouteAnthropic, anthropic, plain, `{"id":"m","usage":{"input_tokens":5,"cache_creation_input_tokens":9,"output_tokens":6}}`, usage.Tokens{Input: 5, Output: 6, CacheWrite5m: 9}},
		{"Responses 流式", RouteOpenAIResponses, responses, sse, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"r\",\"usage\":null}}\n\nevent: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{" + responsesFinal + "}}\n\n", openAI},
		{"Responses 没跑完", RouteOpenAIResponses, responses, sse, "data: {\"type\":\"response.incomplete\",\"response\":{" + responsesFinal + "}}\n\n", openAI},
		{"Responses 非流式", RouteOpenAIResponses, responses, plain, `{"id":"r",` + responsesFinal + `}`, openAI},
		{"Chat 流式:用量在最后一块", RouteOpenAIChat, chat, sse, "data: {\"choices\":[{}],\"usage\":null}\n\ndata: {\"choices\":[]," + chatFinal + "}\n\ndata: [DONE]\n\n", usage.Tokens{Input: 400, Output: 50, CacheRead: 600}},
		{"Chat 非流式:DeepSeek 的命中字段", RouteOpenAIChat, chat, plain, `{"usage":{"prompt_tokens":100,"prompt_cache_hit_tokens":90,"completion_tokens":5}}`, usage.Tokens{Input: 10, Output: 5, CacheRead: 90}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			upstream := upstreamReplying(t, func(w http.ResponseWriter, _ func()) {
				w.Header().Set("Content-Type", tc.contentType)
				_, _ = w.Write([]byte(tc.body))
			})
			p := newGeminiProvider("p1", upstream.URL)
			p.Type = string(tc.typ)
			g := startMeteredGateway(t, p)
			tok, rec := issueSessionToken(t, g, "p1"), &sinkRecorder{}
			require.True(t, g.MeterUsage(tok, rec.sink))
			status, body := rawExchange(t, routeRequest(context.Background(), t, g, tc.route, tok, nil))
			assert.Equal(t, http.StatusOK, status)
			assert.Equal(t, tc.body, string(body), "响应必须逐字节透传")
			calls := rec.settled(t, g)
			require.Len(t, calls, 1)
			assert.Equal(t, "p1", calls[0].provider)
			assert.Equal(t, "model-of-p1", calls[0].entry.Model)
			assert.False(t, calls[0].entry.Subagent)
			assert.Equal(t, tc.want, calls[0].entry.Tokens)
		})
	}
}

// 各 CLI 给子代理的请求带自己的标识(Claude Code 2.1.356、Codex 0.172.0 实测;Pi 的由 Agentre
// 装的扩展加)。Agentre 自己加的那个不外传。
func TestMeterUsage_GivenASubagentsRequest_ThenItIsReportedAsOne(t *testing.T) {
	for name, tc := range map[string]struct {
		header map[string]string
		want   bool
	}{
		"Claude Code 子代理": {map[string]string{"x-claude-code-session-id": "s", "x-claude-code-agent-id": "a8d1"}, true},
		"Claude Code 主线":  {map[string]string{"x-claude-code-session-id": "s"}, false},
		"Codex 子线程":       {map[string]string{"session-id": "s", "thread-id": "t2", "x-codex-parent-thread-id": "s"}, true},
		"Codex 主线":        {map[string]string{"session-id": "s", "thread-id": "s"}, false},
		"Pi 子进程":          {map[string]string{usage.SubagentHeader: "1"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			var seen http.Header
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen = r.Header.Clone()
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(anthropicStart + anthropicDelta))
			}))
			t.Cleanup(upstream.Close)
			p := newGeminiProvider("p1", upstream.URL)
			p.Type = string(llm_provider_entity.TypeAnthropic)
			g := startMeteredGateway(t, p)
			tok, rec := issueSessionToken(t, g, "p1"), &sinkRecorder{}
			g.MeterUsage(tok, rec.sink)
			rawExchange(t, routeRequest(context.Background(), t, g, RouteAnthropic, tok, tc.header))
			calls := rec.settled(t, g)
			require.Len(t, calls, 1)
			assert.Equal(t, tc.want, calls[0].entry.Subagent)
			assert.Empty(t, seen.Get(usage.SubagentHeader))
		})
	}
}

// 读得懂的只有 gzip:要记账的请求不向上游要别的压缩,否则会漏记。没人要记的照原样转。
func TestMeterUsage_GivenTheClientAcceptsOtherEncodings_ThenOnlyReadableOnesAreAskedFor(t *testing.T) {
	var asked string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.Header.Get("Accept-Encoding")
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(anthropicStart))
	}))
	t.Cleanup(upstream.Close)
	p := newGeminiProvider("p1", upstream.URL)
	p.Type = string(llm_provider_entity.TypeAnthropic)
	g := startMeteredGateway(t, p)
	tok := issueSessionToken(t, g, "p1")
	header := map[string]string{"Accept-Encoding": "gzip, deflate, br, zstd"}
	rawExchange(t, routeRequest(context.Background(), t, g, RouteAnthropic, tok, header))
	assert.Equal(t, "gzip, deflate, br, zstd", asked)
	g.MeterUsage(tok, (&sinkRecorder{}).sink)
	rawExchange(t, routeRequest(context.Background(), t, g, RouteAnthropic, tok, header))
	assert.Equal(t, "gzip", asked)
	rawExchange(t, routeRequest(context.Background(), t, g, RouteAnthropic, tok, map[string]string{"Accept-Encoding": "br"}))
	assert.Equal(t, "identity", asked)
}

func TestMeterUsage_Binding(t *testing.T) {
	upstream := upstreamReplying(t, func(w http.ResponseWriter, _ func()) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(geminiJSON))
	})

	t.Run("没有挂观察口的 token(探针、模型测试)什么都不报,也不影响别的会话", func(t *testing.T) {
		g := startMeteredGateway(t, newGeminiProvider("g1", upstream.URL))
		metered, probe := issueSessionToken(t, g, "g1"), issueSessionToken(t, g, "g1")
		rec := &sinkRecorder{}
		g.MeterUsage(metered, rec.sink)
		status, body := rawExchange(t, geminiRequest(context.Background(), t, g, probe))
		assert.Equal(t, http.StatusOK, status)
		assert.Equal(t, geminiJSON, string(body))
		assert.Empty(t, rec.settled(t, g))
	})

	t.Run("会话中途换了供应商,记到实际打到的那家,且两次调用各是一笔", func(t *testing.T) {
		g := startMeteredGateway(t, newGeminiProvider("g1", upstream.URL), newGeminiProvider("g2", upstream.URL))
		tok := issueSessionToken(t, g, "g1")
		rec := &sinkRecorder{}
		g.MeterUsage(tok, rec.sink)
		rawExchange(t, geminiRequest(context.Background(), t, g, tok))
		_, ok := g.SetTokenTarget(tok, "g2", "")
		require.True(t, ok)
		rawExchange(t, geminiRequest(context.Background(), t, g, tok))

		calls := rec.settled(t, g)
		require.Len(t, calls, 2)
		models := map[string]string{calls[0].provider: calls[0].entry.Model, calls[1].provider: calls[1].entry.Model}
		assert.Equal(t, map[string]string{"g1": "model-of-g1", "g2": "model-of-g2"}, models)
		assert.NotEqual(t, calls[0].entry.DedupeID, calls[1].entry.DedupeID)
	})

	t.Run("摘掉观察口之后不再报", func(t *testing.T) {
		g := startMeteredGateway(t, newGeminiProvider("g1", upstream.URL))
		tok := issueSessionToken(t, g, "g1")
		rec := &sinkRecorder{}
		require.True(t, g.MeterUsage(tok, rec.sink))
		require.True(t, g.MeterUsage(tok, nil))
		rawExchange(t, geminiRequest(context.Background(), t, g, tok))
		assert.Empty(t, rec.settled(t, g))
	})

	t.Run("没有这个 token", func(t *testing.T) {
		g := startMeteredGateway(t)
		assert.False(t, g.MeterUsage("nope", (&sinkRecorder{}).sink))
	})
}
