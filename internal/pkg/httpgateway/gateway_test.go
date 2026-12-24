package httpgateway

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
)

func TestGateway_StartStopRoundTrip(t *testing.T) {
	g := New("127.0.0.1", 0, newFakeLookup())
	assert.Equal(t, stateStopped, g.Status().State)

	assert.NoError(t, g.Start(context.Background()))
	st := g.Status()
	assert.Equal(t, stateRunning, st.State)
	assert.NotEmpty(t, st.URL)
	assert.Contains(t, st.Routes, RouteAnthropic)
	assert.Contains(t, st.Routes, RouteOpenAIResponses)

	assert.NoError(t, g.Stop(context.Background()))
	assert.Equal(t, stateStopped, g.Status().State)
}

func TestGateway_StartSoftFailWhenPortTaken(t *testing.T) {
	// 先占一个端口
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	assert.NoError(t, err)
	defer func() { _ = ln.Close() }()
	port := ln.Addr().(*net.TCPAddr).Port

	g := New("127.0.0.1", port, newFakeLookup())
	assert.NoError(t, g.Start(context.Background()), "Start 不应返 error，只把 state 设 stopped")
	st := g.Status()
	assert.Equal(t, stateStopped, st.State)
	assert.NotEmpty(t, st.Reason)
	assert.Empty(t, st.URL)
}

func TestGateway_RestartSucceedsWithNewPort(t *testing.T) {
	g := New("127.0.0.1", 0, newFakeLookup())
	assert.NoError(t, g.Start(context.Background()))
	oldURL := g.URL()

	g.ApplyAddr("127.0.0.1", 0) // 随机一个新端口
	assert.NoError(t, g.Restart(context.Background()))

	newURL := g.URL()
	assert.NotEmpty(t, newURL)
	assert.NotEqual(t, oldURL, newURL, "Restart 应该拿到不同端口")
	assert.Equal(t, stateRunning, g.Status().State)
	assert.NoError(t, g.Stop(context.Background()))
}

func TestGateway_RestartFailureKeepsOldListener(t *testing.T) {
	g := New("127.0.0.1", 0, newFakeLookup())
	assert.NoError(t, g.Start(context.Background()))
	oldURL := g.URL()

	// 占用一个端口当作 Restart 目标
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	assert.NoError(t, err)
	defer func() { _ = blocker.Close() }()
	blocked := blocker.Addr().(*net.TCPAddr).Port

	g.ApplyAddr("127.0.0.1", blocked)
	err = g.Restart(context.Background())
	assert.Error(t, err)
	// 旧 listener 仍然 running
	assert.Equal(t, stateRunning, g.Status().State)
	assert.Equal(t, oldURL, g.URL(), "Restart 失败时旧 URL 不变")

	assert.NoError(t, g.Stop(context.Background()))
}

func TestGateway_TokenLifecycle(t *testing.T) {
	g := New("127.0.0.1", 0, newFakeLookup())
	// State=stopped 时 IssueToken 直接拒绝
	_, err := g.IssueToken(context.Background(),
		&engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:             1,
				LLMProviderKey: "key-1",
			},
		}, time.Minute)
	assert.ErrorIs(t, err, errGatewayNotRunning)

	assert.NoError(t, g.Start(context.Background()))
	tok, err := g.IssueToken(context.Background(),
		&engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:             1,
				LLMProviderKey: "key-1",
			},
		}, time.Minute)
	assert.NoError(t, err)
	assert.NotEmpty(t, tok)
	assert.Equal(t, 1, g.tokens.size())

	g.RevokeToken(tok)
	assert.Equal(t, 0, g.tokens.size())
	assert.NoError(t, g.Stop(context.Background()))
}

// TestGateway_IssueTokenForAndSetTokenTarget 钉死 Gateway 这层的会话 ModelTarget 路由口
// （决策 3/9）：签发按传入的 effective ProviderKey+ModelKey、切换只改路由不换 token 字符串；
// gateway 没跑时 IssueTokenFor 与 IssueToken 一样软失败。
func TestGateway_IssueTokenForAndSetTokenTarget(t *testing.T) {
	g := New("127.0.0.1", 0, newFakeLookup())
	be := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:             1,
			LLMProviderKey: "agent-bound",
		},
	}

	_, err := g.IssueTokenFor(context.Background(), be, "session-picked", "", 0)
	assert.ErrorIs(t, err, errGatewayNotRunning)

	assert.NoError(t, g.Start(context.Background()))
	defer func() { _ = g.Stop(context.Background()) }()

	tok, err := g.IssueTokenFor(context.Background(), be, "session-picked", "", 0)
	assert.NoError(t, err)
	entry, ok := g.tokens.Resolve(tok)
	if assert.True(t, ok) {
		assert.Equal(t, "session-picked", entry.Main.ProviderKey)
		assert.Equal(t, "", entry.Main.ModelKey)
	}

	prev, ok := g.SetTokenTarget(tok, "switched", "fixed-mk")
	assert.True(t, ok)
	assert.Equal(t, "session-picked", prev)
	assert.Equal(t, 1, g.tokens.size(), "切换不得多签一条 token")
	entry, _ = g.tokens.Resolve(tok)
	assert.Equal(t, "switched", entry.Main.ProviderKey)
	assert.Equal(t, "fixed-mk", entry.Main.ModelKey)

	_, ok = g.SetTokenTarget("never-issued", "switched", "")
	assert.False(t, ok)
}

func TestGateway_BaseURL(t *testing.T) {
	// 未启动时 BaseURL 为空。
	g := New("127.0.0.1", 0, newFakeLookup())
	assert.Empty(t, g.URL())

	// 启动后 BaseURL 非空且带 http:// 前缀。
	assert.NoError(t, g.Start(context.Background()))
	defer func() { _ = g.Stop(context.Background()) }()
	base := g.URL()
	assert.NotEmpty(t, base)
	assert.True(t, strings.HasPrefix(base, "http://"), "BaseURL 应以 http:// 开头: %s", base)
}

func TestGateway_RegisterMCP(t *testing.T) {
	g := New("127.0.0.1", 0, newFakeLookup())
	assert.NoError(t, g.Start(context.Background()))
	defer func() { _ = g.Stop(context.Background()) }()

	hit := make(chan string, 1)
	g.RegisterMCP("/mcp/echo/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit <- r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))

	// 命中
	resp, err := http.Get(g.URL() + "/mcp/echo/foo")
	assert.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	select {
	case got := <-hit:
		assert.Equal(t, "/mcp/echo/foo", got)
	case <-time.After(time.Second):
		t.Fatal("mcp handler 未被调用")
	}

	// 未注册 prefix 返 404
	resp, err = http.Get(g.URL() + "/mcp/unknown/x")
	assert.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

// Given 一条请求正停在某个 MCP handler 里(streamable HTTP 的 SSE 长连接会一直挂着),
// When 另一个 MCP 服务注册自己的前缀,Then 注册立即返回、新前缀马上可用 —— 不被那条
// 长请求挡到它结束为止。
func TestGateway_GivenMCPRequestInFlight_WhenRegisteringAnotherMCP_ThenItReturnsPromptly(t *testing.T) {
	g := New("127.0.0.1", 0, newFakeLookup())
	entered := make(chan struct{})
	release := make(chan struct{})
	g.RegisterMCP("/mcp/stream/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		w.WriteHeader(http.StatusOK)
	}))

	served := make(chan struct{})
	go func() {
		defer close(served)
		g.serveMCP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/mcp/stream/sse", nil))
	}()
	defer func() {
		close(release)
		<-served
	}()
	<-entered

	registered := make(chan struct{})
	go func() {
		defer close(registered)
		g.RegisterMCP("/mcp/other/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusAccepted)
		}))
	}()
	select {
	case <-registered:
	case <-time.After(2 * time.Second):
		t.Fatal("RegisterMCP 被进行中的 MCP 请求挡住了")
	}

	rec := httptest.NewRecorder()
	g.serveMCP(rec, httptest.NewRequest(http.MethodPost, "/mcp/other/x", nil))
	assert.Equal(t, http.StatusAccepted, rec.Code)
}

func TestGateway_RegisterMCPIgnoresBadPrefix(t *testing.T) {
	g := New("127.0.0.1", 0, newFakeLookup())
	g.RegisterMCP("/wrong/", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	assert.Equal(t, 0, len(g.mcps))
}

func TestGateway_RegisterControl(t *testing.T) {
	g := New("127.0.0.1", 0, newFakeLookup())
	assert.NoError(t, g.Start(context.Background()))
	defer func() { _ = g.Stop(context.Background()) }()

	// 未注册控制 handler 时 /ctl/* 返 404（gateway 起来了但外部控制未装配）。
	resp, err := http.Get(g.URL() + "/ctl/v1/agents")
	assert.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)

	hit := make(chan string, 1)
	g.RegisterControl(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit <- r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))

	// 命中：/ctl/* 全部转给控制 handler，路径原样透传。
	resp, err = http.Get(g.URL() + "/ctl/v1/agents")
	assert.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	select {
	case got := <-hit:
		assert.Equal(t, "/ctl/v1/agents", got)
	case <-time.After(time.Second):
		t.Fatal("control handler 未被调用")
	}
}

func TestGateway_ServesAnthropicRouteEndToEnd(t *testing.T) {
	upstream, rec := newRecordingUpstream(t, `{"id":"msg_x"}`)
	lookup := newFakeLookup(newAnthropicProvider("key-1", upstream.URL))
	lookup.withModel(newModel("mk-key-1-default", "claude-sonnet-4-6"))

	g := New("127.0.0.1", 0, lookup)
	assert.NoError(t, g.Start(context.Background()))
	defer func() { _ = g.Stop(context.Background()) }()

	tok, err := g.IssueToken(context.Background(),
		&engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:             1,
				Type:           string(engine_profile_entity.TypeClaudeCode),
				LLMProviderKey: "key-1",
			},
		},
		time.Minute,
	)
	assert.NoError(t, err)

	req, _ := http.NewRequest(http.MethodPost, g.URL()+RouteAnthropic, strings.NewReader(`{"model":"opus","messages":[]}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	assert.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, RouteAnthropic, rec.Path)
	assert.Equal(t, testAPIKey("anthropic"), rec.Header.Get("x-api-key"))
}

// 确保 httptest import 没被无用警告掉
var _ = httptest.NewRecorder

func TestServeHookInbox(t *testing.T) {
	g := New("127.0.0.1", 0, newFakeLookup())
	backend := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:             1,
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "key-99",
		},
	}
	tok, err := g.tokens.Issue(backend, backend.LLMProviderKey, "", time.Minute)
	assert.NoError(t, err)

	t.Run("missing token → 401", func(t *testing.T) {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/hook/v1/inbox?session_id=abc", nil)
		g.serveHookInbox(rr, req)
		assert.Equal(t, http.StatusUnauthorized, rr.Code)
	})

	t.Run("invalid token → 401", func(t *testing.T) {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/hook/v1/inbox?session_id=abc", nil)
		req.Header.Set("Authorization", "Bearer notvalid")
		g.serveHookInbox(rr, req)
		assert.Equal(t, http.StatusUnauthorized, rr.Code)
	})

	t.Run("non-GET → 405", func(t *testing.T) {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/hook/v1/inbox?session_id=abc", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		g.serveHookInbox(rr, req)
		assert.Equal(t, http.StatusMethodNotAllowed, rr.Code)
	})

	t.Run("missing session_id → 400", func(t *testing.T) {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/hook/v1/inbox", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		g.serveHookInbox(rr, req)
		assert.Equal(t, http.StatusBadRequest, rr.Code)
	})
}

// TestServeHookInbox_RecordsToolLocation 钉死 hook 的位置上报(spec 识别信号:PostToolUse hook
// 输入的 cwd 覆盖 Bash `cd`)。已装的旧 agrctl 用裸会话号来问收件箱,并把应答里的消息注入给模型:
// 应答的形状不变,消息恒为空。
func TestServeHookInbox_RecordsToolLocation(t *testing.T) {
	g := New("127.0.0.1", 0, newFakeLookup())
	backend := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:             1,
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "key-99",
		},
	}
	tok, err := g.tokens.Issue(backend, backend.LLMProviderKey, "", time.Minute)
	assert.NoError(t, err)
	for name, tc := range map[string]struct {
		query string
		want  *HookLocation
	}{
		"current agrctl":           {"session_id=location:abc&tool_use_id=toolu_1&cwd=%2Frepo%2Fsub", &HookLocation{Cwd: "/repo/sub"}},
		"older agrctl":             {"session_id=abc&tool_use_id=toolu_1&cwd=%2Frepo%2Fsub", &HookLocation{Cwd: "/repo/sub"}},
		"a subagent":               {"session_id=abc&tool_use_id=toolu_1&cwd=%2Frepo%2Fwt&agent_id=a1", &HookLocation{Cwd: "/repo/wt", AgentID: "a1"}},
		"an old CLI without a cwd": {"session_id=abc&tool_use_id=toolu_1", nil},
	} {
		t.Run(name, func(t *testing.T) {
			rr := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/hook/v1/inbox?"+tc.query, nil)
			req.Header.Set("Authorization", "Bearer "+tok)
			g.serveHookInbox(rr, req)
			assert.Equal(t, http.StatusOK, rr.Code)
			assert.JSONEq(t, `{"messages":[]}`, rr.Body.String())
			loc, ok := g.HookLocations().Take("toolu_1")
			assert.Equal(t, tc.want != nil, ok)
			if tc.want != nil {
				assert.Equal(t, *tc.want, loc)
			}
		})
	}
	t.Run("closing the session drops what the current agrctl reported", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/hook/v1/inbox?session_id=location:abc&tool_use_id=toolu_9&cwd=%2Fr", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		g.serveHookInbox(httptest.NewRecorder(), req)
		g.HookLocations().Forget("abc")
		_, ok := g.HookLocations().Take("toolu_9")
		assert.False(t, ok)
	})
}

func TestHookLocations_ForgetDropsTheSessionsRecords(t *testing.T) {
	h := NewHookLocations()
	h.Record("s1", "t1", "/a", "")
	h.Record("s2", "t2", "/b", "")
	h.Record("s1", "", "/c", "") // no tool id → ignored
	h.Record("s1", "t3", "", "") // no cwd → ignored
	h.Forget("s1")
	_, ok := h.Take("t1")
	assert.False(t, ok)
	loc, ok := h.Take("t2")
	assert.True(t, ok)
	assert.Equal(t, "/b", loc.Cwd)
	_, ok = h.Take("t3")
	assert.False(t, ok)
}
