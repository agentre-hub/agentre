package server_svc_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func pluginUIClient(t *testing.T, svc server_svc.ServerSvc) server_svc.PluginUIClient {
	t.Helper()
	client, ok := svc.(server_svc.PluginUIClient)
	require.True(t, ok)
	return client
}

type recordedRequest struct {
	method, path, auth, version string
	body                        []byte
}

// pluginUIServer 起一个按路径回固定应答的假 server，并记下收到的请求。
func pluginUIServer(t *testing.T, status int, reply string) (*httptest.Server, *atomic.Pointer[recordedRequest]) {
	t.Helper()
	var last atomic.Pointer[recordedRequest]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		last.Store(&recordedRequest{
			method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization"),
			version: r.Header.Get(syncwire.HeaderContractVersion), body: raw,
		})
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(srv.Close)
	return srv, &last
}

// Given 已登录，When 预览、安装与启用带界面的插件，
// Then 请求带账号凭据与同步版本头发到契约里的端点，应答原样交回；撞上的占用者随结果返回而不是错误。
func TestPluginUIClient_GivenSignedIn_SendsContractRequestsAndReturnsResults(t *testing.T) {
	ctx := context.Background()

	srv, last := pluginUIServer(t, http.StatusOK,
		`{"code":0,"msg":"ok","data":{"key":"quill","name":"Quill","version":"1.0.0","source":{"type":"git","url":"https://example.com/q","commit":"c1"},"manifest":{"ui":{"api":1,"entry":{"path":"index.html","sha256":"aa","size":3}}},"conflicts":[{"sync_id":"p-2","name":"Other","claims":[{"placement":"tag","name":"quill"}]}]}}`)
	svc, state, _ := setupIntrospectSvc(t, srv.URL, "tok")
	state.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()
	preview, err := pluginUIClient(t, svc).PreviewPlugin(ctx, syncwire.PluginPreviewRequest{
		Key: "quill", Source: syncwire.PluginSourceRef{Type: "git", URL: "https://example.com/q", Commit: "c1"},
	})
	require.NoError(t, err)
	assert.Equal(t, "Quill", preview.Name)
	assert.Equal(t, "p-2", preview.Conflicts[0].SyncID)
	got := last.Load()
	assert.Equal(t, http.MethodPost, got.method)
	assert.Equal(t, syncwire.PathPluginPreview, got.path)
	assert.Equal(t, "Bearer tok", got.auth)
	assert.Equal(t, syncwire.ContractVersion, got.version)
	var sent syncwire.PluginPreviewRequest
	require.NoError(t, json.Unmarshal(got.body, &sent))
	assert.Equal(t, "c1", sent.Source.Commit)

	srv, last = pluginUIServer(t, http.StatusOK,
		`{"code":0,"msg":"ok","data":{"sync_id":"p-1","version":9,"payload":{"key":"quill","name":"Quill","version":"1.0.0","enabled":true}}}`)
	svc, state, _ = setupIntrospectSvc(t, srv.URL, "tok")
	state.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()
	installed, err := pluginUIClient(t, svc).InstallPlugin(ctx, syncwire.PluginInstallRequest{Key: "quill"})
	require.NoError(t, err)
	assert.Equal(t, "p-1", installed.SyncID)
	assert.Equal(t, int64(9), installed.Version)
	assert.Equal(t, "quill", installed.Payload.Key)
	assert.Equal(t, syncwire.PathPluginInstall, last.Load().path)

	srv, last = pluginUIServer(t, http.StatusOK,
		`{"code":0,"msg":"ok","data":{"conflicts":[{"sync_id":"p-2","name":"Other","claims":[]}]}}`)
	svc, state, _ = setupIntrospectSvc(t, srv.URL, "tok")
	state.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()
	enabled, err := pluginUIClient(t, svc).EnablePlugin(ctx, syncwire.PluginEnableRequest{SyncID: "p-1"})
	require.NoError(t, err)
	assert.Zero(t, enabled.Version)
	assert.Equal(t, "Other", enabled.Conflicts[0].Name)
	assert.Equal(t, syncwire.PathPluginEnable, last.Load().path)
}

// Given server 按业务码拒绝，Then 交回带业务码（清单问题另带是哪一项）的类型化错误，且不含 server 的原文；
// 5xx 与连不上则是「server 够不着」。
func TestPluginUIClient_GivenRefusal_ReturnsTheCodeWithoutServerText(t *testing.T) {
	ctx := context.Background()
	refuse := func(status int, reply string) error {
		srv, _ := pluginUIServer(t, status, reply)
		svc, state, _ := setupIntrospectSvc(t, srv.URL, "tok")
		state.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()
		_, err := pluginUIClient(t, svc).InstallPlugin(ctx, syncwire.PluginInstallRequest{Key: "quill"})
		require.Error(t, err)
		return err
	}

	err := refuse(http.StatusBadRequest, `{"code":31603,"msg":"blocked address 10.0.0.7"}`)
	var refused *server_svc.PluginUIError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, syncwire.CodePluginSourceRefused, refused.Code)
	assert.NotContains(t, err.Error(), "10.0.0.7")
	assert.False(t, server_svc.IsUnreachable(err))

	err = refuse(http.StatusBadRequest,
		`{"code":31607,"msg":"bad","data":{"path":"plugin.json","field":"ui.entry","detail":"file does not exist"}}`)
	require.ErrorAs(t, err, &refused)
	require.NotNil(t, refused.Problem)
	assert.Equal(t, "ui.entry", refused.Problem.Field)

	assert.True(t, server_svc.IsUnreachable(refuse(http.StatusBadGateway, "<html>bad gateway</html>")))
	assert.True(t, server_svc.IsUnreachable(refuse(http.StatusInternalServerError, `{"code":-1,"msg":"boom"}`)))

	var mismatch *syncwire.VersionMismatchError
	require.ErrorAs(t, refuse(http.StatusUpgradeRequired,
		`{"code":30506,"msg":"x","data":{"server_version":"9.9.9"}}`), &mismatch)
}

// Given access token 过期，When 安装，Then 刷新一次凭据后重试并成功。
func TestPluginUIClient_GivenExpiredToken_RefreshesAndRetries(t *testing.T) {
	var installs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/oauth/token/refresh" {
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"access_token":"tok-2","refresh_token":"rt-2"}}`))
			return
		}
		if installs.Add(1); r.Header.Get("Authorization") != "Bearer tok-2" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":30101,"msg":"unauthorized"}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"sync_id":"p-1","version":3}}`))
	}))
	defer srv.Close()
	svc, state, kc := setupIntrospectSvc(t, srv.URL, "stale")
	st := loggedInState(srv.URL)
	require.NoError(t, kc.Set(st.KeychainAccount, "rt-1"))
	state.EXPECT().Get(gomock.Any()).Return(st, nil).AnyTimes()

	res, err := pluginUIClient(t, svc).InstallPlugin(context.Background(), syncwire.PluginInstallRequest{Key: "quill"})
	require.NoError(t, err)
	assert.Equal(t, "p-1", res.SyncID)
	assert.Equal(t, int32(2), installs.Load())
}

// Given 已登录，When 按哈希取界面文件，Then 带凭据取回原文；没有这个文件与超过登记大小都是错误；未登录不发请求。
func TestPluginUIClient_GetPluginFile(t *testing.T) {
	ctx := context.Background()
	srv, last := pluginUIServer(t, http.StatusOK, "<html>hi</html>")
	svc, state, _ := setupIntrospectSvc(t, srv.URL, "tok")
	state.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()
	client := pluginUIClient(t, svc)

	body, err := client.GetPluginFile(ctx, "abc123", 15)
	require.NoError(t, err)
	assert.Equal(t, "<html>hi</html>", string(body))
	assert.Equal(t, "/v1/plugins/files/abc123", last.Load().path)
	assert.Equal(t, "Bearer tok", last.Load().auth)
	assert.Equal(t, syncwire.ContractVersion, last.Load().version)

	_, err = client.GetPluginFile(ctx, "abc123", 14)
	require.Error(t, err)

	missing, _ := pluginUIServer(t, http.StatusNotFound, `{"code":30001,"msg":"not found"}`)
	svc, state, _ = setupIntrospectSvc(t, missing.URL, "tok")
	state.EXPECT().Get(gomock.Any()).Return(loggedInState(missing.URL), nil).AnyTimes()
	_, err = pluginUIClient(t, svc).GetPluginFile(ctx, "abc123", 15)
	require.ErrorIs(t, err, server_svc.ErrPluginFileNotFound)

	idle, untouched := pluginUIServer(t, http.StatusOK, "")
	svc, state, _ = setupIntrospectSvc(t, idle.URL, "")
	state.EXPECT().Get(gomock.Any()).Return(&server_state_entity.ServerState{ID: 1}, nil).AnyTimes()
	_, err = pluginUIClient(t, svc).GetPluginFile(ctx, "abc123", 15)
	require.True(t, errors.Is(err, server_svc.ErrNotLoggedIn))
	assert.Nil(t, untouched.Load())
}
