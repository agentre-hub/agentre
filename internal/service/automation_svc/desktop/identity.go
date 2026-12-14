package desktop

import (
	"context"
	"strings"

	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/sync_account_repo"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// desktopDeviceKind 是账号里桌面端的设备类型；agentred 与 agrctl 都不能做执行设备。
const desktopDeviceKind = "desktop"

var (
	// serverStateOf 读本机联机状态（单行）。
	serverStateOf = func(ctx context.Context) (*server_state_entity.ServerState, error) {
		return server_state_repo.ServerState().Get(ctx)
	}
	// accountDevicesOf 读账号里的设备清单。
	accountDevicesOf = func(ctx context.Context) ([]server_svc.Device, error) {
		svc := server_svc.Server()
		if svc == nil {
			return nil, nil
		}
		return svc.ListDevices(ctx)
	}
	// accountKeyOf 取 (server 地址, 远端用户主键) 在本机的账号键；单测替换它。
	accountKeyOf = func(ctx context.Context, serverURL string, remoteUserID int64) (int64, error) {
		accounts := sync_account_repo.SyncAccount()
		if accounts == nil {
			return 0, nil
		}
		return accounts.EnsureKey(ctx, serverURL, remoteUserID)
	}
)

// DeviceIdentity 是 automation_svc.DeviceIdentity 的桌面端实现：本机指纹与登录态读
// server_state，账号里的桌面端读 server 的设备清单。
type DeviceIdentity struct{}

// SelfFingerprint 是本机承载者指纹；从未登录过账号的机器为空。
func (DeviceIdentity) SelfFingerprint(ctx context.Context) (devicefp.Carrier, error) {
	row, err := serverStateOf(ctx)
	if err != nil || row == nil {
		return "", err
	}
	return row.DeviceFingerprint, nil
}

// LoggedIn 报告本机是否登录着账号。
func (DeviceIdentity) LoggedIn(ctx context.Context) (bool, error) {
	row, err := serverStateOf(ctx)
	if err != nil || row == nil {
		return false, err
	}
	return row.IsLoggedIn(), nil
}

// CurrentAccountID 是当前登录账号在本机的账号键；未登录为 0。运行记录上报按它筛掉别的
// 账号留下的行（R13a：换账号不能把上一个账号的运行记录传上去）。
func (DeviceIdentity) CurrentAccountID(ctx context.Context) (int64, error) {
	row, err := serverStateOf(ctx)
	if err != nil || row == nil || !row.IsLoggedIn() {
		return 0, err
	}
	url := strings.TrimRight(strings.TrimSpace(row.ServerURL), "/")
	return accountKeyOf(ctx, url, row.ServerUserID)
}

// DesktopDevices 是账号里的桌面端。读不到（服务端够不着、退避重试中）时把错误交回去：
// 空清单会被读成「这台账号没有别的桌面端」，界面就分不清「没读到」与「已移除」。
func (DeviceIdentity) DesktopDevices(ctx context.Context) ([]automation_svc.AccountDevice, error) {
	devices, err := accountDevicesOf(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]automation_svc.AccountDevice, 0, len(devices))
	for _, d := range devices {
		// 只有桌面端能做执行设备：agentred 跑不了数据源脚本，agrctl 不是执行目标。
		if d.Kind != desktopDeviceKind || d.Fingerprint == "" {
			continue
		}
		out = append(out, automation_svc.AccountDevice{
			Fingerprint: d.Fingerprint, Name: d.Name, Online: d.Online,
		})
	}
	return out, nil
}
