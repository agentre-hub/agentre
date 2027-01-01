package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/internal/pkg/wireversion"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// authPeer stands in for one agentred build: it answers every auth handshake
// with the protocol version this fake claims to speak, and records the version
// the desktop advertised.
type authPeer struct {
	server    *httptest.Server
	requested chan string
}

func newAuthPeer(t *testing.T, reply func(methodID uint32) proto.Message) *authPeer {
	t.Helper()
	peer := &authPeer{requested: make(chan string, 4)}
	upgrader := websocket.Upgrader{Subprotocols: []string{protorpc.Subprotocol}}
	peer.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.Close() }()
		for {
			_, payload, readErr := ws.ReadMessage()
			if readErr != nil {
				return
			}
			var frame agentrewire.RpcFrame
			if proto.Unmarshal(payload, &frame) != nil {
				return
			}
			request := frame.GetRequest()
			if request == nil {
				continue
			}
			peer.requested <- advertisedVersion(t, request)
			encoded, marshalErr := proto.Marshal(reply(request.GetMethodId()))
			if marshalErr != nil {
				return
			}
			response, marshalErr := proto.Marshal(&agentrewire.RpcFrame{
				Id:   frame.GetId(),
				Body: &agentrewire.RpcFrame_Response{Response: &agentrewire.Response{MethodId: request.GetMethodId(), EncodedPayload: encoded}},
			})
			if marshalErr != nil {
				return
			}
			if ws.WriteMessage(websocket.BinaryMessage, response) != nil {
				return
			}
		}
	}))
	t.Cleanup(peer.server.Close)
	return peer
}

func advertisedVersion(t *testing.T, request *agentrewire.Request) string {
	t.Helper()
	switch agentrewire.RpcMethod(request.GetMethodId()) {
	case agentrewire.RpcMethod_RPC_METHOD_AUTH_PAIR:
		value := &agentrewire.AuthPairRequest{}
		require.NoError(t, proto.Unmarshal(request.GetEncodedPayload(), value))
		return value.GetProtocolVersion()
	case agentrewire.RpcMethod_RPC_METHOD_AUTH_CONNECT:
		value := &agentrewire.AuthConnectRequest{}
		require.NoError(t, proto.Unmarshal(request.GetEncodedPayload(), value))
		return value.GetProtocolVersion()
	case agentrewire.RpcMethod_RPC_METHOD_AUTH_DIRECT:
		value := &agentrewire.AuthDirectRequest{}
		require.NoError(t, proto.Unmarshal(request.GetEncodedPayload(), value))
		return value.GetProtocolVersion()
	default:
		value := &agentrewire.AuthAccountRequest{}
		require.NoError(t, proto.Unmarshal(request.GetEncodedPayload(), value))
		return value.GetProtocolVersion()
	}
}

func (p *authPeer) url() string { return "ws" + strings.TrimPrefix(p.server.URL, "http") }

func replyWithVersion(version string) func(uint32) proto.Message {
	return func(methodID uint32) proto.Message {
		switch agentrewire.RpcMethod(methodID) {
		case agentrewire.RpcMethod_RPC_METHOD_AUTH_PAIR:
			return &agentrewire.AuthPairResponse{DeviceToken: "token", DaemonFingerprint: "sha256:daemon", ProtocolVersion: version}
		case agentrewire.RpcMethod_RPC_METHOD_AUTH_CONNECT:
			return &agentrewire.AuthConnectResponse{Ok: true, ProtocolVersion: version}
		case agentrewire.RpcMethod_RPC_METHOD_AUTH_DIRECT:
			return &agentrewire.AuthDirectResponse{Ok: true, InstanceUuid: "uuid-1", ProtocolVersion: version, PeerFingerprint: "sha256:as-the-peer-sees-me"}
		default:
			return &agentrewire.AuthAccountResponse{Ok: true, InstanceUuid: "uuid-1", ProtocolVersion: version}
		}
	}
}

// Given a daemon built from the same wire package, When the desktop pairs with
// it, Then the handshake succeeds and the request carried this build's version
// — the daemon has to be able to reject us too, so advertising is not optional.
func TestAuthPair_GivenPeerSpeaksTheSameProtocolVersion_WhenPairing_ThenSucceedsAndAdvertisesOurVersion(t *testing.T) {
	peer := newAuthPeer(t, replyWithVersion(wireversion.Protocol))

	c, err := DialProtobuf(t.Context(), Options{URL: peer.url()})
	require.NoError(t, err)
	defer func() { _ = c.Close() }()

	result, err := c.AuthPair(t.Context(), &agentrewire.AuthPairRequest{Code: "ABC123", DeviceFingerprint: "sha256:desktop"})
	require.NoError(t, err)
	assert.Equal(t, "token", result.GetDeviceToken())
	assert.Equal(t, wireversion.Protocol, <-peer.requested)
}

// Given an agentred deployed from a different revision, When the desktop
// connects, Then the handshake fails with the version-mismatch sentinel and
// names both versions — `make agentred-deploy` makes skew routine, and "could
// not reach agentred" would send the user hunting the network instead.
func TestAuthConnect_GivenPeerSpeaksAnotherProtocolVersion_WhenConnecting_ThenFailsWithVersionMismatch(t *testing.T) {
	peer := newAuthPeer(t, replyWithVersion("0.0.9"))

	c, err := DialProtobuf(t.Context(), Options{URL: peer.url()})
	require.NoError(t, err)
	defer func() { _ = c.Close() }()

	_, err = c.AuthConnect(t.Context(), &agentrewire.AuthConnectRequest{DeviceFingerprint: "sha256:desktop", DeviceToken: "token"})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrPeerProtocolVersionMismatch)
	assert.NotErrorIs(t, err, ErrPeerProtocolUnsupported)
	assert.Contains(t, err.Error(), "0.0.9")
	assert.Contains(t, err.Error(), wireversion.Protocol)
}

// Given an agentred that leaves the protocol version field unset, When it
// answers the handshake, Then proto3 hands us the empty string and it must be
// read as a mismatch, never as "same version". This is the whole reason the
// check cannot be written as `peer != "" && peer != ours`.
func TestAuthAccount_GivenPeerOmitsTheProtocolVersion_WhenAuthenticating_ThenRejected(t *testing.T) {
	peer := newAuthPeer(t, replyWithVersion(""))

	c, err := DialProtobuf(t.Context(), Options{URL: peer.url()})
	require.NoError(t, err)
	defer func() { _ = c.Close() }()

	_, err = c.AuthAccount(t.Context(), &agentrewire.AuthAccountRequest{Credential: "token"})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrPeerProtocolVersionMismatch)
	assert.Contains(t, err.Error(), wireversion.Protocol)
}

// Given an agentred of the same revision, When the desktop presents its local
// direct credential with auth.direct, Then the request advertises this build's
// version and the connection's own identity is the one the responder states —
// conversation_id derives from it, exactly as for auth.account.
func TestAuthDirect_GivenPeerSpeaksTheSameProtocolVersion_WhenAuthenticating_ThenAdvertisesOurVersionAndTakesSelfFingerprintFromTheResponse(t *testing.T) {
	peer := newAuthPeer(t, replyWithVersion(wireversion.Protocol))

	c, err := DialProtobuf(t.Context(), Options{URL: peer.url()})
	require.NoError(t, err)
	defer func() { _ = c.Close() }()

	result, err := c.AuthDirect(t.Context(), &agentrewire.AuthDirectRequest{Credential: "direct-cred"})
	require.NoError(t, err)
	assert.Equal(t, "uuid-1", result.GetInstanceUuid())
	assert.Equal(t, wireversion.Protocol, <-peer.requested)
	assert.Equal(t, "sha256:as-the-peer-sees-me", c.SelfFingerprint())
}

// Given an agentred from another revision, When auth.direct answers, Then the
// same version-mismatch sentinel as every other handshake comes back.
func TestAuthDirect_GivenPeerSpeaksAnotherProtocolVersion_WhenAuthenticating_ThenFailsWithVersionMismatch(t *testing.T) {
	peer := newAuthPeer(t, replyWithVersion("0.0.9"))

	c, err := DialProtobuf(t.Context(), Options{URL: peer.url()})
	require.NoError(t, err)
	defer func() { _ = c.Close() }()

	_, err = c.AuthDirect(t.Context(), &agentrewire.AuthDirectRequest{Credential: "direct-cred"})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrPeerProtocolVersionMismatch)
	assert.Contains(t, err.Error(), "0.0.9")
}

// auth.direct keeps its method number across versions: a peer answers any other
// method "unauthorized" before authentication, so a renumbered auth.direct would
// hide a version mismatch behind that answer.
//
// Given an agentred on another version, When this desktop presents its local
// direct credential, Then it reads a version mismatch.
func TestAuthDirect_GivenAnAgentredOnAnotherVersion_WhenAuthenticating_ThenFailsWithVersionMismatch(t *testing.T) {
	const authDirectMethod = 67
	registry := protorpc.NewRegistry()
	refuse := func(code int32, message string) func(context.Context, *agentrewire.AuthDirectRequest) (*agentrewire.AuthDirectResponse, error) {
		return func(context.Context, *agentrewire.AuthDirectRequest) (*agentrewire.AuthDirectResponse, error) {
			return nil, &protorpc.Error{Code: code, Message: message}
		}
	}
	for number := range agentrewire.RpcMethod_name {
		if number == 0 {
			continue
		}
		answer := refuse(int32(rpcerror.CodeUnauthorized), "unauthorized")
		if number == authDirectMethod {
			answer = refuse(int32(rpcerror.CodeProtocolVersion), wireversion.Rejection(wireversion.Protocol, "0.2.0"))
		}
		protorpc.RegisterMethod(registry, uint32(number),
			func() *agentrewire.AuthDirectRequest { return &agentrewire.AuthDirectRequest{} }, answer)
	}
	upgrader := websocket.Upgrader{Subprotocols: []string{protorpc.Subprotocol}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		protorpc.NewConn(protorpc.NewWebSocketFrameConn(ws), registry).Serve(r.Context())
	}))
	defer server.Close()

	c, err := DialProtobuf(t.Context(), Options{URL: "ws" + strings.TrimPrefix(server.URL, "http")})
	require.NoError(t, err)
	defer func() { _ = c.Close() }()

	_, err = c.AuthDirect(t.Context(), &agentrewire.AuthDirectRequest{Credential: "direct-cred"})
	var mismatch *ProtocolVersionMismatchError
	require.ErrorAs(t, err, &mismatch)
	assert.Equal(t, "0.2.0", mismatch.Peer)
	assert.Equal(t, wireversion.Protocol, mismatch.Self)
}

// Given a peer that does not offer the agentre-protobuf subprotocol at all,
// When the desktop dials it directly, Then the raw 426 is folded into the
// "speaks no such protocol" sentinel instead of leaking gorilla's bad-handshake
// error verbatim.
func TestDialProtobuf_GivenPeerRefusesTheSubprotocol_WhenDialing_ThenFailsWithProtocolUnsupported(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "protobuf subprotocol required", http.StatusUpgradeRequired)
	}))
	defer server.Close()

	_, err := DialProtobuf(t.Context(), Options{URL: "ws" + strings.TrimPrefix(server.URL, "http")})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrPeerProtocolUnsupported)
	assert.NotErrorIs(t, err, ErrPeerProtocolVersionMismatch)
}

// notThisBuild 是每一个「看起来像」本 build 的号:缺失、少一段、带后缀、补丁号不同、
// 小版本写成 0.10,以及一个更旧的号。相等判据下它们全是同一件事:不是这个号。
var notThisBuild = []string{"", "0.1", "0.1.0-dev", "0.1.1", "0.100.0", "0.0.9"}

// Given 每一个不是本 build 的协议号,
// When  桌面端以 auth.connect / auth.account 握手,
// Then  桌面端以版本不符的哨兵错误收场;对端报了版本时说出两个号,并要求两端使用同一版本。
func TestAuth_GivenAnAgentredOnAnotherProtocolVersion_WhenTheDesktopHandshakes_ThenFailsWithVersionMismatch(t *testing.T) {
	for name, call := range map[string]func(c *ProtobufClient) error{
		"auth.connect": func(c *ProtobufClient) error {
			_, err := c.AuthConnect(t.Context(), &agentrewire.AuthConnectRequest{DeviceFingerprint: "sha256:desktop", DeviceToken: "token"})
			return err
		},
		"auth.account": func(c *ProtobufClient) error {
			_, err := c.AuthAccount(t.Context(), &agentrewire.AuthAccountRequest{Credential: "token"})
			return err
		},
	} {
		for _, peerVersion := range notThisBuild {
			t.Run(name+"/peer="+peerVersion, func(t *testing.T) {
				peer := newAuthPeer(t, replyWithVersion(peerVersion))
				c, err := DialProtobuf(t.Context(), Options{URL: peer.url()})
				require.NoError(t, err)
				defer func() { _ = c.Close() }()

				err = call(c)
				require.Error(t, err)
				assert.ErrorIs(t, err, ErrPeerProtocolVersionMismatch)
				assert.Contains(t, err.Error(), wireversion.Protocol)
				assert.Contains(t, err.Error(), "same version")
				if peerVersion != "" {
					assert.Contains(t, err.Error(), peerVersion)
				}
			})
		}
	}
}

// Given agentred 拒绝了我们的握手,它的话是站在它那一侧说的(peer 是我们,this build 是它),
// When  桌面端把这次拒绝收成错误,
// Then  错误里对端的版本是 agentred 的,Self 是桌面端的,文字也按桌面端这一侧说 —— 照搬
// 对方的原话会把两端说反。
func TestClassifyHandshakeError_GivenAgentredRefusesUs_ThenTheVersionsAreNamedFromOurSide(t *testing.T) {
	const agentred = "0.2.0"
	err := ClassifyHandshakeError(&rpcerror.Error{
		Code: rpcerror.CodeProtocolVersion, Message: wireversion.Rejection(wireversion.Protocol, agentred),
	})

	assert.ErrorIs(t, err, ErrPeerProtocolVersionMismatch)
	var mismatch *ProtocolVersionMismatchError
	require.ErrorAs(t, err, &mismatch)
	assert.Equal(t, agentred, mismatch.Peer)
	assert.Equal(t, wireversion.Protocol, mismatch.Self)
	assert.Contains(t, err.Error(), wireversion.Rejection(agentred, wireversion.Protocol))
}

// Given 我们在对端应答里看到另一个版本(或没有版本),
// When  我们拒绝它,
// Then  同一个错误类型带着两端的版本;没报版本时 Peer 为空。
func TestPeerProtocolVersionError_GivenAnotherVersion_ThenItCarriesBothVersions(t *testing.T) {
	for _, peer := range []string{"0.2.0", ""} {
		err := PeerProtocolVersionError(peer)
		assert.ErrorIs(t, err, ErrPeerProtocolVersionMismatch)
		var mismatch *ProtocolVersionMismatchError
		require.ErrorAs(t, err, &mismatch)
		assert.Equal(t, peer, mismatch.Peer)
		assert.Equal(t, wireversion.Protocol, mismatch.Self)
	}
	assert.NoError(t, PeerProtocolVersionError(wireversion.Protocol))
}

// Given agentred 在握手应答里报出自己的进程号 When 任意一种握手成功 Then 这条连接说得出它。
func TestHandshakes_ExposeTheRunningHost(t *testing.T) {
	peer := newAuthPeer(t, func(methodID uint32) proto.Message {
		switch agentrewire.RpcMethod(methodID) {
		case agentrewire.RpcMethod_RPC_METHOD_AUTH_PAIR:
			return &agentrewire.AuthPairResponse{ProtocolVersion: wireversion.Protocol, HostRunId: "run-pair"}
		case agentrewire.RpcMethod_RPC_METHOD_AUTH_CONNECT:
			return &agentrewire.AuthConnectResponse{Ok: true, ProtocolVersion: wireversion.Protocol, HostRunId: "run-connect"}
		case agentrewire.RpcMethod_RPC_METHOD_AUTH_DIRECT:
			return &agentrewire.AuthDirectResponse{Ok: true, ProtocolVersion: wireversion.Protocol, HostRunId: "run-direct"}
		default:
			return &agentrewire.AuthAccountResponse{Ok: true, ProtocolVersion: wireversion.Protocol, HostRunId: "run-account"}
		}
	})
	for run, handshake := range map[string]func(c *ProtobufClient) error{
		"run-pair": func(c *ProtobufClient) error {
			_, err := c.AuthPair(t.Context(), &agentrewire.AuthPairRequest{})
			return err
		},
		"run-connect": func(c *ProtobufClient) error {
			_, err := c.AuthConnect(t.Context(), &agentrewire.AuthConnectRequest{})
			return err
		},
		"run-direct": func(c *ProtobufClient) error {
			_, err := c.AuthDirect(t.Context(), &agentrewire.AuthDirectRequest{})
			return err
		},
		"run-account": func(c *ProtobufClient) error {
			_, err := c.AuthAccount(t.Context(), &agentrewire.AuthAccountRequest{})
			return err
		},
	} {
		c, err := DialProtobuf(t.Context(), Options{URL: peer.url()})
		require.NoError(t, err)
		require.NoError(t, handshake(c))
		<-peer.requested
		runner, ok := any(c).(interface{ HostRunID() string })
		require.True(t, ok)
		assert.Equal(t, run, runner.HostRunID())
		_ = c.Close()
	}
}
