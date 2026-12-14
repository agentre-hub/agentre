package peer

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/auth"
	"github.com/agentre-hub/agentre/internal/pkg/wireversion"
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
