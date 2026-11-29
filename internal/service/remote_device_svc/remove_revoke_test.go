package remote_device_svc_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/paired_agentred_entity"
	"github.com/agentre-hub/agentre/internal/pkg/relaypeer"
	"github.com/agentre-hub/agentre/internal/repository/remote_device_repo/mock_remote_device_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

// revokingAgentred 是配对连接的对端:一条真 protorpc 连接,只答 auth.revoke,并记下
// 收到的请求与收到时本机行删没删。
type revokingAgentred struct {
	mu       sync.Mutex
	revoked  []string
	failWith error
	// deletedBeforeRevoke 在 auth.revoke 到达那一刻本机行是不是已经删了。
	deleted, deletedBeforeRevoke bool
}

func (a *revokingAgentred) markDeleted() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.deleted = true
}

// pairedConn 是这台桌面端出示过 self 指纹的那条连接(client.ProtobufConnection)。
type pairedConn struct {
	conn *protorpc.Conn
	self string
}

func (c pairedConn) Conn() *protorpc.Conn    { return c.conn }
func (c pairedConn) Closed() <-chan struct{} { return nil }
func (c pairedConn) Close() error            { return nil }
func (c pairedConn) SelfFingerprint() string { return c.self }

func dialRevokingAgentred(t *testing.T, a *revokingAgentred, self string) pairedConn {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	registry := protorpc.NewRegistry()
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_REVOKE),
		func() *agentrewire.AuthRevokeRequest { return &agentrewire.AuthRevokeRequest{} },
		func(_ context.Context, req *agentrewire.AuthRevokeRequest) (*agentrewire.AuthRevokeResponse, error) {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.failWith != nil {
				return nil, a.failWith
			}
			a.revoked = append(a.revoked, req.DeviceFingerprint)
			a.deletedBeforeRevoke = a.deleted
			return &agentrewire.AuthRevokeResponse{Ok: true}, nil
		})
	clientSide, serverSide := relaypeer.Pipe()
	server := protorpc.NewConn(protorpc.NewPayloadFrameConn(serverSide), registry)
	go server.Serve(ctx)
	client := protorpc.NewConn(protorpc.NewPayloadFrameConn(clientSide), protorpc.NewRegistry())
	go client.Serve(ctx)
	return pairedConn{conn: client, self: self}
}

func TestRemove_RevokesThisDesktopsPairingOnTheAgentredFirst(t *testing.T) {
	lanRow := &paired_agentred_entity.PairedAgentred{ID: 1, Origin: "manual", URL: "ws://lan:7456/rpc"}

	Convey("解除一台 LAN 配对的 agentred", t, func() {
		ctrl := gomock.NewController(t)
		repo := mock_remote_device_repo.NewMockPairedAgentredRepo(ctrl)
		kc := mock_remote_device_svc.NewMockKeychainPort(ctrl)
		w := mock_remote_device_svc.NewMockWatcherPort(ctrl)
		pool := mock_remote_device_svc.NewMockConnPool(ctrl)
		svc := remote_device_svc.New(repo, mock_remote_device_svc.NewMockDaemonDialPort(ctrl), kc, pool)
		svc.SetWatcher(w)
		agentred := &revokingAgentred{}

		repo.EXPECT().Get(gomock.Any(), int64(1)).Return(lanRow, nil).AnyTimes()
		repo.EXPECT().Delete(gomock.Any(), int64(1)).DoAndReturn(func(context.Context, int64) error {
			agentred.markDeleted()
			return nil
		})
		kc.EXPECT().Delete("agentre-daemon-token-1").Return(nil)
		w.EXPECT().Stop(int64(1))

		Convey("Given 连得上, Then 先请它解除对这台桌面端(连接上出示的指纹)的配对,再删本机", func() {
			lease := mock_remote_device_svc.NewMockLease(ctrl)
			pool.EXPECT().Borrow(gomock.Any(), int64(1)).Return(lease, nil)
			lease.EXPECT().Client().Return(dialRevokingAgentred(t, agentred, "sha256:this-desktop")).AnyTimes()
			lease.EXPECT().Release()

			res, err := svc.Remove(context.Background(), 1)
			So(err, ShouldBeNil)
			So(agentred.revoked, ShouldResemble, []string{"sha256:this-desktop"})
			So(agentred.deletedBeforeRevoke, ShouldBeFalse)
			So(res.AgentredStillPaired, ShouldBeFalse)
		})

		Convey("Given 连不上, Then 本机照删,并说明那台 agentred 还留着配对", func() {
			pool.EXPECT().Borrow(gomock.Any(), int64(1)).Return(nil, errors.New("dial: connection refused"))

			res, err := svc.Remove(context.Background(), 1)
			So(err, ShouldBeNil)
			So(res.AgentredStillPaired, ShouldBeTrue)
		})

		Convey("Given 它拒绝了这次解除, Then 本机照删,并说明那台 agentred 还留着配对", func() {
			agentred.failWith = &protorpc.Error{Code: -32001, Message: "unauthorized"}
			lease := mock_remote_device_svc.NewMockLease(ctrl)
			pool.EXPECT().Borrow(gomock.Any(), int64(1)).Return(lease, nil)
			lease.EXPECT().Client().Return(dialRevokingAgentred(t, agentred, "sha256:this-desktop")).AnyTimes()
			lease.EXPECT().Release()

			res, err := svc.Remove(context.Background(), 1)
			So(err, ShouldBeNil)
			So(res.AgentredStillPaired, ShouldBeTrue)
		})
	})

	Convey("没有 LAN 配对的行(收编来的纯中转行)不去解除:那台 agentred 上本来就没有这台桌面端的配对", t, func() {
		ctrl := gomock.NewController(t)
		repo := mock_remote_device_repo.NewMockPairedAgentredRepo(ctrl)
		kc := mock_remote_device_svc.NewMockKeychainPort(ctrl)
		w := mock_remote_device_svc.NewMockWatcherPort(ctrl)
		pool := mock_remote_device_svc.NewMockConnPool(ctrl) // 没有 Borrow EXPECT
		svc := remote_device_svc.New(repo, mock_remote_device_svc.NewMockDaemonDialPort(ctrl), kc, pool)
		svc.SetWatcher(w)
		repo.EXPECT().Get(gomock.Any(), int64(2)).Return(&paired_agentred_entity.PairedAgentred{ID: 2, Origin: "manual"}, nil).AnyTimes()
		repo.EXPECT().Delete(gomock.Any(), int64(2)).Return(nil)
		kc.EXPECT().Delete("agentre-daemon-token-2").Return(nil)
		w.EXPECT().Stop(int64(2))

		res, err := svc.Remove(context.Background(), 2)
		So(err, ShouldBeNil)
		So(res.AgentredStillPaired, ShouldBeFalse)
	})
}
