package engine_profile_svc

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire/engineruntime"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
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
	items := []*CLIScanItem{}
	for _, r := range engineruntime.WithCLI() {
		if !r.CLI.AutoCreate {
			continue
		}
		resolved, err := s.resolveCLIPathLocal(ctx, r.ID)
		if err != nil {
			return []*CLIScanItem{}, err
		}
		if resolved.Found {
			items = append(items, &CLIScanItem{Type: r.ID, Path: resolved.Path})
		}
	}
	return items, nil
}

func (s *engineDeviceSvc) scanRemoteCLIs(ctx context.Context, deviceID int64, out *CLIScanDevice) {
	remote := s.remoteCLI
	if remote == nil {
		remote = realRemoteCLI{}
	}
	ctx, cancel := context.WithTimeout(ctx, remoteScanTimeout)
	defer cancel()
	types, err := remote.ScanCLIs(ctx, deviceID)
	if err != nil {
		logger.Ctx(ctx).Warn("engine_profile_svc.ScanCLIs: remote scan failed",
			zap.Int64("deviceID", deviceID), zap.Error(err))
		out.Status = CLIScanFailed
		return
	}
	out.Status = CLIScanScanned
	for _, t := range types {
		out.CLIs = append(out.CLIs, &CLIScanItem{Type: t})
	}
}

// scannableRemotes 列出已配对的远程设备，去掉本机自己。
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
		if view != nil && (self == "" || view.DaemonFingerprint != self) {
			out = append(out, view)
		}
	}
	return out, nil
}

// ScanCLIs 问远端 daemon 它的 PATH 上有哪些 CLI。对方刻意不回路径，只说认不认得出。
func (realRemoteCLI) ScanCLIs(ctx context.Context, deviceID int64) ([]string, error) {
	lease, err := remote_device_svc.Default().Pool().Borrow(ctx, deviceID)
	if err != nil {
		if errors.Is(err, remote_device_svc.ErrDeviceNotFound) {
			return nil, ErrRemoteDeviceNotFound
		}
		return nil, fmt.Errorf("%w: %v", ErrRemoteDialFailed, err)
	}
	defer lease.Release()

	resp, err := wirecall.EngineScan(ctx, lease.Client(), &agentrewire.EngineScanRequest{})
	if err != nil {
		return nil, fmt.Errorf("rpc engine.scan: %w", err)
	}
	var found []string
	for _, item := range resp.GetItems() {
		if item.GetStatus() == wireinbound.EngineScanStatus(true) {
			found = append(found, item.GetBackendType())
		}
	}
	return found, nil
}
