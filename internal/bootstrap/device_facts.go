package bootstrap

import (
	"context"

	"github.com/cago-frame/cago/pkg/logger"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/devicefacts"
	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// initDeviceFacts 装配设备情况(spec 2026-11-25「设备情况上报」):本机情况经 server_svc
// 上报、带上 sync_svc 的本机路径快照,并挂到「连上账号中继」上 —— 每一次(重)连上就
// 整份报一次。两个窄口都是可选的:出入口不认识它们(测试替身)时只是不报。
func initDeviceFacts(server server_svc.ServerSvc, syncSvc sync_svc.SyncSvc) {
	deps := device_facts_svc.SelfDeps{
		Fingerprint: func() (devicefp.Carrier, error) { return remote_device_svc.Default().DeviceFingerprint() },
		CanUpload:   func() bool { return server.AccessToken() != "" },
	}
	if reporter, ok := server.(server_svc.DeviceFactsReporter); ok {
		deps.Upload = reporter.ReportDeviceFacts
	}
	if snapshotter, ok := syncSvc.(sync_svc.LocalPathSnapshotter); ok {
		deps.LocalPaths = snapshotter.LocalPathSnapshot
	}
	opts := []device_facts_svc.Option{device_facts_svc.WithSelf(device_facts_svc.NewSelfReporter(deps))}
	if reader, ok := server.(server_svc.DeviceFactsReader); ok {
		opts = append(opts, device_facts_svc.WithServer(reader))
	}
	opts = append(opts, device_facts_svc.WithRelay(relayDeviceFacts{server: server}))
	facts := device_facts_svc.New(opts...)
	device_facts_svc.SetDefault(facts)
	if observer, ok := syncSvc.(sync_svc.AccountChannelObserver); ok {
		observer.OnAccountChannelConnected(facts.AccountChannelConnected)
	}
}

// relayDeviceFacts 经账号中继调一台设备的 device.facts(设备页「刷新」只在账号里出现的
// 设备):桌面端走 DialDesktopRelay,agentred 走 DialDaemonRelay;连接用完即关。
type relayDeviceFacts struct{ server server_svc.ServerSvc }

func (r relayDeviceFacts) ReadRelayFacts(ctx context.Context, fingerprint devicefp.Carrier, kind string, refresh bool) (syncwire.DeviceFactsReport, error) {
	self, err := remote_device_svc.Default().DeviceFingerprint()
	if err != nil {
		return syncwire.DeviceFactsReport{}, err
	}
	dial := r.server.DialDaemonRelay
	if kind == string(dispatch.KindDesktop) {
		dial = r.server.DialDesktopRelay
	}
	conn, err := dial(ctx, fingerprint, devicefp.Initiator(self))
	if err != nil {
		return syncwire.DeviceFactsReport{}, err
	}
	defer func() { _ = conn.Close() }()
	resp, err := wirecall.DeviceFacts(ctx, conn, &agentrewire.DeviceFactsRequest{Refresh: refresh})
	if err != nil {
		return syncwire.DeviceFactsReport{}, err
	}
	return devicefacts.FromWire(resp), nil
}

// DeviceFactsBoot 起本机设备情况的周期变化检查(变了才报)。与 SyncBoot 一样由
// app.go.startup 调用。
func DeviceFactsBoot(ctx context.Context) {
	if s := device_facts_svc.Default(); s != nil {
		logger.Ctx(ctx).Debug("bootstrap.DeviceFactsBoot: starting device facts change checks")
		s.Start(ctx)
	}
}
