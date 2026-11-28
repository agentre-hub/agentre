package fakepeer

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/daemon/identity"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

func TestServerGivenProductionClientThenNegotiatesBinaryProtobufAndServesTypedAuthSessionRuntime(t *testing.T) {
	server := startTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := client.DialProtobuf(ctx, client.Options{URL: server.URL()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	auth, err := cli.AuthConnect(ctx, &agentrewire.AuthConnectRequest{
		DeviceFingerprint:         testDeviceFingerprint,
		DeviceToken:               testDeviceAuthValue,
		ExpectedDaemonFingerprint: string(identity.DaemonFingerprint(testInstanceUUID)),
	})
	require.NoError(t, err)
	require.True(t, auth.GetOk())

	sessions, err := protorpc.CallMethod(ctx, cli.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_SESSION_LIST),
		&agentrewire.SessionListRequest{}, func() *agentrewire.SessionListResponse { return &agentrewire.SessionListResponse{} })
	require.NoError(t, err)
	assert.Empty(t, sessions.GetSessions())
	caps, err := protorpc.CallMethod(ctx, cli.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_CAPABILITIES),
		&agentrewire.RuntimeCapabilitiesRequest{BackendType: "claudecode"}, func() *agentrewire.RuntimeCapabilitiesResponse { return &agentrewire.RuntimeCapabilitiesResponse{} })
	require.NoError(t, err)
	require.NotNil(t, caps.GetPermissionMode())
}

func TestServerRejectsUnsupportedOrMissingProtobufSubprotocol(t *testing.T) {
	server := startTestServer(t)
	for _, protocols := range [][]string{nil, {"unsupported-protocol"}} {
		dialer := websocket.Dialer{Subprotocols: protocols}
		conn, response, err := dialer.Dial(server.URL(), nil)
		if conn != nil {
			_ = conn.Close()
		}
		require.Error(t, err)
		if response != nil {
			assert.Equal(t, http.StatusBadRequest, response.StatusCode)
			_ = response.Body.Close()
		}
	}
}

// Given 一个已认证的桌面端连接,When 它像设备情况缓存那样问 device.facts,Then 假 peer
// 说它装着并登录了 claudecode(它替真 agentred 跑的那个运行时) —— 派发据此判这台
// 设备能跑 claudecode 引擎配置;未认证的连接问不到。
func TestServerGivenAuthenticatedClientWhenDeviceFactsAskedThenReportsClaudeCodeInstalledAndLoggedIn(t *testing.T) {
	server := startTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := client.DialProtobuf(ctx, client.Options{URL: server.URL()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	newResponse := func() *agentrewire.DeviceFactsResponse { return &agentrewire.DeviceFactsResponse{} }
	method := uint32(agentrewire.RpcMethod_RPC_METHOD_DEVICE_FACTS)

	_, err = protorpc.CallMethod(ctx, cli.Conn(), method, &agentrewire.DeviceFactsRequest{}, newResponse)
	require.Error(t, err, "an unauthenticated connection must not read device facts")

	_, err = cli.AuthConnect(ctx, &agentrewire.AuthConnectRequest{
		DeviceFingerprint:         testDeviceFingerprint,
		DeviceToken:               testDeviceAuthValue,
		ExpectedDaemonFingerprint: string(identity.DaemonFingerprint(testInstanceUUID)),
	})
	require.NoError(t, err)
	facts, err := protorpc.CallMethod(ctx, cli.Conn(), method, &agentrewire.DeviceFactsRequest{}, newResponse)
	require.NoError(t, err)
	assert.Positive(t, facts.GetCollectedAtMs())
	var claude *agentrewire.DeviceRuntimeFact
	for _, rt := range facts.GetRuntimes() {
		if rt.GetRuntime() == "claudecode" {
			claude = rt
		}
	}
	require.NotNil(t, claude, "the fake peer runs claudecode turns, so it must report that runtime")
	assert.True(t, claude.GetFound())
	assert.NotEmpty(t, claude.GetVersion())
	assert.Equal(t, "loggedIn", claude.GetNativeLogin())
}
