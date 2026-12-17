package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// fakeOAuthEnv 模拟完整的 MCP 2025-11-25 授权服务 + 受保护的 Streamable HTTP MCP 服务。
type fakeOAuthEnv struct {
	mu sync.Mutex

	authServer *httptest.Server
	mcpServer  *httptest.Server

	useOIDCOnly     bool
	noDCR           bool
	failRefresh     bool
	omitWWWMetaHint bool
	customMetaURL   string // 用于测试非 HTTPS 元数据地址拦截
	customIssuerURL string // 用于测试 PRM 返回非 HTTPS issuer 拦截

	registeredClientID string
	expectedChallenge  string
	expectedResource   string
	validAccessToken   string
	validRefreshToken  string
	tokenTTLSeconds    int
	refreshCalls       atomic.Int32
	dcrCalls           atomic.Int32
	tokenCounter       int
}

func newFakeOAuthEnv(t *testing.T, opts ...func(*fakeOAuthEnv)) *fakeOAuthEnv {
	t.Helper()
	e := &fakeOAuthEnv{
		validAccessToken:  "access-token-initial-secret",
		validRefreshToken: "refresh-token-initial-secret",
		tokenTTLSeconds:   120,
	}
	for _, fn := range opts {
		fn(e)
	}

	authMux := http.NewServeMux()
	authMux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		if e.useOIDCOnly {
			http.NotFound(w, r)
			return
		}
		e.writeAuthMeta(w)
	})
	authMux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		e.writeAuthMeta(w)
	})
	authMux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			RedirectURIs []string `json:"redirect_uris"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		e.dcrCalls.Add(1)
		e.mu.Lock()
		e.registeredClientID = "dcr-client-123"
		e.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"client_id":                  "dcr-client-123",
			"redirect_uris":              req.RedirectURIs,
			"token_endpoint_auth_method": "none",
		})
	})
	authMux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		grant := r.FormValue("grant_type")
		e.mu.Lock()
		defer e.mu.Unlock()

		switch grant {
		case "authorization_code":
			if r.FormValue("client_id") != e.registeredClientID {
				http.Error(w, `{"error":"invalid_client"}`, http.StatusBadRequest)
				return
			}
			if r.FormValue("code") != "valid-auth-code" {
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
			// 校验 PKCE S256。
			verifier := r.FormValue("code_verifier")
			sum := sha256.Sum256([]byte(verifier))
			gotChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
			if verifier == "" || gotChallenge != e.expectedChallenge {
				http.Error(w, `{"error":"invalid_grant","error_description":"pkce mismatch"}`, http.StatusBadRequest)
				return
			}
			// 校验 RFC 8707 resource。
			if r.FormValue("resource") != e.expectedResource {
				http.Error(w, `{"error":"invalid_target","error_description":"resource mismatch"}`, http.StatusBadRequest)
				return
			}
			e.tokenCounter++
			e.validAccessToken = fmt.Sprintf("access-secret-tok-%d", e.tokenCounter)
			e.validRefreshToken = fmt.Sprintf("refresh-secret-tok-%d", e.tokenCounter)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  e.validAccessToken,
				"token_type":    "Bearer",
				"expires_in":    e.tokenTTLSeconds,
				"refresh_token": e.validRefreshToken,
			})
		case "refresh_token":
			e.refreshCalls.Add(1)
			if e.failRefresh || r.FormValue("refresh_token") != e.validRefreshToken {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error":             "invalid_grant",
					"error_description": "refresh token revoked",
				})
				return
			}
			if r.FormValue("resource") != e.expectedResource {
				http.Error(w, `{"error":"invalid_target"}`, http.StatusBadRequest)
				return
			}
			e.tokenCounter++
			e.validAccessToken = fmt.Sprintf("refreshed-access-tok-%d", e.tokenCounter)
			e.validRefreshToken = fmt.Sprintf("refreshed-refresh-tok-%d", e.tokenCounter)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  e.validAccessToken,
				"token_type":    "Bearer",
				"expires_in":    e.tokenTTLSeconds,
				"refresh_token": e.validRefreshToken,
			})
		default:
			http.Error(w, `{"error":"unsupported_grant_type"}`, http.StatusBadRequest)
		}
	})
	e.authServer = httptest.NewServer(authMux)
	t.Cleanup(e.authServer.Close)

	mcpHandler := newTestStreamableMCPHandler(t, nil)
	mcpMux := http.NewServeMux()
	mcpMux.HandleFunc("/.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, _ *http.Request) {
		asURL := e.authServer.URL
		if e.customIssuerURL != "" {
			asURL = e.customIssuerURL
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"resource":              e.mcpServer.URL + "/mcp",
			"authorization_servers": []string{asURL},
			"scopes_supported":      []string{"mcp:read"},
		})
	})
	mcpMux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		want := "Bearer " + e.validAccessToken
		metaURL := e.customMetaURL
		if metaURL == "" {
			metaURL = e.mcpServer.URL + "/.well-known/oauth-protected-resource/mcp"
		}
		omitHint := e.omitWWWMetaHint
		e.mu.Unlock()

		if r.Header.Get("Authorization") != want {
			if omitHint {
				w.Header().Set("WWW-Authenticate", `Bearer realm="mcp"`)
			} else {
				w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s", scope="mcp:read"`, metaURL))
			}
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mcpHandler.ServeHTTP(w, r)
	})
	e.mcpServer = httptest.NewServer(mcpMux)
	t.Cleanup(e.mcpServer.Close)
	e.expectedResource = e.mcpServer.URL + "/mcp"
	return e
}

func (e *fakeOAuthEnv) writeAuthMeta(w http.ResponseWriter) {
	meta := map[string]any{
		"issuer":                           e.authServer.URL,
		"authorization_endpoint":           e.authServer.URL + "/authorize",
		"token_endpoint":                   e.authServer.URL + "/token",
		"jwks_uri":                         e.authServer.URL + "/jwks",
		"response_types_supported":         []string{"code"},
		"code_challenge_methods_supported": []string{"S256"},
	}
	if !e.noDCR {
		meta["registration_endpoint"] = e.authServer.URL + "/register"
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(meta)
}

func TestHost_OAuthFullFlowSingleFlightRefreshAndFailure(t *testing.T) {
	t.Run("Given OAuth-protected MCP server When OAuthStart and OAuthFinish run Then PKCE+resource+DCR succeed, tokens persist in _oauth, and concurrent refresh is single-flight", func(t *testing.T) {
		env := newFakeOAuthEnv(t)
		clk := newFakeClock()
		secrets := newMemSecretStore()

		h := New(Options{
			Secrets:    secrets,
			Clock:      clk,
			HTTPClient: env.mcpServer.Client(),
		})
		defer func() { _ = h.Close(context.Background()) }()

		applyAndWait(t, h, []Definition{{
			SyncID:   "p-oauth",
			Key:      "linear",
			Name:     "Linear",
			Version:  "1.0.0",
			Enabled:  true,
			Resident: true,
			Manifest: &syncwire.PluginManifest{
				Servers: []syncwire.PluginManifestServer{
					{Name: "remote", Type: pluginspec.ServerTypeHTTP, URL: env.mcpServer.URL + "/mcp"},
				},
			},
		}})

		if st := h.Status("p-oauth"); st.State != StateNeedsLogin {
			t.Fatalf("initial State = %q, want needs_login (reason=%q)", st.State, st.Reason)
		}

		// 启动 OAuth：检查 authorizeURL 的 PKCE S256、resource 与 10 分钟过期。
		ctx := context.Background()
		authURL, state, expiresAt, err := h.OAuthStart(ctx, "p-oauth", "http://127.0.0.1:41234/callback")
		if err != nil {
			t.Fatalf("OAuthStart: %v", err)
		}
		if state == "" {
			t.Fatal("expected non-empty OAuth state")
		}
		if gotTTL := expiresAt.Sub(clk.Now()); gotTTL != 10*time.Minute {
			t.Fatalf("expiresAt TTL = %v, want 10m", gotTTL)
		}
		parsed, err := url.Parse(authURL)
		if err != nil {
			t.Fatalf("parse authURL: %v", err)
		}
		q := parsed.Query()
		if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
			t.Fatalf("missing PKCE S256 params: %v", q)
		}
		if q.Get("resource") != env.mcpServer.URL+"/mcp" {
			t.Fatalf("resource = %q, want %q", q.Get("resource"), env.mcpServer.URL+"/mcp")
		}
		if q.Get("state") != state {
			t.Fatalf("state mismatch: query=%q ret=%q", q.Get("state"), state)
		}
		env.mu.Lock()
		env.expectedChallenge = q.Get("code_challenge")
		env.mu.Unlock()

		// 完成 OAuth 换取令牌并自动重连。
		st, err := h.OAuthFinish(ctx, "p-oauth", state, "valid-auth-code", "")
		if err != nil {
			t.Fatalf("OAuthFinish: %v", err)
		}
		if st.State != StateReady || len(st.Tools) != 1 || st.Tools[0].Name != "ping" {
			t.Fatalf("post-OAuth status = %+v, want ready with ping tool", st)
		}

		// 校验令牌与注册信息已落进 SecretStore["_oauth"] JSON。
		rawStored, ok, err := secrets.Get("p-oauth", OAuthSecretKey)
		if err != nil || !ok || !strings.Contains(rawStored, "dcr-client-123") || !strings.Contains(rawStored, "access-secret-tok-1") {
			t.Fatalf("unexpected stored _oauth secret: ok=%v err=%v raw=%q", ok, err, rawStored)
		}

		// 推进时钟接近过期（TTL=120s，推进 90s 进入提前刷新窗口），并发 8 次调用只应触发 1 次刷新。
		clk.Advance(90 * time.Second)
		const n = 8
		var wg sync.WaitGroup
		callErrs := make([]error, n)
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				_, callErrs[idx] = h.Call(ctx, "p-oauth", "ping", nil)
			}(i)
		}
		wg.Wait()
		for i, ce := range callErrs {
			if ce != nil {
				t.Fatalf("concurrent call %d after refresh failed: %v", i, ce)
			}
		}
		if got := env.refreshCalls.Load(); got != 1 {
			t.Fatalf("refreshCalls = %d, want 1 (single-flight)", got)
		}

		// 模拟刷新失败：推进时钟触发刷新后应转回 needs_login 且错误不含令牌。
		env.mu.Lock()
		env.failRefresh = true
		oldTok := env.validAccessToken
		oldRef := env.validRefreshToken
		env.mu.Unlock()

		clk.Advance(90 * time.Second)
		_, err = h.Call(ctx, "p-oauth", "ping", nil)
		if err == nil {
			t.Fatal("expected Call to fail when token refresh fails")
		}
		if strings.Contains(err.Error(), oldTok) || strings.Contains(err.Error(), oldRef) {
			t.Fatalf("token leaked into error: %v", err)
		}
		if st := h.Status("p-oauth"); st.State != StateNeedsLogin {
			t.Fatalf("State after refresh failure = %q, want needs_login", st.State)
		}
	})

	t.Run("Given OIDC-only auth server When OAuthStart runs Then it falls back to openid-configuration", func(t *testing.T) {
		env := newFakeOAuthEnv(t, func(e *fakeOAuthEnv) { e.useOIDCOnly = true })
		h := New(Options{Secrets: newMemSecretStore(), HTTPClient: env.mcpServer.Client()})
		defer func() { _ = h.Close(context.Background()) }()

		applyAndWait(t, h, []Definition{{
			SyncID:  "p-oidc",
			Key:     "oidc",
			Name:    "OIDC",
			Version: "1.0.0",
			Enabled: true,
			Manifest: &syncwire.PluginManifest{
				Servers: []syncwire.PluginManifestServer{
					{Name: "remote", Type: pluginspec.ServerTypeHTTP, URL: env.mcpServer.URL + "/mcp"},
				},
			},
		}})

		authURL, _, _, err := h.OAuthStart(context.Background(), "p-oidc", "http://127.0.0.1:41234/cb")
		if err != nil {
			t.Fatalf("OAuthStart OIDC fallback: %v", err)
		}
		if !strings.HasPrefix(authURL, env.authServer.URL+"/authorize") {
			t.Fatalf("unexpected authorize URL: %q", authURL)
		}
	})

	t.Run("Given auth server without registration_endpoint When OAuthStart runs Then typed ErrOAuthNoRegistration is returned", func(t *testing.T) {
		env := newFakeOAuthEnv(t, func(e *fakeOAuthEnv) { e.noDCR = true })
		h := New(Options{Secrets: newMemSecretStore(), HTTPClient: env.mcpServer.Client()})
		defer func() { _ = h.Close(context.Background()) }()

		applyAndWait(t, h, []Definition{{
			SyncID:  "p-nodcr",
			Key:     "nodcr",
			Name:    "NoDCR",
			Version: "1.0.0",
			Enabled: true,
			Manifest: &syncwire.PluginManifest{
				Servers: []syncwire.PluginManifestServer{
					{Name: "remote", Type: pluginspec.ServerTypeHTTP, URL: env.mcpServer.URL + "/mcp"},
				},
			},
		}})

		_, _, _, err := h.OAuthStart(context.Background(), "p-nodcr", "http://127.0.0.1:41234/cb")
		if !errors.Is(err, ErrOAuthNoRegistration) {
			t.Fatalf("err = %v, want ErrOAuthNoRegistration", err)
		}
	})

	t.Run("Given non-HTTPS non-loopback resource_metadata URL When OAuthStart runs Then ErrOAuthInsecureURL is returned", func(t *testing.T) {
		env := newFakeOAuthEnv(t, func(e *fakeOAuthEnv) {
			e.customMetaURL = "http://evil.example.com/.well-known/oauth-protected-resource"
		})
		h := New(Options{Secrets: newMemSecretStore(), HTTPClient: env.mcpServer.Client()})
		defer func() { _ = h.Close(context.Background()) }()

		applyAndWait(t, h, []Definition{{
			SyncID:  "p-insecure",
			Key:     "insecure",
			Name:    "Insecure",
			Version: "1.0.0",
			Enabled: true,
			Manifest: &syncwire.PluginManifest{
				Servers: []syncwire.PluginManifestServer{
					{Name: "remote", Type: pluginspec.ServerTypeHTTP, URL: env.mcpServer.URL + "/mcp"},
				},
			},
		}})

		_, _, _, err := h.OAuthStart(context.Background(), "p-insecure", "http://127.0.0.1:41234/cb")
		if !errors.Is(err, ErrOAuthInsecureURL) {
			t.Fatalf("err = %v, want ErrOAuthInsecureURL", err)
		}
	})

	t.Run("Given pending OAuth state expires or user denies When OAuthFinish runs Then status stays needs_login with typed error", func(t *testing.T) {
		env := newFakeOAuthEnv(t)
		clk := newFakeClock()
		h := New(Options{Secrets: newMemSecretStore(), Clock: clk, HTTPClient: env.mcpServer.Client()})
		defer func() { _ = h.Close(context.Background()) }()

		applyAndWait(t, h, []Definition{{
			SyncID:  "p-exp",
			Key:     "exp",
			Name:    "Exp",
			Version: "1.0.0",
			Enabled: true,
			Manifest: &syncwire.PluginManifest{
				Servers: []syncwire.PluginManifestServer{
					{Name: "remote", Type: pluginspec.ServerTypeHTTP, URL: env.mcpServer.URL + "/mcp"},
				},
			},
		}})

		// 1. 超时 10 分钟。
		_, state1, _, err := h.OAuthStart(context.Background(), "p-exp", "http://127.0.0.1:41234/cb")
		if err != nil {
			t.Fatalf("OAuthStart 1: %v", err)
		}
		clk.Advance(11 * time.Minute)
		if _, err := h.OAuthFinish(context.Background(), "p-exp", state1, "valid-auth-code", ""); !errors.Is(err, ErrOAuthStateInvalid) {
			t.Fatalf("expired state err = %v, want ErrOAuthStateInvalid", err)
		}
		if h.Status("p-exp").State != StateNeedsLogin {
			t.Fatalf("status after expiry = %+v", h.Status("p-exp"))
		}

		// 2. 用户拒绝，以及重复使用同一 state 被拒绝。
		_, state2, _, err := h.OAuthStart(context.Background(), "p-exp", "http://127.0.0.1:41234/cb")
		if err != nil {
			t.Fatalf("OAuthStart 2: %v", err)
		}
		st, err := h.OAuthFinish(context.Background(), "p-exp", state2, "", "access_denied")
		if !errors.Is(err, ErrOAuthDenied) {
			t.Fatalf("denied err = %v, want ErrOAuthDenied", err)
		}
		if st.State != StateNeedsLogin || !strings.Contains(st.Reason, "access_denied") {
			t.Fatalf("status after deny = %+v", st)
		}
		if _, err := h.OAuthFinish(context.Background(), "p-exp", state2, "valid-auth-code", ""); !errors.Is(err, ErrOAuthStateInvalid) {
			t.Fatalf("replayed state err = %v, want ErrOAuthStateInvalid", err)
		}
	})

	t.Run("Given WWW-Authenticate without resource_metadata When OAuthStart runs Then it falls back to RFC 9728 well-known", func(t *testing.T) {
		env := newFakeOAuthEnv(t, func(e *fakeOAuthEnv) { e.omitWWWMetaHint = true })
		h := New(Options{Secrets: newMemSecretStore(), HTTPClient: env.mcpServer.Client()})
		defer func() { _ = h.Close(context.Background()) }()

		applyAndWait(t, h, []Definition{{
			SyncID:  "p-wk",
			Key:     "wk",
			Name:    "WK",
			Version: "1.0.0",
			Enabled: true,
			Manifest: &syncwire.PluginManifest{
				Servers: []syncwire.PluginManifestServer{
					{Name: "remote", Type: pluginspec.ServerTypeHTTP, URL: env.mcpServer.URL + "/mcp"},
				},
			},
		}})

		authURL, _, _, err := h.OAuthStart(context.Background(), "p-wk", "http://127.0.0.1:41234/cb")
		if err != nil {
			t.Fatalf("OAuthStart well-known fallback: %v", err)
		}
		if !strings.HasPrefix(authURL, env.authServer.URL+"/authorize") {
			t.Fatalf("unexpected authorize URL: %q", authURL)
		}
	})

	t.Run("Given PRM returns non-HTTPS non-loopback issuer When OAuthStart runs Then ErrOAuthInsecureURL is returned", func(t *testing.T) {
		env := newFakeOAuthEnv(t, func(e *fakeOAuthEnv) {
			e.customIssuerURL = "http://evil-issuer.example.com"
		})
		h := New(Options{Secrets: newMemSecretStore(), HTTPClient: env.mcpServer.Client()})
		defer func() { _ = h.Close(context.Background()) }()

		applyAndWait(t, h, []Definition{{
			SyncID:  "p-badiss",
			Key:     "badiss",
			Name:    "BadIssuer",
			Version: "1.0.0",
			Enabled: true,
			Manifest: &syncwire.PluginManifest{
				Servers: []syncwire.PluginManifestServer{
					{Name: "remote", Type: pluginspec.ServerTypeHTTP, URL: env.mcpServer.URL + "/mcp"},
				},
			},
		}})

		_, _, _, err := h.OAuthStart(context.Background(), "p-badiss", "http://127.0.0.1:41234/cb")
		if !errors.Is(err, ErrOAuthInsecureURL) {
			t.Fatalf("err = %v, want ErrOAuthInsecureURL", err)
		}
	})

	t.Run("Given user never finishes OAuth within 10 minutes When clock advances Then status stays needs_login with timeout reason and notifies host", func(t *testing.T) {
		env := newFakeOAuthEnv(t)
		clk := newFakeClock()
		var notified atomic.Int32
		h := New(Options{
			Secrets:    newMemSecretStore(),
			Clock:      clk,
			HTTPClient: env.mcpServer.Client(),
			OnChange: func(syncID string) {
				if syncID == "p-abandon" {
					notified.Add(1)
				}
			},
		})
		defer func() { _ = h.Close(context.Background()) }()

		applyAndWait(t, h, []Definition{{
			SyncID:  "p-abandon",
			Key:     "abandon",
			Name:    "Abandon",
			Version: "1.0.0",
			Enabled: true,
			Manifest: &syncwire.PluginManifest{
				Servers: []syncwire.PluginManifestServer{
					{Name: "remote", Type: pluginspec.ServerTypeHTTP, URL: env.mcpServer.URL + "/mcp"},
				},
			},
		}})

		beforeNotify := notified.Load()
		_, _, _, err := h.OAuthStart(context.Background(), "p-abandon", "http://127.0.0.1:41234/cb")
		if err != nil {
			t.Fatalf("OAuthStart: %v", err)
		}

		// 等待后台超时协程注册时钟后推进超过 10 分钟。
		waitDeadline := time.Now().Add(200 * time.Millisecond)
		for clk.PendingTimers() == 0 && time.Now().Before(waitDeadline) {
			time.Sleep(5 * time.Millisecond)
		}
		clk.Advance(10*time.Minute + time.Second)

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			st := h.Status("p-abandon")
			if st.State == StateNeedsLogin && strings.Contains(strings.ToLower(st.Reason), "timed out") && notified.Load() > beforeNotify {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("expected needs_login with timeout reason after 10m abandonment, got status=%+v notified=%d", h.Status("p-abandon"), notified.Load())
	})
}
