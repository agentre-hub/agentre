package bootstrap

import (
	"github.com/cago-frame/cago/pkg/logger"

	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/automation_svc/desktop"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
)

// initAutomation 装配自动化服务：本机与账号的设备身份、定义变化的同步通知、数据源脚本执行器、
// 显式注入的账号侧客户端，以及「按派发规则开新会话并起一轮」与「重启后继续跟会话」两个桌面端端口。
//
// 显式传入 server（未包装的真实实现），避免桌面端账号适配器通过全局单例断言时被装饰器遮掉
// server_svc.AutomationClient。
//
// 这里只接端口，不启动调度器：调度要排在聊天服务注册与启动清理之后（见 app.Startup），
// 否则恢复运行中记录时会读到一个还没就绪的 chat_svc。
func initAutomation(server server_svc.ServerSvc) {
	var client server_svc.AutomationClient
	if server != nil {
		var ok bool
		client, ok = server.(server_svc.AutomationClient)
		if !ok {
			logger.Default().Error("bootstrap.initAutomation: server service does not implement AutomationClient")
		}
	}
	automation_svc.SetDefault(automation_svc.New(
		automation_svc.WithDeviceIdentity(desktop.DeviceIdentity{}),
		automation_svc.WithChangeNotifier(desktop.ChangeNotifier{}),
		automation_svc.WithSessionStarter(desktop.SessionStarter{}),
		automation_svc.WithSessionWatcher(desktop.SessionWatcher{}),
		automation_svc.WithInbox(desktop.Inbox{Client: client}),
		automation_svc.WithRunReporter(desktop.RunReporter{Client: client}),
		automation_svc.WithRemoteAutomations(desktop.RemoteAutomations{Client: client}),
	))
}

// initAutomationAccount 把自动化的账号侧挂到同步引擎上:每个同步周期兜底拉一次收件箱、
// 重试一次运行记录上报;账号通道每次(重)连上立刻做一次;通道上的收件箱提醒点名本机时
// 立刻拉一次(帧的指纹筛选在 sync_svc,这里只接拉取)。三个动作都只在调度器运行时
// 工作(见 automation_svc.Notify*),与调度器的启动门一致 —— 非主实例 / 退出中不在网上下手。
func initAutomationAccount(syncSvc sync_svc.SyncSvc) {
	if observer, ok := syncSvc.(sync_svc.CadenceObserver); ok {
		observer.OnCadence(automation_svc.NotifyCadence)
	}
	if observer, ok := syncSvc.(sync_svc.AccountChannelObserver); ok {
		observer.OnAccountChannelConnected(automation_svc.NotifyAccountConnected)
	}
	if observer, ok := syncSvc.(sync_svc.AutomationInboxObserver); ok {
		observer.OnAutomationInbox(automation_svc.NotifyInbox)
	}
}
