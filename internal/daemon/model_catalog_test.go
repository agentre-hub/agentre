package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/pkg/llmcatalog"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/syncwiretest"
)

// catalogServer 是只认 device-token-2 的账号 server:旧 token 答 401,刷新换到新的。
type catalogServer struct {
	*httptest.Server
	mu   sync.Mutex
	seen []string // 模型资料请求的 Authorization 与版本头
}

func newCatalogServer(t *testing.T) *catalogServer {
	s := &catalogServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case syncwire.PathModelCatalog:
			s.mu.Lock()
			s.seen = append(s.seen, r.Header.Get("Authorization")+" "+r.Header.Get(syncwire.HeaderContractVersion))
			s.mu.Unlock()
			if r.Header.Get("Authorization") != "Bearer device-token-2" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":` + syncwiretest.ModelCatalog + `}`))
		case "/v1/oauth/token/refresh":
			_, _ = w.Write([]byte(`{"access_token":"device-token-2","expires_in":900,"refresh_token":"r2","refresh_expires_in":3600}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *catalogServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.seen...)
}

func catalogDaemon(t *testing.T, serverURL string, credential *state.AccountCredential) (*Daemon, string) {
	t.Helper()
	was := llmcatalog.Default().Current()
	t.Cleanup(func() { llmcatalog.Default().Replace(was) })
	// 不用 t.TempDir():IPC 的 unix socket 路径在 macOS 上限长。
	dir, err := os.MkdirTemp("", "agentred-cat-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	st, err := state.Load(dir)
	require.NoError(t, err)
	if credential != nil {
		st.Login("account-42", *credential)
	}
	require.NoError(t, st.Save())
	d, err := New(Options{DataDir: dir, LANHost: "127.0.0.1", LANPort: 0, AccountServerURL: serverURL})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- d.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case runErr := <-errCh:
			assert.NoError(t, runErr)
		case <-time.After(daemonStopWait):
			t.Error("Run did not return after cancel")
		}
	})
	require.Eventually(t, func() bool {
		d.mu.RLock()
		defer d.mu.RUnlock()
		return d.lan != nil && d.lan.Addr() != ""
	}, 2*time.Second, 10*time.Millisecond)
	return d, dir
}

func freshCredential(token string) *state.AccountCredential {
	return &state.AccountCredential{
		AccessToken: token, RefreshToken: "r1",
		AccessTokenExpiresAt:  time.Now().Add(time.Hour).Unix(),
		RefreshTokenExpiresAt: time.Now().Add(24 * time.Hour).Unix(),
	}
}

func catalogLength(model string) int {
	m, _ := llmcatalog.Default().Current().Context(model)
	return m.Length
}

// 登录着的 agentred 启动就取一次:凭据过期先刷新再取,结果换进本进程并存在数据目录。
func TestDaemonModelCatalog_GivenLoggedIn_WhenStarted_ThenFetchesAppliesAndSaves(t *testing.T) {
	server := newCatalogServer(t)
	_, dir := catalogDaemon(t, server.URL, freshCredential("device-token-1"))

	require.Eventually(t, func() bool {
		b, err := os.ReadFile(filepath.Join(dir, "model-catalog.json")) //nolint:gosec // G304: 测试自己的临时目录
		return err == nil && strings.Contains(string(b), "r-2026-12-22.3")
	}, 5*time.Second, 10*time.Millisecond)
	assert.Len(t, llmcatalog.Default().Current().Models, 3)
	assert.Equal(t, []string{
		"Bearer device-token-1 " + syncwire.ContractVersion,
		"Bearer device-token-2 " + syncwire.ContractVersion,
	}, server.requests())
}

// 没登录不发请求,用内置的;运行中登录之后马上取,不等下一个整点。
func TestDaemonModelCatalog_GivenLoggedOut_ThenBuiltinUntilLogin(t *testing.T) {
	server := newCatalogServer(t)
	d, _ := catalogDaemon(t, server.URL, nil)
	time.Sleep(50 * time.Millisecond)
	assert.Empty(t, server.requests())
	assert.Greater(t, len(llmcatalog.Default().Current().Models), 3)

	d.state.Login("account-42", *freshCredential("device-token-2"))
	require.Eventually(t, func() bool {
		return catalogLength("qwen3-max") == 262_144 &&
			len(llmcatalog.Default().Current().Models) == 3
	}, 5*time.Second, 10*time.Millisecond)

	d.state.Logout()
	d.modelCatalog.AccountChanged(context.Background())
	assert.Greater(t, len(llmcatalog.Default().Current().Models), 3, "登出后回到内置的一份")
}
