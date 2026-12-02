package remote_device_svc_test

import (
	"context"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/paired_agentred_entity"
	repomock "github.com/agentre-hub/agentre/internal/repository/remote_device_repo/mock_remote_device_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
)

// 三种行：收编来的纯中转行、账号直连行、手动 LAN 配对行。
func leftAccountRows() []*paired_agentred_entity.PairedAgentred {
	return []*paired_agentred_entity.PairedAgentred{
		{ID: 5, Name: "gpu-node", DaemonFingerprint: "sha256:gpu"},
		{ID: 4, Name: "direct-box", URL: "ws://direct/rpc", Origin: "account", DaemonFingerprint: "sha256:direct"},
		{ID: 3, Name: "lan-box", URL: "ws://lan/rpc", DaemonFingerprint: "sha256:lan"},
	}
}

var thisDesktop = server_svc.Device{Fingerprint: "sha256:this-desktop", Name: "my-mac", Kind: "desktop", IsThisDevice: true}

// adoptList 模拟一次成功的账号设备清单读取（经设备面板那条 AdoptListedDevices）。
func adoptList(
	repo *repomock.MockPairedAgentredRepo, svc remote_device_svc.RemoteDeviceSvc, devices ...server_svc.Device,
) {
	repo.EXPECT().List(gomock.Any()).Return(leftAccountRows(), nil)
	repo.EXPECT().ListDeleted(gomock.Any()).Return(nil, nil)
	_, _, err := svc.AdoptListedDevices(context.Background(), devices)
	So(err, ShouldBeNil)
}

// listLeft 交回设备面板的清单里每一行的 LeftAccount，按行号。
func listLeft(repo *repomock.MockPairedAgentredRepo, svc remote_device_svc.RemoteDeviceSvc) map[int64]bool {
	repo.EXPECT().List(gomock.Any()).Return(leftAccountRows(), nil)
	views, err := svc.List(context.Background())
	So(err, ShouldBeNil)
	out := map[int64]bool{}
	for _, v := range views {
		out[v.ID] = v.LeftAccount
	}
	return out
}

// 只靠账号存在的行（纯中转收编行、账号直连行）在最近一次成功的账号设备清单里没有它时
// 「已离开账号」：设备面板与派发方案据此不再把它当成一台配对设备列出。判据与会话视图的
// 「已移除」是同一条（session_device.go leftTheAccount）。
func TestList_LeftAccount(t *testing.T) {
	Convey("Given 还没读过账号设备清单, When 列配对设备, Then 一行都不算离开账号", t, func() {
		repo, _, svc := adoptFixture(t)

		So(listLeft(repo, svc), ShouldResemble, map[int64]bool{5: false, 4: false, 3: false})
	})

	Convey("Given 一次成功的账号清单里没有这三台, When 列配对设备, Then 收编行与账号直连行离开了账号, 手动 LAN 配对不受影响", t, func() {
		repo, _, svc := adoptFixture(t)
		adoptList(repo, svc, thisDesktop)

		So(listLeft(repo, svc), ShouldResemble, map[int64]bool{5: true, 4: true, 3: false})
	})

	Convey("Given 账号清单里有它们, When 列配对设备, Then 都还在账号里", t, func() {
		repo, _, svc := adoptFixture(t)
		adoptList(repo, svc, thisDesktop,
			server_svc.Device{Fingerprint: "sha256:gpu", Name: "gpu-node", Kind: "agentred"},
			server_svc.Device{Fingerprint: "sha256:direct", Name: "direct-box", Kind: "agentred"},
		)

		So(listLeft(repo, svc), ShouldResemble, map[int64]bool{5: false, 4: false, 3: false})
	})

	Convey("Given 它离开过账号又回来了, When 下一次成功读到清单, Then 不需要任何操作就重新列出", t, func() {
		repo, _, svc := adoptFixture(t)
		adoptList(repo, svc, thisDesktop)
		So(listLeft(repo, svc)[5], ShouldBeTrue)

		adoptList(repo, svc, thisDesktop, server_svc.Device{Fingerprint: "sha256:gpu", Name: "gpu-node", Kind: "agentred"})

		So(listLeft(repo, svc)[5], ShouldBeFalse)
	})

	Convey("Given 派发方案自己读到了一份清单, When 交给 RecordAccountDevices, Then 判据用它, 且不收编、不碰配对表", t, func() {
		repo, _, svc := adoptFixture(t)
		// 清单里有一台本机没有记录的 agentred：只记清单，不建行（repo 没有 Create 的预期）。
		svc.RecordAccountDevices([]server_svc.Device{
			thisDesktop, {Fingerprint: "sha256:new", Name: "new-box", Kind: "agentred"},
		})

		So(listLeft(repo, svc), ShouldResemble, map[int64]bool{5: true, 4: true, 3: false})
	})
}

// 会话视图不受列表隐藏影响：行没有删，「<最后的名称> 已移除」照旧取那一行的名字。
func TestSessionDevice_GivenTheRowLeftTheAccount_ThenItIsRemovedUnderItsLastName(t *testing.T) {
	Convey("a row hidden from the list still names the removed device in its sessions", t, func() {
		repo, _, svc := adoptFixture(t)
		adoptList(repo, svc, thisDesktop)
		So(listLeft(repo, svc)[5], ShouldBeTrue)

		repo.EXPECT().List(gomock.Any()).Return(leftAccountRows(), nil)
		st, err := svc.SessionDevice(context.Background(), "sha256:gpu")

		So(err, ShouldBeNil)
		So(st, ShouldResemble, &remote_device_svc.SessionDeviceState{ID: 5, Name: "gpu-node", Removed: true})
	})
}
