package bootstrap

import (
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/automation_svc/desktop"
)

// initAutomation 装配自动化服务：本机与账号的设备身份、定义变化的同步通知、数据源脚本执行器，
// 以及「按派发规则开新会话并起一轮」与「重启后继续跟会话」两个桌面端端口。
//
// 这里只接端口，不启动调度器：调度要排在聊天服务注册与启动清理之后（见 app.Startup），
// 否则恢复运行中记录时会读到一个还没就绪的 chat_svc。
func initAutomation() {
	automation_svc.SetDefault(automation_svc.New(
		automation_svc.WithDeviceIdentity(desktop.DeviceIdentity{}),
		automation_svc.WithChangeNotifier(desktop.ChangeNotifier{}),
		automation_svc.WithSessionStarter(desktop.SessionStarter{}),
		automation_svc.WithSessionWatcher(desktop.SessionWatcher{}),
	))
}
