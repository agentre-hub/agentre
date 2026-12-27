package peer

import (
	"context"
	"net"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/auth"
	"github.com/agentre-hub/agentre/internal/daemon/portforward"
	"github.com/agentre-hub/agentre/internal/model/entity/port_forward_entity"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/wireversion"
	"github.com/agentre-hub/agentre/internal/repository/port_forward_repo/mock_port_forward_repo"
	"github.com/agentre-hub/agentre/internal/service/app_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// Given 桌面端入站连接通过 auth.account 认证为浏览器控制台（Kind = "relay_client"），
// When 它调用仅限执行端之间的 PLUGIN_CALL_TOOL，
// Then 桌面端已把核验结果里的 Kind 记进连接状态并按 CodeScopeDenied 拒绝；
// 而调用桌面端尚未装配的 PLUGIN_RETRY 时答 method not found。
func TestProtobufInbound_AuthAccountRecordsKindForExecutorOnlyPluginGate(t *testing.T) {
	t.Parallel()

	dialWithKind := func(kind string) (context.Context, *protorpc.Conn) {
		registry := NewProtobufInboundRegistry(ProtobufInboundDeps{
			VerifyAccountCredential: func(_ context.Context, _ string) (auth.Introspection, error) {
				return auth.Introspection{
					AccountID:       "42",
					Kind:            kind,
					PeerFingerprint: "sha256:" + kind,
				}, nil
			},
		})
		clientTransport, serverTransport := peerProtoPipePair()
		client := protorpc.NewConn(clientTransport, protorpc.NewRegistry())
		server := protorpc.NewConn(serverTransport, registry)
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		go client.Serve(ctx)
		go server.Serve(ctx)

		_, err := wirecall.AuthAccount(ctx, wirecall.On(client), &agentrewire.AuthAccountRequest{
			Credential:      "tok",
			ProtocolVersion: wireversion.Protocol,
		})
		require.NoError(t, err)
		return ctx, client
	}

	ctx, console := dialWithKind("relay_client")
	_, err := wirecall.PluginCallTool(ctx, wirecall.On(console), &agentrewire.PluginCallToolRequest{PluginSyncId: "p1", Tool: "t1"})
	var rpcErr *protorpc.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, rpcerror.CodeScopeDenied, rpcErr.Code)

	_, err = wirecall.PluginRetry(ctx, wirecall.On(console), &agentrewire.PluginRetryRequest{PluginSyncId: "p1"})
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, protorpc.CodeMethodNotFound, rpcErr.Code)

	ctx2, agentred := dialWithKind("agentred")
	_, err = wirecall.PluginCallTool(ctx2, wirecall.On(agentred), &agentrewire.PluginCallToolRequest{PluginSyncId: "p1", Tool: "t1"})
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, protorpc.CodeMethodNotFound, rpcErr.Code)
}

func TestProductionProtobufInbound_DelegatesPluginRPCsToRegisteredPluginSvc(t *testing.T) {
	prev := plugin_svc.Plugin()
	svc := plugin_svc.New(plugin_svc.Deps{DataDir: t.TempDir()})
	plugin_svc.RegisterPlugin(svc)
	t.Cleanup(func() {
		_ = svc.Close(context.Background())
		plugin_svc.RegisterPlugin(prev)
	})

	deps := productionProtobufInboundDeps(newDevicePortForward())
	require.NotNil(t, deps.Peripheral.Plugins, "生产装配必须挂上 Peripheral.Plugins")

	_, err := deps.Peripheral.Plugins.Log(context.Background(), &agentrewire.PluginLogRequest{PluginSyncId: "missing"})
	require.Error(t, err)
	var rpcErr *rpcerror.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.NotEqual(t, protorpc.CodeMethodNotFound, rpcErr.Code, "已注册 plugin_svc 时应进入真实处理器而非 method not found")
}

func TestProductionProtobufInbound_DelegatesAppRPCsAndAppSecretsToRegisteredAppSvc(t *testing.T) {
	prev := app_svc.App()
	svc, err := app_svc.New(context.Background(), app_svc.Deps{DataDir: t.TempDir()})
	require.NoError(t, err)
	app_svc.RegisterApp(svc)
	t.Cleanup(func() {
		_ = svc.Close(context.Background())
		app_svc.RegisterApp(prev)
	})

	deps := productionProtobufInboundDeps(newDevicePortForward())
	require.NotNil(t, deps.Peripheral.Apps, "生产装配必须挂上 Peripheral.Apps")

	resp, err := deps.Peripheral.Apps.List(context.Background(), &agentrewire.AppListRequest{})
	require.NoError(t, err)
	assert.Empty(t, resp.GetApps())

	// subject.kind="app" 的 PLUGIN_SET_SECRETS 应路由到 app_svc 而不是返回 method not found。
	_, err = deps.Peripheral.Plugins.SetSecrets(context.Background(), &agentrewire.PluginSetSecretsRequest{
		Subject: &agentrewire.SecretSubject{Kind: "app", Id: "missing-app"},
		Values:  map[string]string{"TOKEN": "val"},
	})
	require.Error(t, err)
	var rpcErr *rpcerror.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.NotEqual(t, protorpc.CodeMethodNotFound, rpcErr.Code, "app 密钥写入应进入 app_svc 处理器")
}

type runningAppStub struct {
	app_svc.AppSvc
	app apphost.RunningApp
}

func (s runningAppStub) RunningApp(appID string) (apphost.RunningApp, bool) {
	return s.app, appID == "vnc"
}

// 桌面端的生产装配按应用 ID 问 app_svc 应用此刻在哪；没有 app_svc 或应用没在运行时打不开。
func TestNewDevicePortForward_ResolvesAppMappingsThroughAppSvc(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	prev := app_svc.App()
	t.Cleanup(func() { app_svc.RegisterApp(prev) })
	stub := runningAppStub{app: apphost.RunningApp{Port: listener.Addr().(*net.TCPAddr).Port, Key: apphost.NewAccessKey("k")}}

	for _, tc := range []struct {
		name, appID string
		svc         app_svc.AppSvc
		ok          bool
	}{{"running", "vnc", stub, true}, {"not running", "other", stub, false}, {"no service", "vnc", nil, false}} {
		t.Run(tc.name, func(t *testing.T) {
			app_svc.RegisterApp(tc.svc)
			ctx, _, mock := testutils.Database(t)
			mock.ExpectQuery("SELECT \\* FROM `port_forwards` WHERE id = \\?").
				WillReturnRows(sqlmock.NewRows([]string{"id", "name", "target", "enabled"}).
					AddRow(2, portforward.AppPortForwardName(tc.appID), portforward.AppTarget(tc.appID), true))
			conn, _, err := newDevicePortForward().DialDeclared(ctx, 2)
			if tc.ok {
				require.NoError(t, err)
				require.NoError(t, conn.Close())
				return
			}
			var rpcErr *rpcerror.Error
			require.ErrorAs(t, err, &rpcErr)
			assert.EqualValues(t, rpcerror.CodePortForwardNoListener, rpcErr.Code)
		})
	}
}

func TestPortForwardHandlers_HidesAppOwnedMappingsFromList(t *testing.T) {
	ctrl := gomock.NewController(t)
	inner := mock_port_forward_repo.NewMockPortForwardRepo(ctrl)

	manual := &port_forward_entity.PortForward{ID: 1, Port: 3000, Name: "Dev Web", Target: "http://127.0.0.1:3000", Enabled: true}
	appOwned := &port_forward_entity.PortForward{ID: 2, Port: 41234, Name: portforward.AppPortForwardName("status-board"), Target: "http://127.0.0.1:41234", Enabled: true}

	inner.EXPECT().List(gomock.Any()).Return([]*port_forward_entity.PortForward{manual, appOwned}, nil)

	h := portforward.NewHandlers(portforward.Options{Repo: inner})
	resp, err := h.List(context.Background(), &agentrewire.PortForwardListRequest{})
	require.NoError(t, err)
	require.Len(t, resp.GetMappings(), 1)
	assert.Equal(t, "Dev Web", resp.GetMappings()[0].GetName(), "用户手动映射列表不应显示应用自动创建的映射")
}
