package httpgateway

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/http/httputil"
	"strings"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

// UsageSink 收一笔从上游响应里读到的用量。providerKey 是这次请求实际打到的供应商 —— 会话
// 中途换了供应商时,它比绑定那一刻的更准。
//
// 它在响应透传之外的 goroutine 里被调用,拖多久都不影响响应;ctx 不随请求取消。
type UsageSink func(ctx context.Context, providerKey string, entry usage.Entry)

// UsageMeter 让宿主把经某个 token 的模型流量认到一条会话上。*Gateway 满足它。
type UsageMeter interface {
	// MeterUsage 从下一个请求起,把经 token 的上游响应用量交给 sink;nil 表示不再读。
	// false 表示没有这个 token。token 撤销后在途的请求照样交。
	MeterUsage(token string, sink UsageSink) bool
}

var _ UsageMeter = (*Gateway)(nil)

// MeterUsage 实现 UsageMeter。
func (g *Gateway) MeterUsage(token string, sink UsageSink) bool {
	return g.tokens.setUsageSink(token, sink)
}

// meteredBodyLimit 是为读用量而留存的响应副本上限(线上字节,压缩过的按压缩后算)。超过的
// 响应照常透传,只是不记用量。
const meteredBodyLimit = 32 << 20

// usageReader 从一份完整(或断在半路)的响应正文里读出这次调用的用量;false 表示里面没有。
type usageReader func(body []byte, contentType string) (usage.Report, bool)

// usageReaders 是每种上游协议的读法。
var usageReaders = map[llm_provider_entity.ProviderType]usageReader{
	llm_provider_entity.TypeAnthropic:      anthropicUsage,
	llm_provider_entity.TypeOpenAIResponse: responsesUsage,
	llm_provider_entity.TypeOpenAIChat:     chatUsage,
	llm_provider_entity.TypeGemini:         geminiUsage,
}

// subagentRequest 报这个请求是不是某个子代理发出的。CLI 自己的零碎调用(输入建议、生成标题)
// 不带标识,算主线。
func subagentRequest(h http.Header) bool {
	for _, name := range []string{
		"X-Claude-Code-Agent-Id",   // Claude Code 2.1.356 实测
		"X-Codex-Parent-Thread-Id", // Codex 0.172.0 实测
		usage.SubagentHeader,       // Pi,由 Agentre 的扩展加
	} {
		if h.Get(name) != "" {
			return true
		}
	}
	return false
}

// askForReadable 让要记账的请求只向上游要读得懂的压缩(见 decodedBody)。
func askForReadable(h http.Header) {
	accepted := "identity"
	if strings.Contains(strings.ToLower(h.Get("Accept-Encoding")), "gzip") {
		accepted = "gzip"
	}
	h.Set("Accept-Encoding", accepted)
}

// meterProxy 让一次转发的响应用量交给 sink(nil = 没人要,原样转发)。Agentre 自己加的标识不外传。
func (f *Forwarder) meterProxy(
	proxy *httputil.ReverseProxy, r *http.Request, sink UsageSink, provider *llm_provider_entity.LLMProvider, modelID string,
) {
	subagent, rewrite := subagentRequest(r.Header), proxy.Rewrite
	proxy.Rewrite = func(pr *httputil.ProxyRequest) {
		rewrite(pr)
		pr.Out.Header.Del(usage.SubagentHeader)
		if sink != nil {
			askForReadable(pr.Out.Header)
		}
	}
	if sink != nil {
		proxy.ModifyResponse = func(resp *http.Response) error {
			f.meter(resp, sink, llm_provider_entity.ProviderType(provider.Type), provider.ProviderKey, modelID, subagent)
			return nil
		}
	}
}

// meter 给成功的响应换上一个边透传边留副本的 Body;响应结束(或客户端断开)后另起
// goroutine 从副本里读用量。副本只在内存里,不落日志。
func (f *Forwarder) meter(
	resp *http.Response, sink UsageSink, typ llm_provider_entity.ProviderType, providerKey, modelID string, subagent bool,
) {
	read := usageReaders[typ]
	if read == nil || resp.StatusCode < 200 || resp.StatusCode > 299 {
		return
	}
	ctx := context.WithoutCancel(resp.Request.Context())
	contentType, encoding := resp.Header.Get("Content-Type"), resp.Header.Get("Content-Encoding")
	resp.Body = &meteredBody{ReadCloser: resp.Body, settle: func(body []byte, truncated bool) {
		f.settling.Go(func() {
			if truncated {
				logger.Ctx(ctx).Warn("httpgateway.meter: response too large to meter; usage not recorded",
					zap.String("providerKey", providerKey), zap.String("model", modelID))
				return
			}
			plain, ok := decodedBody(body, encoding)
			if !ok {
				logger.Ctx(ctx).Warn("httpgateway.meter: unsupported content encoding; usage not recorded",
					zap.String("providerKey", providerKey), zap.String("contentEncoding", encoding))
				return
			}
			report, ok := read(plain, contentType)
			if !ok {
				return
			}
			// 每个上游响应在这里只经过一次,没有重放可言:响应 id 有的中转不给、有的是常量,
			// 所以标识由自己生成。
			entry := usage.Entry{DedupeID: uuid.NewString(), Model: modelID, Subagent: subagent, Tokens: usage.Normalize(report)}
			if !entry.Tokens.IsZero() {
				sink(ctx, providerKey, entry)
			}
		})
	}}
}

// meteredBody 原样交出上游字节,顺手留一份副本;关闭时把副本交给 settle,恰好一次。
// ReverseProxy 在同一个 goroutine 里读与关,所以不加锁。
type meteredBody struct {
	io.ReadCloser
	kept     []byte
	overflow bool
	settle   func(body []byte, truncated bool)
}

func (b *meteredBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	switch {
	case b.overflow:
	case len(b.kept)+n > meteredBodyLimit:
		b.kept, b.overflow = nil, true
	default:
		b.kept = append(b.kept, p[:n]...)
	}
	return n, err
}

func (b *meteredBody) Close() error {
	if b.settle != nil {
		b.settle(b.kept, b.overflow)
		b.settle, b.kept = nil, nil
	}
	return b.ReadCloser.Close()
}

// decodedBody 还原内容编码。中途断开的 gzip 解到断开处为止;false 表示不认识这种编码。
func decodedBody(body []byte, encoding string) ([]byte, bool) {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "identity":
		return body, true
	case "gzip", "x-gzip":
		zr, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, true
		}
		// 出错(多半是断在半路)时已解出的部分照用。
		plain, _ := io.ReadAll(io.LimitReader(zr, 4*meteredBodyLimit))
		return plain, true
	default:
		return nil, false
	}
}

// eachJSON 按次序把响应里的每个 JSON 交给 take:SSE 的每条事件,或整个正文。读到坏的或断在
// 半路的就跳过。
func eachJSON(body []byte, contentType string, take func(data []byte)) {
	if mediaType, _, _ := mime.ParseMediaType(contentType); mediaType == "text/event-stream" {
		for _, data := range sseData(body) {
			take(data)
		}
		return
	}
	take(body)
}

// anthropicTokens 是 Messages API 的 usage。
type anthropicTokens struct {
	Input         int64 `json:"input_tokens"` // 不含缓存
	Output        int64 `json:"output_tokens"`
	CacheRead     int64 `json:"cache_read_input_tokens"`
	CacheWrite    int64 `json:"cache_creation_input_tokens"`
	CacheCreation struct {
		In5m int64 `json:"ephemeral_5m_input_tokens"`
		In1h int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

// anthropicUsage 合并 message_start 与 message_delta 的 usage。两处都是累计值,有的上游只在其中
// 一处给全、另一处填 0,所以逐格取较大的。
func anthropicUsage(body []byte, contentType string) (usage.Report, bool) {
	var r usage.Report
	found := false
	eachJSON(body, contentType, func(data []byte) {
		var ev struct {
			Usage   *anthropicTokens `json:"usage"`
			Message struct {
				Usage *anthropicTokens `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(data, &ev) != nil {
			return
		}
		for _, u := range []*anthropicTokens{ev.Message.Usage, ev.Usage} {
			if u == nil {
				continue
			}
			found = true
			r.Input, r.Output = max(r.Input, u.Input), max(r.Output, u.Output)
			r.CacheRead, r.CacheWrite = max(r.CacheRead, u.CacheRead), max(r.CacheWrite, u.CacheWrite)
			r.CacheWrite5m, r.CacheWrite1h = max(r.CacheWrite5m, u.CacheCreation.In5m), max(r.CacheWrite1h, u.CacheCreation.In1h)
		}
	})
	return r, found
}

// openAIDetails 是输入里命中与写入缓存的部分,都已含在输入总数里。
type openAIDetails struct {
	Cached     int64 `json:"cached_tokens"`
	CacheWrite int64 `json:"cache_write_tokens"`
}

// responsesUsage 读 Responses API:流式的在最后那条 response.* 事件里,非流式的在顶层。
func responsesUsage(body []byte, contentType string) (usage.Report, bool) {
	type tokens struct {
		Input   int64         `json:"input_tokens"`
		Output  int64         `json:"output_tokens"` // 含推理
		Details openAIDetails `json:"input_tokens_details"`
	}
	var last *tokens
	eachJSON(body, contentType, func(data []byte) {
		var ev struct {
			Usage    *tokens `json:"usage"`
			Response struct {
				Usage *tokens `json:"usage"`
			} `json:"response"`
		}
		if json.Unmarshal(data, &ev) != nil {
			return
		}
		if u := cmp.Or(ev.Response.Usage, ev.Usage); u != nil {
			last = u
		}
	})
	if last == nil {
		return usage.Report{}, false
	}
	return usage.Report{
		Input: last.Input, Output: last.Output,
		CacheRead: last.Details.Cached, CacheWrite: last.Details.CacheWrite, InputIncludesCache: true,
	}, true
}

// chatUsage 读 Chat Completions:流式的在最后一块里(客户端要了才有)。
func chatUsage(body []byte, contentType string) (usage.Report, bool) {
	type tokens struct {
		Input    int64         `json:"prompt_tokens"`
		Output   int64         `json:"completion_tokens"`
		Details  openAIDetails `json:"prompt_tokens_details"`
		CacheHit int64         `json:"prompt_cache_hit_tokens"` // DeepSeek
	}
	var last *tokens
	eachJSON(body, contentType, func(data []byte) {
		var ev struct {
			Usage *tokens `json:"usage"`
		}
		if json.Unmarshal(data, &ev) == nil && ev.Usage != nil {
			last = ev.Usage
		}
	})
	if last == nil {
		return usage.Report{}, false
	}
	return usage.Report{
		Input: last.Input, Output: last.Output,
		CacheRead: max(last.Details.Cached, last.CacheHit), CacheWrite: last.Details.CacheWrite, InputIncludesCache: true,
	}, true
}

// geminiUsage 读出响应里最后一份 usageMetadata。流式响应的每一块都带到此为止的累计值,
// 只有最后一份是这次调用的总数。
//
// 三种形状:SSE(alt=sse)、一组 JSON(不带 alt=sse 的流)、单个 JSON。读到坏的或断在半路的
// 就停,用已经读到的。
func geminiUsage(body []byte, contentType string) (usage.Report, bool) {
	var last *geminiUsageMetadata
	take := func(dec *json.Decoder) error {
		var resp struct {
			UsageMetadata *geminiUsageMetadata `json:"usageMetadata"`
		}
		err := dec.Decode(&resp)
		if err == nil && resp.UsageMetadata != nil {
			last = resp.UsageMetadata
		}
		return err
	}

	if mediaType, _, _ := mime.ParseMediaType(contentType); mediaType == "text/event-stream" {
		for _, data := range sseData(body) {
			_ = take(json.NewDecoder(bytes.NewReader(data)))
		}
	} else {
		dec := json.NewDecoder(bytes.NewReader(body))
		if bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
			_, _ = dec.Token()
			for dec.More() && take(dec) == nil {
			}
		} else {
			_ = take(dec)
		}
	}
	if last == nil {
		return usage.Report{}, false
	}
	return last.report(), true
}

// sseData 切出每条事件的 data;同一条事件的多行 data 用换行接起来,末尾缺空行的也算。
func sseData(body []byte) [][]byte {
	var events [][]byte
	var data []byte
	for line := range bytes.Lines(body) {
		line = bytes.TrimRight(line, "\r\n")
		if value, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			data = append(append(data, value...), '\n')
			continue
		}
		if len(line) == 0 && data != nil {
			events, data = append(events, data), nil
		}
	}
	if data != nil {
		events = append(events, data)
	}
	return events
}

// geminiUsageMetadata 是 Gemini API 的 usageMetadata。
type geminiUsageMetadata struct {
	PromptTokenCount        int64 `json:"promptTokenCount"` // 含 cachedContentTokenCount
	CachedContentTokenCount int64 `json:"cachedContentTokenCount"`
	ToolUsePromptTokenCount int64 `json:"toolUsePromptTokenCount"` // 内置工具喂回的输入,不含在 prompt 里
	CandidatesTokenCount    int64 `json:"candidatesTokenCount"`    // 不含思考
	ThoughtsTokenCount      int64 `json:"thoughtsTokenCount"`
}

func (m geminiUsageMetadata) report() usage.Report {
	return usage.Report{
		Input:              m.PromptTokenCount + m.ToolUsePromptTokenCount,
		Output:             m.CandidatesTokenCount + m.ThoughtsTokenCount,
		CacheRead:          m.CachedContentTokenCount,
		InputIncludesCache: true,
	}
}
