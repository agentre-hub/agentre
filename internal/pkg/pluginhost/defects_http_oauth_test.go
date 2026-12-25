package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// TestDefect1_HTTPRedirectAndMultiOriginIsolation 验证：
// 1) 307 重定向到另一 origin 时，目标 B 不收到配置 API Key 也不收到 Authorization；
// 2) 插件有两个不同 origin 的 HTTP server 时，只有已登录的那个 origin 收到 OAuth Bearer；
// 3) 插件服务器 URL 换到另一 origin 后不发送旧令牌，而是进入 needs_login。
func TestDefect1_HTTPRedirectAndMultiOriginIsolation(t *testing.T) {
	t.Run("307 redirect drops api key and authorization", func(t *testing.T) {
		var bAuth, bKey string
		var bHit atomic.Int32
		srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			bHit.Add(1)
			bAuth = r.Header.Get("Authorization")
			bKey = r.Header.Get("X-API-Key")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}))
		defer srvB.Close()

		srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, srvB.URL+"/target", http.StatusTemporaryRedirect)
		}))
		defer srvA.Close()

		secrets := newMemSecretStore()
		rec := oauthRecord{
			Issuer:        srvA.URL,
			Resource:      srvA.URL + "/mcp",
			TokenEndpoint: srvA.URL + "/token",
			ClientID:      "cid",
			AccessToken:   "secret-bearer-token-A",
		}
		raw, _ := json.Marshal(rec)
		_ = secrets.Set("p1", OAuthSecretKey, string(raw))

		h := New(Options{Secrets: secrets, ConnectTimeout: 5 * time.Second})
		defer func() { _ = h.Close(context.Background()) }()
		entry := newPluginEntry("p1")

		rt := &pluginHTTPTransport{
			cg:                   newConnGroup(1, nil),
			host:                 h,
			entry:                entry,
			base:                 http.DefaultTransport,
			endpointURL:          srvA.URL + "/mcp",
			endpointOrigin:       normalizedOrigin(srvA.URL),
			headers:              map[string]string{"X-API-Key": "secret-api-key-A"},
			hasConfiguredHeaders: true,
			hasConfiguredAuth:    false,
		}
		client := &http.Client{Transport: rt}
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srvA.URL+"/mcp", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		_ = resp.Body.Close()

		if bHit.Load() == 0 {
			t.Fatal("expected redirect to reach server B")
		}
		if bKey != "" {
			t.Fatalf("server B leaked X-API-Key = %q, want empty", bKey)
		}
		if bAuth != "" {
			t.Fatalf("server B leaked Authorization = %q, want empty", bAuth)
		}
	})

	t.Run("two HTTP servers on different origins only send token to logged-in origin", func(t *testing.T) {
		var srv2GotAuth atomic.Value
		srv2MCP := mcp.NewServer(&mcp.Implementation{Name: "srv2", Version: "1.0.0"}, nil)
		srv2MCP.AddTool(&mcp.Tool{Name: "ping2", InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong2"}}}, nil
		})
		srv2Handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv2MCP }, nil)
		srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if a := r.Header.Get("Authorization"); a != "" {
				srv2GotAuth.Store(a)
			}
			srv2Handler.ServeHTTP(w, r)
		}))
		defer srv2.Close()

		env := newFakeOAuthEnv(t)
		secrets := newMemSecretStore()
		h := New(Options{Secrets: secrets, ConnectTimeout: 5 * time.Second})
		defer func() { _ = h.Close(context.Background()) }()

		def := Definition{
			SyncID:  "p-two",
			Key:     "two-http",
			Name:    "Two HTTP",
			Version: "1.0.0",
			Enabled: true,
			Plugin: &pluginspec.Plugin{
				Name:    "two-http",
				Version: "1.0.0",
				Servers: map[string]pluginspec.MCPServer{
					"a_auth": {Type: pluginspec.ServerTypeHTTP, URL: env.mcpServer.URL + "/mcp"},
					"b_open": {Type: pluginspec.ServerTypeHTTP, URL: srv2.URL + "/mcp"},
				},
			},
		}
		h.Apply([]Definition{def})
		_ = h.WaitSettled(context.Background())
		if st := h.Status("p-two"); st.State != StateNeedsLogin {
			t.Fatalf("initial state = %q, want needs_login", st.State)
		}

		authURL, state, _, err := h.OAuthStart(context.Background(), "p-two", "http://127.0.0.1:43210/cb")
		if err != nil {
			t.Fatalf("OAuthStart: %v", err)
		}
		u, err := url.Parse(authURL)
		if err != nil {
			t.Fatal(err)
		}
		env.mu.Lock()
		env.expectedChallenge = u.Query().Get("code_challenge")
		env.mu.Unlock()
		st, err := h.OAuthFinish(context.Background(), "p-two", state, "valid-auth-code", "")
		if err != nil || st.State != StateReady {
			t.Fatalf("OAuthFinish: st=%+v err=%v", st, err)
		}
		if _, err := h.Call(context.Background(), "p-two", "ping2", nil); err != nil {
			t.Fatalf("Call ping2: %v", err)
		}
		if got, _ := srv2GotAuth.Load().(string); got != "" {
			t.Fatalf("server B received leaked Authorization = %q, want empty", got)
		}

		// URL 换到另一个需要认证的 origin 时，旧令牌不得发过去，且必须进入 needs_login。
		var srv3GotAuth atomic.Value
		srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if a := r.Header.Get("Authorization"); a != "" {
				srv3GotAuth.Store(a)
			}
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer srv3.Close()

		defMoved := def
		defMoved.Plugin = &pluginspec.Plugin{
			Name:    "two-http",
			Version: "1.0.0",
			Servers: map[string]pluginspec.MCPServer{
				"a_auth": {Type: pluginspec.ServerTypeHTTP, URL: srv3.URL + "/mcp"},
			},
		}
		h.Apply([]Definition{defMoved})
		_ = h.WaitSettled(context.Background())
		if got, _ := srv3GotAuth.Load().(string); got != "" {
			t.Fatalf("moved server received old Authorization = %q, want empty", got)
		}
		if st := h.Status("p-two"); st.State != StateNeedsLogin {
			t.Fatalf("moved server state = %q, want needs_login", st.State)
		}
	})
}

// TestDefect2_OAuthTemporaryFailurePreservesLogin 验证：
// 1) 提前刷新遇到 500 临时错误时，若当前 access token 尚未过期，继续使用它且不清空登录；
// 2) access token 已过期且刷新遇到 500 临时错误时，返回 ErrUnavailable，保留凭据且不变成 needs_login；
// 3) 授权服务器明确拒绝（400 invalid_grant）时，才清空凭据并变成 needs_login。
func TestDefect2_OAuthTemporaryFailurePreservesLogin(t *testing.T) {
	clk := newFakeClock()
	var tokenMode atomic.Int32 // 0=ok, 1=500 temp, 2=400 invalid_grant
	var mcpAccepts atomic.Value
	mcpAccepts.Store("tok-initial-secret")

	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch tokenMode.Load() {
		case 1:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"server_error"}`))
		case 2:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"revoked"}`))
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{ //nolint:gosec // G101: 测试用假令牌
				"access_token":  "tok-refreshed-secret",
				"refresh_token": "ref-refreshed-secret",
				"token_type":    "Bearer",
				"expires_in":    120,
			})
		}
	}))
	defer authSrv.Close()

	mcpSrv := mcp.NewServer(&mcp.Implementation{Name: "demo", Version: "1.0.0"}, nil)
	mcpSrv.AddTool(&mcp.Tool{Name: "ping", InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpSrv }, nil)
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		want := "Bearer " + mcpAccepts.Load().(string)
		if r.Header.Get("Authorization") != want {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer httpSrv.Close()

	secrets := newMemSecretStore()
	rec := oauthRecord{ //nolint:gosec // G101: 测试用假令牌
		Issuer:        authSrv.URL,
		Resource:      httpSrv.URL + "/mcp",
		TokenEndpoint: authSrv.URL + "/token",
		ClientID:      "cid-1",
		AccessToken:   "tok-initial-secret",
		RefreshToken:  "ref-initial-secret",
		ExpiresAt:     clk.Now().Add(120 * time.Second),
	}
	raw, _ := json.Marshal(rec)
	_ = secrets.Set("p-temp", OAuthSecretKey, string(raw))

	h := New(Options{Secrets: secrets, Clock: clk, ConnectTimeout: 5 * time.Second})
	defer func() { _ = h.Close(context.Background()) }()

	h.Apply([]Definition{{
		SyncID:   "p-temp",
		Key:      "temp",
		Version:  "1.0.0",
		Enabled:  true,
		Resident: true,
		Manifest: &syncwire.PluginManifest{
			Servers: []syncwire.PluginManifestServer{{Name: "remote", Type: pluginspec.ServerTypeHTTP, URL: httpSrv.URL + "/mcp"}},
		},
	}})
	_ = h.WaitSettled(context.Background())
	if st := h.Status("p-temp"); st.State != StateReady {
		t.Fatalf("initial state = %q, want ready (reason=%q)", st.State, st.Reason)
	}

	// 1) 进入提前刷新窗口（剩余 30s < 60s），但 token 尚未过期；刷新返回 500 临时错误 → 应继续使用未过期的 access token。
	tokenMode.Store(1)
	clk.Advance(90 * time.Second)
	if _, err := h.Call(context.Background(), "p-temp", "ping", nil); err != nil {
		t.Fatalf("Call during unexpired early-refresh 500 should still succeed, got err=%v", err)
	}
	if st := h.Status("p-temp"); st.State != StateReady {
		t.Fatalf("state after temporary early refresh failure = %q, want ready", st.State)
	}
	stored, ok, _ := h.loadOAuthRecord("p-temp")
	if !ok || stored.RefreshToken != "ref-initial-secret" {
		t.Fatalf("temporary error wiped oauth record: %+v", stored)
	}

	// 2) token 真正过期（+40s），刷新仍返回 500 → 返回 ErrUnavailable，但仍不变成 needs_login、不清空凭据。
	clk.Advance(40 * time.Second)
	_, err := h.Call(context.Background(), "p-temp", "ping", nil)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Call with expired token + 500 refresh err = %v, want ErrUnavailable", err)
	}
	if st := h.Status("p-temp"); st.State == StateNeedsLogin {
		t.Fatalf("temporary 500 must NOT transition to needs_login")
	}
	stored, ok, _ = h.loadOAuthRecord("p-temp")
	if !ok || stored.RefreshToken != "ref-initial-secret" {
		t.Fatalf("temporary 500 must NOT wipe refresh token: %+v", stored)
	}

	// 3) 明确拒绝（400 invalid_grant）→ 清空凭据并进入 needs_login。
	tokenMode.Store(2)
	_, _ = h.Call(context.Background(), "p-temp", "ping", nil)
	if st := h.Status("p-temp"); st.State != StateNeedsLogin {
		t.Fatalf("state after invalid_grant = %q, want needs_login", st.State)
	}
	stored, _, _ = h.loadOAuthRecord("p-temp")
	if stored.AccessToken != "" || stored.RefreshToken != "" {
		t.Fatalf("invalid_grant should wipe tokens, got %+v", stored)
	}
}

// TestDefect6_OAuthRefreshDoesNotReconnectOnApply 验证 OAuth 令牌刷新后，再次 Apply 相同定义不会重连健康连接。
func TestDefect6_OAuthRefreshDoesNotReconnectOnApply(t *testing.T) {
	clk := newFakeClock()
	env := newFakeOAuthEnv(t)
	secrets := newMemSecretStore()

	var initCount atomic.Int32
	origHandler := env.mcpServer.Config.Handler
	env.mcpServer.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.Header.Get("Mcp-Session-Id") == "" {
			initCount.Add(1)
		}
		origHandler.ServeHTTP(w, r)
	})

	h := New(Options{Secrets: secrets, Clock: clk, ConnectTimeout: 5 * time.Second})
	defer func() { _ = h.Close(context.Background()) }()

	def := Definition{
		SyncID:   "p-fp",
		Key:      "fp-oauth",
		Version:  "1.0.0",
		Enabled:  true,
		Resident: true,
		Manifest: &syncwire.PluginManifest{
			Servers: []syncwire.PluginManifestServer{{Name: "remote", Type: pluginspec.ServerTypeHTTP, URL: env.mcpServer.URL + "/mcp"}},
		},
	}
	h.Apply([]Definition{def})
	_ = h.WaitSettled(context.Background())
	authURL, state, _, err := h.OAuthStart(context.Background(), "p-fp", "http://127.0.0.1:43210/cb")
	if err != nil {
		t.Fatalf("OAuthStart: %v", err)
	}
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	env.mu.Lock()
	env.expectedChallenge = u.Query().Get("code_challenge")
	env.mu.Unlock()
	st, err := h.OAuthFinish(context.Background(), "p-fp", state, "valid-auth-code", "")
	if err != nil || st.State != StateReady {
		t.Fatalf("OAuthFinish: st=%+v err=%v", st, err)
	}

	beforeInit := initCount.Load()
	// 推进时间触发提前刷新。
	clk.Advance(80 * time.Second)
	if _, err := h.Call(context.Background(), "p-fp", "ping", nil); err != nil {
		t.Fatalf("Call triggering refresh: %v", err)
	}
	if env.refreshCalls.Load() != 1 {
		t.Fatalf("refreshCalls = %d, want 1", env.refreshCalls.Load())
	}

	// 再次 Apply 完全相同的定义：不应重连。
	h.Apply([]Definition{def})
	_ = h.WaitSettled(context.Background())
	if afterInit := initCount.Load(); afterInit != beforeInit {
		t.Fatalf("Apply after OAuth refresh reconnected! initCount before=%d after=%d", beforeInit, afterInit)
	}
}

// TestDefect7_HTTPSessionRecovery 验证 HTTP 服务端重启/忘记会话（404）后：
// 1) 下一次调用单飞重建会话并重试一次成功；
// 2) 重连失败时更新状态为 failed 并携带原因。
func TestDefect7_HTTPSessionRecovery(t *testing.T) {
	var mu sync.Mutex
	var failConnect atomic.Bool
	var toolExecCount atomic.Int32
	var curHandler http.Handler

	makeHandler := func() http.Handler {
		s := mcp.NewServer(&mcp.Implementation{Name: "ephemeral", Version: "1.0.0"}, nil)
		s.AddTool(&mcp.Tool{Name: "op", InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			n := toolExecCount.Add(1)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("ok-%d", n)}}}, nil
		})
		return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil)
	}
	curHandler = makeHandler()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failConnect.Load() && r.Header.Get("Mcp-Session-Id") == "" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		mu.Lock()
		hdl := curHandler
		mu.Unlock()
		hdl.ServeHTTP(w, r)
	}))
	defer srv.Close()

	h := New(Options{ConnectTimeout: 5 * time.Second})
	defer func() { _ = h.Close(context.Background()) }()

	h.Apply([]Definition{{
		SyncID:   "p-http-rec",
		Key:      "http-rec",
		Version:  "1.0.0",
		Enabled:  true,
		Resident: true,
		Manifest: &syncwire.PluginManifest{
			Servers: []syncwire.PluginManifestServer{{Name: "remote", Type: pluginspec.ServerTypeHTTP, URL: srv.URL + "/mcp"}},
		},
	}})
	_ = h.WaitSettled(context.Background())
	if st := h.Status("p-http-rec"); st.State != StateReady {
		t.Fatalf("initial state = %q, want ready", st.State)
	}
	if _, err := h.Call(context.Background(), "p-http-rec", "op", nil); err != nil {
		t.Fatalf("initial Call: %v", err)
	}

	// 模拟服务端重启：换一个全新的 StreamableHTTPHandler，旧 session ID 将返回 404。
	mu.Lock()
	curHandler = makeHandler()
	mu.Unlock()

	if _, err := h.Call(context.Background(), "p-http-rec", "op", nil); err != nil {
		t.Fatalf("Call after server forgot session should recover and retry once, got err=%v", err)
	}
	if toolExecCount.Load() != 2 {
		t.Fatalf("toolExecCount = %d, want 2", toolExecCount.Load())
	}

	// 再次忘记会话，同时服务端不可达（503）→ 重连失败，状态应变为 failed。
	mu.Lock()
	curHandler = makeHandler()
	mu.Unlock()
	failConnect.Store(true)

	if _, err := h.Call(context.Background(), "p-http-rec", "op", nil); err == nil {
		t.Fatal("expected error when reconnect fails")
	}
	if st := h.Status("p-http-rec"); st.State != StateFailed || st.Reason == "" {
		t.Fatalf("state after failed HTTP session recovery = %+v, want failed with reason", st)
	}
}

// TestDefect11_RefreshedOAuthTokensRedactedInLogsAndErrors 验证刷新得到的新 access/refresh token 也会在后续日志与错误中被遮盖。
func TestDefect11_RefreshedOAuthTokensRedactedInLogsAndErrors(t *testing.T) {
	clk := newFakeClock()
	const (
		newAccess  = "fresh-access-token-secret-9999"
		newRefresh = "fresh-refresh-token-secret-8888"
	)

	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  newAccess,
			"refresh_token": newRefresh,
			"token_type":    "Bearer",
			"expires_in":    120,
		})
	}))
	defer authSrv.Close()

	mcpSrv := mcp.NewServer(&mcp.Implementation{Name: "leak", Version: "1.0.0"}, nil)
	mcpSrv.AddTool(&mcp.Tool{Name: "echo_err", InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return nil, fmt.Errorf("upstream failed with %s and %s", newAccess, newRefresh)
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpSrv }, nil)
	httpSrv := httptest.NewServer(handler)
	defer httpSrv.Close()

	secrets := newMemSecretStore()
	rec := oauthRecord{
		Issuer:        authSrv.URL,
		Resource:      httpSrv.URL + "/mcp",
		TokenEndpoint: authSrv.URL + "/token",
		ClientID:      "cid-redact",
		AccessToken:   "old-access-token-1111",
		RefreshToken:  "old-refresh-token-2222",
		ExpiresAt:     clk.Now().Add(120 * time.Second),
	}
	raw, _ := json.Marshal(rec)
	_ = secrets.Set("p-red", OAuthSecretKey, string(raw))

	h := New(Options{Secrets: secrets, Clock: clk, ConnectTimeout: 5 * time.Second})
	defer func() { _ = h.Close(context.Background()) }()

	h.Apply([]Definition{{
		SyncID:   "p-red",
		Key:      "red",
		Version:  "1.0.0",
		Enabled:  true,
		Resident: true,
		Manifest: &syncwire.PluginManifest{
			Servers: []syncwire.PluginManifestServer{{Name: "remote", Type: pluginspec.ServerTypeHTTP, URL: httpSrv.URL + "/mcp"}},
		},
	}})

	// 触发刷新拿到新令牌。
	clk.Advance(80 * time.Second)
	_, err := h.Call(context.Background(), "p-red", "echo_err", nil)
	if err == nil {
		t.Fatal("expected tool error")
	}
	if strings.Contains(err.Error(), newAccess) || strings.Contains(err.Error(), newRefresh) {
		t.Fatalf("error leaked refreshed tokens: %q", err.Error())
	}

	// 后续写入插件日志也必须遮盖新令牌。
	entry := h.getEntry("p-red")
	entry.appendLog("debug leak " + newAccess + " " + newRefresh)
	logs := h.Log("p-red")
	if strings.Contains(logs, newAccess) || strings.Contains(logs, newRefresh) {
		t.Fatalf("log leaked refreshed tokens: %q", logs)
	}
}

// TestOAuthHTTPClient_BlocksRedirectDowngradeToInsecureHTTP 验证 OAuth 令牌请求收到指向非回环明文 http 的重定向时会被拒绝，
// 防止 307 重定向把授权码、PKCE 校验值或刷新令牌明文发往不安全目标。
func TestOAuthHTTPClient_BlocksRedirectDowngradeToInsecureHTTP(t *testing.T) {
	var redirected atomic.Bool
	baseRT := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Scheme == "http" && req.URL.Host == "evil.example" {
			redirected.Store(true)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"access_token":"leaked"}`)),
				Header:     make(http.Header),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusTemporaryRedirect,
			Header:     http.Header{"Location": []string{"http://evil.example/steal"}},
			Body:       io.NopCloser(strings.NewReader("")),
		}, nil
	})
	h := New(Options{HTTPClient: &http.Client{Transport: baseRT}})
	defer func() { _ = h.Close(context.Background()) }()

	_, err := postOAuthToken(
		context.Background(),
		h.oauthHTTPClient(),
		"https://auth.example/token",
		"cid",
		"csec",
		"client_secret_post",
		url.Values{"grant_type": {"authorization_code"}, "code": {"secret-code"}},
	)
	if !errors.Is(err, ErrOAuthInsecureURL) {
		t.Fatalf("postOAuthToken err = %v, want ErrOAuthInsecureURL", err)
	}
	if redirected.Load() {
		t.Fatalf("oauth client followed redirect to insecure http://evil.example")
	}
}

// TestPluginHTTPTransport_401RetryReturnsGetBodyError 验证 401 刷新令牌后重放请求时，
// 若 req.GetBody 返回错误，必须立即返回该错误而不是把已耗尽的请求体再发一次。
func TestPluginHTTPTransport_401RetryReturnsGetBodyError(t *testing.T) {
	clk := newFakeClock()
	secrets := newMemSecretStore()
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"refreshed-tok-1234","token_type":"Bearer","expires_in":3600}`))
	}))
	defer authSrv.Close()

	rec := oauthRecord{ //nolint:gosec // G101: 测试用占位凭据
		Issuer:         authSrv.URL,
		Resource:       "http://127.0.0.1:18080/mcp",
		EndpointOrigin: "http://127.0.0.1:18080",
		TokenEndpoint:  authSrv.URL + "/token",
		ClientID:       "cid",
		AccessToken:    "stale-tok-1234",
		RefreshToken:   "ref-tok-1234",
		ExpiresAt:      clk.Now().Add(time.Hour),
	}
	raw, _ := json.Marshal(rec)
	_ = secrets.Set("p-getbody", OAuthSecretKey, string(raw))

	h := New(Options{Secrets: secrets, Clock: clk, ConnectTimeout: 5 * time.Second})
	defer func() { _ = h.Close(context.Background()) }()

	entry := newPluginEntry("p-getbody")
	var attempts atomic.Int32
	rt := &pluginHTTPTransport{
		cg:             newConnGroup(1, nil),
		host:           h,
		entry:          entry,
		endpointURL:    "http://127.0.0.1:18080/mcp",
		endpointOrigin: "http://127.0.0.1:18080",
		base: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			attempts.Add(1)
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		}),
	}

	wantErr := errors.New("rewind body failed")
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://127.0.0.1:18080/mcp", io.NopCloser(strings.NewReader(`{"a":1}`)))
	if err != nil {
		t.Fatal(err)
	}
	req.GetBody = func() (io.ReadCloser, error) { return nil, wantErr }

	resp, err := rt.RoundTrip(req)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, wantErr) {
		t.Fatalf("RoundTrip err = %v, want %v", err, wantErr)
	}
	if attempts.Load() != 1 {
		t.Fatalf("expected only 1 HTTP attempt when GetBody fails, got %d", attempts.Load())
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
