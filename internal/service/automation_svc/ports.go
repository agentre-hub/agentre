package automation_svc

import (
	"context"

	"github.com/agentre-hub/agentre/internal/pkg/hookexec"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

//go:generate mockgen -source ports.go -destination mock_automation_svc/mock_ports.go

// AccountDevice 是账号里的一台桌面端（agentred 不算：它不能做执行设备）。
type AccountDevice struct {
	Fingerprint devicefp.Carrier
	Name        string
	Online      bool
}

// DeviceIdentity 回答「这台机器是谁、登录着吗、账号里有哪些桌面端」。
// 生产实现读 server_state_entity 与 server_svc.ListDevices。
type DeviceIdentity interface {
	// SelfFingerprint 本机承载者指纹（未登录过账号的机器为空）。
	SelfFingerprint(ctx context.Context) (devicefp.Carrier, error)
	// LoggedIn 本机是否登录着账号。未登录时执行设备固定是本机、Webhook 不可开启。
	LoggedIn(ctx context.Context) (bool, error)
	// DesktopDevices 账号里的桌面端设备；未登录时为空。
	DesktopDevices(ctx context.Context) ([]AccountDevice, error)
}

// ChangeNotifier 把本地定义的变化交给同步层（生产实现转 sync_svc.NotifyLocalChange）。
// 只在写库成功之后调用；通知失败不能回滚、也不能让这次写入失败，所以不返回错误。
type ChangeNotifier interface {
	Created(ctx context.Context, syncID string)
	Updated(ctx context.Context, syncID string)
	Deleted(ctx context.Context, syncID string)
}

// ScriptRunner 执行一次数据源脚本；生产实现是 hookexec.NewOSRunner()。
type ScriptRunner interface {
	Run(ctx context.Context, spec hookexec.RunSpec) (*hookexec.RunResult, error)
}

// Clock 交回当前时刻（unix 毫秒），下次运行时间与{{date}}都以它为准。
type Clock interface {
	Now() int64
}
