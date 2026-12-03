package dispatch_svc_test

import (
	"context"
	"errors"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/paired_agentred_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	repomock "github.com/agentre-hub/agentre/internal/repository/remote_device_repo/mock_remote_device_repo"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	svcmock "github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

const lanFP devicefp.Carrier = "sha256:lan" // 手动 LAN 配对的 agentred

// accountServer 是账号设备清单的来源；每次 Plan 都现读一次。
type accountServer struct {
	server_svc.ServerSvc
	devices []server_svc.Device
	err     error
}

func (s *accountServer) ListDevices(context.Context) ([]server_svc.Device, error) {
	return s.devices, s.err
}

// leftAccountWorld 接上生产的设备来源：真实的 remote_device_svc（配对表是 mock 仓储）+
// 假的账号服务。配对表里一行收编来的纯中转行（机房）与一行手动 LAN 配对（实验室）。
func leftAccountWorld(t *testing.T, server *accountServer) *world {
	t.Helper()
	ctrl := gomock.NewController(t)
	repo := repomock.NewMockPairedAgentredRepo(ctrl)
	now := time.Now().UnixMilli() // 两台都在线
	repo.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{
		{ID: 7, Name: "机房", DaemonFingerprint: boxFP, LastSeenAt: now},
		{ID: 8, Name: "实验室", URL: "ws://lan/rpc", DaemonFingerprint: lanFP, LastSeenAt: now},
	}, nil).AnyTimes()
	kc := keychain.NewMemory()
	_ = kc.Set("agentre-device-fingerprint", string(selfFP))
	rds := remote_device_svc.New(repo, svcmock.NewMockDaemonDialPort(ctrl), kc, nil)

	prevRDS, prevServer := remote_device_svc.Default(), server_svc.Server()
	remote_device_svc.SetDefault(rds)
	server_svc.SetDefault(server)
	t.Cleanup(func() {
		remote_device_svc.SetDefault(prevRDS)
		server_svc.SetDefault(prevServer)
	})

	w := newWorld()
	w.devicesPort = dispatch_svc.DefaultDeps(nil).Devices // 生产的设备来源
	w.reports[lanFP] = runtimeFacts("claudecode", true, syncwire.NativeLoginLoggedIn)
	return w
}

var (
	selfInAccount = server_svc.Device{Fingerprint: selfFP, Name: "my-mac", Kind: "desktop", IsThisDevice: true}
	boxInAccount  = server_svc.Device{Fingerprint: boxFP, Name: "机房", Kind: "agentred", Online: true}
)

// 新会话的设备行：只靠账号存在的配对行（收编来的纯中转行、账号直连行）在这次读到的账号
// 设备清单里没有它时已离开账号，不再提供；会话视图同一条判据答「已移除」。
func TestPlan_GivenAnAdoptedDeviceThatLeftTheAccount(t *testing.T) {
	ctx := context.Background()

	Convey("Given 账号清单里已经没有收编来的那台, When 算方案, Then 不提供它, 手动 LAN 配对照旧提供", t, func() {
		w := leftAccountWorld(t, &accountServer{devices: []server_svc.Device{selfInAccount}})

		p, err := w.svc(t).Plan(ctx, &dispatch_svc.PlanRequest{AgentID: 1})

		So(err, ShouldBeNil)
		So(deviceOf(p, boxFP), ShouldBeNil)
		So(deviceOf(p, lanFP), ShouldNotBeNil)
		So(deviceOf(p, lanFP).Eligible, ShouldBeTrue)
	})

	Convey("Given 账号清单里还有它, When 算方案, Then 照旧提供", t, func() {
		w := leftAccountWorld(t, &accountServer{devices: []server_svc.Device{selfInAccount, boxInAccount}})

		p, err := w.svc(t).Plan(ctx, &dispatch_svc.PlanRequest{AgentID: 1})

		So(err, ShouldBeNil)
		So(deviceOf(p, boxFP), ShouldNotBeNil)
		So(deviceOf(p, boxFP).Eligible, ShouldBeTrue)
		So(deviceOf(p, boxFP).PairedID(), ShouldEqual, 7)
	})

	Convey("Given 账号清单读失败（还没成功读过）, When 算方案, Then 什么都不藏", t, func() {
		w := leftAccountWorld(t, &accountServer{err: errors.New("server offline")})

		p, err := w.svc(t).Plan(ctx, &dispatch_svc.PlanRequest{AgentID: 1})

		So(err, ShouldBeNil)
		So(deviceOf(p, boxFP), ShouldNotBeNil)
		So(deviceOf(p, boxFP).Eligible, ShouldBeTrue)
		So(deviceOf(p, lanFP), ShouldNotBeNil)
	})

	Convey("Given 它离开账号后又回来了, When 再算方案, Then 不需要任何操作就重新提供", t, func() {
		server := &accountServer{devices: []server_svc.Device{selfInAccount}}
		w := leftAccountWorld(t, server)
		svc := w.svc(t)
		p, err := svc.Plan(ctx, &dispatch_svc.PlanRequest{AgentID: 1})
		So(err, ShouldBeNil)
		So(deviceOf(p, boxFP), ShouldBeNil)

		server.devices = []server_svc.Device{selfInAccount, boxInAccount}
		p, err = svc.Plan(ctx, &dispatch_svc.PlanRequest{AgentID: 1})

		So(err, ShouldBeNil)
		So(deviceOf(p, boxFP), ShouldNotBeNil)
		So(deviceOf(p, boxFP).Eligible, ShouldBeTrue)
	})
}
