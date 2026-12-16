package plugin_svc_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

func jsonBodyReader(s string) io.Reader { return bytes.NewBufferString(s) }

type memPipe struct {
	in, out chan []byte
	done    chan struct{}
	once    *sync.Once
}

func memPipePair() (*memPipe, *memPipe) {
	a, b := make(chan []byte, 16), make(chan []byte, 16)
	done := make(chan struct{})
	once := &sync.Once{}
	return &memPipe{a, b, done, once}, &memPipe{b, a, done, once}
}

func (p *memPipe) ReadFrame() ([]byte, error) {
	select {
	case b := <-p.in:
		return b, nil
	case <-p.done:
		return nil, io.EOF
	}
}

func (p *memPipe) WriteFrame(b []byte) error {
	select {
	case p.out <- append([]byte(nil), b...):
		return nil
	case <-p.done:
		return io.EOF
	}
}

func (p *memPipe) Close() error          { p.once.Do(func() { close(p.done) }); return nil }
func (p *memPipe) Done() <-chan struct{} { return p.done }

func newTestWireCaller(t *testing.T, reg *protorpc.Registry) wirecall.Caller {
	t.Helper()
	clientPipe, serverPipe := memPipePair()
	clientConn := protorpc.NewConn(clientPipe, protorpc.NewRegistry())
	serverConn := protorpc.NewConn(serverPipe, reg)
	serverConn.SetAuth(protorpc.AuthState{Authenticated: true, DeviceFingerprint: "sha256:self", Kind: "desktop"})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		_ = clientPipe.Close()
		_ = serverPipe.Close()
	})
	go clientConn.Serve(ctx)
	go serverConn.Serve(ctx)
	return wirecall.On(clientConn)
}

func TestOAuthLoopback_ForwardsCallbackToTargetDeviceAndClosesOneShot(t *testing.T) {
	ctx := context.Background()
	repo := newMemPluginRepo()
	row := &plugin_entity.Plugin{Key: "linear", Name: "Linear", Version: "1.0.0", Enabled: true, Status: 1}
	require.NoError(t, row.SetSource(plugin_entity.Source{Type: syncwire.PluginSourceRemote, URL: "https://mcp.linear.app/mcp"}))
	require.NoError(t, row.SetManifest(syncwire.PluginManifest{
		Servers: []syncwire.PluginManifestServer{{Name: "main", Type: "http", URL: "https://mcp.linear.app/mcp"}},
	}))
	require.NoError(t, row.SetPlacement(plugin_entity.Placement{Mode: syncwire.PluginPlacementSession}))
	require.NoError(t, repo.Create(ctx, row))

	var (
		mu              sync.Mutex
		capturedRedir   string
		finishedState   string
		finishedCode    string
		finishCallCount int
	)

	reg := protorpc.NewRegistry()
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_OAUTH_START),
		func() *agentrewire.PluginOAuthStartRequest { return &agentrewire.PluginOAuthStartRequest{} },
		func(_ context.Context, r *agentrewire.PluginOAuthStartRequest) (*agentrewire.PluginOAuthStartResponse, error) {
			mu.Lock()
			capturedRedir = r.RedirectUri
			mu.Unlock()
			return &agentrewire.PluginOAuthStartResponse{
				AuthorizeUrl: "https://linear.app/oauth/authorize?state=st-999",
				State:        "st-999",
				ExpiresAt:    time.Now().Add(10 * time.Minute).UnixMilli(),
			}, nil
		})
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_OAUTH_FINISH),
		func() *agentrewire.PluginOAuthFinishRequest { return &agentrewire.PluginOAuthFinishRequest{} },
		func(_ context.Context, r *agentrewire.PluginOAuthFinishRequest) (*agentrewire.PluginOAuthFinishResponse, error) {
			mu.Lock()
			finishedState = r.State
			finishedCode = r.Code
			finishCallCount++
			mu.Unlock()
			return &agentrewire.PluginOAuthFinishResponse{
				Plugin: &agentrewire.DevicePluginState{
					SyncId: row.SyncID,
					Key:    row.Key,
					State:  syncwire.PluginStateReady,
				},
			}, nil
		})
	remoteCaller := newTestWireCaller(t, reg)

	svc := plugin_svc.New(plugin_svc.Deps{
		Plugins:       repo,
		Keychain:      keychain.NewMemory(),
		DataDir:       t.TempDir(),
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
		Dialer: pluginrpc.DialerFunc(func(_ context.Context, fp string) (pluginrpc.ConnLease, error) {
			require.Equal(t, "sha256:remote-box", fp)
			return pluginrpc.ConnLease{Caller: remoteCaller}, nil
		}),
	})
	defer func() { _ = svc.Close(ctx) }()

	startRes, err := svc.StartOAuth(ctx, row.SyncID, "sha256:remote-box")
	require.NoError(t, err)
	assert.Equal(t, "st-999", startRes.State)
	assert.Contains(t, startRes.AuthorizeURL, "https://linear.app/oauth/authorize")

	mu.Lock()
	redir := capturedRedir
	mu.Unlock()
	u, err := url.Parse(redir)
	require.NoError(t, err)
	assert.Equal(t, "http", u.Scheme)
	assert.Equal(t, "127.0.0.1", u.Hostname())
	assert.Equal(t, "/oauth/callback", u.Path)

	// 错误 state 返回 400 且不关闭监听。
	badResp, err := http.Get(redir + "?state=wrong&code=bad")
	require.NoError(t, err)
	_ = badResp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, badResp.StatusCode)

	// 正确 state 触发目标设备 OAuthFinish，返回 200 且响应页不含授权码。
	okResp, err := http.Get(redir + "?state=st-999&code=secret-auth-code-xyz")
	require.NoError(t, err)
	body, _ := io.ReadAll(okResp.Body)
	_ = okResp.Body.Close()
	assert.Equal(t, http.StatusOK, okResp.StatusCode)
	assert.NotContains(t, string(body), "secret-auth-code-xyz")

	mu.Lock()
	assert.Equal(t, "st-999", finishedState)
	assert.Equal(t, "secret-auth-code-xyz", finishedCode)
	assert.Equal(t, 1, finishCallCount)
	mu.Unlock()

	// 一次性监听器应在完成后迅速关闭。
	require.Eventually(t, func() bool {
		resp, gerr := http.Get(redir + "?state=st-999&code=again")
		if gerr != nil {
			return true
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusGone
	}, 2*time.Second, 20*time.Millisecond)
}

func TestDeviceOps_LocalAndRemoteRoutingAndInboundPort(t *testing.T) {
	ctx := context.Background()
	repo := newMemPluginRepo()
	kc := keychain.NewMemory()

	row := &plugin_entity.Plugin{Key: "gh", Name: "GitHub", Version: "1.0.0", Enabled: true, Status: 1}
	require.NoError(t, row.SetSource(plugin_entity.Source{Type: syncwire.PluginSourceRemote, URL: "https://example.com/mcp"}))
	require.NoError(t, row.SetManifest(syncwire.PluginManifest{
		Config: []syncwire.PluginConfigItem{{Key: "TOKEN", Secret: true, Required: true}},
	}))
	require.NoError(t, row.SetPlacement(plugin_entity.Placement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "sha256:self"}))
	require.NoError(t, repo.Create(ctx, row))

	var remoteSecretsCalls int
	reg := protorpc.NewRegistry()
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_SET_SECRETS),
		func() *agentrewire.PluginSetSecretsRequest { return &agentrewire.PluginSetSecretsRequest{} },
		func(_ context.Context, _ *agentrewire.PluginSetSecretsRequest) (*agentrewire.PluginSetSecretsResponse, error) {
			remoteSecretsCalls++
			return &agentrewire.PluginSetSecretsResponse{SecretsSet: []string{"TOKEN"}}, nil
		})
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_LOG),
		func() *agentrewire.PluginLogRequest { return &agentrewire.PluginLogRequest{} },
		func(_ context.Context, _ *agentrewire.PluginLogRequest) (*agentrewire.PluginLogResponse, error) {
			return &agentrewire.PluginLogResponse{Text: "remote log output"}, nil
		})
	remoteCaller := newTestWireCaller(t, reg)

	svc := plugin_svc.New(plugin_svc.Deps{
		Plugins:       repo,
		Keychain:      kc,
		DataDir:       t.TempDir(),
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
		Dialer: pluginrpc.DialerFunc(func(_ context.Context, fp string) (pluginrpc.ConnLease, error) {
			return pluginrpc.ConnLease{Caller: remoteCaller}, nil
		}),
	})
	defer func() { _ = svc.Close(ctx) }()

	// 同时给本机与远端设备分发密钥。
	require.NoError(t, svc.SetSecrets(ctx, row.SyncID, plugin_svc.SetPluginSecretsInput{
		Secrets:            map[string]string{"TOKEN": "ghp_secret_abc"},
		DeviceFingerprints: []string{"sha256:self", "sha256:other-box"},
	}))
	assert.Equal(t, 1, remoteSecretsCalls)
	val, err := kc.Get(plugin_svc.PluginSecretSlot(row.SyncID, "TOKEN"))
	require.NoError(t, err)
	assert.Equal(t, "ghp_secret_abc", val)

	// 读远端日志走 DeviceClient。
	logText, err := svc.GetDeviceLog(ctx, row.SyncID, "sha256:other-box")
	require.NoError(t, err)
	assert.Equal(t, "remote log output", logText)

	// 本地绑定码完整流程（含 InboundPluginPort 验证）。
	bindStart, err := svc.StartBind(ctx, row.SyncID)
	require.NoError(t, err)
	assert.Len(t, bindStart.Code, 6)

	port := svc.InboundPluginPort()
	require.NotNil(t, port)
	stResp, err := port.BindStatus(ctx, &agentrewire.PluginBindStatusRequest{
		PluginSyncId: row.SyncID,
		Code:         bindStart.Code,
	})
	require.NoError(t, err)
	assert.Equal(t, "waiting", stResp.GetState())
}
