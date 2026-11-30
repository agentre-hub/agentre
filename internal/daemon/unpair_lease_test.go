package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/auth"
	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/daemon/leases"
	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/model/entity/paired_agentred_entity"
	"github.com/agentre-hub/agentre/internal/pkg/relaypeer"
	"github.com/agentre-hub/agentre/internal/pkg/wireversion"
	"github.com/agentre-hub/agentre/internal/repository/remote_device_repo/mock_remote_device_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// unpairFixture 是一台没登录账号的 agentred(向 server 申请租约必然失败)、两台已配对
// 桌面端,以及一条以 caller 身份认证过、跑着这台 daemon 真实 RPC 表的连接。
func unpairFixture(t *testing.T, caller string) (*Daemon, *protorpc.Conn) {
	t.Helper()
	return unpairFixtureAs(t, protorpc.AuthState{Authenticated: caller != "", DeviceFingerprint: caller})
}

func unpairFixtureAs(t *testing.T, caller protorpc.AuthState) (*Daemon, *protorpc.Conn) {
	t.Helper()
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })
	d.state.Mutate(func(s *state.State) {
		s.PairedPeers["desk-a"] = state.PairedPeer{DeviceName: "A", DeviceToken: "tok-a"}
		s.PairedPeers["desk-b"] = state.PairedPeer{DeviceName: "B", DeviceToken: "tok-b"}
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	clientSide, serverSide := relaypeer.Pipe()
	server := protorpc.NewConn(protorpc.NewPayloadFrameConn(serverSide), d.protobufRegistry.Clone())
	if caller.Authenticated {
		server.SetAuth(caller)
	}
	go server.Serve(ctx)
	client := protorpc.NewConn(protorpc.NewPayloadFrameConn(clientSide), protorpc.NewRegistry())
	go client.Serve(ctx)
	return d, client
}

func attachFrom(d *Daemon, holder, desktop, apiKey string) {
	d.leases.Attach(holder, []leases.Lease{{
		ProviderKey: "pk-" + desktop, APIKey: apiKey, ExpiresAt: time.Now().Add(24 * time.Hour), AttachedBy: desktop,
	}})
}

func servedKey(d *Daemon, providerKey string) (string, error) {
	lease, err := d.leases.Get(context.Background(), providerKey, syncwire.LeasePurposeTurn)
	return lease.APIKey, err
}

// Given desk-a 附带的租约还被会话持着,When 经 auth.revoke 解除 desk-a 的配对,Then 它
// 附带的 key 不再提供,desk-b 的照旧。
func TestDaemon_GivenLeasesAttachedByADesktop_WhenItIsUnpaired_ThenItsKeysAreNoLongerServed(t *testing.T) {
	d, client := unpairFixture(t, "desk-a")
	attachFrom(d, "session-1", "desk-a", "a-key")
	attachFrom(d, "session-2", "desk-b", "b-key")
	key, err := servedKey(d, "pk-desk-a")
	require.NoError(t, err)
	require.Equal(t, "a-key", key)

	require.NoError(t, revoke(client, "desk-a"))

	_, err = servedKey(d, "pk-desk-a")
	assert.ErrorIs(t, err, rpcerror.ErrProviderLeaseUnavailable)
	key, err = servedKey(d, "pk-desk-b")
	require.NoError(t, err)
	assert.Equal(t, "b-key", key)
	assert.NotContains(t, d.state.Snapshot().PairedPeers, "desk-a")
}

func revoke(client *protorpc.Conn, fingerprint string) error {
	_, err := protorpc.CallMethod(context.Background(), client, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_REVOKE),
		&agentrewire.AuthRevokeRequest{DeviceFingerprint: fingerprint},
		func() *agentrewire.AuthRevokeResponse { return &agentrewire.AuthRevokeResponse{} })
	return err
}

// 只有当前连接已认证的设备自己能解除自己的配对;否则拒绝,配对与附带的租约都不变。
func TestDaemon_AuthRevoke_OnlyTheAuthenticatedDeviceMayRevokeItself(t *testing.T) {
	device := func(fingerprint string) protorpc.AuthState {
		return protorpc.AuthState{Authenticated: true, DeviceFingerprint: fingerprint}
	}
	for name, tc := range map[string]struct {
		caller protorpc.AuthState
		target string
		code   int32 // 0 = 允许
	}{
		"itself":                      {device("desk-a"), "desk-a", 0},
		"itself, over the account":    {protorpc.AuthState{Authenticated: true, AccountID: "42", Kind: "desktop", DeviceFingerprint: "desk-a"}, "desk-a", 0},
		"another desktop":             {device("desk-b"), "desk-a", rpcerror.CodeScopeDenied},
		"another, over the account":   {protorpc.AuthState{Authenticated: true, AccountID: "42", Kind: "desktop", DeviceFingerprint: "desk-b"}, "desk-a", rpcerror.CodeScopeDenied},
		"no target":                   {device("desk-b"), "", rpcerror.CodeScopeDenied},
		"a padded target":             {device("desk-a"), " desk-a ", rpcerror.CodeScopeDenied},
		"a connection with no device": {device(""), "", rpcerror.CodeScopeDenied},
		"not authenticated":           {protorpc.AuthState{DeviceFingerprint: "desk-a"}, "desk-a", rpcerror.CodeUnauthorized},
	} {
		t.Run(name, func(t *testing.T) {
			d, client := unpairFixtureAs(t, tc.caller)
			require.NoError(t, d.state.Save())
			attachFrom(d, "session-1", "desk-a", "a-key")
			attachFrom(d, "session-2", "desk-b", "b-key")

			err := revoke(client, tc.target)

			onDisk, loadErr := state.Load(d.opts.DataDir)
			require.NoError(t, loadErr)
			_, err2 := servedKey(d, "pk-desk-b")
			assert.NoError(t, err2)
			if tc.code == 0 {
				require.NoError(t, err)
				assert.NotContains(t, d.state.Snapshot().PairedPeers, "desk-a")
				assert.NotContains(t, onDisk.Snapshot().PairedPeers, "desk-a")
				_, err = servedKey(d, "pk-desk-a")
				assert.ErrorIs(t, err, rpcerror.ErrProviderLeaseUnavailable)
				return
			}
			var rpcErr *protorpc.Error
			require.ErrorAs(t, err, &rpcErr)
			assert.Equal(t, tc.code, rpcErr.Code)
			for _, peers := range []map[string]state.PairedPeer{d.state.Snapshot().PairedPeers, onDisk.Snapshot().PairedPeers} {
				assert.Len(t, peers, 2)
			}
			key, err := servedKey(d, "pk-desk-a")
			require.NoError(t, err)
			assert.Equal(t, "a-key", key)
		})
	}
}

// 个人 token 不是设备:不论有哪些范围,都不能解除配对。
func TestDaemon_AuthRevoke_GivenAPersonalToken_ThenItIsRefused(t *testing.T) {
	_, err := auth.AuthorizeMethod(protorpc.AuthState{
		Authenticated: true, Kind: auth.KindPersonalToken, DeviceFingerprint: "desk-a",
		Scopes: []string{"read", "write", "chat", "admin"},
	}, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_REVOKE))
	var rpcErr *rpcerror.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, rpcerror.CodeScopeDenied, rpcErr.Code)
}

// Given desk-a 附带的租约还被会话持着,When desk-a 重新配对(旧的设备 token 作废),Then
// 旧配对担保的那些 key 一并作废。
func TestDaemon_GivenLeasesAttachedByADesktop_WhenItPairsAgain_ThenTheOldPairingsKeysAreDropped(t *testing.T) {
	d, client := unpairFixture(t, "")
	attachFrom(d, "session-1", "desk-a", "a-key")
	attachFrom(d, "session-2", "desk-b", "b-key")
	code, err := d.pairing.Generate()
	require.NoError(t, err)

	_, err = protorpc.CallMethod(context.Background(), client, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_PAIR),
		&agentrewire.AuthPairRequest{
			Code: code, DeviceName: "A", DeviceFingerprint: "desk-a",
			ProtocolVersion: wireversion.Protocol,
		},
		func() *agentrewire.AuthPairResponse { return &agentrewire.AuthPairResponse{} })
	require.NoError(t, err)

	_, err = servedKey(d, "pk-desk-a")
	assert.ErrorIs(t, err, rpcerror.ErrProviderLeaseUnavailable)
	_, err = servedKey(d, "pk-desk-b")
	assert.NoError(t, err)
}

// desktopPool 是桌面端那一侧的连接池替身:借出的就是已以 self 身份认证、连着这台 daemon
// 真实 RPC 表的那条连接。
type desktopPool struct {
	conn *protorpc.Conn
	self string
}

func (p desktopPool) Borrow(context.Context, int64) (remote_device_svc.Lease, error) {
	return desktopLease(p), nil
}
func (desktopPool) Close() error { return nil }

type desktopLease desktopPool

func (l desktopLease) Client() client.ProtobufConnection { return desktopConn(l) }
func (desktopLease) SelfUpdate(context.Context, *agentrewire.AgentredSelfUpdateRequest) (*agentrewire.AgentredSelfUpdateResponse, error) {
	return nil, errors.New("not used")
}
func (desktopLease) Closed() <-chan struct{} { return nil }
func (desktopLease) Release()                {}

type desktopConn desktopPool

func (c desktopConn) Conn() *protorpc.Conn    { return c.conn }
func (desktopConn) Closed() <-chan struct{}   { return nil }
func (desktopConn) Close() error              { return nil }
func (c desktopConn) SelfFingerprint() string { return c.self }

// Given desk-a 附带的租约还被会话持着,When desk-a 在自己的设置 › 设备里解除与这台 agentred
// 的配对,Then 这台 agentred 上 desk-a 的配对没了、它附带的 key 不再提供,desk-b 的照旧。
func TestDaemon_GivenLeasesAttachedByADesktop_WhenThatDesktopUnpairsThisAgentred_ThenItsKeysAreNoLongerServed(t *testing.T) {
	d, conn := unpairFixture(t, "desk-a")
	attachFrom(d, "session-1", "desk-a", "a-key")
	attachFrom(d, "session-2", "desk-b", "b-key")

	ctrl := gomock.NewController(t)
	repo := mock_remote_device_repo.NewMockPairedAgentredRepo(ctrl)
	repo.EXPECT().Get(gomock.Any(), int64(1)).
		Return(&paired_agentred_entity.PairedAgentred{ID: 1, Origin: "manual", URL: "ws://agentred:7456/rpc"}, nil).AnyTimes()
	repo.EXPECT().Delete(gomock.Any(), int64(1)).Return(nil)
	kc := mock_remote_device_svc.NewMockKeychainPort(ctrl)
	kc.EXPECT().Delete(gomock.Any()).Return(nil)
	desktop := remote_device_svc.New(repo, mock_remote_device_svc.NewMockDaemonDialPort(ctrl), kc,
		desktopPool{conn: conn, self: "desk-a"})

	res, err := desktop.Remove(context.Background(), 1)
	require.NoError(t, err)
	assert.False(t, res.AgentredStillPaired)

	assert.NotContains(t, d.state.Snapshot().PairedPeers, "desk-a")
	_, err = servedKey(d, "pk-desk-a")
	assert.ErrorIs(t, err, rpcerror.ErrProviderLeaseUnavailable)
	key, err := servedKey(d, "pk-desk-b")
	require.NoError(t, err)
	assert.Equal(t, "b-key", key)
}
