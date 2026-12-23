package httpgateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"sort"
	"strings"
	"sync"

	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/pkg/llmurl"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// ProviderLookup 抽象 llm_provider 仓储依赖，方便单测注入 mock。
type ProviderLookup interface {
	FindByKey(ctx context.Context, key string) (*llm_provider_entity.LLMProvider, error)
}

// ModelLookup 是 ProviderLookup 的可选扩展：能按稳定 model_key 解析真实 Model 记录。
//
// 桌面端注入的 llm_provider_repo.LLMProvider() 天然实现它，因此本地网关能在请求时
// 解析 provider-default 的当前默认模型 / fixed-model 的指定模型（决策 8/9：provider-default
// 必须本轮解析当前默认）。旧实现（daemon 侧 state-backed lookup）未实现时，网关退化为
// 不重写 body —— 由 CLI 侧 --model 已带解析结果兜底；daemon 的模型解析能力由远端任务补齐。
type ModelLookup interface {
	FindModelByKey(ctx context.Context, modelKey string) (*llm_provider_model_entity.LLMProviderModel, error)
}

// Forwarder 单实例承担三条路由的 HTTP 转发；类型在 mux 装配阶段绑死，避免每次请求重判。
type Forwarder struct {
	tokens *TokenRegistry
	lookup ProviderLookup
	// transport 是上游 HTTP 出口；nil 走 http.DefaultTransport。单测注入它来观察
	// 默认上游地址，而不真正连到供应商公网端点。
	transport http.RoundTripper
	// settling 数在途的用量结算,Gateway.Stop 等它们做完。
	settling sync.WaitGroup
}

// NewForwarder 构造转发器。
func NewForwarder(tokens *TokenRegistry, lookup ProviderLookup) *Forwarder {
	return &Forwarder{tokens: tokens, lookup: lookup}
}

// AnthropicHandler /v1/messages → 严格匹配 type=anthropic。
func (f *Forwarder) AnthropicHandler() http.HandlerFunc {
	return f.handle(llm_provider_entity.TypeAnthropic)
}

// OpenAIResponsesHandler /v1/responses → 严格匹配 type=openai-response（codex 默认）。
func (f *Forwarder) OpenAIResponsesHandler() http.HandlerFunc {
	return f.handle(llm_provider_entity.TypeOpenAIResponse)
}

// OpenAIChatHandler /v1/chat/completions → 严格匹配 type=openai-chat（codex wire_api=chat）。
func (f *Forwarder) OpenAIChatHandler() http.HandlerFunc {
	return f.handle(llm_provider_entity.TypeOpenAIChat)
}

// GeminiHandler POST /v1beta/models/{model}:{method} → 严格匹配 type=gemini。
//
// 与另三条路由的差别：只收 POST；token 在 x-goog-api-key 头或 ?key= 查询参数里，模型名
// 在路径里而不在 body 里。路径模型一律改写成 token 绑定的模型（含 agy 每轮的旁路模型），
// 解析不出就 502 —— 这条路没有 CLI --model 兜底，透传路径模型等于打到 agy 的内置模型。
// body 原样透传，原查询参数保留（key 除外），上游错误与 SSE 都由 ReverseProxy 原样回传。
func (f *Forwarder) GeminiHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		token := extractGeminiKey(r)
		if token == "" {
			writeJSONError(w, http.StatusUnauthorized, "missing token")
			return
		}
		entry, ok := f.tokens.Resolve(token)
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "invalid or expired token")
			return
		}
		pathModel, method, ok := splitGeminiPath(r.URL.Path)
		if !ok {
			http.NotFound(w, r)
			return
		}
		rt, _ := entry.ResolveModel(pathModel)
		provider, ok := f.resolveProvider(w, r, rt, llm_provider_entity.TypeGemini)
		if !ok {
			return
		}
		modelID, err := f.resolveModelID(r.Context(), provider, rt)
		if err != nil {
			writeJSONError(w, http.StatusBadGateway, "resolve model: "+err.Error())
			return
		}
		if modelID == "" {
			writeJSONError(w, http.StatusBadGateway, "resolve model: no bound model to rewrite the path model to")
			return
		}
		target, err := llmurl.Build(
			llmurl.EffectiveBaseURL(provider.Type, provider.BaseURL), geminiModelsPrefix+modelID+":"+method)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "build upstream URL: "+err.Error())
			return
		}
		query := r.URL.Query()
		query.Del("key")
		body, ok := readRequestBody(w, r)
		if !ok {
			return
		}

		proxy := &httputil.ReverseProxy{
			Transport:     f.transport,
			FlushInterval: -1, // SSE 立刻 flush
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(target)
				pr.Out.URL.Path = target.Path
				pr.Out.URL.RawPath = ""
				pr.Out.URL.RawQuery = query.Encode()
				pr.Out.Host = target.Host
				pr.Out.Header.Del("Authorization")
				pr.Out.Header.Set("x-goog-api-key", provider.APIKey)
				pr.Out.Body = io.NopCloser(bytes.NewReader(body))
				pr.Out.ContentLength = int64(len(body))
			},
		}
		f.meterProxy(proxy, r, entry.usage, provider, modelID)
		proxy.ServeHTTP(w, r)
	}
}

const geminiModelsPrefix = "/v1beta/models/"

// extractGeminiKey 取会话 token：x-goog-api-key 头优先，其次 ?key=。
func extractGeminiKey(r *http.Request) string {
	if v := strings.TrimSpace(r.Header.Get("x-goog-api-key")); v != "" {
		return v
	}
	return strings.TrimSpace(r.URL.Query().Get("key"))
}

// splitGeminiPath 把 /v1beta/models/{model}:{method} 拆成 model 与 method。
func splitGeminiPath(path string) (model, method string, ok bool) {
	rest, found := strings.CutPrefix(path, geminiModelsPrefix)
	if !found {
		return "", "", false
	}
	model, method, found = strings.Cut(rest, ":")
	if !found || model == "" || method == "" || strings.Contains(rest, "/") {
		return "", "", false
	}
	return model, method, true
}

// handle 是统一转发逻辑：鉴权 → 模型路由 → 严格匹配 provider type → body 改写 →
// httputil.ReverseProxy 透传上游。
func (f *Forwarder) handle(expected llm_provider_entity.ProviderType) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := extractBearerOrAPIKey(r)
		if token == "" {
			writeJSONError(w, http.StatusUnauthorized, "missing token")
			return
		}
		entry, ok := f.tokens.Resolve(token)
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "invalid or expired token")
			return
		}

		body, ok := readRequestBody(w, r)
		if !ok {
			return
		}

		reqBody := parseRequestBody(body)
		rt, _ := entry.ResolveModel(reqBody.model)

		provider, ok := f.resolveProvider(w, r, rt, expected)
		if !ok {
			return
		}

		modelID, err := f.resolveModelID(r.Context(), provider, rt)
		if err != nil {
			writeJSONError(w, http.StatusBadGateway, "resolve model: "+err.Error())
			return
		}
		rewritten := reqBody.withModel(modelID)

		target, err := llmurl.Build(llmurl.EffectiveBaseURL(provider.Type, provider.BaseURL), r.URL.Path)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "build upstream URL: "+err.Error())
			return
		}

		proxy := &httputil.ReverseProxy{
			Transport:     f.transport,
			FlushInterval: -1, // SSE 立刻 flush
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(target)
				pr.Out.URL.Path = target.Path
				pr.Out.URL.RawQuery = r.URL.RawQuery
				pr.Out.Host = target.Host
				// 去掉子进程带来的认证头，按上游协议补正确的。
				pr.Out.Header.Del("Authorization")
				pr.Out.Header.Del("X-Api-Key")
				pr.Out.Header.Del("x-api-key")
				applyUpstreamAuth(pr.Out.Header, expected, provider.APIKey)
				pr.Out.Header.Set("Content-Type", "application/json")
				pr.Out.Body = io.NopCloser(bytes.NewReader(rewritten))
				pr.Out.ContentLength = int64(len(rewritten))
			},
		}
		f.meterProxy(proxy, r, entry.usage, provider, modelID)
		proxy.ServeHTTP(w, r)
	}
}

// readRequestBody 在转发前把请求体整个读进内存（请求体很小，可接受）；失败时已写好错误
// 响应并返回 false。不能把 r.Body 直接交给上游请求：网关一写响应头 net/http 就会关掉它，
// 上游若在收完请求体之前就开始回，转发会读到已关闭的 body 而断开上游连接，回复被截断。
func readRequestBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	body, err := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "read body: "+err.Error())
		return nil, false
	}
	return body, true
}

// resolveProvider 按 token target 取 provider 并严格校验类型；失败时已写好错误响应并返回 false。
func (f *Forwarder) resolveProvider(
	w http.ResponseWriter, r *http.Request, rt TokenTarget, expected llm_provider_entity.ProviderType,
) (*llm_provider_entity.LLMProvider, bool) {
	provider, err := f.lookup.FindByKey(r.Context(), rt.ProviderKey)
	if errors.Is(err, rpcerror.ErrProviderLeaseUnavailable) {
		// agentred 上的账号供应商只经内存租约拿 key:租约过期、账号服务器又连不上。
		writeJSONError(w, http.StatusServiceUnavailable, rpcerror.ErrProviderLeaseUnavailable.Message)
		return nil, false
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "lookup provider: "+err.Error())
		return nil, false
	}
	if provider == nil || !provider.IsActive() {
		writeJSONError(w, http.StatusBadGateway, "provider missing or inactive")
		return nil, false
	}
	if llm_provider_entity.ProviderType(provider.Type) != expected {
		writeJSONError(w, http.StatusBadRequest, "provider type mismatch")
		return nil, false
	}
	return provider, true
}

// resolveModelID 解析 token target 对应的真实 ModelID（供 body 模型改写）。
//
//   - target.ModelKey 非空（fixed-model）：按指定 model_key 解析；
//   - target.ModelKey 空（provider-default）：按 Provider 当前默认模型解析（决策 9：
//     必须本轮解析当前默认，不能沿用旧快照）；
//   - 解析不到/模型停用 → error（网关 502，不静默降级）。
//
// lookup 没实现 ModelLookup 时返回空串：不重写 body，由 CLI --model 兜底。
func (f *Forwarder) resolveModelID(ctx context.Context, provider *llm_provider_entity.LLMProvider, target TokenTarget) (string, error) {
	ml, ok := f.lookup.(ModelLookup)
	if !ok {
		return "", nil
	}
	modelKey := target.ModelKey
	if strings.TrimSpace(modelKey) == "" {
		modelKey = provider.DefaultModelKey
	}
	if strings.TrimSpace(modelKey) == "" {
		return "", fmt.Errorf("provider %q has no default model", provider.ProviderKey)
	}
	m, err := ml.FindModelByKey(ctx, modelKey)
	if err != nil {
		return "", err
	}
	if m == nil {
		return "", fmt.Errorf("model %q not found", modelKey)
	}
	if !m.IsEnabled() {
		return "", fmt.Errorf("model %q disabled", modelKey)
	}
	return strings.TrimSpace(m.ModelID), nil
}

// extractBearerOrAPIKey 兼容 OpenAI（Authorization: Bearer xxx）与 Anthropic（x-api-key: xxx）两种鉴权头。
func extractBearerOrAPIKey(r *http.Request) string {
	if v := strings.TrimSpace(r.Header.Get("Authorization")); v != "" {
		const prefix = "Bearer "
		if strings.HasPrefix(v, prefix) {
			return strings.TrimSpace(v[len(prefix):])
		}
		return v
	}
	if v := strings.TrimSpace(r.Header.Get("x-api-key")); v != "" {
		return v
	}
	if v := strings.TrimSpace(r.Header.Get("X-Api-Key")); v != "" {
		return v
	}
	return ""
}

// applyUpstreamAuth 按目标 provider 类型补正确的鉴权头。
func applyUpstreamAuth(h http.Header, t llm_provider_entity.ProviderType, key string) {
	switch t {
	case llm_provider_entity.TypeAnthropic:
		h.Set("x-api-key", key)
		// 保留 client 端发的 anthropic-version 头（如有）。
		if h.Get("anthropic-version") == "" {
			h.Set("anthropic-version", "2023-06-01")
		}
	default:
		h.Set("Authorization", "Bearer "+key)
	}
}

// requestBody 是转发请求体的一次顶层解析:只拆顶层字段,每个字段的值保留原字节。
//
// Claude Code / Codex 每轮都把整段对话发上来(可达数 MB),所以只解析一次、只拆一层:
// 读 model 用它,改写 model 也用它,其它值从不解码成 Go 值 —— 解成 map[string]any 会把
// 大整数转成 float64 丢精度、重排数字格式。
type requestBody struct {
	raw []byte
	// fields 为 nil 表示 body 不是 JSON 对象(空体、非 JSON、数组等):原样转发、不改写。
	fields map[string]json.RawMessage
	// model 是顶层 "model" 字段的字符串值;缺字段或不是字符串时为空(→ 走主 provider)。
	model string
}

func parseRequestBody(body []byte) requestBody {
	rb := requestBody{raw: body}
	if len(body) == 0 {
		return rb
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return rb
	}
	rb.fields = fields
	if v, ok := fields["model"]; ok {
		var model string
		if json.Unmarshal(v, &model) == nil {
			rb.model = model
		}
	}
	return rb
}

// withModel 返回把顶层 "model" 改写成 newModel 后要转发的字节。
//
// newModel 为空、body 不是 JSON 对象、或 model 已经是 newModel 时原样返回 raw;否则只替换
// (缺字段时补上)model,其它顶层字段按键名排序写回,值逐字节保留。
func (rb requestBody) withModel(newModel string) []byte {
	if rb.fields == nil || strings.TrimSpace(newModel) == "" {
		return rb.raw
	}
	if _, ok := rb.fields["model"]; ok && rb.model == newModel {
		return rb.raw
	}
	keys := make([]string, 0, len(rb.fields)+1)
	for k := range rb.fields {
		if k != "model" {
			keys = append(keys, k)
		}
	}
	keys = append(keys, "model")
	sort.Strings(keys)

	var out bytes.Buffer
	out.Grow(len(rb.raw) + len(newModel) + 16)
	out.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			out.WriteByte(',')
		}
		writeJSONString(&out, k)
		out.WriteByte(':')
		if k == "model" {
			writeJSONString(&out, newModel)
		} else {
			out.Write(rb.fields[k])
		}
	}
	out.WriteByte('}')
	return out.Bytes()
}

// writeJSONString 把 s 编成 JSON 字符串写进 out。
func writeJSONString(out *bytes.Buffer, s string) {
	b, _ := json.Marshal(s) // 字符串的 Marshal 不会失败
	out.Write(b)
}

// writeJSONError 输出 `{"error":"..."}` 的 JSON 错误响应。
func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
