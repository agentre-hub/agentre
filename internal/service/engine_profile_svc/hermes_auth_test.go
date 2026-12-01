package engine_profile_svc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/hermes"
	"github.com/agentre-hub/agentre/internal/pkg/backendcred"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
)

// fakeHermesServe is a scripted gated serve used by the service-level auth
// tests. It mirrors the real native PKCE flow.
type fakeHermesServe struct {
	provider     string
	username     string
	password     string
	refreshToken string
	accessToken  string

	mu             sync.Mutex
	state          string
	refreshCalls   int
	authorizeCalls int
}

func newFakeHermesServe() *fakeHermesServe {
	return &fakeHermesServe{
		provider:     "basic",
		username:     "alice",
		password:     "correct-horse",
		refreshToken: "refresh-1",
		accessToken:  "access-1",
	}
}

func (f *fakeHermesServe) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/auth/providers", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"providers":[{"name":"basic","display_name":"Basic","supports_password":true},{"name":"oidc","display_name":"SSO","supports_password":false}]}`))
	})
	mux.HandleFunc("/auth/native/authorize", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.authorizeCalls++
		f.state = r.URL.Query().Get("state")
		f.mu.Unlock()
		if r.URL.Query().Get("code_challenge") == "" || r.URL.Query().Get("code_challenge_method") != "S256" {
			http.Error(w, "bad pkce", http.StatusBadRequest)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "hermes_session_pkce", Value: "c", Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
		w.WriteHeader(http.StatusFound)
	})
	mux.HandleFunc("/auth/password-login", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		state := f.state
		f.mu.Unlock()
		if c, err := r.Cookie("hermes_session_pkce"); err != nil || c.Value == "" {
			http.Error(w, "no cookie", http.StatusUnauthorized)
			return
		}
		var body struct {
			Provider string `json:"provider"`
			Username string `json:"username"`
			Password string `json:"password"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Provider != f.provider {
			http.Error(w, "no such provider", http.StatusNotFound)
			return
		}
		if body.Username != f.username || body.Password != f.password {
			http.Error(w, "bad creds", http.StatusUnauthorized)
			return
		}
		next := "http://127.0.0.1:54999/cb?code=code-1&state=" + url.QueryEscape(state)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "next": next})
	})
	mux.HandleFunc("/auth/native/token", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": f.accessToken, "refresh_token": f.refreshToken,
			"provider": f.provider, "user_id": "user-7",
		})
	})
	mux.HandleFunc("/auth/native/refresh", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.refreshCalls++
		f.mu.Unlock()
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["refresh_token"] != f.refreshToken || body["provider"] != f.provider {
			http.Error(w, "invalid_grant", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": f.accessToken + "-refreshed", "refresh_token": f.refreshToken,
			"provider": f.provider, "user_id": "user-7",
		})
	})
	return mux
}

func newServiceWithHermesKeychain(kc keychain.Keychain) *engineDeviceSvc {
	return &engineDeviceSvc{
		now:    func() int64 { return 1 },
		hermes: backendcred.NewHermesCredentials(func() backendcred.Store { return kc }),
	}
}

func TestListHermesAuthProviders_ReturnsServerDirectory(t *testing.T) {
	server := httptest.NewServer(newFakeHermesServe().handler())
	t.Cleanup(server.Close)
	svc := newServiceWithHermesKeychain(keychain.NewMemory())

	resp, err := svc.ListHermesAuthProviders(context.Background(), &ListHermesAuthProvidersRequest{URL: server.URL})

	require.NoError(t, err)
	require.Len(t, resp.Providers, 2)
	assert.Equal(t, "basic", resp.Providers[0].Name)
	assert.True(t, resp.Providers[0].SupportsPassword)
	assert.False(t, resp.Providers[1].SupportsPassword)
}

func TestLoginHermes_GivenValidCredentials_ThenOnlyRefreshTokenIsStored(t *testing.T) {
	server := httptest.NewServer(newFakeHermesServe().handler())
	t.Cleanup(server.Close)
	kc := keychain.NewMemory()
	svc := newServiceWithHermesKeychain(kc)

	resp, err := svc.LoginHermes(context.Background(), &LoginHermesRequest{
		URL: server.URL, Provider: "basic", Username: "alice", Password: "correct-horse",
	})

	require.NoError(t, err)
	assert.Equal(t, "user-7", resp.UserID)
	assert.Equal(t, "basic", resp.Provider)

	stored, err := kc.Get(backendcred.HermesAccount(server.URL))
	require.NoError(t, err)
	assert.Equal(t, "refresh-1", stored)
	assert.NotEqual(t, "correct-horse", stored)
	// The password must not appear anywhere in the keychain.
	_, err = kc.Get("correct-horse")
	assert.ErrorIs(t, err, keychain.ErrNotFound)
}

func TestLoginHermes_GivenBadCredentials_ThenLocalizedInvalidCredentials(t *testing.T) {
	server := httptest.NewServer(newFakeHermesServe().handler())
	t.Cleanup(server.Close)
	svc := newServiceWithHermesKeychain(keychain.NewMemory())

	_, err := svc.LoginHermes(context.Background(), &LoginHermesRequest{
		URL: server.URL, Provider: "basic", Username: "alice", Password: "wrong",
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "用户名或密码错误")
}

func TestLoginHermes_GivenRateLimited_ThenLocalizedRateLimited(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/auth/native/authorize", func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "hermes_session_pkce", Value: "c", Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
		w.WriteHeader(http.StatusFound)
	})
	mux.HandleFunc("/auth/password-login", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "slow down", http.StatusTooManyRequests)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	svc := newServiceWithHermesKeychain(keychain.NewMemory())

	_, err := svc.LoginHermes(context.Background(), &LoginHermesRequest{
		URL: server.URL, Provider: "basic", Username: "alice", Password: "x",
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "过于频繁")
}

func TestLoginHermes_GivenUnsupportedProvider_ThenReadableReason(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/auth/native/authorize", func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "hermes_session_pkce", Value: "c", Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
		w.WriteHeader(http.StatusFound)
	})
	mux.HandleFunc("/auth/password-login", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "oauth only", http.StatusNotFound)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	svc := newServiceWithHermesKeychain(keychain.NewMemory())

	_, err := svc.LoginHermes(context.Background(), &LoginHermesRequest{
		URL: server.URL, Provider: "oidc", Username: "alice", Password: "x",
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "浏览器授权")
}

// 凭据按 serve 地址存：登出这台机器上指向同一个 serve 的所有引擎配置一起登出。
func TestLogoutHermes_ClearsKeychainForTheServe(t *testing.T) {
	ctx, _, _, svc := setupSvcTest(t)
	kc := keychain.NewMemory()
	svc.hermes = backendcred.NewHermesCredentials(func() backendcred.Store { return kc })
	const serve = "http://127.0.0.1:9119"
	require.NoError(t, kc.Set(backendcred.HermesAccount(serve), "refresh-1"))
	require.NoError(t, kc.Set(backendcred.HermesAccount("http://127.0.0.1:9200"), "refresh-other"))

	_, err := svc.LogoutHermes(ctx, &LogoutHermesRequest{URL: "ws://127.0.0.1:9119"})

	require.NoError(t, err)
	_, err = kc.Get(backendcred.HermesAccount(serve))
	assert.ErrorIs(t, err, keychain.ErrNotFound, "地址按 serve 归一后再找槽位")
	other, err := kc.Get(backendcred.HermesAccount("http://127.0.0.1:9200"))
	require.NoError(t, err)
	assert.Equal(t, "refresh-other", other, "别的 serve 的凭据不动")
}

func TestBuildItem_CarriesHermesAuthDisplayFields(t *testing.T) {
	svc := newServiceWithHermesKeychain(keychain.NewMemory())
	row := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:                 9,
			Type:               string(engine_profile_entity.TypeHermes),
			Name:               "h",
			HermesURL:          "http://127.0.0.1:9119",
			HermesAuthProvider: "basic",
			HermesUserID:       "user-7",
		},
	}
	item := svc.buildItem(row, nil, engineSettingsItemLookup{})
	assert.Equal(t, "basic", item.HermesAuthProvider)
	assert.Equal(t, "user-7", item.HermesUserID)
}

// TestBuildItem_CarriesACPCommand：acp 的可执行文件与参数随 engineSettingsItem 读出（agrctl
// get backend 的 config 里要有它们）。
func TestBuildItem_CarriesACPCommand(t *testing.T) {
	svc := newServiceWithHermesKeychain(keychain.NewMemory())
	row := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:         9,
			Type:       string(engine_profile_entity.TypeACP),
			Name:       "a",
			ACPCommand: "/usr/local/bin/gemini",
			ACPArgs:    []string{"--acp"},
		},
	}
	item := svc.buildItem(row, nil, engineSettingsItemLookup{})
	assert.Equal(t, "/usr/local/bin/gemini", item.ACPCommand)
	assert.Equal(t, []string{"--acp"}, item.ACPArgs)
}

func TestHermesAuthCode_UnreachableIsReadable(t *testing.T) {
	_, frontendCode, ok := hermesAuthCode(hermes.ErrAuthUnreachable)
	require.True(t, ok)
	assert.Equal(t, HermesCodeUnreachable, frontendCode)
	assert.False(t, strings.Contains(strings.ToUpper(frontendCode), "PASSWORD"))
}

func TestTestHermes_GivenLoginRequired_ThenStructuredCode(t *testing.T) {
	ctx, _, prober, svc := setupSvcTest(t)
	prober.EXPECT().Run(gomock.Any(), gomock.Any(), gomock.Any()).Return("", hermes.ErrLoginRequired)

	resp, err := svc.Test(ctx, &TestEngineProfileRequest{
		Type: string(engine_profile_entity.TypeHermes), Name: "h",
		HermesURL: "http://127.0.0.1:9119",
	})

	require.NoError(t, err)
	require.False(t, resp.OK)
	assert.Equal(t, HermesCodeLoginRequired, resp.Code)
	assert.NotEmpty(t, resp.Message)
}

func TestTestHermes_GivenLoginExpired_ThenStructuredCode(t *testing.T) {
	ctx, _, prober, svc := setupSvcTest(t)
	prober.EXPECT().Run(gomock.Any(), gomock.Any(), gomock.Any()).Return("", hermes.ErrLoginExpired)

	resp, err := svc.Test(ctx, &TestEngineProfileRequest{
		Type: string(engine_profile_entity.TypeHermes), Name: "h",
		HermesURL: "http://127.0.0.1:9119",
	})

	require.NoError(t, err)
	require.False(t, resp.OK)
	assert.Equal(t, HermesCodeLoginExpired, resp.Code)
}

func TestListHermesAuthProviders_GivenInvalidURL_ThenInvalidParameter(t *testing.T) {
	svc := newServiceWithHermesKeychain(keychain.NewMemory())
	_, err := svc.ListHermesAuthProviders(context.Background(), &ListHermesAuthProvidersRequest{URL: "not a url"})
	require.Error(t, err)
}
