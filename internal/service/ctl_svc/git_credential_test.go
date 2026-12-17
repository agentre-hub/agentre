package ctl_svc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

type stubGitCredMinter struct {
	cred *GitCredential
	err  error
}

func (s *stubGitCredMinter) MintGitCredential(_ context.Context) (*GitCredential, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.cred, nil
}

func TestGitCredentialRoute_SessionAndHandshakeOnly(t *testing.T) {
	svc := newCtlSvc()
	svc.RegisterGitCredentials(&stubGitCredMinter{
		//nolint:gosec // G101: 单测假凭据，非真实密钥
		cred: &GitCredential{
			ServerURL: "https://app.agentrehub.com",
			Username:  "agentre",
			Password:  "agr_git_secret_123",
			ExpiresAt: 1700003600000,
		},
	})
	h := svc.ControlHandler()

	t.Run("未携带有效 token 返回 401 且不泄露凭据", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/ctl/v1/git-credential", strings.NewReader("{}"))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "agr_git_secret_123") {
			t.Fatalf("leaked secret in 401 body")
		}
	})

	t.Run("会话级 token 只能拿到短期 git 凭据且无多余字段", func(t *testing.T) {
		tok := svc.SessionToken(3, 9)
		req := httptest.NewRequest(http.MethodPost, "/ctl/v1/git-credential", strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var raw map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
			t.Fatalf("decode json: %v", err)
		}
		if len(raw) != 4 {
			t.Fatalf("expected exactly 4 fields, got %v", raw)
		}
		if raw["server_url"] != "https://app.agentrehub.com" || raw["username"] != "agentre" || raw["password"] != "agr_git_secret_123" {
			t.Fatalf("unexpected payload: %v", raw)
		}
	})

	t.Run("server 公开源站随响应返回给助手", func(t *testing.T) {
		svc.RegisterGitCredentials(&stubGitCredMinter{
			//nolint:gosec // G101: 单测假凭据，非真实密钥
			cred: &GitCredential{
				ServerURL:  "http://192.168.8.141:8443",
				PublicURLs: []string{"http://docker.local:8443"},
				Username:   "agentre",
				Password:   "agr_git_secret_456",
				ExpiresAt:  1700003600000,
			},
		})
		req := httptest.NewRequest(http.MethodPost, "/ctl/v1/git-credential", strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+svc.Token())
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var got GitCredential
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode json: %v", err)
		}
		if len(got.PublicURLs) != 1 || got.PublicURLs[0] != "http://docker.local:8443" {
			t.Fatalf("public_urls = %v", got.PublicURLs)
		}
	})

	t.Run("本机握手 token 也可换取短期 git 凭据", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/ctl/v1/git-credential", strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+svc.Token())
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("GET 请求被拒绝 405", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/ctl/v1/git-credential", nil)
		req.Header.Set("Authorization", "Bearer "+svc.Token())
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", rec.Code)
		}
	})

	t.Run("未登录返回 503", func(t *testing.T) {
		svc.RegisterGitCredentials(&stubGitCredMinter{err: server_svc.ErrNotLoggedIn})
		req := httptest.NewRequest(http.MethodPost, "/ctl/v1/git-credential", strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+svc.Token())
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", rec.Code)
		}
	})

	t.Run("上游失败返回 502 且不把底层错误原文泄露给调用方", func(t *testing.T) {
		svc.RegisterGitCredentials(&stubGitCredMinter{err: errors.New("boom secret-device-token")})
		req := httptest.NewRequest(http.MethodPost, "/ctl/v1/git-credential", strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+svc.Token())
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "secret-device-token") {
			t.Fatalf("error body leaked raw error: %s", rec.Body.String())
		}
	})
}

type desktopTunnelNotifier struct {
	desktopHandler http.Handler
	tunnelCalls    int
}

func (n *desktopTunnelNotifier) Notify(*agentrewire.RpcNotification) error { return nil }

func (n *desktopTunnelNotifier) Request(ctx context.Context, method string, params any, result any) error {
	if method != wire.MethodMCPProxy {
		return errors.New("unexpected tunnel method: " + method)
	}
	n.tunnelCalls++
	reqParams, ok := params.(wire.MCPProxyRequest)
	if !ok {
		return errors.New("unexpected params type")
	}
	httpReq := httptest.NewRequestWithContext(ctx, reqParams.Method, reqParams.Path, bytes.NewReader(reqParams.Body))
	for k, vs := range reqParams.Headers {
		for _, v := range vs {
			httpReq.Header.Add(k, v)
		}
	}
	rec := httptest.NewRecorder()
	n.desktopHandler.ServeHTTP(rec, httpReq)
	out := result.(*wire.MCPProxyResponse)
	out.Status = rec.Code
	out.Headers = rec.Header().Clone()
	out.Body = rec.Body.Bytes()
	return nil
}

// TestGitCredential_DesktopOwnedSessionOnAgentredTunnel 覆盖最常用的远端会话路径：
// agrctl helper → agentred ctlProxy → 反向隧道(runtime.mcpProxy) → 桌面端 ctl_svc → 短期 git 凭据。
func TestGitCredential_DesktopOwnedSessionOnAgentredTunnel(t *testing.T) {
	desktopSvc := newCtlSvc()
	desktopSvc.RegisterGitCredentials(&stubGitCredMinter{
		//nolint:gosec // G101: 单测假凭据，非真实密钥
		cred: &GitCredential{
			ServerURL: "https://app.agentrehub.com",
			Username:  "agentre",
			Password:  "agr_git_tunneled_secret",
			ExpiresAt: 1700003600000,
		},
	})
	desktopSessionTok := desktopSvc.SessionToken(7, 42)
	tunnel := &desktopTunnelNotifier{desktopHandler: desktopSvc.ControlHandler()}

	// agentred 侧登记一条归属于桌面端的会话。
	sessions := handlers.NewCtlSessions(func() string { return "http://127.0.0.1:1" })
	sessions.BindDesktopForTest(100, devicefp.Initiator("sha256:desktop-1"), "conv-remote-1", handlers.DesktopCtlSession{
		Token:            desktopSessionTok,
		DesktopSessionID: 42,
	})
	agentredSessionTok := sessions.Credentials(7, 100).Token
	if agentredSessionTok == "" {
		t.Fatal("expected non-empty agentred session token")
	}

	proxy := handlers.NewCtlProxyHandler(handlers.CtlProxyDeps{
		Sessions: sessions,
		Tunnel: func(peer devicefp.Initiator, conversationID string) handlers.NotifierPort {
			if peer == devicefp.Initiator("sha256:desktop-1") && conversationID == "conv-remote-1" {
				return tunnel
			}
			return nil
		},
	})

	req := httptest.NewRequest(http.MethodPost, "/ctl/v1/git-credential", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+agentredSessionTok)
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if tunnel.tunnelCalls != 1 {
		t.Fatalf("tunnelCalls = %d, want 1", tunnel.tunnelCalls)
	}
	var got GitCredential
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.ServerURL != "https://app.agentrehub.com" || got.Username != "agentre" || got.Password != "agr_git_tunneled_secret" {
		t.Fatalf("unexpected credential: %+v", got)
	}
}

type fakeGitCredentialServer struct {
	server_svc.ServerSvc
	state    *server_state_entity.ServerState
	stateErr error
	repos    []server_svc.GitRepoInfo
	reposErr error
	// reposBlock 让仓库列表一直挂到 ctx 结束。
	reposBlock bool
	cred       *server_svc.GitCredential
	credErr    error
}

func (f *fakeGitCredentialServer) GetState(context.Context) (*server_state_entity.ServerState, error) {
	return f.state, f.stateErr
}

func (f *fakeGitCredentialServer) MintGitCredentials(context.Context) (*server_svc.GitCredential, error) {
	return f.cred, f.credErr
}

func (f *fakeGitCredentialServer) ListGitRepos(ctx context.Context) ([]server_svc.GitRepoInfo, error) {
	if f.reposBlock {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return f.repos, f.reposErr
}

func TestServerGitCredentialMinter_PublicURLsFromHostedRepos(t *testing.T) {
	prev := server_svc.Server()
	t.Cleanup(func() { server_svc.SetDefault(prev) })

	t.Run("从 server 返回的托管仓库地址提取公开源站并去重", func(t *testing.T) {
		server_svc.SetDefault(&fakeGitCredentialServer{
			state: &server_state_entity.ServerState{
				ServerURL:       "http://192.168.8.141:8443/",
				ServerUserID:    7,
				DeviceID:        42,
				KeychainAccount: "k",
			},
			//nolint:gosec // G101: 单测假凭据，非真实密钥
			cred: &server_svc.GitCredential{Username: "agentre", Password: "agr_git_minted", ExpiresAt: 123},
			repos: []server_svc.GitRepoInfo{
				{ProjectSyncID: "p1", URL: "http://docker.local:8443/git/p1.git"},
				{ProjectSyncID: "p2", URL: "http://docker.local:8443/git/p2.git"},
				{ProjectSyncID: "p3", URL: "/git/p3.git"},
				{ProjectSyncID: "p4", URL: "https://hub.example/git/p4.git"},
			},
		})
		got, err := ServerGitCredentialMinter().MintGitCredential(context.Background())
		if err != nil {
			t.Fatalf("MintGitCredential: %v", err)
		}
		if got.ServerURL != "http://192.168.8.141:8443" {
			t.Fatalf("ServerURL = %q", got.ServerURL)
		}
		if len(got.PublicURLs) != 2 || got.PublicURLs[0] != "http://docker.local:8443" || got.PublicURLs[1] != "https://hub.example" {
			t.Fatalf("PublicURLs = %v", got.PublicURLs)
		}
		if got.Password != "agr_git_minted" {
			t.Fatalf("unexpected credential: %+v", got)
		}
	})

	// 凭据助手整体只有 4 秒：列表慢时不能把已签好的凭据一起拖超时。
	t.Run("托管仓库列表迟迟不回时按短超时放弃，凭据照常返回", func(t *testing.T) {
		prevTimeout := gitCredentialRepoListTimeout
		gitCredentialRepoListTimeout = 50 * time.Millisecond
		t.Cleanup(func() { gitCredentialRepoListTimeout = prevTimeout })
		server_svc.SetDefault(&fakeGitCredentialServer{
			state: &server_state_entity.ServerState{
				ServerURL: "https://app.agentrehub.com", ServerUserID: 7, DeviceID: 42, KeychainAccount: "k",
			},
			//nolint:gosec // G101: 单测假凭据，非真实密钥
			cred:       &server_svc.GitCredential{Username: "agentre", Password: "agr_git_minted", ExpiresAt: 123},
			reposBlock: true,
		})
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		started := time.Now()
		got, err := ServerGitCredentialMinter().MintGitCredential(ctx)
		if err != nil {
			t.Fatalf("MintGitCredential: %v", err)
		}
		if elapsed := time.Since(started); elapsed > time.Second {
			t.Fatalf("MintGitCredential waited %v for the repo list", elapsed)
		}
		if got.Password != "agr_git_minted" || len(got.PublicURLs) != 0 {
			t.Fatalf("unexpected credential: %+v", got)
		}
	})

	t.Run("托管仓库列表失败时仍签发凭据但不带公开源站", func(t *testing.T) {
		server_svc.SetDefault(&fakeGitCredentialServer{
			state: &server_state_entity.ServerState{
				ServerURL:       "https://app.agentrehub.com",
				ServerUserID:    7,
				DeviceID:        42,
				KeychainAccount: "k",
			},
			//nolint:gosec // G101: 单测假凭据，非真实密钥
			cred:     &server_svc.GitCredential{Username: "agentre", Password: "agr_git_minted", ExpiresAt: 123},
			reposErr: errors.New("list failed"),
		})
		got, err := ServerGitCredentialMinter().MintGitCredential(context.Background())
		if err != nil {
			t.Fatalf("MintGitCredential: %v", err)
		}
		if len(got.PublicURLs) != 0 {
			t.Fatalf("PublicURLs = %v, want empty", got.PublicURLs)
		}
		if got.ServerURL != "https://app.agentrehub.com" || got.Password != "agr_git_minted" {
			t.Fatalf("unexpected credential: %+v", got)
		}
	})
}
