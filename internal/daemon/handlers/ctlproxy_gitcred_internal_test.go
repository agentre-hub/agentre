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
}

func (s *stubGitCredServer) Post(ctx context.Context, pathAndQuery string, body []byte) (int, []byte, error) {
	return s.postFn(ctx, pathAndQuery, body)
}

func (s *stubGitCredServer) Get(context.Context, string) (int, []byte, error) {
	return http.StatusNotFound, nil, nil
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
