package main

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// otherSyncVersion 是 server 报告的另一个同步契约版本:由当前版本推导,升版本时永远不会与它相等。
const otherSyncVersion = syncwire.ContractVersion + "-other"

// loginServer 是完整走一遍设备流的账号 server，记下每个请求及其同步契约版本头。
type loginServer struct {
	mu            sync.Mutex
	requests      []string
	versionHeader map[string]string
	server        *httptest.Server
}

func newLoginServer(t *testing.T, healthStatus int, healthBody string, snapshotStatus int, snapshotBody string) *loginServer {
	t.Helper()
	s := &loginServer{versionHeader: map[string]string{}}
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := r.Method + " " + r.URL.Path
		s.mu.Lock()
		s.requests = append(s.requests, request)
		s.versionHeader[r.URL.Path] = r.Header.Get(syncwire.HeaderContractVersion)
		s.mu.Unlock()
		switch r.URL.Path {
		case "/v1/healthz":
			assert.Empty(t, r.Header.Get("Authorization"))
			w.WriteHeader(healthStatus)
			_, _ = io.WriteString(w, healthBody)
		case "/v1/oauth/device/authorize":
			_, _ = io.WriteString(w, `{"device_code":"code-1","user_code":"ABCD","verification_uri":"https://verify.example/device","verification_uri_complete":"https://verify.example/device?user_code=ABCD","interval":1,"expires_in":60}`)
		case "/v1/oauth/device/token":
			_, _ = io.WriteString(w, `{"access_token":"device-token","token_type":"Bearer","expires_in":3600,"refresh_token":"refresh-token","refresh_expires_in":7200,"device_id":9}`)
		case "/v1/auth/me":
			_, _ = io.WriteString(w, `{"code":0,"msg":"ok","data":{"user_id":42,"device_id":9}}`)
		case syncwire.PathEngineSnapshot:
			w.WriteHeader(snapshotStatus)
			_, _ = io.WriteString(w, snapshotBody)
		default:
			t.Errorf("unexpected request %s", request)
		}
	}))
	t.Cleanup(s.server.Close)
	return s
}

func (s *loginServer) seen() ([]string, map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...), s.versionHeader
}

type loginRun struct {
	dir     string
	err     error
	opened  int
	out     string
	errOut  string
	onDisk  []byte
	initial []byte
}

func runLogin(t *testing.T, serverURL string, client loginHTTPDoer) loginRun {
	t.Helper()
	run := loginRun{dir: t.TempDir()}
	_, err := state.Load(run.dir)
	require.NoError(t, err)
	path := filepath.Join(run.dir, "state.json")
	run.initial, err = os.ReadFile(path) //nolint:gosec // G304: this test's own temp dir
	require.NoError(t, err)
	cmd := newLoginCmdWithDeps(loginDeps{
		dataDir: func() (string, error) { return run.dir, nil }, http: client,
		openBrowser: func(string) error { run.opened++; return nil },
		wait:        func(time.Duration) error { return nil },
		platform:    "linux", version: "dev", hostname: func() (string, error) { return "devbox", nil },
	})
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"--server", serverURL})
	run.err = cmd.Execute()
	run.out, run.errOut = out.String(), errOut.String()
	run.onDisk, err = os.ReadFile(path) //nolint:gosec // G304: this test's own temp dir
	require.NoError(t, err)
	return run
}

// Given server 报告的同步契约版本与本机相同，When 登录，Then 先核对 healthz 再申请设备码，
// 只有引擎快照那一个请求带版本头。
func TestLogin_GivenTheSameSyncVersion_ThenHealthIsCheckedBeforeTheDeviceCodeAndOnlyTheSnapshotIsGated(t *testing.T) {
	server := newLoginServer(t, http.StatusOK,
		`{"code":0,"msg":"ok","data":{"status":"ok","version":"v9.9.9","sync_version":"`+syncwire.ContractVersion+`"}}`,
		http.StatusOK, `{"code":0,"data":{}}`)

	run := runLogin(t, server.server.URL, server.server.Client())

	require.NoError(t, run.err)
	requests, headers := server.seen()
	assert.Equal(t, []string{
		"GET /v1/healthz", "POST /v1/oauth/device/authorize", "POST /v1/oauth/device/token",
		"GET /v1/auth/me", "GET " + syncwire.PathEngineSnapshot,
	}, requests)
	assert.Equal(t, map[string]string{
		"/v1/healthz": "", "/v1/oauth/device/authorize": "", "/v1/oauth/device/token": "", "/v1/auth/me": "",
		syncwire.PathEngineSnapshot: syncwire.ContractVersion,
	}, headers)
	assert.Equal(t, 1, run.opened)
}

// Given healthz 的同步契约版本不同或没有报告（产品版本不能顶替它），When 登录，Then 一个设备码
// 也不申请、不开浏览器、state.json 一个字节都不变，报错只摆出两端版本与「两端要用同一版本」。
func TestLogin_GivenADifferentOrMissingSyncVersion_ThenItIsRefusedBeforeAnyDeviceCode(t *testing.T) {
	for name, tc := range map[string]struct{ data, serverVersion string }{
		"different":                   {`{"status":"ok","version":"v1","sync_version":"` + otherSyncVersion + `"}`, `"` + otherSyncVersion + `"`},
		"missing":                     {`{"status":"ok","version":"` + syncwire.ContractVersion + `"}`, "did not report"},
		"almost equal (not trimmed)":  {`{"status":"ok","sync_version":" ` + syncwire.ContractVersion + `"}`, `" ` + syncwire.ContractVersion + `"`},
		"a v prefix is not stripped":  {`{"status":"ok","sync_version":"v` + syncwire.ContractVersion + `"}`, `"v` + syncwire.ContractVersion + `"`},
		"explicitly empty is missing": {`{"status":"ok","sync_version":""}`, "did not report"},
	} {
		t.Run(name, func(t *testing.T) {
			server := newLoginServer(t, http.StatusOK, `{"code":0,"msg":"ok","data":`+tc.data+`}`, http.StatusOK, `{}`)

			run := runLogin(t, server.server.URL, server.server.Client())

			require.Error(t, run.err)
			var mismatch *syncwire.VersionMismatchError
			require.ErrorAs(t, run.err, &mismatch)
			assert.Contains(t, run.err.Error(), tc.serverVersion)
			assert.Contains(t, run.err.Error(), `"`+syncwire.ContractVersion+`"`)
			assert.Contains(t, run.err.Error(), "both sides must use the same version")
			for _, blame := range []string{"upgrade", "update", "older", "newer", "outdated"} {
				assert.NotContains(t, run.err.Error(), blame)
			}
			requests, headers := server.seen()
			assert.Equal(t, []string{"GET /v1/healthz"}, requests)
			assert.Empty(t, headers["/v1/healthz"])
			assert.Zero(t, run.opened)
			assert.Equal(t, string(run.initial), string(run.onDisk))
		})
	}
}

// server 有问题（够不着、非 200、错误信封、不是 healthz 的 200）不是版本不一致：同样在申请
// 设备码之前停下，但不说版本。
func TestLogin_GivenTheServerIsUnhealthyOrUnreachable_ThenItIsAServerProblemNotAMismatch(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"503":                        {http.StatusServiceUnavailable, `{"code":0,"data":{"status":"ok","sync_version":"0.2.0"}}`},
		"204":                        {http.StatusNoContent, ``},
		"error envelope":             {http.StatusOK, `{"code":10001,"msg":"nope","data":{"status":"ok","sync_version":"0.2.0"}}`},
		"no status":                  {http.StatusOK, `{"code":0,"data":{"sync_version":"0.2.0"}}`},
		"a login page":               {http.StatusOK, `<html>sign in</html>`},
		"another service's JSON":     {http.StatusOK, `{"status":"ok","sync_version":"` + syncwire.ContractVersion + `"}`},
		"426 from healthz is no 426": {http.StatusUpgradeRequired, `{"code":30506,"data":{"server_version":"0.2.0"}}`},
	} {
		t.Run(name, func(t *testing.T) {
			server := newLoginServer(t, tc.status, tc.body, http.StatusOK, `{}`)

			run := runLogin(t, server.server.URL, server.server.Client())

			require.Error(t, run.err)
			var mismatch *syncwire.VersionMismatchError
			assert.False(t, errors.As(run.err, &mismatch))
			assert.NotContains(t, run.err.Error(), "same version")
			requests, _ := server.seen()
			assert.Equal(t, []string{"GET /v1/healthz"}, requests)
			assert.Zero(t, run.opened)
			assert.Equal(t, string(run.initial), string(run.onDisk))
		})
	}

	t.Run("unreachable", func(t *testing.T) {
		calls := 0
		run := runLogin(t, "http://account.example", roundTripDoer(func(r *http.Request) (*http.Response, error) {
			calls++
			assert.Equal(t, "/v1/healthz", r.URL.Path)
			return nil, errors.New("connection refused")
		}))
		require.Error(t, run.err)
		var mismatch *syncwire.VersionMismatchError
		assert.False(t, errors.As(run.err, &mismatch))
		assert.Equal(t, 1, calls)
		assert.Equal(t, string(run.initial), string(run.onDisk))
	})
}

type roundTripDoer func(*http.Request) (*http.Response, error)

func (f roundTripDoer) Do(r *http.Request) (*http.Response, error) { return f(r) }

// 登录后的第一次快照被 426 拒绝：登录本身已经成立，警告里写明两端版本。
func TestLogin_GivenTheFirstSnapshotIsRefusedForItsVersion_ThenLoginStandsAndBothVersionsAreShown(t *testing.T) {
	server := newLoginServer(t, http.StatusOK,
		`{"code":0,"data":{"status":"ok","sync_version":"`+syncwire.ContractVersion+`"}}`,
		http.StatusUpgradeRequired, `{"code":30506,"msg":"x","data":{"server_version":"`+otherSyncVersion+`","client_version":"echoed"}}`)

	run := runLogin(t, server.server.URL, server.server.Client())

	require.NoError(t, run.err)
	assert.Contains(t, run.errOut, `"`+otherSyncVersion+`"`)
	assert.Contains(t, run.errOut, `"`+syncwire.ContractVersion+`"`)
	assert.NotContains(t, run.errOut, "echoed")
	got, err := state.Load(run.dir)
	require.NoError(t, err)
	assert.True(t, got.IsLoggedIn())
}
