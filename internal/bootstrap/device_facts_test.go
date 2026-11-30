package bootstrap

import (
	"context"
	"testing"

	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// observingSync 截获「连上账号中继」的旁听登记与本机路径快照的取用。
type observingSync struct {
	sync_svc.SyncSvc
	listeners []func(context.Context)
	// shownPaths 是这台电脑显示自己的项目路径,uploadPaths 是报给 server 的账号那一份。
	shownPaths, uploadPaths []syncwire.LocalPathItem
}

func (o *observingSync) OnAccountChannelConnected(fn func(context.Context)) {
	o.listeners = append(o.listeners, fn)
}

func (o *observingSync) LocalPathSnapshot(context.Context) ([]syncwire.LocalPathItem, error) {
	return o.uploadPaths, nil
}

func (o *observingSync) ThisComputerLocalPaths(context.Context) ([]syncwire.LocalPathItem, error) {
	return o.shownPaths, nil
}

type reportingServer struct {
	server_svc.ServerSvc
	mismatch *syncwire.VersionMismatch
}

func (reportingServer) AccessToken() string { return "token" }

func (s reportingServer) SyncVersionMismatch() *syncwire.VersionMismatch { return s.mismatch }

func (reportingServer) ReportDeviceFacts(context.Context, *syncwire.DeviceFactsReport) error {
	return nil
}

// Given 同步引擎与 server 出入口都已装配,When 装配设备情况,Then 默认服务就位,且它
// 登记成了「连上账号中继」的旁听者 —— 连上就整份上报这一条触发是接线接出来的,不接
// 就永远不会发生。
func TestInitDeviceFacts_GivenSyncAndServer_ThenServiceIsInstalledAndListensForRelayConnects(t *testing.T) {
	prev := device_facts_svc.Default()
	t.Cleanup(func() { device_facts_svc.SetDefault(prev) })
	syncSvc := &observingSync{}

	initDeviceFacts(reportingServer{}, syncSvc)

	if device_facts_svc.Default() == nil {
		t.Fatal("device facts service was not installed")
	}
	if len(syncSvc.listeners) != 1 {
		t.Fatalf("relay-connect listeners = %d, want 1", len(syncSvc.listeners))
	}
}

// Given 未登录(报给 server 的那份为空,本机却配着项目路径),When 装配本机情况,Then 这台
// 电脑显示自己时带的是本机路径,上报带的是账号那一份 —— 设备页「这台电脑」不会因为没登录
// 就写「没有项目路径」,上报也不会越过账号边界。
func TestSelfDeps_GivenLoggedOutWithLocalProjects_ThenShownPathsAreThisComputersAndUploadedPathsAreTheAccounts(t *testing.T) {
	syncSvc := &observingSync{
		shownPaths:  []syncwire.LocalPathItem{{ProjectSyncID: "p", Path: "/Users/me/p"}},
		uploadPaths: []syncwire.LocalPathItem{},
	}

	deps := selfDeps(reportingServer{}, syncSvc)

	if deps.LocalPaths == nil {
		t.Fatal("this computer's shown paths are not wired")
	}
	shown, _ := deps.LocalPaths(context.Background())
	if len(shown) != 1 || shown[0].ProjectSyncID != "p" {
		t.Fatalf("shown paths = %+v, want this computer's project p", shown)
	}
	if deps.UploadLocalPaths == nil {
		t.Fatal("the uploaded (account) paths are not wired")
	}
	uploaded, _ := deps.UploadLocalPaths(context.Background())
	if len(uploaded) != 0 {
		t.Fatalf("uploaded paths = %+v, want the (empty) account snapshot", uploaded)
	}
}

// Given 登录着但与 server 的同步版本不一致,When 问此刻报不报得了,Then 报不了 —— 周期检查
// 因此连探测都不做(没人收的探测是白起一批子进程);恢复一致后又报得了。
func TestSelfDeps_GivenASyncVersionMismatch_ThenFactsAreNotUploadedUntilItIsResolved(t *testing.T) {
	paused := selfDeps(reportingServer{mismatch: &syncwire.VersionMismatch{ServerVersion: "0.2.0"}}, &observingSync{})
	if paused.CanUpload() {
		t.Fatal("facts must not be collected for upload while the sync versions differ")
	}
	if !selfDeps(reportingServer{}, &observingSync{}).CanUpload() {
		t.Fatal("facts must be uploadable once the versions match")
	}
}
