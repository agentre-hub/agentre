package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type stubGitCredServer struct {
	postFn func(ctx context.Context, path string, body []byte) (int, []byte, error)
	getFn  func(ctx context.Context, path string) (int, []byte, error)
}

func (s *stubGitCredServer) Post(ctx context.Context, pathAndQuery string, body []byte) (int, []byte, error) {
	return s.postFn(ctx, pathAndQuery, body)
}

func (s *stubGitCredServer) Get(ctx context.Context, path string) (int, []byte, error) {
	if s.getFn != nil {
		return s.getFn(ctx, path)
	}
	return http.StatusNotFound, nil, nil
}

// 与桌面端网关同一口径：agentred 登录的 server 地址与托管仓库的公开地址不同时，
// 凭据助手要靠 public_urls 认出公开源站，否则 git push agentre 拿不到凭据。
func TestCtlProxy_GitCredential_ConsoleSessionReportsPublicOrigins(t *testing.T) {
	sessions := NewCtlSessions(func() string { return "http://127.0.0.1:1" })
	sessions.bind(2, "", "conv-1", DesktopCtlSession{}, false)
	tok := sessions.Credentials(1, 2).Token

	var gotGet string
	srv := &stubGitCredServer{
		postFn: func(context.Context, string, []byte) (int, []byte, error) {
			return http.StatusOK, []byte(`{"code":0,"msg":"ok","data":{"username":"agentre","password":"agr_git_x","expires_at":1}}`), nil
		},
		getFn: func(_ context.Context, path string) (int, []byte, error) {
			gotGet = path
			return http.StatusOK, []byte(`{"code":0,"msg":"ok","data":{"items":[` +
				`{"project_sync_id":"p1","url":"https://git.example.com/git/p1.git"},` +
				`{"project_sync_id":"p2","url":"https://git.example.com/git/p2.git"},` +
				`{"project_sync_id":"p3","url":"/git/p3.git"}]}}`), nil
		},
	}
	h := NewCtlProxyHandler(CtlProxyDeps{
		Sessions: sessions,
		Server:   srv,
		Relay:    CtlRelay{ServerURL: func() string { return "http://10.0.0.5:8443" }},
	})
	req := httptest.NewRequest(http.MethodPost, "/ctl/v1/git-credential", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if gotGet != "/v1/git/repos" {
		t.Fatalf("server GET path = %q, want /v1/git/repos", gotGet)
	}
	var got struct {
		ServerURL  string   `json:"server_url"`
		PublicURLs []string `json:"public_urls"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.ServerURL != "http://10.0.0.5:8443" || len(got.PublicURLs) != 1 || got.PublicURLs[0] != "https://git.example.com" {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
}

func TestCtlProxy_GitCredential_ConsoleSessionMintsShortLivedCred(t *testing.T) {
	sessions := NewCtlSessions(func() string { return "http://127.0.0.1:1" })
	// 控制台拥有的会话：无 desktop owner。
	sessions.bind(2, "", "conv-1", DesktopCtlSession{}, false)
	tok := sessions.Credentials(1, 2).Token
	if tok == "" {
		t.Fatal("expected non-empty session token")
	}

	var gotPath string
	srv := &stubGitCredServer{
		postFn: func(_ context.Context, path string, _ []byte) (int, []byte, error) {
			gotPath = path
			return http.StatusOK, []byte(`{"code":0,"msg":"ok","data":{"username":"agentre","password":"agr_git_from_agentred","expires_at":1700003600000}}`), nil
		},
	}

	h := NewCtlProxyHandler(CtlProxyDeps{
		Sessions: sessions,
		Server:   srv,
		Relay: CtlRelay{
			ServerURL: func() string { return "https://app.agentrehub.com" },
		},
	})

	req := httptest.NewRequest(http.MethodPost, "/ctl/v1/git-credential", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if gotPath != "/v1/git/credentials" {
		t.Fatalf("server path = %q, want /v1/git/credentials", gotPath)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("expected exactly 4 fields, got %v", got)
	}
	if got["server_url"] != "https://app.agentrehub.com" || got["username"] != "agentre" || got["password"] != "agr_git_from_agentred" {
		t.Fatalf("unexpected body: %v", got)
	}

	// 未知 token 返回 401 且不泄露凭据。
	req2 := httptest.NewRequest(http.MethodPost, "/ctl/v1/git-credential", strings.NewReader("{}"))
	req2.Header.Set("Authorization", "Bearer bad-token")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("bad token status = %d, want 401", rec2.Code)
	}
	if strings.Contains(rec2.Body.String(), "agr_git_from_agentred") {
		t.Fatal("leaked secret in 401 body")
	}
}
