package remote_device_svc_test

import (
	"context"
	"errors"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/paired_agentred_entity"
	repomock "github.com/agentre-hub/agentre/internal/repository/remote_device_repo/mock_remote_device_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// readAccountList 模拟一次成功的账号设备清单读取。登录着时清单里至少有本机这一台，
// 所以「账号里没有那台机器」用这份清单来说，不用空清单。rows / deleted 是收编时读到的本机记录。
func readAccountList(
	repo *repomock.MockPairedAgentredRepo, svc remote_device_svc.RemoteDeviceSvc,
	rows, deleted []*paired_agentred_entity.PairedAgentred,
) error {
	repo.EXPECT().List(gomock.Any()).Return(rows, nil)
	repo.EXPECT().ListDeleted(gomock.Any()).Return(deleted, nil)
	_, _, err := svc.AdoptListedDevices(context.Background(), []server_svc.Device{
		{Fingerprint: "sha256:this-desktop", Name: "my-mac", Kind: "desktop", IsThisDevice: true},
	})
	return err
}

// 会话所在设备已移除（spec 2026-11-30「会话所在设备已移除」）：会话头与提示条要显示
// 它最后的名称并说「已移除」，而不是把它当成一台离线的机器。判据只认两种事实 ——
// 本机留着的移除记录（软删行），或一次成功的账号设备清单里已经没有这台只靠账号存在的机器。
// 读失败 / 还没读过账号清单 / 已登出 / 没有存活行也没有移除记录，都不是「已移除」。
func TestSessionDevice(t *testing.T) {
	now := time.Now().UnixMilli()

	Convey("Given 一台存活配对行, When 问它此刻的状态, Then 名字与在线态照旧, 不判移除", t, func() {
		repo, _, _, _, svc := setupSvc(t)
		repo.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{
			{ID: 7, Name: "build-box", URL: "ws://box/rpc", DaemonFingerprint: "sha256:box", LastSeenAt: now},
		}, nil)

		st, err := svc.SessionDevice(context.Background(), "sha256:box")

		So(err, ShouldBeNil)
		So(st, ShouldResemble, &remote_device_svc.SessionDeviceState{
			ID: 7, Name: "build-box", Online: true,
		})
	})

	Convey("Given 一台离线但还在的机器, When 问它此刻的状态, Then 是离线, 不是已移除", t, func() {
		repo, _, _, _, svc := setupSvc(t)
		repo.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{
			{ID: 7, Name: "build-box", URL: "ws://box/rpc", DaemonFingerprint: "sha256:box"},
		}, nil)

		st, err := svc.SessionDevice(context.Background(), "sha256:box")

		So(err, ShouldBeNil)
		So(st.Removed, ShouldBeFalse)
		So(st.Online, ShouldBeFalse)
		So(st.Name, ShouldEqual, "build-box")
	})

	Convey("Given 用户从这台桌面移除过它, When 问它此刻的状态, Then 已移除, 名字取移除记录里最后那个", t, func() {
		repo, _, _, _, svc := setupSvc(t)
		repo.EXPECT().List(gomock.Any()).Return(nil, nil)
		repo.EXPECT().ListDeleted(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{
			{ID: 9, Name: "build-box (renamed)", DaemonFingerprint: "sha256:box"},
		}, nil)

		st, err := svc.SessionDevice(context.Background(), "sha256:box")

		So(err, ShouldBeNil)
		So(st, ShouldResemble, &remote_device_svc.SessionDeviceState{
			Name: "build-box (renamed)", Removed: true,
		})
	})

	Convey("Given 移除记录里没有名字, When 问它此刻的状态, Then 仍判已移除, 名字留空交给调用方回退指纹", t, func() {
		repo, _, _, _, svc := setupSvc(t)
		repo.EXPECT().List(gomock.Any()).Return(nil, nil)
		repo.EXPECT().ListDeleted(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{
			{ID: 9, Name: "", DaemonFingerprint: "sha256:box"},
		}, nil)

		st, err := svc.SessionDevice(context.Background(), "sha256:box")

		So(err, ShouldBeNil)
		So(st, ShouldResemble, &remote_device_svc.SessionDeviceState{Removed: true})
	})

	Convey("Given 移除之后又亲手配对回来, When 问它此刻的状态, Then 存活行赢, 不算已移除", t, func() {
		repo, _, _, _, svc := setupSvc(t)
		repo.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{
			{ID: 11, Name: "build-box", URL: "ws://box/rpc", DaemonFingerprint: "sha256:box", LastSeenAt: now},
		}, nil)

		st, err := svc.SessionDevice(context.Background(), "sha256:box")

		So(err, ShouldBeNil)
		So(st.Removed, ShouldBeFalse)
		So(st.ID, ShouldEqual, 11)
	})

	Convey("Given 既没有存活行也没有移除记录, When 问它此刻的状态, Then 答不出（不当成已移除）", t, func() {
		repo, _, _, _, svc := setupSvc(t)
		repo.EXPECT().List(gomock.Any()).Return(nil, nil)
		repo.EXPECT().ListDeleted(gomock.Any()).Return(nil, nil)

		st, err := svc.SessionDevice(context.Background(), "sha256:box")

		So(err, ShouldBeNil)
		So(st, ShouldBeNil)
	})

	Convey("Given 配对表读不出来, When 问它此刻的状态, Then 报错（调用方保持今天的降级）, 不判已移除", t, func() {
		repo, _, _, _, svc := setupSvc(t)
		repo.EXPECT().List(gomock.Any()).Return(nil, errors.New("db down"))

		st, err := svc.SessionDevice(context.Background(), "sha256:box")

		So(err, ShouldNotBeNil)
		So(st, ShouldBeNil)
	})

	Convey("Given 移除记录读不出来, When 问它此刻的状态, Then 报错, 不判已移除", t, func() {
		repo, _, _, _, svc := setupSvc(t)
		repo.EXPECT().List(gomock.Any()).Return(nil, nil)
		repo.EXPECT().ListDeleted(gomock.Any()).Return(nil, errors.New("db down"))

		st, err := svc.SessionDevice(context.Background(), "sha256:box")

		So(err, ShouldNotBeNil)
		So(st, ShouldBeNil)
	})

	Convey("Given 本机指纹, When 问它此刻的状态, Then 不查表直接答不出（本机永远不是已移除）", t, func() {
		_, _, _, _, svc := setupSvc(t)

		st, err := svc.SessionDevice(context.Background(), "")

		So(err, ShouldBeNil)
		So(st, ShouldBeNil)
	})

	Convey("Given 只靠账号存在的机器已经不在账号清单里, When 问它此刻的状态, Then 已移除, 名字取存活行上最后那个", t, func() {
		repo, _, svc := adoptFixture(t)
		accountOnly := &paired_agentred_entity.PairedAgentred{
			ID: 5, Name: "gpu-node", DaemonFingerprint: "sha256:gpu",
		}
		// 一次成功的账号设备清单：里面没有它（账号里一台 agentred 都不剩了）。
		So(readAccountList(repo, svc, []*paired_agentred_entity.PairedAgentred{accountOnly}, nil), ShouldBeNil)

		repo.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{accountOnly}, nil)
		st, err := svc.SessionDevice(context.Background(), "sha256:gpu")

		So(err, ShouldBeNil)
		So(st, ShouldResemble, &remote_device_svc.SessionDeviceState{
			ID: 5, Name: "gpu-node", Removed: true,
		})
	})

	// 本机的行与移除记录都带名字（entity.Check），所以「没有名称」只可能是两样都没有：
	// 移除过的中转行离开账号之后，它的移除记录会被收编回收（tombstonedFingerprints）。
	Convey("Given 移除记录已随机器离开账号被回收, When 账号清单成功读过且没有它, Then 已移除, 没有名字", t, func() {
		repo, _, svc := adoptFixture(t)
		repo.EXPECT().Purge(gomock.Any(), int64(9)).Return(nil)
		So(readAccountList(repo, svc, nil, []*paired_agentred_entity.PairedAgentred{
			{ID: 9, Name: "gpu-node", DaemonFingerprint: "sha256:gpu"},
		}), ShouldBeNil)

		repo.EXPECT().List(gomock.Any()).Return(nil, nil)
		repo.EXPECT().ListDeleted(gomock.Any()).Return(nil, nil)
		st, err := svc.SessionDevice(context.Background(), "sha256:gpu")

		So(err, ShouldBeNil)
		So(st, ShouldResemble, &remote_device_svc.SessionDeviceState{Removed: true})
	})

	Convey("Given 本机没有它的任何记录但账号里有它, When 问它此刻的状态, Then 答不出（不当成已移除）", t, func() {
		repo, _, svc := adoptFixture(t)
		// 收编失败：清单读到了，行没建成。
		repo.EXPECT().List(gomock.Any()).Return(nil, errors.New("db busy"))
		_, _, err := svc.AdoptListedDevices(context.Background(), []server_svc.Device{
			{Fingerprint: "sha256:gpu", Name: "gpu-node", Kind: "agentred"},
		})
		So(err, ShouldNotBeNil)

		repo.EXPECT().List(gomock.Any()).Return(nil, nil)
		repo.EXPECT().ListDeleted(gomock.Any()).Return(nil, nil)
		st, err := svc.SessionDevice(context.Background(), "sha256:gpu")

		So(err, ShouldBeNil)
		So(st, ShouldBeNil)
	})

	Convey("Given 登出把收编来的行清掉了, When 问它此刻的状态, Then 答不出（登出不是移除）", t, func() {
		repo, w, svc := adoptFixture(t)
		row := &paired_agentred_entity.PairedAgentred{ID: 5, Name: "gpu-node", DaemonFingerprint: "sha256:gpu"}
		So(readAccountList(repo, svc, []*paired_agentred_entity.PairedAgentred{row}, nil), ShouldBeNil)

		repo.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{row}, nil)
		repo.EXPECT().Delete(gomock.Any(), int64(5)).Return(nil)
		repo.EXPECT().Purge(gomock.Any(), int64(5)).Return(nil)
		w.EXPECT().Stop(int64(5)).AnyTimes()
		_, err := svc.DiscardAdoptedDevices(context.Background())
		So(err, ShouldBeNil)

		repo.EXPECT().List(gomock.Any()).Return(nil, nil)
		repo.EXPECT().ListDeleted(gomock.Any()).Return(nil, nil)
		st, err := svc.SessionDevice(context.Background(), "sha256:gpu")

		So(err, ShouldBeNil)
		So(st, ShouldBeNil)
	})

	Convey("Given 问的是本机自己的指纹而账号清单里没有本机, When 问它此刻的状态, Then 答不出（本机永远不是已移除）", t, func() {
		repo, _, svc := adoptFixture(t)
		repo.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{
			{ID: 1, Name: "other", DaemonFingerprint: "sha256:other"},
		}, nil)
		repo.EXPECT().ListDeleted(gomock.Any()).Return(nil, nil)
		_, _, err := svc.AdoptListedDevices(context.Background(), []server_svc.Device{
			{Fingerprint: "sha256:other", Name: "other", Kind: "agentred"},
		})
		So(err, ShouldBeNil)

		repo.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
		repo.EXPECT().ListDeleted(gomock.Any()).Return(nil, nil).AnyTimes()
		st, err := svc.SessionDevice(context.Background(), "sha256:this-desktop")

		So(err, ShouldBeNil)
		So(st, ShouldBeNil)
	})

	Convey("Given 读不出本机指纹, When 问一台没有任何记录、账号里也没有的机器, Then 报错, 不判移除（它可能就是本机）", t, func() {
		repo, _, kc, _, svc := setupSvc(t)
		gomock.InOrder(
			kc.EXPECT().Get("agentre-device-fingerprint").Return("sha256:this-desktop", nil),
			kc.EXPECT().Get("agentre-device-fingerprint").Return("", errors.New("keychain locked")),
		)
		So(readAccountList(repo, svc, nil, nil), ShouldBeNil)

		repo.EXPECT().List(gomock.Any()).Return(nil, nil)
		repo.EXPECT().ListDeleted(gomock.Any()).Return(nil, nil)
		st, err := svc.SessionDevice(context.Background(), "sha256:gpu")

		So(err, ShouldNotBeNil)
		So(st, ShouldBeNil)
	})

	Convey("Given 账号直连的机器已经不在账号清单里, When 问它此刻的状态, Then 已移除（地址是账号下发的，不是手动配对）", t, func() {
		repo, _, svc := adoptFixture(t)
		accountDirect := &paired_agentred_entity.PairedAgentred{
			ID: 4, Name: "gpu-node", URL: "ws://gpu/rpc", Origin: "account", DaemonFingerprint: "sha256:gpu",
		}
		So(readAccountList(repo, svc, []*paired_agentred_entity.PairedAgentred{accountDirect}, nil), ShouldBeNil)

		repo.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{accountDirect}, nil)
		st, err := svc.SessionDevice(context.Background(), "sha256:gpu")

		So(err, ShouldBeNil)
		So(st, ShouldResemble, &remote_device_svc.SessionDeviceState{ID: 4, Name: "gpu-node", Removed: true})
	})

	Convey("Given 移除记录是另一台机器的, When 问这一台, Then 答不出（不借用别人的记录）", t, func() {
		repo, _, _, _, svc := setupSvc(t)
		repo.EXPECT().List(gomock.Any()).Return(nil, nil)
		repo.EXPECT().ListDeleted(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{
			{ID: 9, Name: "other-box", DaemonFingerprint: "sha256:other"},
		}, nil)

		st, err := svc.SessionDevice(context.Background(), "sha256:box")

		So(err, ShouldBeNil)
		So(st, ShouldBeNil)
	})

	Convey("Given 账号清单读回来是空的（登录着时至少该有本机）, When 问它此刻的状态, Then 不当成依据, 不判移除", t, func() {
		repo, _, svc := adoptFixture(t)
		_, _, err := svc.AdoptListedDevices(context.Background(), nil)
		So(err, ShouldBeNil)

		repo.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{
			{ID: 5, Name: "gpu-node", DaemonFingerprint: "sha256:gpu"},
		}, nil)
		st, err := svc.SessionDevice(context.Background(), "sha256:gpu")

		So(err, ShouldBeNil)
		So(st.Removed, ShouldBeFalse)
	})

	Convey("Given 还没读过账号设备清单, When 问一台只靠账号存在的机器, Then 只是离线, 不判移除", t, func() {
		repo, _, _, _, svc := setupSvc(t)
		repo.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{
			{ID: 5, Name: "gpu-node", DaemonFingerprint: "sha256:gpu"},
		}, nil)

		st, err := svc.SessionDevice(context.Background(), "sha256:gpu")

		So(err, ShouldBeNil)
		So(st.Removed, ShouldBeFalse)
		So(st.Name, ShouldEqual, "gpu-node")
	})

	Convey("Given 手动 LAN 配对的机器不在账号清单里, When 问它此刻的状态, Then 只是离线（它本来就可能不属于账号）", t, func() {
		repo, _, svc := adoptFixture(t)
		lan := &paired_agentred_entity.PairedAgentred{
			ID: 3, Name: "lan-box", URL: "ws://lan/rpc", DaemonFingerprint: "sha256:lan",
		}
		So(readAccountList(repo, svc, []*paired_agentred_entity.PairedAgentred{lan}, nil), ShouldBeNil)

		repo.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{lan}, nil)
		st, err := svc.SessionDevice(context.Background(), "sha256:lan")

		So(err, ShouldBeNil)
		So(st.Removed, ShouldBeFalse)
	})

	Convey("Given 登出之后再问, When 账号清单已忘掉, Then 只是离线, 不判移除", t, func() {
		repo, _, svc := adoptFixture(t)
		accountDirect := &paired_agentred_entity.PairedAgentred{
			ID: 4, Name: "gpu-node", URL: "ws://gpu/rpc", Origin: "account",
			DaemonFingerprint: "sha256:gpu", TLSMode: "pin-cert", TLSCertPEM: "X",
		}
		So(readAccountList(repo, svc, []*paired_agentred_entity.PairedAgentred{accountDirect}, nil), ShouldBeNil)

		// 登出：账号直连行不是纯收编行，DiscardAdoptedDevices 不删它，但账号清单的依据没了。
		repo.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{accountDirect}, nil)
		_, err := svc.DiscardAdoptedDevices(context.Background())
		So(err, ShouldBeNil)

		repo.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{accountDirect}, nil)
		st, err := svc.SessionDevice(context.Background(), "sha256:gpu")

		So(err, ShouldBeNil)
		So(st.Removed, ShouldBeFalse)
	})
}

// 收编只按「账号里有」增行；账号里没有了这件事本身不留行。判据因此只能是「最近一次成功
// 读到的清单里没有它」，读失败不写清单（stub 报错时连 AdoptListedDevices 都不会被调到）。
func TestSessionDevice_GivenAFailedAccountRead_ThenTheLastGoodListStands(t *testing.T) {
	Convey("a failed account fetch leaves the previous list in place", t, func() {
		repo, _, svc := adoptFixture(t)
		accountOnly := &paired_agentred_entity.PairedAgentred{
			ID: 5, Name: "gpu-node", DaemonFingerprint: "sha256:gpu",
		}
		repo.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{accountOnly}, nil)
		repo.EXPECT().ListDeleted(gomock.Any()).Return(nil, nil)
		_, _, err := svc.AdoptListedDevices(context.Background(), []server_svc.Device{
			{Fingerprint: devicefp.Carrier("sha256:gpu"), Name: "gpu-node", Kind: "agentred"},
		})
		So(err, ShouldBeNil)

		// 这次拉取失败：EnsureFromAccount 把错误原样上抛，清单不动。
		withServerSvc(t, stubServerSvc{err: errors.New("server offline")})
		_, _, err = svc.EnsureFromAccount(context.Background())
		So(err, ShouldNotBeNil)

		repo.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{accountOnly}, nil)
		st, err := svc.SessionDevice(context.Background(), "sha256:gpu")

		So(err, ShouldBeNil)
		So(st.Removed, ShouldBeFalse)
	})
}
