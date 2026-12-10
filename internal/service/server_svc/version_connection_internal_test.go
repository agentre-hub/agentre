package server_svc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo/mock_server_state_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// otherSyncVersion 是 server 报告的另一个同步契约版本:由当前版本推导,升版本时永远不会与它相等。
const otherSyncVersion = syncwire.ContractVersion + "-other"

// 旧连接上迟到的 426 结果只落在旧 client 上：service 换了连接之后，它既不改变新
// 连接的暂停状态，也不往界面发事件。健康检查的迟到结果同理。
func TestLateResultFromTheOldConnection_CannotTouchTheNewOne(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var oldHits atomic.Int32
	oldServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oldHits.Add(1)
		entered <- struct{}{}
		<-release
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUpgradeRequired)
		_, _ = w.Write([]byte(`{"code":30506,"msg":"version mismatch","data":{"server_version":"` + otherSyncVersion + `","client_version":"ignored"}}`))
	}))
	defer oldServer.Close()

	newServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))
	}))
	defer newServer.Close()

	var mu sync.Mutex
	var events []map[string]any
	oldClient := NewHTTPClient(oldServer.URL, "old-token")
	svc := New(oldClient, func(payload any) {
		mu.Lock()
		defer mu.Unlock()
		if event, ok := payload.(map[string]any); ok {
			events = append(events, event)
		}
	}).(*service)

	done := make(chan error, 1)
	go func() {
		_, err := oldClient.doGated(context.Background(), http.MethodPost, "/v1/sync/push", map[string]any{}, nil)
		done <- err
	}()
	<-entered

	newClient := NewHTTPClient(newServer.URL, "new-token")
	svc.setClient(newClient)
	require.Nil(t, svc.SyncVersionMismatch())

	close(release)
	err := <-done
	var mismatch *syncwire.VersionMismatchError
	require.ErrorAs(t, err, &mismatch)
	assert.Equal(t, otherSyncVersion, mismatch.ServerVersion)

	assert.Nil(t, svc.SyncVersionMismatch(), "the new connection must stay untouched")
	assert.Nil(t, newClient.VersionMismatch())
	mu.Lock()
	defer mu.Unlock()
	assert.Empty(t, events, "an event about the old server must not reach the new account")
}

// 登出换掉整条连接：登出时还在路上的请求迟到一个 426，不能让登出后的界面又显示版本不一致。
func TestLogout_GivenALate426_ThenItIsNotShownAfterSigningOut(t *testing.T) {
	for name, signOut := range map[string]func(*service) error{
		"user logout":            func(s *service) error { return s.Logout(context.Background()) },
		"rejected refresh token": func(s *service) error { return s.clearLogin(context.Background()) },
	} {
		t.Run(name, func(t *testing.T) {
			keychain.SetDefault(keychain.NewMemory())
			repo := mock_server_state_repo.NewMockServerStateRepo(gomock.NewController(t))
			repo.EXPECT().Get(gomock.Any()).Return(&server_state_entity.ServerState{ID: 1}, nil).AnyTimes()
			repo.EXPECT().ClearLoginFields(gomock.Any()).Return(nil)
			server_state_repo.RegisterServerState(repo)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
			}))
			defer srv.Close()

			var mu sync.Mutex
			var kinds []any
			old := NewHTTPClient(srv.URL, "old-token")
			svc := New(old, func(payload any) {
				mu.Lock()
				defer mu.Unlock()
				kinds = append(kinds, payload.(map[string]any)["kind"])
			}).(*service)
			require.NoError(t, signOut(svc))

			old.setVersionMismatch(&syncwire.VersionMismatch{ServerVersion: otherSyncVersion, ClientVersion: syncwire.ContractVersion})
			assert.Nil(t, svc.SyncVersionMismatch())
			assert.Empty(t, svc.AccessToken())
			assert.Equal(t, srv.URL, svc.getClient().baseURL, "地址不变，中继等仍按它找 server")
			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, []any{"logged_out"}, kinds)
		})
	}
}

// 200 但不是 healthz 的应答（登录页、代理自己的 JSON）说明够不着 server，不是版本不一致。
func TestHealthcheck_GivenA200ThatIsNotHealthz_ThenItIsUnreachable(t *testing.T) {
	for _, body := range []string{`{}`, `{"code":0,"data":{}}`, `<html></html>`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		c := NewHTTPClient(srv.URL, "")
		_, err := c.checkSyncVersion(context.Background())
		require.ErrorIs(t, err, ErrServerUnreachable, body)
		assert.Nil(t, c.VersionMismatch(), body)
		srv.Close()
	}
}
