// internal/service/remote_device_svc/remove_test.go
package remote_device_svc_test

import (
	"context"
	"errors"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/paired_agentred_entity"
	"github.com/agentre-hub/agentre/internal/repository/remote_device_repo/mock_remote_device_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
)

func TestRemove(t *testing.T) {
	manualRow := &paired_agentred_entity.PairedAgentred{ID: 1, Origin: "manual", URL: "ws://manual:7456/rpc"}

	Convey("repo.Delete failure surfaces", t, func() {
		repo, _, _, _, svc := setupSvc(t)
		repo.EXPECT().Get(gomock.Any(), int64(1)).Return(manualRow, nil).AnyTimes()
		repo.EXPECT().Delete(gomock.Any(), int64(1)).Return(errors.New("db"))
		_, err := svc.Remove(context.Background(), 1)
		So(err, ShouldNotBeNil)
	})
	Convey("happy path deletes row + token", t, func() {
		repo, _, kc, w, svc := setupSvc(t)
		repo.EXPECT().Get(gomock.Any(), int64(1)).Return(manualRow, nil).AnyTimes()
		repo.EXPECT().Delete(gomock.Any(), int64(1)).Return(nil)
		kc.EXPECT().Delete("agentre-daemon-token-1").Return(nil)
		w.EXPECT().Stop(int64(1))
		_, err := svc.Remove(context.Background(), 1)
		So(err, ShouldBeNil)
	})
	// 移除不会让 watcher 报一次离线(它只是被停掉):池子必须被单独告知,否则这台设备
	// 最后一次上线留下的保温让它的池连接永远不按空闲回收。
	Convey("removing a device stops its pooled connection being kept warm", t, func() {
		ctrl := gomock.NewController(t)
		repo := mock_remote_device_repo.NewMockPairedAgentredRepo(ctrl)
		kc := mock_remote_device_svc.NewMockKeychainPort(ctrl)
		w := mock_remote_device_svc.NewMockWatcherPort(ctrl)
		sink := mock_remote_device_svc.NewMockDeviceOnlineSink(ctrl)
		// 解除配对先经池子请那台 agentred 解除(remove_revoke_test.go);这里它连不上。
		pool := mock_remote_device_svc.NewMockConnPool(ctrl)
		pool.EXPECT().Borrow(gomock.Any(), int64(1)).Return(nil, errors.New("unreachable"))
		svc := remote_device_svc.New(repo, mock_remote_device_svc.NewMockDaemonDialPort(ctrl), kc, struct {
			remote_device_svc.ConnPool
			remote_device_svc.DeviceOnlineSink
		}{ConnPool: pool, DeviceOnlineSink: sink})
		svc.SetWatcher(w)
		repo.EXPECT().Get(gomock.Any(), int64(1)).Return(manualRow, nil).AnyTimes()
		repo.EXPECT().Delete(gomock.Any(), int64(1)).Return(nil)
		kc.EXPECT().Delete("agentre-daemon-token-1").Return(nil)
		w.EXPECT().Stop(int64(1))
		sink.EXPECT().SetDeviceOnline(int64(1), false)

		_, err := svc.Remove(context.Background(), 1)
		So(err, ShouldBeNil)
	})
	Convey("keychain delete failure does not error (logged)", t, func() {
		repo, _, kc, w, svc := setupSvc(t)
		repo.EXPECT().Get(gomock.Any(), int64(1)).Return(manualRow, nil).AnyTimes()
		repo.EXPECT().Delete(gomock.Any(), int64(1)).Return(nil)
		kc.EXPECT().Delete("agentre-daemon-token-1").Return(errors.New("kc down"))
		w.EXPECT().Stop(int64(1))
		_, err := svc.Remove(context.Background(), 1)
		So(err, ShouldBeNil)
	})

	// D15：用户在设备面板移除一台「来自账号的直连」设备时，本机的地址、证书与本地直连凭据
	// 一并删除；软删行（墓碑，按指纹挡住再次收编）照留，但不再带着地址列表与证书。
	Convey("account-direct row: its addresses and certificate are cleared before the tombstone is left", t, func() {
		repo, _, kc, w, svc := setupSvc(t)
		repo.EXPECT().Get(gomock.Any(), int64(3)).Return(&paired_agentred_entity.PairedAgentred{
			ID: 3, Origin: "account", URL: "wss://192.168.1.10:7456/rpc", DaemonFingerprint: "sha256:abc",
			TLSMode: "pin-cert", TLSCertPEM: "-----BEGIN CERTIFICATE-----",
			DirectURLsJSON: `["wss://192.168.1.10:7456/rpc","wss://10.0.0.2:7456/rpc"]`,
		}, nil).AnyTimes()
		gomock.InOrder(
			repo.EXPECT().ClearAccountDirect(gomock.Any(), int64(3)).Return(nil),
			repo.EXPECT().Delete(gomock.Any(), int64(3)).Return(nil),
		)
		kc.EXPECT().Delete("agentre-daemon-token-3").Return(nil)
		w.EXPECT().Stop(int64(3))

		_, err := svc.Remove(context.Background(), 3)
		So(err, ShouldBeNil)
	})

	Convey("account-direct row: a failure to clear its endpoint surfaces and leaves no tombstone behind", t, func() {
		repo, _, _, _, svc := setupSvc(t)
		repo.EXPECT().Get(gomock.Any(), int64(3)).Return(&paired_agentred_entity.PairedAgentred{
			ID: 3, Origin: "account", URL: "wss://192.168.1.10:7456/rpc", DaemonFingerprint: "sha256:abc",
		}, nil).AnyTimes()
		repo.EXPECT().ClearAccountDirect(gomock.Any(), int64(3)).Return(errors.New("db"))
		// 没有 Delete EXPECT：清不掉就不留一块带着地址与证书的墓碑。

		_, err := svc.Remove(context.Background(), 3)
		So(err, ShouldNotBeNil)
	})

	Convey("reading the row fails: the failure surfaces and nothing is deleted", t, func() {
		repo, _, _, _, svc := setupSvc(t)
		repo.EXPECT().Get(gomock.Any(), int64(3)).Return(nil, errors.New("db"))

		_, err := svc.Remove(context.Background(), 3)
		So(err, ShouldNotBeNil)
	})
}
