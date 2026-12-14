package server_svc_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo/mock_server_state_repo"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// otherSyncVersion 是 server 报告的另一个同步契约版本:由当前版本推导,升版本时永远不会与它相等。
const otherSyncVersion = syncwire.ContractVersion + "-other"

// newerSyncVersion 是恢复检查时 healthz 报告的又一个版本：由当前版本推导，升版本时永远不会与它相等。
const newerSyncVersion = syncwire.ContractVersion + "-newer"

// gatedCalls 是桌面端所有受同步契约版本约束的请求。回调返回调用的错误。
func gatedCalls(svc server_svc.ServerSvc) map[string]func(context.Context) error {
	return map[string]func(context.Context) error{
		"push": func(ctx context.Context) error {
			_, err := svc.SyncPush(ctx, []syncwire.PushItem{{Kind: syncwire.KindProject, SyncID: "p-1"}})
			return err
		},
		"pull": func(ctx context.Context) error {
			_, err := svc.SyncPull(ctx, 0, 10)
			return err
		},
		"local-paths": func(ctx context.Context) error {
			return svc.ReportLocalPaths(ctx, []syncwire.LocalPathItem{{ProjectSyncID: "p-1", Path: "/work"}})
		},
		"put-avatar": func(ctx context.Context) error {
			return svc.PutAvatar(ctx, "hash-1", "image/png", "data:image/png;base64,QQ==")
		},
		"get-avatar": func(ctx context.Context) error {
			_, _, err := svc.GetAvatar(ctx, "hash-1")
			return err
		},
		"device-facts": func(ctx context.Context) error {
			return svc.(server_svc.DeviceFactsReporter).ReportDeviceFacts(ctx, &syncwire.DeviceFactsReport{CollectedAt: 1})
		},
	}
}

func okBody(path string) string {
	if path == "/v1/sync/pull" {
		return `{"code":0,"msg":"ok","data":{"items":[],"next_cursor":0,"has_more":false}}`
	}
	if path == "/v1/sync/avatars" {
		return `{"code":0,"msg":"ok","data":{"content_hash":"hash-1","content_type":"image/png","content":"data:image/png;base64,QQ=="}}`
	}
	return `{"code":0,"msg":"ok","data":{}}`
}

func TestGatedRequests_CarryTheSyncContractHeader(t *testing.T) {
	type seenReq struct {
		path, version string
	}
	var mu sync.Mutex
	var seen []seenReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, seenReq{path: r.URL.Path, version: r.Header.Get(syncwire.HeaderContractVersion)})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(okBody(r.URL.Path)))
	}))
	defer srv.Close()

	svc, mRepo, _ := setupServerSvc(t, srv.URL)
	mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()

	for name, call := range gatedCalls(svc) {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, call(context.Background()))
		})
	}
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, seen, len(gatedCalls(svc)))
	for _, req := range seen {
		assert.Equal(t, syncwire.ContractVersion, req.version, "gated request %s must carry the contract version", req.path)
	}
}

func TestNonGatedRequests_DoNotCarryTheSyncContractHeader(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.URL.Path] = r.Header.Get(syncwire.HeaderContractVersion)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/devices":
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"devices":[]}}`))
		case syncwire.PathDeviceFactsList:
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"devices":[]}}`))
		default:
			_, _ = w.Write([]byte(okBody(r.URL.Path)))
		}
	}))
	defer srv.Close()

	svc, mRepo, _ := setupServerSvc(t, srv.URL)
	mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()

	_, err := svc.ListDevices(context.Background())
	require.NoError(t, err)
	_, err = svc.(server_svc.DeviceFactsReader).ListDeviceFacts(context.Background())
	require.NoError(t, err)

	mu.Lock()
	defer mu.Unlock()
	assert.Empty(t, seen["/v1/devices"])
	assert.Empty(t, seen[syncwire.PathDeviceFactsList])
}

// 401 重试发的是同一个受约束请求，版本头在两次请求上都要有；刷新本身不是同步请求。
func TestGatedRequest_KeepsHeaderOnRetryAfter401(t *testing.T) {
	var mu sync.Mutex
	var pushHeaders, refreshHeaders []string
	var pushes int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/sync/push":
			mu.Lock()
			pushes++
			n := pushes
			pushHeaders = append(pushHeaders, r.Header.Get(syncwire.HeaderContractVersion))
			mu.Unlock()
			if n == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"code":401,"msg":"unauthorized"}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"results":[]}}`))
		case "/v1/oauth/token/refresh":
			mu.Lock()
			refreshHeaders = append(refreshHeaders, r.Header.Get(syncwire.HeaderContractVersion))
			mu.Unlock()
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"access_token":"a2","refresh_token":"r2","token_type":"Bearer","expires_in":3600}}`))
		default:
			_, _ = w.Write([]byte(okBody(r.URL.Path)))
		}
	}))
	defer srv.Close()

	svc, mRepo, kc := setupServerSvc(t, srv.URL)
	require.NoError(t, kc.Set("agentre.server.refresh_token", "r1"))
	mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()

	_, err := svc.SyncPush(context.Background(), []syncwire.PushItem{{Kind: syncwire.KindProject, SyncID: "p-1"}})
	require.NoError(t, err)
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{syncwire.ContractVersion, syncwire.ContractVersion}, pushHeaders)
	assert.Equal(t, []string{""}, refreshHeaders)
}

func TestVersionMismatch_PausesEveryGatedRequestWithoutMoreNetwork(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUpgradeRequired)
		_, _ = w.Write([]byte(`{"code":30506,"msg":"version mismatch","data":{"server_version":"` + otherSyncVersion + `","client_version":"9.9.9"}}`))
	}))
	defer srv.Close()

	svc, mRepo, kc := setupServerSvc(t, srv.URL)
	require.NoError(t, kc.Set("agentre.server.refresh_token", "r1"))
	mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()

	_, err := svc.SyncPush(context.Background(), []syncwire.PushItem{{Kind: syncwire.KindProject, SyncID: "p-1"}})
	require.Error(t, err)
	var mismatch *syncwire.VersionMismatchError
	require.True(t, errors.As(err, &mismatch))
	assert.Equal(t, otherSyncVersion, mismatch.ServerVersion)
	assert.Equal(t, syncwire.ContractVersion, mismatch.ClientVersion, "our side is our own contract version, not the echoed client version")
	require.EqualValues(t, 1, hits.Load())

	for name, call := range gatedCalls(svc) {
		t.Run(name, func(t *testing.T) {
			err := call(context.Background())
			require.Error(t, err)
			var m *syncwire.VersionMismatchError
			assert.True(t, errors.As(err, &m), "paused request returns the typed mismatch")
		})
	}
	assert.EqualValues(t, 1, hits.Load(), "a paused gated request must not touch the network")
	assert.False(t, svc.Offline(), "a version mismatch is not an outage")

	// 登录与刷新凭据原样保留：不重刷、不登出。
	token, err := kc.Get("agentre.server.refresh_token")
	require.NoError(t, err)
	assert.Equal(t, "r1", token)
}

func Test426WithoutTheMismatchCode_IsAnOrdinaryErrorAndDoesNotPause(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUpgradeRequired)
		_, _ = w.Write([]byte(`{"code":123,"msg":"proxy wants an upgrade"}`))
	}))
	defer srv.Close()

	svc, mRepo, _ := setupServerSvc(t, srv.URL)
	mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()

	_, err := svc.SyncPush(context.Background(), []syncwire.PushItem{{Kind: syncwire.KindProject, SyncID: "p-1"}})
	require.Error(t, err)
	var mismatch *syncwire.VersionMismatchError
	assert.False(t, errors.As(err, &mismatch))
	assert.Nil(t, svc.SyncVersionMismatch())

	_, err = svc.SyncPush(context.Background(), []syncwire.PushItem{{Kind: syncwire.KindProject, SyncID: "p-1"}})
	require.Error(t, err)
	assert.EqualValues(t, 2, hits.Load(), "a non-contract 426 must not pause sync")
}

func TestUnreachableServer_IsNotAVersionMismatch(t *testing.T) {
	svc, mRepo, _ := setupServerSvc(t, "http://127.0.0.1:1")
	mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState("http://127.0.0.1:1"), nil).AnyTimes()

	_, err := svc.SyncPush(context.Background(), []syncwire.PushItem{{Kind: syncwire.KindProject, SyncID: "p-1"}})
	require.ErrorIs(t, err, server_svc.ErrServerUnreachable)
	var mismatch *syncwire.VersionMismatchError
	assert.False(t, errors.As(err, &mismatch))
	assert.Nil(t, svc.SyncVersionMismatch())
	assert.True(t, svc.Offline())
}

type healthzGate struct {
	mu      sync.Mutex
	version string
	status  int
	body    string
}

func (h *healthzGate) set(version string) {
	h.mu.Lock()
	h.version, h.status, h.body = version, http.StatusOK, ""
	h.mu.Unlock()
}

func (h *healthzGate) fail(status int, body string) {
	h.mu.Lock()
	h.status, h.body = status, body
	h.mu.Unlock()
}

func (h *healthzGate) respond(w http.ResponseWriter) {
	h.mu.Lock()
	defer h.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if h.status != 0 && h.status != http.StatusOK {
		w.WriteHeader(h.status)
		_, _ = w.Write([]byte(h.body))
		return
	}
	body := h.body
	if body == "" {
		body = `{"code":0,"msg":"ok","data":{"status":"ok","db_ping":true,"redis":true,"version":"v9","sync_version":"` + h.version + `"}}`
	}
	_, _ = w.Write([]byte(body))
}

func TestVersionRecovery_RechecksHealthzAndResumes(t *testing.T) {
	gate := &healthzGate{}
	gate.set(otherSyncVersion)
	var mismatchHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/healthz" {
			gate.respond(w)
			return
		}
		if r.URL.Path == "/v1/sync/push" {
			if mismatchHits.Add(1) == 1 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUpgradeRequired)
				_, _ = w.Write([]byte(`{"code":30506,"msg":"version mismatch","data":{"server_version":"` + otherSyncVersion + `","client_version":"0.1.0"}}`))
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(okBody(r.URL.Path)))
	}))
	defer srv.Close()

	svc, mRepo, _ := setupServerSvc(t, srv.URL)
	mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()

	_, err := svc.SyncPush(context.Background(), []syncwire.PushItem{{Kind: syncwire.KindProject, SyncID: "p-1"}})
	require.Error(t, err)
	require.NotNil(t, svc.SyncVersionMismatch())

	// 仍然不同：保持暂停并把展示的版本更新成最新一次 healthz 的答案。
	gate.set(newerSyncVersion)
	mismatch, err := svc.CheckSyncVersion(context.Background())
	require.NoError(t, err)
	require.NotNil(t, mismatch)
	assert.Equal(t, newerSyncVersion, mismatch.ServerVersion)
	require.NotNil(t, svc.SyncVersionMismatch())
	assert.Equal(t, newerSyncVersion, svc.SyncVersionMismatch().ServerVersion)

	// healthz 够不着：网络错误，保留上一次已知版本与暂停。
	gate.fail(http.StatusBadGateway, "<html>bad gateway</html>")
	mismatch, err = svc.CheckSyncVersion(context.Background())
	require.ErrorIs(t, err, server_svc.ErrServerUnreachable)
	assert.Nil(t, mismatch)
	require.NotNil(t, svc.SyncVersionMismatch())
	assert.Equal(t, newerSyncVersion, svc.SyncVersionMismatch().ServerVersion)

	// 版本一致：清掉状态，受约束的请求不再被暂停。
	gate.set(syncwire.ContractVersion)
	mismatch, err = svc.CheckSyncVersion(context.Background())
	require.NoError(t, err)
	assert.Nil(t, mismatch)
	assert.Nil(t, svc.SyncVersionMismatch())

	_, err = svc.SyncPush(context.Background(), []syncwire.PushItem{{Kind: syncwire.KindProject, SyncID: "p-1"}})
	require.NoError(t, err)
}

func TestVersionRecovery_HealthyHealthzWithoutSyncVersionIsStillAMismatch(t *testing.T) {
	var healthzHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/sync/push" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUpgradeRequired)
			_, _ = w.Write([]byte(`{"code":30506,"msg":"version mismatch","data":{"server_version":"` + otherSyncVersion + `","client_version":"0.1.0"}}`))
			return
		}
		if r.URL.Path == "/v1/healthz" {
			healthzHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"status":"ok","db_ping":true,"redis":true,"version":"v9"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(okBody(r.URL.Path)))
	}))
	defer srv.Close()

	svc, mRepo, _ := setupServerSvc(t, srv.URL)
	mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()

	_, err := svc.SyncPush(context.Background(), []syncwire.PushItem{{Kind: syncwire.KindProject, SyncID: "p-1"}})
	require.Error(t, err)

	mismatch, err := svc.CheckSyncVersion(context.Background())
	require.NoError(t, err)
	require.NotNil(t, mismatch)
	assert.Empty(t, mismatch.ServerVersion)
	assert.Equal(t, syncwire.ContractVersion, mismatch.ClientVersion)
	assert.EqualValues(t, 1, healthzHits.Load())
	assert.NotNil(t, svc.SyncVersionMismatch())
}

func TestVersionMismatch_LogoutClearsThePause(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/sync/push" {
			w.WriteHeader(http.StatusUpgradeRequired)
			_, _ = w.Write([]byte(`{"code":30506,"msg":"version mismatch","data":{"server_version":"` + otherSyncVersion + `","client_version":"0.1.0"}}`))
			return
		}
		_, _ = w.Write([]byte(okBody(r.URL.Path)))
	}))
	defer srv.Close()

	svc, mRepo, _ := setupServerSvc(t, srv.URL)
	mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()
	mRepo.EXPECT().ClearLoginFields(gomock.Any()).Return(nil)

	_, err := svc.SyncPush(context.Background(), []syncwire.PushItem{{Kind: syncwire.KindProject, SyncID: "p-1"}})
	require.Error(t, err)
	require.NotNil(t, svc.SyncVersionMismatch())

	require.NoError(t, svc.Logout(context.Background()))
	assert.Nil(t, svc.SyncVersionMismatch())
}

func TestVersionMismatch_ParallelGatedCallsAreRaceFreeAndStayPaused(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUpgradeRequired)
		_, _ = w.Write([]byte(`{"code":30506,"msg":"version mismatch","data":{"server_version":"` + otherSyncVersion + `","client_version":"0.1.0"}}`))
	}))
	defer srv.Close()

	svc, mRepo, _ := setupServerSvc(t, srv.URL)
	mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()

	_, err := svc.SyncPush(context.Background(), []syncwire.PushItem{{Kind: syncwire.KindProject, SyncID: "p-1"}})
	require.Error(t, err)
	require.EqualValues(t, 1, hits.Load())

	calls := gatedCalls(svc)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		for _, call := range calls {
			wg.Add(1)
			go func(call func(context.Context) error) {
				defer wg.Done()
				err := call(context.Background())
				var mismatch *syncwire.VersionMismatchError
				if !errors.As(err, &mismatch) {
					t.Errorf("expected typed mismatch, got %v", err)
				}
			}(call)
		}
	}
	wg.Wait()
	assert.EqualValues(t, 1, hits.Load())
}

// 登录前先核对 healthz 的同步版本；不一致时连设备码都不申请。
func TestStartLogin_RefusesBeforeDeviceAuthorizationOnVersionMismatch(t *testing.T) {
	var authorizeHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/healthz":
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"status":"ok","sync_version":"` + otherSyncVersion + `"}}`))
		case "/v1/oauth/device/authorize":
			authorizeHits.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	svc, mRepo, _ := setupServerSvc(t, srv.URL)
	mRepo.EXPECT().Get(gomock.Any()).Return(&server_state_entity.ServerState{ID: 1}, nil).AnyTimes()

	_, err := svc.StartLogin(context.Background(), srv.URL)
	require.Error(t, err)
	assert.EqualValues(t, 0, authorizeHits.Load())
	var coded *httputils.Error
	require.True(t, errors.As(err, &coded))
	assert.Equal(t, code.ServerSyncVersionMismatch, coded.Code)
	assert.Contains(t, coded.Msg, otherSyncVersion)
	assert.Contains(t, coded.Msg, syncwire.ContractVersion)
	assert.Contains(t, coded.Msg, "同一版本")
}

func TestStartLogin_RefusesWhenHealthzReportsNoSyncVersion(t *testing.T) {
	var authorizeHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/healthz":
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"status":"ok","version":"v9"}}`))
		case "/v1/oauth/device/authorize":
			authorizeHits.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	svc, mRepo, _ := setupServerSvc(t, srv.URL)
	mRepo.EXPECT().Get(gomock.Any()).Return(&server_state_entity.ServerState{ID: 1}, nil).AnyTimes()

	_, err := svc.StartLogin(context.Background(), srv.URL)
	require.Error(t, err)
	assert.EqualValues(t, 0, authorizeHits.Load())
	var coded *httputils.Error
	require.True(t, errors.As(err, &coded))
	assert.Equal(t, code.ServerSyncVersionMissing, coded.Code)
	assert.Contains(t, coded.Msg, syncwire.ContractVersion)
	assert.Contains(t, coded.Msg, "同一版本")
}

func TestCheckURL_AlsoRejectsADifferentSyncVersion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"status":"ok","sync_version":"` + otherSyncVersion + `"}}`))
	}))
	defer srv.Close()

	svc, _, _ := setupServerSvc(t, "http://unused")
	_, err := svc.CheckURL(context.Background(), srv.URL)
	require.Error(t, err)
	var coded *httputils.Error
	require.True(t, errors.As(err, &coded))
	assert.Equal(t, code.ServerSyncVersionMismatch, coded.Code)
}

// 未登录时 CheckURL / StartLogin 之外的行为不变：登录接口本身不是受约束请求。
func TestLoginEndpoints_DoNotCarryTheSyncContractHeader(t *testing.T) {
	var headers []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		headers = append(headers, r.Header.Get(syncwire.HeaderContractVersion))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/healthz":
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"status":"ok","sync_version":"` + syncwire.ContractVersion + `"}}`))
		case "/v1/oauth/device/authorize":
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"device_code":"dc","user_code":"X","verification_uri":"http://h","interval":1,"expires_in":60}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	svc, mRepo, _ := setupServerSvc(t, srv.URL)
	mRepo.EXPECT().Get(gomock.Any()).Return(&server_state_entity.ServerState{ID: 1}, nil).AnyTimes()
	mRepo.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	_, err := svc.StartLogin(context.Background(), srv.URL)
	require.NoError(t, err)
	mu.Lock()
	defer mu.Unlock()
	for _, header := range headers {
		assert.Empty(t, header)
	}
}

func TestVersionMismatchEvent_ReportsBothVersions(t *testing.T) {
	var mu sync.Mutex
	var events []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/sync/push" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUpgradeRequired)
			_, _ = w.Write([]byte(`{"code":30506,"msg":"version mismatch","data":{"server_version":"` + otherSyncVersion + `","client_version":"0.1.0"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(okBody(r.URL.Path)))
	}))
	defer srv.Close()

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	mRepo := mock_server_state_repo.NewMockServerStateRepo(ctrl)
	server_state_repo.RegisterServerState(mRepo)
	keychain.SetDefault(keychain.NewMemory())
	svc := server_svc.New(server_svc.NewHTTPClient(srv.URL, ""), func(payload any) {
		mu.Lock()
		defer mu.Unlock()
		if m, ok := payload.(map[string]any); ok {
			events = append(events, m)
		}
	})
	mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()

	_, err := svc.SyncPush(context.Background(), []syncwire.PushItem{{Kind: syncwire.KindProject, SyncID: "p-1"}})
	require.Error(t, err)
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, events, 1, "一次版本变化只该发一条事件，界面会据此刷新")
	assert.Equal(t, "sync_version_mismatch", events[len(events)-1]["kind"])
	body, err := json.Marshal(events[len(events)-1]["mismatch"])
	require.NoError(t, err)
	assert.JSONEq(t, `{"server_version":"`+otherSyncVersion+`","client_version":"`+syncwire.ContractVersion+`"}`, string(body))
}

// 本机路径与设备情况的上报不自己敲 healthz：暂停时它们不联网，恢复后（同步引擎
// 已经核对过版本）不需要重启就继续工作。
func TestLocalPathAndDeviceFactsReports_ResumeWithoutTheirOwnHealthz(t *testing.T) {
	gate := &healthzGate{}
	gate.set(otherSyncVersion)
	var healthzHits, pathHits, factHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/healthz":
			healthzHits.Add(1)
			gate.respond(w)
		case "/v1/sync/push":
			w.WriteHeader(http.StatusUpgradeRequired)
			_, _ = w.Write([]byte(`{"code":30506,"msg":"version mismatch","data":{"server_version":"` + otherSyncVersion + `","client_version":"0.1.0"}}`))
		case "/v1/sync/local-paths":
			pathHits.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))
		case syncwire.PathDeviceFacts:
			factHits.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))
		default:
			_, _ = w.Write([]byte(okBody(r.URL.Path)))
		}
	}))
	defer srv.Close()

	svc, mRepo, _ := setupServerSvc(t, srv.URL)
	mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()

	_, err := svc.SyncPush(context.Background(), []syncwire.PushItem{{Kind: syncwire.KindProject, SyncID: "p-1"}})
	require.Error(t, err)

	require.Error(t, svc.ReportLocalPaths(context.Background(), []syncwire.LocalPathItem{{ProjectSyncID: "p-1", Path: "/work"}}))
	require.Error(t, svc.(server_svc.DeviceFactsReporter).ReportDeviceFacts(context.Background(), &syncwire.DeviceFactsReport{CollectedAt: 1}))
	assert.EqualValues(t, 0, pathHits.Load())
	assert.EqualValues(t, 0, factHits.Load())
	assert.EqualValues(t, 0, healthzHits.Load(), "the reports must not drive recovery themselves")

	gate.set(syncwire.ContractVersion)
	mismatch, err := svc.CheckSyncVersion(context.Background())
	require.NoError(t, err)
	assert.Nil(t, mismatch)
	assert.EqualValues(t, 1, healthzHits.Load())

	require.NoError(t, svc.ReportLocalPaths(context.Background(), []syncwire.LocalPathItem{{ProjectSyncID: "p-1", Path: "/work"}}))
	require.NoError(t, svc.(server_svc.DeviceFactsReporter).ReportDeviceFacts(context.Background(), &syncwire.DeviceFactsReport{CollectedAt: 1}))
	assert.EqualValues(t, 1, pathHits.Load())
	assert.EqualValues(t, 1, factHits.Load())
}
