package engine_profile_svc

import (
	"context"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire/engineruntime"
)

// remoteScanTimeout 一台远程设备最多等这么久：扫描只是查几个文件，超过它就当没有回应，
// 不让一台卡住的设备拖住整次扫描。
const remoteScanTimeout = 10 * time.Second

// ScanCLIs 在本机与在线的远程设备上找「找到就能直接建出引擎配置」的 CLI。
//
// 建哪些、写什么默认值由前端共享包判断，这里只报事实。一台设备问不到只影响它自己那一格；
// 离线设备不拨号。
func (s *engineDeviceSvc) ScanCLIs(ctx context.Context, req *ScanCLIsRequest) (*ScanCLIsResponse, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	local := &CLIScanDevice{IsLocal: true, Status: CLIScanScanned}
	clis, err := s.scanLocalCLIs(ctx)
	if err != nil {
		logger.Ctx(ctx).Warn("engine_profile_svc.ScanCLIs: local scan failed", zap.Error(err))
		local.Status = CLIScanFailed
	}
	local.CLIs = clis
	resp := &ScanCLIsResponse{Devices: []*CLIScanDevice{local}}
	if req.LocalOnly {
		return resp, nil
	}
	remotes, err := scannableRemotes(ctx)
	if err != nil {
		return nil, err
	}
	devices := make([]*CLIScanDevice, len(remotes))
	var wg sync.WaitGroup
	for i, view := range remotes {
		devices[i] = &CLIScanDevice{Name: view.Name, Status: CLIScanOffline, CLIs: []*CLIScanItem{}}
		if !view.Online {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.scanRemoteCLIs(ctx, view.ID, devices[i])
		}()
	}
	wg.Wait()
	resp.Devices = append(resp.Devices, devices...)
	return resp, nil
}

// scanLocalCLIs 与「类型选择器上装没装」同一条判断：用户给本机固定过路径就只看那条。
func (s *engineDeviceSvc) scanLocalCLIs(ctx context.Context) ([]*CLIScanItem, error) {
	return findAutoCreateCLIs(func(backendType string) (*ResolveCLIPathResponse, error) {
		return s.resolveCLIPathLocal(ctx, backendType)
	})
}

// findAutoCreateCLIs 逐个问「找到就能直接建出引擎配置」的 CLI；任何一个问不到就整台算失败，
// 不把「没问到」报成「没装」。
func findAutoCreateCLIs(resolve func(backendType string) (*ResolveCLIPathResponse, error)) ([]*CLIScanItem, error) {
	items := []*CLIScanItem{}
	for _, r := range engineruntime.WithCLI() {
		if !r.CLI.AutoCreate {
			continue
		}
		resolved, err := resolve(r.ID)
		if err != nil {
			return []*CLIScanItem{}, err
		}
		if resolved.Found {
			items = append(items, &CLIScanItem{Type: r.ID, Path: resolved.Path})
		}
	}
	return items, nil
}

// scanRemoteCLIs 用 cli.resolvePath 而不是 engine.scan：后者要求对方登录了账号，只做了局域网
// 配对的 agentred 会一律拒绝。
func (s *engineDeviceSvc) scanRemoteCLIs(ctx context.Context, deviceID int64, out *CLIScanDevice) {
	remote := s.remoteCLI
	if remote == nil {
		remote = realRemoteCLI{}
	}
	ctx, cancel := context.WithTimeout(ctx, remoteScanTimeout)
	defer cancel()
	clis, err := findAutoCreateCLIs(func(backendType string) (*ResolveCLIPathResponse, error) {
		return remote.ResolveCLIPath(ctx, deviceID, backendType)
	})
	if err != nil {
		logger.Ctx(ctx).Warn("engine_profile_svc.ScanCLIs: remote scan failed",
			zap.Int64("deviceID", deviceID), zap.Error(err))
		out.Status = CLIScanFailed
		return
	}
	out.Status = CLIScanScanned
	for _, cli := range clis {
		// 路径不往外给：磁盘布局是那台机器自己的事。
		out.CLIs = append(out.CLIs, &CLIScanItem{Type: cli.Type})
	}
}

// scannableRemotes 列出已配对的远程设备，去掉本机自己与已从账号移除的（设备页也不再列它们）。
func scannableRemotes(ctx context.Context) ([]*remote_device_svc.DeviceView, error) {
	rds := remote_device_svc.Default()
	if rds == nil {
		return nil, nil
	}
	views, err := rds.List(ctx)
	if err != nil {
		return nil, err
	}
	// 读不出本机指纹时不筛：多扫一遍自己只是多列一行。
	self, _ := rds.DeviceFingerprint()
	out := make([]*remote_device_svc.DeviceView, 0, len(views))
	for _, view := range views {
		if view == nil || view.LeftAccount || (self != "" && view.DaemonFingerprint == self) {
			continue
		}
		out = append(out, view)
	}
	return out, nil
}
