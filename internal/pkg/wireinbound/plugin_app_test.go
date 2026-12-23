package wireinbound

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

type fakePlugins struct {
	calls []string
}

func (f *fakePlugins) SetSecrets(context.Context, *agentrewire.PluginSetSecretsRequest) (*agentrewire.PluginSetSecretsResponse, error) {
	f.calls = append(f.calls, "setSecrets")
	return &agentrewire.PluginSetSecretsResponse{SecretsSet: []string{"TOKEN"}}, nil
}

func (f *fakePlugins) Retry(context.Context, *agentrewire.PluginRetryRequest) (*agentrewire.PluginRetryResponse, error) {
	f.calls = append(f.calls, "retry")
	return &agentrewire.PluginRetryResponse{Plugin: &agentrewire.DevicePluginState{SyncId: "p1", State: "ready"}}, nil
}

func (f *fakePlugins) Log(context.Context, *agentrewire.PluginLogRequest) (*agentrewire.PluginLogResponse, error) {
	f.calls = append(f.calls, "log")
	return &agentrewire.PluginLogResponse{Text: "started\n"}, nil
}

func (f *fakePlugins) OAuthStart(context.Context, *agentrewire.PluginOAuthStartRequest) (*agentrewire.PluginOAuthStartResponse, error) {
	f.calls = append(f.calls, "oauthStart")
	return &agentrewire.PluginOAuthStartResponse{AuthorizeUrl: "https://auth.example.com", State: "s1", ExpiresAt: 1000}, nil
}

func (f *fakePlugins) OAuthFinish(context.Context, *agentrewire.PluginOAuthFinishRequest) (*agentrewire.PluginOAuthFinishResponse, error) {
	f.calls = append(f.calls, "oauthFinish")
	return &agentrewire.PluginOAuthFinishResponse{Plugin: &agentrewire.DevicePluginState{SyncId: "p1", State: "ready"}}, nil
}

func (f *fakePlugins) BindStart(context.Context, *agentrewire.PluginBindStartRequest) (*agentrewire.PluginBindStartResponse, error) {
	f.calls = append(f.calls, "bindStart")
	return &agentrewire.PluginBindStartResponse{Code: "123456", ExpiresAt: 2000}, nil
}

func (f *fakePlugins) BindStatus(context.Context, *agentrewire.PluginBindStatusRequest) (*agentrewire.PluginBindStatusResponse, error) {
	f.calls = append(f.calls, "bindStatus")
	return &agentrewire.PluginBindStatusResponse{State: "waiting"}, nil
}

func (f *fakePlugins) Events(context.Context, *agentrewire.PluginEventsRequest) (*agentrewire.PluginEventsResponse, error) {
	f.calls = append(f.calls, "events")
	return &agentrewire.PluginEventsResponse{AcceptedIds: []string{"ev-1"}}, nil
}

func (f *fakePlugins) CallTool(context.Context, *agentrewire.PluginCallToolRequest) (*agentrewire.PluginCallToolResponse, error) {
	f.calls = append(f.calls, "callTool")
	return &agentrewire.PluginCallToolResponse{ResultJson: []byte(`{"ok":true}`)}, nil
}

func (f *fakePlugins) CallOpen(context.Context, *agentrewire.PluginCallOpenRequest) (*agentrewire.PluginCallOpenResponse, error) {
	f.calls = append(f.calls, "callOpen")
	return &agentrewire.PluginCallOpenResponse{HeldOpen: true}, nil
}

func (f *fakePlugins) Catalog(context.Context, *agentrewire.PluginCatalogRequest) (*agentrewire.PluginCatalogResponse, error) {
	f.calls = append(f.calls, "catalog")
	return &agentrewire.PluginCatalogResponse{CatalogJson: []byte(`{"plugins":[]}`), FetchedAt: 3000}, nil
}

type fakeApps struct {
	calls []string
}

func (f *fakeApps) List(context.Context, *agentrewire.AppListRequest) (*agentrewire.AppListResponse, error) {
	f.calls = append(f.calls, "list")
	return &agentrewire.AppListResponse{Apps: []*agentrewire.DeviceAppState{{Id: "a1", State: "running"}}}, nil
}

func (f *fakeApps) Install(context.Context, *agentrewire.AppInstallRequest) (*agentrewire.AppInstallResponse, error) {
	f.calls = append(f.calls, "install")
	return &agentrewire.AppInstallResponse{App: &agentrewire.DeviceAppState{Id: "a1", State: "starting"}}, nil
}

func (f *fakeApps) Control(context.Context, *agentrewire.AppControlRequest) (*agentrewire.AppControlResponse, error) {
	f.calls = append(f.calls, "control")
	return &agentrewire.AppControlResponse{App: &agentrewire.DeviceAppState{Id: "a1", State: "stopped"}}, nil
}

func (f *fakeApps) Update(context.Context, *agentrewire.AppUpdateRequest) (*agentrewire.AppUpdateResponse, error) {
	f.calls = append(f.calls, "update")
	return &agentrewire.AppUpdateResponse{App: &agentrewire.DeviceAppState{Id: "a1", Autostart: true}}, nil
}

func (f *fakeApps) Log(context.Context, *agentrewire.AppLogRequest) (*agentrewire.AppLogResponse, error) {
	f.calls = append(f.calls, "log")
	return &agentrewire.AppLogResponse{Text: "listening\n"}, nil
}

func (f *fakeApps) Open(context.Context, *agentrewire.AppOpenRequest) (*agentrewire.AppOpenResponse, error) {
	f.calls = append(f.calls, "open")
	return &agentrewire.AppOpenResponse{MappingId: 42, LocalPort: 8080, Path: "/"}, nil
}

func (f *fakeApps) AgentAnswer(context.Context, *agentrewire.AppAgentAnswerRequest) (*agentrewire.AppAgentAnswerResponse, error) {
	f.calls = append(f.calls, "agentAnswer")
	return &agentrewire.AppAgentAnswerResponse{App: &agentrewire.DeviceAppState{Id: "a1"}}, nil
}

func (f *fakeApps) Sessions(context.Context, *agentrewire.AppSessionsRequest) (*agentrewire.AppSessionsResponse, error) {
	f.calls = append(f.calls, "sessions")
	return &agentrewire.AppSessionsResponse{}, nil
}

func dialPeripheralWithAuth(t *testing.T, deps PeripheralDeps, auth protorpc.AuthState) (context.Context, *protorpc.Conn) {
	t.Helper()
	registry := protorpc.NewRegistry()
	RegisterPeripheralMethods(registry, deps)
	clientTransport, serverTransport := peripheralPipePair()
	client := protorpc.NewConn(clientTransport, protorpc.NewRegistry())
	server := protorpc.NewConn(serverTransport, registry)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go client.Serve(ctx)
	go server.Serve(ctx)
	if auth.Authenticated || auth.Kind != "" || auth.DeviceFingerprint != "" {
		server.SetAuth(auth)
	}
	return ctx, client
}

func callAllPluginMethods(ctx context.Context, client *protorpc.Conn) map[string]error {
	errs := map[string]error{}
	_, errs["setSecrets"] = wirecall.PluginSetSecrets(ctx, wirecall.On(client), &agentrewire.PluginSetSecretsRequest{Subject: &agentrewire.SecretSubject{Kind: "plugin", Id: "p1"}})
	_, errs["retry"] = wirecall.PluginRetry(ctx, wirecall.On(client), &agentrewire.PluginRetryRequest{PluginSyncId: "p1"})
	_, errs["log"] = wirecall.PluginLog(ctx, wirecall.On(client), &agentrewire.PluginLogRequest{PluginSyncId: "p1"})
	_, errs["oauthStart"] = wirecall.PluginOAuthStart(ctx, wirecall.On(client), &agentrewire.PluginOAuthStartRequest{PluginSyncId: "p1", RedirectUri: "http://127.0.0.1/cb"})
	_, errs["oauthFinish"] = wirecall.PluginOAuthFinish(ctx, wirecall.On(client), &agentrewire.PluginOAuthFinishRequest{PluginSyncId: "p1", State: "s1", Code: "c1"})
	_, errs["bindStart"] = wirecall.PluginBindStart(ctx, wirecall.On(client), &agentrewire.PluginBindStartRequest{PluginSyncId: "p1"})
	_, errs["bindStatus"] = wirecall.PluginBindStatus(ctx, wirecall.On(client), &agentrewire.PluginBindStatusRequest{PluginSyncId: "p1", Code: "123456"})
	_, errs["events"] = wirecall.PluginEvents(ctx, wirecall.On(client), &agentrewire.PluginEventsRequest{PluginSyncId: "p1"})
	_, errs["callTool"] = wirecall.PluginCallTool(ctx, wirecall.On(client), &agentrewire.PluginCallToolRequest{PluginSyncId: "p1", Tool: "t1"})
	_, errs["callOpen"] = wirecall.PluginCallOpen(ctx, wirecall.On(client), &agentrewire.PluginCallOpenRequest{ConversationId: "c1", PluginSyncId: "p1", CallId: "k1", Tool: "t1", Origin: &agentrewire.PluginCallOpenRequest_Page{Page: &agentrewire.PluginCallPage{CallId: "k0"}}})
	_, errs["catalog"] = wirecall.PluginCatalog(ctx, wirecall.On(client), &agentrewire.PluginCatalogRequest{Url: "https://example.com/index.json"})
	return errs
}

func callAllAppMethods(ctx context.Context, client *protorpc.Conn) map[string]error {
	errs := map[string]error{}
	_, errs["list"] = wirecall.AppList(ctx, wirecall.On(client), &agentrewire.AppListRequest{})
	_, errs["install"] = wirecall.AppInstall(ctx, wirecall.On(client), &agentrewire.AppInstallRequest{Source: &agentrewire.AppInstallSource{Type: "directory", Path: "/tmp/a"}})
	_, errs["control"] = wirecall.AppControl(ctx, wirecall.On(client), &agentrewire.AppControlRequest{AppId: "a1", Action: "restart"})
	_, errs["update"] = wirecall.AppUpdate(ctx, wirecall.On(client), &agentrewire.AppUpdateRequest{AppId: "a1"})
	_, errs["log"] = wirecall.AppLog(ctx, wirecall.On(client), &agentrewire.AppLogRequest{AppId: "a1"})
	_, errs["open"] = wirecall.AppOpen(ctx, wirecall.On(client), &agentrewire.AppOpenRequest{AppId: "a1"})
	_, errs["agentAnswer"] = wirecall.AppAgentAnswer(ctx, wirecall.On(client), &agentrewire.AppAgentAnswerRequest{AppId: "a1", Allow: true})
	_, errs["sessions"] = wirecall.AppSessions(ctx, wirecall.On(client), &agentrewire.AppSessionsRequest{AppId: "a1"})
	return errs
}

// Given 宿主提供了 PluginPort 与 AppPort，When 同账号执行端调齐全部 18 个方法，
// Then 每一个方法都到达对应端口并返回应答。
func TestPluginsAndApps_GivenPorts_WhenAnAuthenticatedExecutorCalls_ThenAll18MethodsReachPorts(t *testing.T) {
	t.Parallel()

	plugins := &fakePlugins{}
	apps := &fakeApps{}
	ctx, client := dialPeripheralWithAuth(t, PeripheralDeps{Plugins: plugins, Apps: apps}, protorpc.AuthState{
		Authenticated: true, DeviceFingerprint: "sha256:desk", AccountID: "42", Kind: "desktop",
	})

	for name, err := range callAllPluginMethods(ctx, client) {
		require.NoError(t, err, name)
	}
	for name, err := range callAllAppMethods(ctx, client) {
		require.NoError(t, err, name)
	}
	assert.ElementsMatch(t, []string{
		"setSecrets", "retry", "log", "oauthStart", "oauthFinish",
		"bindStart", "bindStatus", "events", "callTool", "callOpen", "catalog",
	}, plugins.calls)
	assert.ElementsMatch(t, []string{
		"list", "install", "control", "update", "log", "open", "agentAnswer", "sessions",
	}, apps.calls)
}

// Given 宿主没有装配插件/应用能力（端口为 nil），When 已鉴权的对端调用 18 个方法中的任意一个，
// Then 返回协议约定的 method not found（-32601），且注册面仍覆盖全部 18 个方法。
func TestPluginsAndApps_GivenNilPorts_WhenAuthenticatedPeerCalls_ThenMethodNotFound(t *testing.T) {
	t.Parallel()

	ctx, client := dialPeripheralWithAuth(t, PeripheralDeps{}, protorpc.AuthState{
		Authenticated: true, DeviceFingerprint: "sha256:desk", Kind: "desktop",
	})

	for name, err := range callAllPluginMethods(ctx, client) {
		var rpcErr *protorpc.Error
		require.ErrorAs(t, err, &rpcErr, name)
		assert.Equal(t, protorpc.CodeMethodNotFound, rpcErr.Code, name)
	}
	for name, err := range callAllAppMethods(ctx, client) {
		var rpcErr *protorpc.Error
		require.ErrorAs(t, err, &rpcErr, name)
		assert.Equal(t, protorpc.CodeMethodNotFound, rpcErr.Code, name)
	}
}

// Given 未鉴权的连接，When 它调用 18 个方法中的任意一个（无论端口是否装配），
// Then 一律以 -32001 拒绝，且不会触达端口。
func TestPluginsAndApps_GivenUnauthenticatedCaller_WhenAnyMethodCalled_ThenRejectedBeforePort(t *testing.T) {
	t.Parallel()

	plugins := &fakePlugins{}
	apps := &fakeApps{}
	ctx, client := dialPeripheralWithAuth(t, PeripheralDeps{Plugins: plugins, Apps: apps}, protorpc.AuthState{})

	for name, err := range callAllPluginMethods(ctx, client) {
		var rpcErr *protorpc.Error
		require.ErrorAs(t, err, &rpcErr, name)
		assert.Equal(t, int32(-32001), rpcErr.Code, name)
	}
	for name, err := range callAllAppMethods(ctx, client) {
		var rpcErr *protorpc.Error
		require.ErrorAs(t, err, &rpcErr, name)
		assert.Equal(t, int32(-32001), rpcErr.Code, name)
	}
	assert.Empty(t, plugins.calls)
	assert.Empty(t, apps.calls)
}

// Given 浏览器控制台（relay_client）或 server 镜像（server_mirror）连接，
// When 它调用仅限执行端之间的 PLUGIN_EVENTS / PLUGIN_CALL_TOOL，
// Then 以 CodeScopeDenied（-32005）拒绝；而其余 16 个面向控制台的方法照常通过。
// 反之，已配对未登录的局域网桌面端（Kind 为空）与同账号 agentred 均获准调用。
func TestPluginsAndApps_GivenCallerClasses_ThenExecutorOnlyGateEnforcedAndLanPairedDesktopAllowed(t *testing.T) {
	t.Parallel()

	t.Run("console rejected on executor-only methods but allowed on others", func(t *testing.T) {
		t.Parallel()
		plugins := &fakePlugins{}
		apps := &fakeApps{}
		ctx, client := dialPeripheralWithAuth(t, PeripheralDeps{Plugins: plugins, Apps: apps}, protorpc.AuthState{
			Authenticated: true, DeviceFingerprint: "sha256:browser", AccountID: "42", Kind: "relay_client",
		})
		for name, err := range callAllPluginMethods(ctx, client) {
			if name == "events" || name == "callTool" {
				var rpcErr *protorpc.Error
				require.ErrorAs(t, err, &rpcErr, name)
				assert.Equal(t, rpcerror.CodeScopeDenied, rpcErr.Code, name)
				continue
			}
			require.NoError(t, err, name)
		}
		for name, err := range callAllAppMethods(ctx, client) {
			require.NoError(t, err, name)
		}
		assert.NotContains(t, plugins.calls, "events")
		assert.NotContains(t, plugins.calls, "callTool")
	})

	t.Run("lan-paired desktop (empty Kind) and same-account agentred allowed on all 18", func(t *testing.T) {
		t.Parallel()
		for _, kind := range []string{"", "agentred"} {
			plugins := &fakePlugins{}
			apps := &fakeApps{}
			ctx, client := dialPeripheralWithAuth(t, PeripheralDeps{Plugins: plugins, Apps: apps}, protorpc.AuthState{
				Authenticated: true, DeviceFingerprint: "sha256:peer", Kind: kind,
			})
			for name, err := range callAllPluginMethods(ctx, client) {
				require.NoError(t, err, kind+" "+name)
			}
			for name, err := range callAllAppMethods(ctx, client) {
				require.NoError(t, err, kind+" "+name)
			}
		}
	})
}

// Given wireinbound.Contract()，Then 18 个新方法都在契约表里、两侧宿主都必须答得出，
// 且 PLUGIN_EVENTS / PLUGIN_CALL_TOOL 不把控制台列为调用方。
func TestContract_PluginAndAppRowsPresentOnBothHosts(t *testing.T) {
	t.Parallel()

	byMethod := map[agentrewire.RpcMethod]Requirement{}
	for _, req := range Contract() {
		byMethod[req.Method] = req
	}

	executorOnly := map[agentrewire.RpcMethod]bool{
		agentrewire.RpcMethod_RPC_METHOD_PLUGIN_EVENTS:    true,
		agentrewire.RpcMethod_RPC_METHOD_PLUGIN_CALL_TOOL: true,
	}
	for m := agentrewire.RpcMethod_RPC_METHOD_PLUGIN_SET_SECRETS; m <= agentrewire.RpcMethod_RPC_METHOD_APP_AGENT_ANSWER; m++ {
		req, ok := byMethod[m]
		require.Truef(t, ok, "Contract() 缺少 %v", m)
		assert.Truef(t, slices.Contains(req.Hosts, HostDesktop), "%v 应要求 HostDesktop", m)
		assert.Truef(t, slices.Contains(req.Hosts, HostAgentred), "%v 应要求 HostAgentred", m)
		if executorOnly[m] {
			assert.Falsef(t, slices.Contains(req.Callers, CallerConsole), "%v 是执行端之间的方法，不应列 CallerConsole", m)
			assert.Truef(t, slices.Contains(req.Callers, CallerAgentredToExecutor), "%v 应列 CallerAgentredToExecutor", m)
		} else {
			assert.Truef(t, slices.Contains(req.Callers, CallerConsole), "%v 应列 CallerConsole", m)
		}
	}
}
