package httpgateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/pkg/llmurl"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// fakeLookup 测试用 provider+model lookup，返回构造时 inject 的 map，同时实现
// ProviderLookup 与 ModelLookup（桌面端 llm_provider_repo 的等价物）。
type fakeLookup struct {
	providers map[string]*llm_provider_entity.LLMProvider
	models    map[string]*llm_provider_model_entity.LLMProviderModel
}

func (f *fakeLookup) FindByKey(_ context.Context, key string) (*llm_provider_entity.LLMProvider, error) {
	return f.providers[key], nil
}

func (f *fakeLookup) FindModelByKey(_ context.Context, modelKey string) (*llm_provider_model_entity.LLMProviderModel, error) {
	return f.models[modelKey], nil
}

func newFakeLookup(items ...*llm_provider_entity.LLMProvider) *fakeLookup {
	m := make(map[string]*llm_provider_entity.LLMProvider, len(items))
	for _, p := range items {
		m[p.ProviderKey] = p
	}
	return &fakeLookup{providers: m, models: map[string]*llm_provider_model_entity.LLMProviderModel{}}
}

func (f *fakeLookup) withModel(m *llm_provider_model_entity.LLMProviderModel) *fakeLookup {
	if f.models == nil {
		f.models = map[string]*llm_provider_model_entity.LLMProviderModel{}
	}
	f.models[m.ModelKey] = m
	return f
}

func assertOpenAIForwarded(
	t *testing.T,
	provider *llm_provider_entity.LLMProvider,
	models []*llm_provider_model_entity.LLMProviderModel,
	handler func(*Forwarder) http.HandlerFunc,
	backendID int64,
	path string,
	body string,
	apiKeyName string,
) {
	t.Helper()
	upstream, rec := newRecordingUpstream(t, `{"id":"openai_x"}`)
	provider.BaseURL = upstream.URL
	tokens := NewTokenRegistry()
	lookup := newFakeLookup(provider)
	for _, m := range models {
		lookup.withModel(m)
	}
	f := NewForwarder(tokens, lookup)

	w := issueAndRequest(t, handler(f), tokens,
		&engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:             backendID,
				Type:           string(engine_profile_entity.TypeCodex),
				LLMProviderKey: provider.ProviderKey,
			},
		},
		path,
		body,
	)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, path, rec.Path)
	assert.Equal(t, "Bearer "+testAPIKey(apiKeyName), rec.Header.Get("Authorization"))
}

func testAPIKey(name string) string {
	return strings.Join([]string{"k", name}, "-")
}

// newModel 构造一条属于 provider 的稳定模型记录（ModelKey 稳定，ModelID 是执行 id）。
func newModel(key, modelID string) *llm_provider_model_entity.LLMProviderModel {
	return &llm_provider_model_entity.LLMProviderModel{
		ModelKey: key, ModelID: modelID, Enabled: llm_provider_model_entity.EnabledOn, Status: consts.ACTIVE,
	}
}

func newAnthropicProvider(key, baseURL string) *llm_provider_entity.LLMProvider {
	return &llm_provider_entity.LLMProvider{
		ProviderKey: key, Type: string(llm_provider_entity.TypeAnthropic), Name: "a",
		DefaultModelKey: "mk-" + key + "-default", APIKey: testAPIKey("anthropic"), BaseURL: baseURL,
		Status: consts.ACTIVE,
	}
}

func newOpenAIResponseProvider(key, baseURL string) *llm_provider_entity.LLMProvider {
	return &llm_provider_entity.LLMProvider{
		ProviderKey: key, Type: string(llm_provider_entity.TypeOpenAIResponse), Name: "r",
		DefaultModelKey: "mk-" + key + "-default", APIKey: testAPIKey("resp"), BaseURL: baseURL,
		Status: consts.ACTIVE,
	}
}

func newOpenAIChatProvider(key, baseURL string) *llm_provider_entity.LLMProvider {
	return &llm_provider_entity.LLMProvider{
		ProviderKey: key, Type: string(llm_provider_entity.TypeOpenAIChat), Name: "c",
		DefaultModelKey: "mk-" + key + "-default", APIKey: testAPIKey("chat"), BaseURL: baseURL,
		Status: consts.ACTIVE,
	}
}

// recordingUpstream 起一个 httptest server 抓所有进来的请求，便于断言 path / headers / body。
type recordedRequest struct {
	Path   string
	Method string
	Header http.Header
	Body   []byte
}

func newRecordingUpstream(t *testing.T, response string) (*httptest.Server, *recordedRequest) {
	t.Helper()
	rec := &recordedRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.Path = r.URL.Path
		rec.Method = r.Method
		rec.Header = r.Header.Clone()
		rec.Body = body
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

// issueAndRequest 帮测试发一条带 token 的请求到 forwarder handler。
func issueAndRequest(t *testing.T, h http.HandlerFunc, tokens *TokenRegistry, b *engine_profile_entity.Backend, path string, body string) *httptest.ResponseRecorder {
	t.Helper()
	tok, err := tokens.Issue(b, b.LLMProviderKey, "", time.Minute)
	assert.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

func TestForwarder_AnthropicHappyPath(t *testing.T) {
	upstream, rec := newRecordingUpstream(t, `{"id":"msg_x","content":[{"type":"text","text":"pong"}]}`)
	tokens := NewTokenRegistry()
	lookup := newFakeLookup(newAnthropicProvider("key-1", upstream.URL))
	lookup.withModel(newModel("mk-key-1-default", "claude-sonnet-4-6"))
	f := NewForwarder(tokens, lookup)

	w := issueAndRequest(t, f.AnthropicHandler(), tokens,
		&engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:             5,
				Type:           string(engine_profile_entity.TypeClaudeCode),
				LLMProviderKey: "key-1",
			},
		},
		"/v1/messages",
		`{"model":"opus","messages":[{"role":"user","content":"hi"}]}`,
	)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "/v1/messages", rec.Path)
	assert.Equal(t, testAPIKey("anthropic"), rec.Header.Get("x-api-key"))
	assert.Empty(t, rec.Header.Get("Authorization"))

	var body map[string]any
	assert.NoError(t, json.Unmarshal(rec.Body, &body))
	assert.Equal(t, "claude-sonnet-4-6", body["model"]) // model 已按默认模型改写
}

// TestForwarder_ProviderDefaultFollowsCurrentDefault 钉死 spec 决策 8/9：provider-default
// 的 model 在本轮按 Provider 当前默认模型解析 —— Provider 默认模型变化后，同一 token 的
// 下一条请求必须改写为新的默认模型，而不是沿用旧值。
func TestForwarder_ProviderDefaultFollowsCurrentDefault(t *testing.T) {
	upstream, rec := newRecordingUpstream(t, `{"ok":"x"}`)
	provider := newAnthropicProvider("key-1", upstream.URL)
	provider.DefaultModelKey = "mk-a"
	lookup := newFakeLookup(provider)
	lookup.withModel(newModel("mk-a", "claude-sonnet-4-6"))
	lookup.withModel(newModel("mk-b", "claude-sonnet-4-7"))

	tokens := NewTokenRegistry()
	f := NewForwarder(tokens, lookup)
	be := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:             5,
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "key-1",
		},
	}
	tok, err := tokens.Issue(be, "key-1", "", 0)
	assert.NoError(t, err)

	send := func() map[string]any {
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"opus"}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec2 := httptest.NewRecorder()
		f.AnthropicHandler()(rec2, req)
		assert.Equal(t, http.StatusOK, rec2.Code)
		var body map[string]any
		assert.NoError(t, json.Unmarshal(rec.Body, &body))
		return body
	}

	assert.Equal(t, "claude-sonnet-4-6", send()["model"], "当前默认 mk-a → claude-sonnet-4-6")

	// 管理员把默认模型切到 mk-b：provider-default 下一轮必须动态跟随，不用重签 token。
	provider.DefaultModelKey = "mk-b"
	assert.Equal(t, "claude-sonnet-4-7", send()["model"], "默认切换后同一 token 必须解析到新默认")
}

// TestForwarder_FixedModelRoutesToSpecifiedModel 钉死 spec 决策 9：token 的可变路由目标
// 是 ProviderKey+ModelKey —— 主目标带具体 ModelKey（fixed-model）时，请求必须改写为
// 指定 Model 的 ModelID，而不是 Provider 当前默认模型。
func TestForwarder_FixedModelRoutesToSpecifiedModel(t *testing.T) {
	upstream, rec := newRecordingUpstream(t, `{"ok":"x"}`)
	provider := newAnthropicProvider("key-1", upstream.URL)
	provider.DefaultModelKey = "mk-a"
	lookup := newFakeLookup(provider)
	lookup.withModel(newModel("mk-a", "claude-sonnet-4-6"))
	lookup.withModel(newModel("mk-b", "claude-sonnet-4-7"))

	tokens := NewTokenRegistry()
	f := NewForwarder(tokens, lookup)
	be := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:             5,
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "key-1",
		},
	}
	// 主目标 = fixed-model（providerKey + modelKey），与 provider 默认模型（mk-a）不同。
	tok, err := tokens.Issue(be, "key-1", "mk-b", 0)
	assert.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"opus"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec2 := httptest.NewRecorder()
	f.AnthropicHandler()(rec2, req)
	assert.Equal(t, http.StatusOK, rec2.Code)

	var body map[string]any
	assert.NoError(t, json.Unmarshal(rec.Body, &body))
	assert.Equal(t, "claude-sonnet-4-7", body["model"], "fixed-model 必须路由到指定 ModelID，而不是默认模型")
}

func TestForwarder_AliasRoutingPicksTierProvider(t *testing.T) {
	// 主 provider 走 fallback；OPUS alias 路由到另一条 provider，确保用上 tier model。
	mainUpstream, mainRec := newRecordingUpstream(t, `{"ok":"main"}`)
	opusUpstream, opusRec := newRecordingUpstream(t, `{"ok":"opus"}`)
	defer mainUpstream.Close()
	defer opusUpstream.Close()

	tokens := NewTokenRegistry()
	main := newAnthropicProvider("key-1", mainUpstream.URL)
	opus := newAnthropicProvider("key-2", opusUpstream.URL)
	lookup := newFakeLookup(main, opus)
	lookup.withModel(newModel("mk-key-1-default", "claude-sonnet-fallback"))
	lookup.withModel(newModel("mk-key-2-default", "claude-opus-4-1"))
	f := NewForwarder(tokens, lookup)

	w := issueAndRequest(t, f.AnthropicHandler(), tokens,
		&engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:             5,
				Type:           string(engine_profile_entity.TypeClaudeCode),
				LLMProviderKey: "key-1",
				ModelRoutes:    `{"OPUS":{"providerKey":"key-2"}}`,
			},
		},
		"/v1/messages",
		`{"model":"opus","messages":[]}`,
	)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, testAPIKey("anthropic"), opusRec.Header.Get("x-api-key"))
	var body map[string]any
	assert.NoError(t, json.Unmarshal(opusRec.Body, &body))
	assert.Equal(t, "claude-opus-4-1", body["model"])
	// 主 provider 不应该被调到
	assert.Empty(t, mainRec.Path)
}

func TestForwarder_OpenAIResponses(t *testing.T) {
	assertOpenAIForwarded(t,
		newOpenAIResponseProvider("key-1", ""),
		[]*llm_provider_model_entity.LLMProviderModel{newModel("mk-key-1-default", "gpt-5-codex")},
		(*Forwarder).OpenAIResponsesHandler,
		6,
		"/v1/responses",
		`{"model":"gpt-5","input":"hi"}`,
		"resp",
	)
}

func TestForwarder_OpenAIChat(t *testing.T) {
	assertOpenAIForwarded(t,
		newOpenAIChatProvider("key-1", ""),
		[]*llm_provider_model_entity.LLMProviderModel{newModel("mk-key-1-default", "gpt-4o")},
		(*Forwarder).OpenAIChatHandler,
		7,
		"/v1/chat/completions",
		`{"model":"gpt-4o","messages":[]}`,
		"chat",
	)
}

// recordingTransport 是上游出口的替身：记下 forwarder 实际要打的完整 URL 并回 200，
// 不发生任何真实网络请求（默认上游是供应商公网端点）。
type recordingTransport struct {
	urls []string
}

func (rt *recordingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rt.urls = append(rt.urls, r.URL.String())
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
		Request:    r,
	}, nil
}

// TestForwarder_EmptyBaseURLForwardsToTypeDefault 钉死「Base URL 留空 = 走该类型默认端点」：
// 表单与服务端都允许空 base_url，网关必须与探测路径同一口径解析默认上游，而不是 500。
func TestForwarder_EmptyBaseURLForwardsToTypeDefault(t *testing.T) {
	cases := []struct {
		name     string
		provider *llm_provider_entity.LLMProvider
		handler  func(*Forwarder) http.HandlerFunc
		backend  engine_profile_entity.BackendType
		path     string
		want     string
	}{
		{"anthropic", newAnthropicProvider("key-1", ""), (*Forwarder).AnthropicHandler,
			engine_profile_entity.TypeClaudeCode, "/v1/messages", "https://api.anthropic.com/v1/messages"},
		{"openai responses", newOpenAIResponseProvider("key-1", "  "), (*Forwarder).OpenAIResponsesHandler,
			engine_profile_entity.TypeCodex, "/v1/responses", "https://api.openai.com/v1/responses"},
		{"openai chat", newOpenAIChatProvider("key-1", ""), (*Forwarder).OpenAIChatHandler,
			engine_profile_entity.TypeCodex, "/v1/chat/completions", "https://api.openai.com/v1/chat/completions"},
	}
	for _, tc := range cases {
		t.Run("Given a "+tc.name+" provider with an empty base URL, when a request is forwarded, then it goes to the type default", func(t *testing.T) {
			tokens := NewTokenRegistry()
			lookup := newFakeLookup(tc.provider).withModel(newModel("mk-key-1-default", "m-1"))
			transport := &recordingTransport{}
			f := NewForwarder(tokens, lookup)
			f.transport = transport

			w := issueAndRequest(t, tc.handler(f), tokens,
				&engine_profile_entity.Backend{
					EngineProfile: engine_profile_entity.EngineProfile{
						ID:             9,
						Type:           string(tc.backend),
						LLMProviderKey: "key-1",
					},
				},
				tc.path, `{"model":"x"}`,
			)

			assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Equal(t, []string{tc.want}, transport.urls)
		})
	}
}

func TestForwarder_RejectsProviderTypeMismatch(t *testing.T) {
	upstream, _ := newRecordingUpstream(t, `{}`)
	tokens := NewTokenRegistry()
	// /v1/messages handler 但 provider 是 openai-chat → 400
	lookup := newFakeLookup(newOpenAIChatProvider("key-1", upstream.URL))
	f := NewForwarder(tokens, lookup)

	w := issueAndRequest(t, f.AnthropicHandler(), tokens,
		&engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:             1,
				Type:           string(engine_profile_entity.TypeClaudeCode),
				LLMProviderKey: "key-1",
			},
		},
		"/v1/messages",
		`{"model":"opus"}`,
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	var body map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	assert.Contains(t, body["error"], "type mismatch")
}

// TestForwarder_SwitchedProviderRoutesSameTokenToNewUpstream 钉死会话切换供应商的转发
// 侧（规格「网关路由与子进程重启」）：token 字符串整段会话不变（它已烤进 CLI 子进程
// env），换供应商改的只是它的路由目标 —— 同一个 token 的下一条请求必须打到新供应商的
// BaseURL、带新供应商的 APIKey、body 的 model 改写成新供应商的默认模型。
func TestForwarder_SwitchedProviderRoutesSameTokenToNewUpstream(t *testing.T) {
	oldUpstream, oldRec := newRecordingUpstream(t, `{"ok":"old"}`)
	newUpstream, newRec := newRecordingUpstream(t, `{"ok":"new"}`)

	oldProvider := newAnthropicProvider("key-old", oldUpstream.URL)
	switched := newAnthropicProvider("key-new", newUpstream.URL)
	switched.APIKey = "k-switched"

	tokens := NewTokenRegistry()
	lookup := newFakeLookup(oldProvider, switched)
	lookup.withModel(newModel("mk-key-old-default", "claude-old"))
	lookup.withModel(newModel("mk-key-new-default", "claude-new"))
	f := NewForwarder(tokens, lookup)
	be := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:             5,
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "key-old",
		},
	}
	tok, err := tokens.Issue(be, "key-old", "", 0)
	assert.NoError(t, err)

	send := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/messages",
			strings.NewReader(`{"model":"whatever","messages":[]}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		f.AnthropicHandler()(rec, req)
		return rec
	}

	assert.Equal(t, http.StatusOK, send().Code)
	assert.Equal(t, "/v1/messages", oldRec.Path)

	prev, ok := tokens.SetTokenTarget(tok, "key-new", "")
	assert.True(t, ok)
	assert.Equal(t, "key-old", prev)

	assert.Equal(t, http.StatusOK, send().Code, "token 字符串没变，仍然有效")
	assert.Equal(t, "/v1/messages", newRec.Path, "切换后的请求打到新供应商")
	assert.Equal(t, "k-switched", newRec.Header.Get("x-api-key"), "用新供应商的 APIKey")
	var body map[string]any
	assert.NoError(t, json.Unmarshal(newRec.Body, &body))
	assert.Equal(t, "claude-new", body["model"], "model 改写成新供应商的默认模型")
}

// TestForwarder_SwitchedToMissingProviderKeeps502 切换目标在本机缺失/停用时，转发端点
// 维持既有的 502（规格「网关路由与子进程重启」）：不静默回落旧供应商 —— 那会让用户以为
// 换成功了、实际还在老那家上跑。
func TestForwarder_SwitchedToMissingProviderKeeps502(t *testing.T) {
	upstream, _ := newRecordingUpstream(t, `{"ok":"old"}`)
	tokens := NewTokenRegistry()
	f := NewForwarder(tokens, newFakeLookup(newAnthropicProvider("key-old", upstream.URL)))

	tok, err := tokens.Issue(
		&engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   5,
				Type: string(engine_profile_entity.TypeClaudeCode),
			},
		},
		"key-old", "", 0)
	assert.NoError(t, err)
	_, ok := tokens.SetTokenTarget(tok, "key-gone", "")
	assert.True(t, ok)

	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"x"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	f.AnthropicHandler()(rec, req)
	assert.Equal(t, http.StatusBadGateway, rec.Code)
}

func TestForwarder_MissingTokenReturns401(t *testing.T) {
	tokens := NewTokenRegistry()
	lookup := newFakeLookup()
	f := NewForwarder(tokens, lookup)

	req := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader([]byte(`{}`)))
	w := httptest.NewRecorder()
	f.AnthropicHandler()(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestForwarder_UnknownTokenReturns401(t *testing.T) {
	tokens := NewTokenRegistry()
	lookup := newFakeLookup()
	f := NewForwarder(tokens, lookup)

	req := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Authorization", "Bearer nope")
	w := httptest.NewRecorder()
	f.AnthropicHandler()(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// TestForwarder_ProviderDefaultMissingModelKeeps502 钉死决策 7 的网关侧：Provider 存在
// 但没有合法启用的默认模型（配置损坏）时转发端点 502，不静默把 alias 原样透传。
func TestForwarder_ProviderDefaultMissingModelKeeps502(t *testing.T) {
	upstream, _ := newRecordingUpstream(t, `{"ok":"x"}`)
	provider := newAnthropicProvider("key-1", upstream.URL)
	provider.DefaultModelKey = "mk-gone"
	tokens := NewTokenRegistry()
	f := NewForwarder(tokens, newFakeLookup(provider))

	tok, err := tokens.Issue(
		&engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:             5,
				Type:           string(engine_profile_entity.TypeClaudeCode),
				LLMProviderKey: "key-1",
			},
		},
		"key-1", "", 0)
	assert.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"opus"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	f.AnthropicHandler()(rec, req)
	assert.Equal(t, http.StatusBadGateway, rec.Code)
}

func TestBuildTargetURL(t *testing.T) {
	cases := []struct {
		name    string
		baseURL string
		path    string
		want    string
	}{
		{"plain host", "https://api.anthropic.com", "/v1/messages", "https://api.anthropic.com/v1/messages"},
		{"trailing slash", "https://api.anthropic.com/", "/v1/messages", "https://api.anthropic.com/v1/messages"},
		{"with /v1", "https://api.anthropic.com/v1", "/v1/messages", "https://api.anthropic.com/v1/messages"},
		{"with /v1/ trailing", "https://api.anthropic.com/v1/", "/v1/messages", "https://api.anthropic.com/v1/messages"},
		{"openai responses", "https://api.openai.com/v1", "/v1/responses", "https://api.openai.com/v1/responses"},
		{"openai chat", "https://api.openai.com", "/v1/chat/completions", "https://api.openai.com/v1/chat/completions"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, err := llmurl.Build(tc.baseURL, tc.path)
			assert.NoError(t, err)
			if assert.NotNil(t, u) {
				assert.Equal(t, tc.want, u.String())
			}
		})
	}
}

func TestBuildTargetURL_RejectsEmpty(t *testing.T) {
	_, err := llmurl.Build("", "/v1/messages")
	assert.Error(t, err)
}

func TestRewriteModelField(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		model    string
		wantJSON string
	}{
		{"sets model", `{"model":"opus","messages":[]}`, "claude-sonnet-4-6", `{"messages":[],"model":"claude-sonnet-4-6"}`},
		{"empty body passthrough", "", "x", ""},
		{"empty newModel passthrough", `{"model":"foo"}`, "", `{"model":"foo"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := parseRequestBody([]byte(tc.body)).withModel(tc.model)
			// 字段顺序 unstable，用解析后比较；空字符串走原样断言
			if tc.wantJSON == "" {
				assert.Empty(t, string(out))
				return
			}
			if tc.model == "" || tc.body == "" {
				assert.Equal(t, tc.wantJSON, string(out))
				return
			}
			var got, want map[string]any
			assert.NoError(t, json.Unmarshal(out, &got))
			assert.NoError(t, json.Unmarshal([]byte(tc.wantJSON), &want))
			assert.Equal(t, want, got)
		})
	}
}

// forwardedBody 把 body 经 Anthropic 转发一次,返回上游实际收到的字节。provider 当前默认模型的
// 执行 id 是 claude-sonnet-4-6。
func forwardedBody(t *testing.T, body string) []byte {
	t.Helper()
	upstream, rec := newRecordingUpstream(t, `{"ok":true}`)
	lookup := newFakeLookup(newAnthropicProvider("key-1", upstream.URL))
	lookup.withModel(newModel("mk-key-1-default", "claude-sonnet-4-6"))
	tokens := NewTokenRegistry()
	f := NewForwarder(tokens, lookup)
	w := issueAndRequest(t, f.AnthropicHandler(), tokens,
		&engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{
			ID: 5, Type: string(engine_profile_entity.TypeClaudeCode), LLMProviderKey: "key-1",
		}},
		"/v1/messages", body)
	if !assert.Equal(t, http.StatusOK, w.Code) {
		return nil
	}
	return rec.Body
}

// Given 请求体里有超出 float64 精度的整数、带小数点的浮点数和 HTML 字符,When 网关把 model 改写成
// 目标模型,Then 只有 model 变了,其它每个值都按原字节转发 —— 不被转成 float64 丢精度,
// 不被重排数字格式,也不被转义。
func TestForwarder_GivenNumbersAndText_WhenRewritingModel_ThenOtherValuesKeepTheirBytes(t *testing.T) {
	got := forwardedBody(t, `{"model":"opus","max_tokens":12345678901234567890,"temperature":1.0,`+
		`"metadata":{"n":1e3, "seed": 9007199254740993},"messages":[{"role":"user","content":"a<b>&c"}]}`)

	assert.Equal(t, `{"max_tokens":12345678901234567890,"messages":[{"role":"user","content":"a<b>&c"}],`+
		`"metadata":{"n":1e3, "seed": 9007199254740993},"model":"claude-sonnet-4-6","temperature":1.0}`, string(got))
}

// Given 请求体的 model 已经就是目标模型,When 转发,Then 上游收到的是原样字节(连空白都不动)。
func TestForwarder_GivenModelAlreadyTarget_WhenForwarding_ThenBodyIsUntouched(t *testing.T) {
	body := `{ "model": "claude-sonnet-4-6", "max_tokens": 12345678901234567890, "messages": [ ] }`

	assert.Equal(t, body, string(forwardedBody(t, body)))
}

// Given 各种不需要/不能改写 model 的请求体,When 转发,Then 按既有约定处理:缺 model 字段时补上,
// 非对象 / 非 JSON / 空体原样转发,model 不是字符串时照样改写成目标模型。
func TestForwarder_GivenEdgeBodies_WhenForwarding_ThenModelRewriteFollowsContract(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"缺 model 字段时补上", `{"messages":[],"stream":true}`, `{"messages":[],"model":"claude-sonnet-4-6","stream":true}`},
		{"非 JSON 原样转发", `not json`, `not json`},
		{"JSON 数组原样转发", `[{"model":"opus"}]`, `[{"model":"opus"}]`},
		{"空体原样转发", ``, ``},
		{"model 不是字符串时改写", `{"model":7,"x":1}`, `{"model":"claude-sonnet-4-6","x":1}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, string(forwardedBody(t, tc.body)))
		})
	}
}

// drainTransport 读完转发出去的请求体后回 200,不发生真实网络请求;基准用它只量网关自己的开销。
type drainTransport struct{}

func (drainTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
		Request:    r,
	}, nil
}

// conversationBody 造一个约 size 字节的 Claude Code 风格请求体:整段对话随每轮请求重发。
func conversationBody(model string, size int) string {
	var b strings.Builder
	b.WriteString(`{"model":"` + model + `","max_tokens":32000,"temperature":1.0,"stream":true,"messages":[`)
	for i := 0; b.Len() < size; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_%08d",`+
			`"content":"line %d: func handle(w http.ResponseWriter, r *http.Request) { if err != nil { return } } \\n"}]}`, i, i)
	}
	b.WriteString(`]}`)
	return b.String()
}

// BenchmarkForwarder_LargeBody 量一条约 2 MB 请求体经网关转发的开销:rewrite = model 需改写,
// unchanged = model 已是目标模型。
func BenchmarkForwarder_LargeBody(b *testing.B) {
	for _, bc := range []struct{ name, model string }{{"rewrite", "opus"}, {"unchanged", "claude-sonnet-4-6"}} {
		body := conversationBody(bc.model, 2<<20)
		b.Run(bc.name, func(b *testing.B) {
			lookup := newFakeLookup(newAnthropicProvider("key-1", "https://upstream.invalid"))
			lookup.withModel(newModel("mk-key-1-default", "claude-sonnet-4-6"))
			tokens := NewTokenRegistry()
			f := NewForwarder(tokens, lookup)
			f.transport = drainTransport{}
			be := &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{
				ID: 5, Type: string(engine_profile_entity.TypeClaudeCode), LLMProviderKey: "key-1",
			}}
			tok, err := tokens.Issue(be, "key-1", "", 0)
			if err != nil {
				b.Fatal(err)
			}
			h := f.AnthropicHandler()
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+tok)
				w := httptest.NewRecorder()
				h(w, req)
				if w.Code != http.StatusOK {
					b.Fatalf("status %d: %s", w.Code, w.Body.String())
				}
			}
		})
	}
}

func TestExtractBearerOrAPIKey(t *testing.T) {
	cases := []struct {
		name string
		set  map[string]string
		want string
	}{
		{"bearer", map[string]string{"Authorization": "Bearer tok123"}, "tok123"},
		{"plain auth", map[string]string{"Authorization": "tok"}, "tok"},
		{"x-api-key", map[string]string{"X-Api-Key": "abc"}, "abc"},
		{"none", map[string]string{}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			for k, v := range tc.set {
				req.Header.Set(k, v)
			}
			assert.Equal(t, tc.want, extractBearerOrAPIKey(req))
		})
	}
}

// ensure url package import isn't dropped if test set shrinks
var _ = url.Parse

// leaseUnavailableLookup 是一个账号供应商此刻拿不到凭据租约的 lookup(agentred 上 server
// 连不上、租约又过期了)。
type leaseUnavailableLookup struct{}

func (leaseUnavailableLookup) FindByKey(_ context.Context, key string) (*llm_provider_entity.LLMProvider, error) {
	return nil, fmt.Errorf("provider %q: %w", key, rpcerror.ErrProviderLeaseUnavailable)
}

// Given 一轮还在跑,网关转发时供应商的凭据租约拿不到,When CLI 发来请求,Then 网关不转发、
// 回 503 并说清是「凭据租约过期，账号服务器连不上」—— 不是笼统的 500「lookup provider」。
func TestForwarder_GivenNoLease_WhenForwarding_ThenAnswers503NamingTheLease(t *testing.T) {
	upstream, rec := newRecordingUpstream(t, `{"ok":true}`)
	_ = upstream
	tokens := NewTokenRegistry()
	f := NewForwarder(tokens, leaseUnavailableLookup{})
	be := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:             9,
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "pk-1",
		},
	}

	resp := issueAndRequest(t, f.AnthropicHandler(), tokens, be, "/v1/messages", `{"model":"x"}`)
	assert.Equal(t, http.StatusServiceUnavailable, resp.Code)
	assert.Contains(t, resp.Body.String(), rpcerror.ErrProviderLeaseUnavailable.Message)
	assert.Empty(t, rec.Path, "nothing reaches the upstream without a key")
}
