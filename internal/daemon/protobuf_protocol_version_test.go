package daemon

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/wireversion"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

func protobufHandshakeConns(t *testing.T) (*protorpc.Conn, *Daemon, context.Context) {
	t.Helper()
	daemon, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(daemon.db) })
	clientTransport, serverTransport := protobufTestPipePair()
	client := protorpc.NewConn(clientTransport, protorpc.NewRegistry())
	server := protorpc.NewConn(serverTransport, daemon.protobufRegistry.Clone())
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go client.Serve(ctx)
	go server.Serve(ctx)
	return client, daemon, ctx
}

// notThisBuild 是本 build 之外、每一个都「看起来像」的版本号:缺失、少一段、带后缀、
// 补丁号不同、小版本写成 0.10、以及一个更旧的号。相等判据下它们全是同一件事:不是这个号。
var notThisBuild = []string{"", "0.1", "0.1.0-dev", "0.1.1", "0.100.0", "0.0.9"}

// Given a desktop built from the same wire package, When it pairs, Then the
// daemon accepts it and answers with its own protocol version — the desktop
// verifies us in the same breath, so a silent response is a failed handshake.
func TestAuthPair_GivenCallerAdvertisesTheSameProtocolVersion_WhenPairing_ThenAcceptedAndDaemonAnswersItsVersion(t *testing.T) {
	client, daemon, ctx := protobufHandshakeConns(t)
	code, err := daemon.pairing.Generate()
	require.NoError(t, err)

	response, err := protorpc.CallMethod(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_PAIR),
		&agentrewire.AuthPairRequest{Code: code, DeviceName: "desktop", DeviceFingerprint: "device-1", ProtocolVersion: wireversion.Protocol},
		func() *agentrewire.AuthPairResponse { return &agentrewire.AuthPairResponse{} })

	require.NoError(t, err)
	require.NotEmpty(t, response.GetDeviceToken())
	require.Equal(t, wireversion.Protocol, response.GetProtocolVersion())
}

// Given 每一个不是本 build 的协议号,
// When  桌面端用它配对,
// Then  daemon 以协议版本码拒绝,原话里带上两端版本与「需要使用同一版本」,且不判断新旧。
func TestAuthPair_GivenCallerAdvertisesAnotherProtocolVersion_WhenPairing_ThenRefusedWithProtocolVersionCode(t *testing.T) {
	for _, peer := range notThisBuild {
		t.Run("peer="+peer, func(t *testing.T) {
			client, daemon, ctx := protobufHandshakeConns(t)
			code, err := daemon.pairing.Generate()
			require.NoError(t, err)

			_, err = protorpc.CallMethod(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_PAIR),
				&agentrewire.AuthPairRequest{
					Code: code, DeviceName: "desktop", DeviceFingerprint: "device-1",
					ProtocolVersion: peer,
				},
				func() *agentrewire.AuthPairResponse { return &agentrewire.AuthPairResponse{} })

			var rpcErr *protorpc.Error
			require.ErrorAs(t, err, &rpcErr)
			require.Equal(t, rpcerror.CodeProtocolVersion, rpcErr.Code)
			require.Contains(t, rpcErr.Message, wireversion.Protocol,
				"the rejection names this build's own version")
			require.Contains(t, rpcErr.Message, "same version",
				"the rejection asks for the same version without blaming a side")
			if peer != "" {
				require.Contains(t, rpcErr.Message, peer, "the rejection names the peer's version")
			}
		})
	}
}

// The account handshake carries the same version field and must gate on it too;
// it is the one the relay and the web console use.
func TestAuthAccount_GivenCallerOmitsTheProtocolVersion_WhenAuthenticating_ThenRefusedWithProtocolVersionCode(t *testing.T) {
	client, _, ctx := protobufHandshakeConns(t)

	_, err := protorpc.CallMethod(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_ACCOUNT),
		&agentrewire.AuthAccountRequest{Credential: "token"},
		func() *agentrewire.AuthAccountResponse { return &agentrewire.AuthAccountResponse{} })

	var rpcErr *protorpc.Error
	require.ErrorAs(t, err, &rpcErr)
	require.Equal(t, rpcerror.CodeProtocolVersion, rpcErr.Code)
	require.Contains(t, rpcErr.Message, wireversion.Protocol)
}

// Given 每一个不是本 build 的协议号,
// When  它以设备 token(auth.connect)或账号凭据(auth.account,中继与控制台走这条)握手,
// Then  agentred 以协议版本码拒绝;只有逐字相同才通过。
func TestAuth_GivenADesktopOnAnotherProtocolVersion_WhenItHandshakes_ThenRefusedWithProtocolVersionCode(t *testing.T) {
	calls := map[string]func(ctx context.Context, client *protorpc.Conn, version string) error{
		"auth.connect": func(ctx context.Context, client *protorpc.Conn, version string) error {
			_, err := protorpc.CallMethod(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_CONNECT),
				&agentrewire.AuthConnectRequest{DeviceFingerprint: "device-1", DeviceToken: "token",
					ProtocolVersion: version},
				func() *agentrewire.AuthConnectResponse { return &agentrewire.AuthConnectResponse{} })
			return err
		},
		"auth.account": func(ctx context.Context, client *protorpc.Conn, version string) error {
			_, err := protorpc.CallMethod(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_ACCOUNT),
				&agentrewire.AuthAccountRequest{Credential: "token", ProtocolVersion: version},
				func() *agentrewire.AuthAccountResponse { return &agentrewire.AuthAccountResponse{} })
			return err
		},
	}
	for name, call := range calls {
		for _, peer := range notThisBuild {
			t.Run(name+"/peer="+peer, func(t *testing.T) {
				client, _, ctx := protobufHandshakeConns(t)
				err := call(ctx, client, peer)

				var rpcErr *protorpc.Error
				require.ErrorAs(t, err, &rpcErr)
				require.Equal(t, rpcerror.CodeProtocolVersion, rpcErr.Code)
				require.Contains(t, rpcErr.Message, wireversion.Protocol)
				if peer != "" {
					require.Contains(t, rpcErr.Message, peer)
				}
			})
		}
	}
}

// Given a desktop on 0.14.0, whose auth.direct is method 67, When it presents its
// local direct credential here, Then the call lands on our auth.direct and both
// ends learn that the versions differ. The version travels in the payload, so a
// handshake under another number would answer "unauthorized" instead.
func TestAuthDirect_GivenADesktopOnTheLastReleasedVersion_WhenAuthenticating_ThenItIsToldTheVersionsDiffer(t *testing.T) {
	const authDirectMethod = 67
	conn, _, ctx := protobufHandshakeConns(t)

	_, err := protorpc.CallMethod(ctx, conn, authDirectMethod,
		&agentrewire.AuthDirectRequest{Credential: "token", ProtocolVersion: "0.14.0"},
		func() *agentrewire.AuthDirectResponse { return &agentrewire.AuthDirectResponse{} })

	var rpcErr *protorpc.Error
	require.ErrorAs(t, err, &rpcErr)
	require.Equal(t, int32(rpcerror.CodeProtocolVersion), rpcErr.Code)
	require.Contains(t, rpcErr.Message, "0.14.0")
	require.Contains(t, rpcErr.Message, wireversion.Protocol)
}
