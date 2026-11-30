package devicefactsreport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/daemon/syncgate"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func report() *syncwire.DeviceFactsReport {
	return &syncwire.DeviceFactsReport{
		CollectedAt: 42,
		Runtimes:    []syncwire.RuntimeFact{{Runtime: "codex", Found: true, Version: "0.46.0"}},
	}
}

// Given 登录了账号的 agentred,When 上报设备情况,Then 用设备凭据 POST 到账号 server 的
// 设备情况端点,请求体就是那份情况。
func TestUploader_GivenLoggedInDaemon_WhenUploading_ThenPostsTheReportWithItsDeviceCredential(t *testing.T) {
	var got syncwire.DeviceFactsReport
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/prefix"+syncwire.PathDeviceFacts, r.URL.Path)
		assert.Equal(t, "Bearer device-token", r.Header.Get("Authorization"))
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		body, _ := io.ReadAll(r.Body)
		assert.NoError(t, json.Unmarshal(body, &got))
		_, _ = io.WriteString(w, `{"code":0,"msg":"ok","data":{}}`)
	}))
	t.Cleanup(server.Close)

	u := Uploader{
		LoggedIn: func() bool { return true }, ServerURL: func() string { return server.URL + "/prefix/" },
		AccessToken: func() string { return "device-token" }, HTTP: server.Client(),
	}
	require.NoError(t, u.Upload(context.Background(), report()))
	assert.Equal(t, *report(), got)
}

// server 还没有这个端点(404)或答了业务错误:上报失败但只是一个错误,由调用方下次重试。
func TestUploader_GivenServerWithoutEndpoint_ThenUploadFailsWithoutPanicking(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"404": func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) },
		"business error": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"code":10001,"msg":"nope"}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(handler)
			t.Cleanup(server.Close)
			u := Uploader{
				LoggedIn: func() bool { return true }, ServerURL: func() string { return server.URL },
				AccessToken: func() string { return "t" }, HTTP: server.Client(),
			}
			assert.Error(t, u.Upload(context.Background(), report()))
		})
	}
}

// 未登录账号的 agentred 只供已配对桌面端直读:一个请求都不发。
func TestUploader_GivenLoggedOutDaemon_ThenSendsNothing(t *testing.T) {
	called := false
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	t.Cleanup(server.Close)
	u := Uploader{
		LoggedIn: func() bool { return false }, ServerURL: func() string { return server.URL },
		AccessToken: func() string { return "t" }, HTTP: server.Client(),
	}
	assert.ErrorIs(t, u.Upload(context.Background(), report()), ErrNotLoggedIn)
	assert.False(t, called)
}

// 版本被拒之后不再发请求；反代自己的 426 只是一次失败的上报。
func TestUploader_GivenA426_ThenOnlyTheVersionRefusalStopsFurtherUploads(t *testing.T) {
	for name, tc := range map[string]struct {
		body     string
		requests int
	}{
		"version refusal": {`{"code":30506,"data":{"server_version":"0.2.0"}}`, 1},
		"a proxy's 426":   {`upgrade required`, 2},
	} {
		t.Run(name, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				assert.Equal(t, syncwire.ContractVersion, r.Header.Get(syncwire.HeaderContractVersion))
				w.WriteHeader(http.StatusUpgradeRequired)
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(server.Close)
			u := Uploader{
				LoggedIn: func() bool { return true }, ServerURL: func() string { return server.URL },
				AccessToken: func() string { return "t" }, HTTP: server.Client(), Gate: syncgate.New(nil),
			}
			for range 2 {
				err := u.Upload(context.Background(), report())
				var mismatch *syncwire.VersionMismatchError
				assert.Equal(t, tc.requests == 1, errors.As(err, &mismatch), "%v", err)
				assert.Error(t, err)
			}
			assert.Equal(t, tc.requests, requests)
		})
	}
}

// 应答到的时候已经换了账号连接：不算报成功，否则新连接会以为 server 已经有这份情况。
func TestUploader_GivenTheConnectionChangesMeanwhile_ThenTheReportDoesNotCountAsUploaded(t *testing.T) {
	st, err := state.Load(t.TempDir())
	require.NoError(t, err)
	st.Login("42", state.AccountCredential{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		st.Login("43", state.AccountCredential{})
		_, _ = io.WriteString(w, `{"code":0}`)
	}))
	t.Cleanup(server.Close)
	u := Uploader{
		LoggedIn: st.IsLoggedIn, ServerURL: func() string { return server.URL },
		AccessToken: func() string { return "t" }, HTTP: server.Client(), Gate: syncgate.New(st.AccountConnection),
	}
	assert.ErrorIs(t, u.Upload(context.Background(), report()), syncgate.ErrSuperseded)
}

// 拿到凭条之后、取凭据时换了账号：旧账号采集的情况不能用新账号的凭据发出去，一个请求都不发。
func TestUploader_GivenTheConnectionChangesWhileReadingTheCredential_ThenNothingIsSent(t *testing.T) {
	st, err := state.Load(t.TempDir())
	require.NoError(t, err)
	st.Login("42", state.AccountCredential{})
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		_, _ = io.WriteString(w, `{"code":0}`)
	}))
	t.Cleanup(server.Close)
	gate := syncgate.New(st.AccountConnection)
	u := Uploader{
		LoggedIn: st.IsLoggedIn, ServerURL: func() string { return server.URL }, HTTP: server.Client(),
		Gate: gate, CollectedIn: gate.Epoch,
		AccessToken: func() string { st.Login("43", state.AccountCredential{}); return "new-account-token" },
	}
	require.ErrorIs(t, u.Upload(context.Background(), report()), syncgate.ErrSuperseded)
	assert.Zero(t, requests)
}
