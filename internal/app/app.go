// Package app contains the Wails binding layer. Methods on App are exposed to
// the frontend via wails generation under frontend/wailsjs/go/app/App.*.
// Each method should remain a thin pass-through to the corresponding service
// singleton — keep business logic in internal/service/<domain>_svc/.
package app

import (
	"context"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agentre-hub/agentre/internal/bootstrap"
	"github.com/agentre-hub/agentre/internal/buildinfo"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/piagent"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/paths"
	"github.com/agentre-hub/agentre/internal/pkg/portforward"
	"github.com/agentre-hub/agentre/internal/pkg/webkitgpu"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/service/agent_svc"
	"github.com/agentre-hub/agentre/internal/service/app_svc"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/automationtool_svc"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/ctl_svc"
	"github.com/agentre-hub/agentre/internal/service/data_svc"
	"github.com/agentre-hub/agentre/internal/service/department_svc"
	"github.com/agentre-hub/agentre/internal/service/orgtool_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	watcher "github.com/agentre-hub/agentre/internal/service/remote_device_watcher_svc"
	"github.com/agentre-hub/agentre/internal/service/review_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/subagent_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/internal/service/terminal_svc"
	"github.com/agentre-hub/agentre/internal/service/usage_svc"
	"github.com/agentre-hub/agentre/internal/service/usage_view_svc"

	"github.com/cago-frame/cago/configs"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
	"go.uber.org/zap"
)

// App is the Wails binding root. Each exported method becomes a frontend RPC.
// RuntimeMode describes whether native window management is allowed. Unknown is
// deliberately distinct so frontend callers can fail closed.
type RuntimeMode string

const (
	RuntimeModeUnknown     RuntimeMode = "unknown"
	RuntimeModeInteractive RuntimeMode = "interactive"
	RuntimeModeHeadless    RuntimeMode = "headless"
)

type App struct {
	ctx         context.Context
	runtimeMode RuntimeMode
	// boot 是启动初始化的进度，启动页经 BootStatus 轮询它；bootFn 由 UseBoot 装上，
	// startServicesHook 只给测试换掉真实服务。见 boot.go。
	boot              bootState
	bootFn            BootFunc
	startServicesHook func(context.Context)
	// automationSchedulerCancel 停自动化的调度器与它所有的会话跟随器。
	automationSchedulerCancel context.CancelFunc
	// automationSchedulerMu 串行化调度器的启动与关停：启动要等主实例确认，可能晚于退出开始。
	automationSchedulerMu sync.Mutex
	// automationSchedulerStopped 标记退出流程已经开始，晚到的启动不再开。
	automationSchedulerStopped bool
	peerMu                     sync.Mutex
	peerCancel                 context.CancelFunc
	peerDone                   chan struct{}
	// peerRestartMu 串行化「停旧登记 + 建新登记」这一对操作，见 restartInboundPeer。
	peerRestartMu sync.Mutex
	ccUsageStop   func()
	terminalSvc   *terminal_svc.Service

	// quitConfirmed 标记本次退出已被用户确认(或自动更新重启),OnBeforeClose 见到即放行。
	quitConfirmed  atomic.Bool
	finalQuit      func(context.Context)
	finalQuitOnce  sync.Once
	quitBeginOnce  sync.Once
	forcedExitOnce sync.Once
	forceExit      func(int)
	// forcedExitDelay 是退出放行(或确认退出)之后进程最多还能活多久,见 armForcedExit。
	forcedExitDelay time.Duration

	// quitHeld 标记退出已放行、正等 agent 结束;quitReady 标记 agent 已结束,再次请求的
	// 原生退出可以过 OnBeforeClose 了。见 beginQuit。
	quitHeld  atomic.Bool
	quitReady atomic.Bool

	// 唯一一次结束 agent 的开始时刻与结束信号,所有等待方共用,见 stopAgents。
	agentStopOnce  sync.Once
	agentStopStart time.Time
	agentStopDone  chan struct{}

	// 以下是退出流程碰外部世界的接缝,NewApp 接上真实实现,单测替换。
	hideWindow     func(context.Context)
	emit           func(ctx context.Context, name string, data ...any)
	beginShutdown  func()
	shutdownAgents func(context.Context)
	// agentStopLimit 是等 shutdownAgents 的硬时限,所有等待方共用,见 stopAgents。
	agentStopLimit time.Duration
	relaunch       func(pid int, target relaunchTarget) error

	shutdownCleanup func(context.Context)
	shutdownOnce    sync.Once

	// primary 在本进程确认是主实例(DomReady)时关闭,原生卡的启动清理等它,见 DomReady。
	// 懒建:单测里直接构造的零值 App 也得能用。
	primaryOnce        sync.Once
	primaryConfirmOnce sync.Once
	primary            chan struct{}

	// runGPUWatchdog 跑到 ctx 结束为止,见 startGPUWatchdog;NewApp 接上真实实现,单测替换。
	runGPUWatchdog    func(context.Context)
	gpuWatchdogOnce   sync.Once
	gpuWatchdogMu     sync.Mutex
	cancelGPUWatchdog context.CancelFunc

	// portForwards 是端口转发那些专属监听(每条映射一个 127.0.0.1:<随机端口>)。
	// 懒装配:零值 App(单测里直接构造的那种)与 NewApp 出来的都得能用。
	portForwardsMu sync.Mutex
	portForwards   *portforward.Listeners

	// appForwards 是本机应用与经账号中继到达的应用各自的入口监听（见 app_forward.go），
	// openedApps 索引开着的应用入口。Shutdown 时统一关闭。
	appForwardsMu sync.Mutex
	appForwards   map[string]*portforward.Listeners
	openedApps    map[string]openedApp

	lastImportPath   string
	lastImportPathMu sync.Mutex

	// reviewAttachmentsMu 保护审阅附件的本机回环 HTTP 服务与分块上传临时状态（懒初始化，
	// 零值 App 也能用；退出时由 closeReviewAttachments 回收）。
	reviewAttachmentsMu sync.Mutex
	reviewAttServer     *reviewAttachmentServer
	reviewAttToken      string
	reviewUploads       map[string]*reviewUploadState
}

// AppInfo contains build and runtime metadata exposed to the frontend.
type AppInfo struct {
	Name        string      `json:"name"`
	Version     string      `json:"version"`
	Commit      string      `json:"commit"`
	Env         string      `json:"env"`
	RuntimeMode RuntimeMode `json:"runtimeMode"`
	// Channel 是构建渠道（stable / beta / nightly / dev），前端据此显示渠道标签、
	// 决定是否提供检查更新。
	Channel paths.Channel `json:"channel"`
}

// NewApp creates a new App application struct. Omitted or invalid modes remain
// unknown so native window management stays fail-closed.
func NewApp(modes ...RuntimeMode) *App {
	mode := RuntimeModeUnknown
	if len(modes) == 1 && (modes[0] == RuntimeModeInteractive || modes[0] == RuntimeModeHeadless) {
		mode = modes[0]
	}
	a := &App{
		runtimeMode: mode,
		finalQuit: func(ctx context.Context) {
			wailsruntime.Quit(ctx)
		},
		forceExit:       os.Exit,
		forcedExitDelay: forcedExitDelay,
		hideWindow:      wailsruntime.WindowHide,
		emit:            wailsruntime.EventsEmit,
		beginShutdown:   chat_svc.BeginShutdown,
		shutdownAgents:  agentruntime.ShutdownAll,
		agentStopLimit:  agentStopHardLimit,
		relaunch:        startRelaunchHelper,
		runGPUWatchdog:  webkitgpu.Run,
	}
	a.shutdownCleanup = a.cleanupResources
	return a
}

var resetStaleActiveSessions = bootstrap.ResetStaleActiveSessions

// settleOrphanedAgrctlCards 是启动清理的第二步,见 runStartupRecovery。
var settleOrphanedAgrctlCards = chat_svc.SettleOrphanedAgrctlCards

// settleUnfinishedNativeCards 是启动清理的第三步(只在主实例上跑),见 runStartupRecovery。
var settleUnfinishedNativeCards = func(ctx context.Context, cutoff time.Time) (int, error) {
	svc := chat_svc.Chat()
	if svc == nil {
		return 0, nil
	}
	return svc.SettleUnfinishedNativeCards(ctx, cutoff)
}

// DomReady is wired to wails OnDomReady. The page loads only in the primary
// instance: on Linux Wails launches OnStartup before it takes the single-instance
// lock, and a second instance exits before loading the page. Reaching DomReady
// therefore confirms this process is the primary one (dev builds take no lock, so
// there it means the only one). Wails calls it on the UI thread and again after a
// page reload, so it only signals, once.
func (a *App) DomReady(ctx context.Context) {
	a.primaryConfirmOnce.Do(func() { close(a.primaryConfirmed()) })
	a.startGPUWatchdog(ctx)
}

// startGPUWatchdog 在后台清理卡死的 WebKit GPU 进程(见 webkitgpu),整个进程只起一个。
// 它跟着窗口走而不是跟着服务走:初始化失败页同样要靠 GPU 进程显示。
func (a *App) startGPUWatchdog(ctx context.Context) {
	if a.runGPUWatchdog == nil {
		return
	}
	a.gpuWatchdogOnce.Do(func() {
		ctx, cancel := context.WithCancel(ctx)
		a.gpuWatchdogMu.Lock()
		a.cancelGPUWatchdog = cancel
		a.gpuWatchdogMu.Unlock()
		go a.runGPUWatchdog(ctx)
	})
}

func (a *App) stopGPUWatchdog() {
	a.gpuWatchdogMu.Lock()
	defer a.gpuWatchdogMu.Unlock()
	if a.cancelGPUWatchdog != nil {
		a.cancelGPUWatchdog()
	}
}

// primaryConfirmed 在 DomReady 确认本进程是主实例时关闭。
func (a *App) primaryConfirmed() chan struct{} {
	a.primaryOnce.Do(func() { a.primary = make(chan struct{}) })
	return a.primary
}

// Startup is wired to wails OnStartup. The context is saved so we can call
// the runtime methods.
//
// 装了启动函数（UseBoot）时，初始化放进后台、窗口不等它，成功后才启动服务；
// 否则直接启动服务。
func (a *App) Startup(ctx context.Context) {
	a.ctx = ctx
	if a.bootFn != nil {
		go a.runBoot(ctx)
		return
	}
	a.startServices(ctx)
}

// startServices 启动依赖数据库与服务的全部部分，只能在初始化成功之后调用。
func (a *App) startServices(ctx context.Context) {
	a.registerNotificationHandlers()
	a.runStartupRecovery(ctx, a.registerChatService)
	// 桌面端全局审批弹窗背后的队列：装在这里而不是 registerChatService，因为它不依赖
	// chat_svc，只要 a.ctx 就绪即可推事件（ctl_svc.RegisterDeps 在 registerChatService
	// 里另外接，互不影响）。
	a.registerCtlExternalApprovals()
	a.registerHostingService()
	// 自动化的调度排在聊天服务注册与启动清理之后：恢复「运行中 / 等你处理」的记录要跟会话，
	// 而那时 chat_svc 才刚就绪。运行记录 / 定义的变化推给界面（定时与远程触发没有用户操作）。
	if svc := automation_svc.Automation(); svc != nil {
		automation_svc.SetPublisher(automationPublisher(func(automationID int64) {
			wailsruntime.EventsEmit(a.ctx, automation_svc.ChangedEvent, map[string]any{"automationId": automationID})
		}))
		// 调度器要等本进程确认是主实例再起：见 startAutomationScheduler。
		go a.startAutomationScheduler(ctx)
	}
	// 常驻 CLI 子进程的按时清扫:池的条数上限管不了「留多久」,一个开过一次就再没
	// 碰过的会话能把 CLI 连同它的 MCP server 挂到退出为止。
	agentruntime.DefaultCLISessionPool().StartIdleSweeper(ctx,
		agentruntime.DefaultIdleSessionTTL, cliSessionSweepInterval)

	// Server 联机：绑定 wails 事件源后启动 boot 协程（最长一次刷新）。
	server_svc.Server().SetEmitter(func(payload any) {
		wailsruntime.EventsEmit(a.ctx, "server.state", payload)
		a.onServerStateEvent(payload)
	})
	// 模型资料:先换上本机存下的那份(只读本地),再在后台按时向 server 取。
	bootstrap.ModelCatalogBoot(context.Background())
	bootstrap.ServerBoot(context.Background())
	a.startInboundPeer(context.Background())
	// 出站对端客户端（R18/R19）：接线后前端才能把对话派到另一台桌面端 / 接入其会话。
	a.registerPeerService()
	// 工作区多端同步的下行轮询（R3：30 秒一轮）。未登录时每一轮都是空操作（R12）。
	//
	// 落地什么要喊出来：项目树没有任何推送通道，另一台设备同步过来的项目只能靠这里通知
	// 界面，否则就要干等下一次别的交互。emitter 必须在 SyncBoot 之前绑好，否则第一轮
	// 下行没有听众。
	if s := sync_svc.Default(); s != nil {
		s.SetEmitter(func(kinds []string) {
			wailsruntime.EventsEmit(a.ctx, sync_svc.AppliedEvent, kinds)
			if p := plugin_svc.Plugin(); p != nil {
				p.OnSyncApplied(context.Background(), kinds)
			}
			if appSvc := app_svc.App(); appSvc != nil {
				appSvc.OnSyncApplied(context.Background(), kinds)
			}
		})
	}
	if p := plugin_svc.Plugin(); p != nil {
		p.SetEmitter(func() {
			wailsruntime.EventsEmit(a.ctx, plugin_svc.PluginsChangedEvent)
		})
	}
	bootstrap.PluginBoot(context.Background())
	if appSvc := app_svc.App(); appSvc != nil {
		appSvc.SetEmitter(func() {
			wailsruntime.EventsEmit(a.ctx, app_svc.AppsChangedEvent)
		})
		appSvc.SetAccessPromptEmitter(func(prompt app_svc.AppAgentAccessPrompt) {
			wailsruntime.EventsEmit(a.ctx, app_svc.AppAgentAccessRequestEvent, prompt)
		})
		appSvc.SetAppForwarder(appForwarder{a})
	}
	bootstrap.AppBoot(context.Background())
	a.watchDevicesChanged(sync_svc.Default())
	bootstrap.SyncBoot(context.Background())
	// 本机设备情况的周期变化检查:装了 / 升级了 CLI、登录态变了就报给 server。
	bootstrap.DeviceFactsBoot(context.Background())

	// 本机写入五类资源（provider/model、backend、project、department、agent）成功后
	// 就喊一声 config:changed，组织页 / 提供方设置 / 后端设置 / 侧边栏据此就地重拉。
	// 与上面的 sync_svc.SetEmitter 不同，这条不看登录态——Wails、orgtool、ctl 三条
	// 写入路径都从域服务里直接调用它（docs/specs/2026-09-22-agrctl-resource-management.md
	// 「Real-time refresh」、design decision 11）。
	sync_svc.SetConfigChangeEmitter(func(kinds []string) {
		wailsruntime.EventsEmit(a.ctx, sync_svc.ConfigChangedEvent, kinds)
	})
	// 审阅关联会话的实时态（等批准 / 提问、恢复运行、轮次结束）走自己的事件，只唤醒审阅界面。
	review_svc.SetLiveEmitter(func() {
		wailsruntime.EventsEmit(a.ctx, review_svc.LiveChangedEvent)
	})
	// 记下了新的用量：打开着的「设置 → 用量」据此重新取数。
	usage_view_svc.SetChangeEmitter(func() {
		wailsruntime.EventsEmit(a.ctx, usage_view_svc.ChangedEvent)
	})

	// Remote device watcher：注入 wails 事件 emitter,Boot 拉起所有 ACTIVE 设备的 watcher。
	// 顺带把 device online/offline 事件接到 cc_usage_svc(动态起/停 per-device 配额 ticker)。
	remoteDeviceEmit := watcher.EmitterFunc(func(p watcher.StateEvent) {
		wailsruntime.EventsEmit(a.ctx, watcher.EventName, p)
		a.onRemoteDeviceState(p.ID, p.Online)
		a.onRemoteDeviceOnline(p.ID, p.Online)
	})
	bootstrap.InitRemoteDeviceWatcher(context.Background(), remoteDeviceEmit)
	bootstrap.RemoteDeviceWatcherBoot(context.Background())

	// 远端会话补齐:按 chat_sessions.exec_device_id 连回各台配对 daemon,把桌面端
	// 离线期间产生的转录与待决策接回来(「关掉 App,下次打开看到这段时间的全部内容」)。
	// 必须在 InitRemoteDevice 之后(要连接池)、且脱离 startup ctx 起 goroutine ——
	// 它会逐台 daemon 拨号,不能把窗口显示卡在这上面。
	//nolint:gosec // G118: startup catch-up deliberately outlives the startup context
	go a.catchUpRemoteSessions()

	// Claude Code OAuth usage HUD:启动后台 60s 轮询,wails event "cc_usage:update"
	// 推送给前端 QuotaMeter。Shutdown 时停所有 ticker。
	a.ccUsageStop = a.startCCUsage()

	a.terminalSvc = newTerminalService(a.ctx)
	// 会话终端归属于对话:任何入口删掉对话(用户删除、批量清理、入站删除)都关掉它开的终端。
	terminals := a.terminalSvc
	chat_svc.RegisterSessionDeletedCleanup(func(ctx context.Context, sessionID int64) {
		terminals.CloseChatSession(ctx, sessionID)
	})

	// 更新检查:5s 后首次判定,随后常驻 tick 到 a.ctx 结束。
	go a.startAutoUpdateCheck()

	logger.Default().Info("app startup", zap.Any("info", a.Info()))
}

// catchUpRemoteSessions 补齐所有记录了远端执行位置的会话。失败只记日志:某台 daemon
// 关着是常态,不该影响 App 启动。
func (a *App) catchUpRemoteSessions() {
	svc := chat_svc.Chat()
	if svc == nil {
		return
	}
	if err := svc.CatchUpRemoteSessions(context.Background()); err != nil {
		logger.Default().Warn("app.Startup: catch up remote sessions", zap.Error(err))
	}
}

// onRemoteDeviceOnline 某台配对 daemon 重新上线时,补齐它上面的会话。
//
// catchUpRemoteSessions 只在 Startup 跑一次:开机自启早于 Wi-Fi/VPN 就绪、或那台 daemon
// 恰好在重启时,那一次逐台拨号必然失败;补成过的设备断开又连上时(agentred 重启),空闲
// 会话也没有别的东西去接它这期间改写的卡片。设备监视本来就在报上线/下线(配额 ticker 已经
// 挂在同一条信号上),补齐挂上去即可,不必另起一个轮询。
//
// 每次上线只多一次会话清单:只有落下内容、或 daemon 说还在跑的会话才 attach(判据在
// chat_svc 那侧),所以设备抖动不会变成 attach 风暴。
//
// 上线/下线两种信号都先转给连接池:在线期间池连接不因空闲关闭,下线后恢复空闲回收。
func (a *App) onRemoteDeviceOnline(id int64, online bool) {
	if rd := remote_device_svc.Default(); rd != nil {
		if sink, ok := rd.Pool().(remote_device_svc.DeviceOnlineSink); ok {
			sink.SetDeviceOnline(id, online)
		}
	}
	if !online {
		return
	}
	// 设备重新上线后异步补齐托管项目的 agentre remote（幂等、限频、不阻塞 watcher）。
	ensureDeviceRemotesAsync(id)
	svc := chat_svc.Chat()
	if svc == nil {
		return
	}
	// 脱离 watcher 的事件回调:补齐要逐条拨号 + 走完补齐三步,不能把回调按在这上面。
	go func() {
		if err := svc.CatchUpRemoteDevice(context.Background(), id); err != nil {
			logger.Default().Warn("app: catch up remote device", zap.Int64("deviceId", id), zap.Error(err))
		}
	}()
}

// watchDevicesChanged 让设备页在清单可能变了时重读：心跳带回新的版本或系统（见
// remote_device_svc.RecordDeviceBuild）、账号里有设备上线、配对或移除、账号通道每次（重）连上——
// 断线期间的变化没有通知可补。要排在 SyncBoot 之前，第一次连上才有听众。
func (a *App) watchDevicesChanged(sync sync_svc.SyncSvc) {
	// server 说账号用量有更新时转给前端,「用量」页据此重取「整个账号」。
	usage_svc.SetAccountUsageChangedEmitter(func() {
		wailsruntime.EventsEmit(a.ctx, usage_svc.AccountUsageChangedEvent)
	})
	remote_device_svc.SetDevicesChangedEmitter(func() {
		wailsruntime.EventsEmit(a.ctx, remote_device_svc.DevicesChangedEvent)
	})
	if o, ok := sync.(sync_svc.AccountChannelObserver); ok {
		o.OnAccountChannelConnected(func(context.Context) { remote_device_svc.NotifyDevicesChanged() })
	}
	if o, ok := sync.(sync_svc.DevicePresenceObserver); ok {
		o.OnDevicePresence(remote_device_svc.NotifyDevicesChanged)
	}
}

// runStartupRecovery 是启动清理的编排:会话重置 → 聊天服务就绪 → 后台收尾孤儿 agrctl 卡,
// 以及确认主实例之后在后台收尾原生任务卡。先记下启动时刻 cutoff,收尾只处理建于它之前的卡。
func (a *App) runStartupRecovery(ctx context.Context, registerChat func()) {
	cutoff := time.Now()
	a.resetStaleSessionsOnStartup(ctx)
	registerChat()
	// 承载 agrctl 的进程随上一个桌面进程死掉,本机父会话里仍 running/waiting 的 agrctl 卡
	// 再没有谁会给它写终态:收成已取消。远端父会话的卡归 agentred,不在此列。大库上这一步
	// 要几十秒,所以排在聊天服务就绪之后、跑在后台,失败只记日志;cutoff 保证它碰不到
	// 启动之后新开的卡。
	go func() {
		if _, err := settleOrphanedAgrctlCards(ctx, cutoff); err != nil {
			logger.Ctx(ctx).Warn("app.Startup: settle orphaned agrctl cards", zap.Error(err))
		}
	}()
	// 上一个进程留下的、没有结果的原生任务卡(子代理、命令、旧状态 stopped)同样再没人收尾。
	// 只在主实例上做:第二个实例的任务归属表是空的,它会把主实例正在跑的卡当成遗留改掉。
	// 跑在后台,不挡聊天功能;单张卡失败只记日志,下次启动再试。
	go func() {
		select {
		case <-a.primaryConfirmed():
		case <-ctx.Done():
			return
		}
		if _, err := settleUnfinishedNativeCards(ctx, cutoff); err != nil {
			logger.Ctx(ctx).Warn("app.Startup: settle unfinished native cards", zap.Error(err))
		}
	}()
}

func (a *App) resetStaleSessionsOnStartup(ctx context.Context) {
	if err := resetStaleActiveSessions(ctx); err != nil {
		logger.Ctx(ctx).Warn("app.Startup: reset stale active sessions", zap.Error(err))
	}
}

// Shutdown is wired to wails OnShutdown. Confirmed quit, direct quit and the
// update restart all end here (Wails stops the main loop, closes the window, then
// calls it), and it is the last point before the process exits.
//
// 先不再开新轮次,再结束所有 agent(stopAgents):正常退出时 beginQuit 已经在事件循环停下之前
// 结束了它们,这里立刻返回;没经过 beginQuit 的退出在这里结束,最多等 ShutdownTimeout(5 秒,
// 所有 agent 共用)。其余资源清理放进 goroutine,不等 —— 卡住的连接或外部进程不得拖住退出;
// 整个进程的存活上限由 armForcedExit 兜底。
func (a *App) Shutdown(ctx context.Context) {
	a.stopGPUWatchdog()
	if !a.servicesStarted() {
		// 初始化没成功（或还没结束）：服务从没启动过，没有要收尾的。
		logger.Ctx(ctx).Info("app.Shutdown: services never started, nothing to clean up")
		return
	}
	quitConfirmed := a.quitConfirmed.Load()
	logger.Ctx(ctx).Info("app.Shutdown: shutdown started",
		zap.Bool("quitConfirmed", quitConfirmed))
	a.shutdownOnce.Do(func() {
		logger.Ctx(ctx).Info("app.Shutdown: cleanup starting",
			zap.Bool("quitConfirmed", quitConfirmed))
		// 窗口马上要没了：迟到的设备通知不再往它发。
		usage_svc.SetAccountUsageChangedEmitter(nil)
		remote_device_svc.SetDevicesChangedEmitter(nil)
		a.beginShutdown()
		// 先停自动化的调度与跟随，再结束 agent：跟随器看到调度上下文已取消就不写终态，运行记录
		// 留在「运行中 / 等你处理」，交给下次启动按会话的实际状态恢复（spec「桌面端重启」）。
		a.stopAutomationScheduler()
		a.stopAgents(context.WithoutCancel(ctx))
		// 端口转发的专属监听同步收掉。两个理由:关一条监听只是一次系统调用,不会
		// 拖住退出(上面那条「不等资源清理」的纪律管的是卡得住的外部进程);而它
		// 们各自握着一条**长活**的连接池租约,必须赶在 cleanupResources 关掉整个
		// 连接池之前还回去,否则那些 entry 的引用计数永远降不下来。
		a.forwards().CloseAll()
		a.closeAllAppForwards()
		go func() {
			logger.Ctx(ctx).Info("app.Shutdown: shutdown cleanup scheduled")
			a.shutdownCleanup(context.WithoutCancel(ctx))
			logger.Ctx(ctx).Info("app.Shutdown: shutdown cleanup completed")
		}()
	})
	logger.Ctx(ctx).Info("app.Shutdown: shutdown returning")
}

// agentStopHardLimit 是 Shutdown 等结束 agent 那一步的硬时限:ShutdownAll 自己按
// ShutdownTimeout 返回,这里在它之上留一点余量,万一它卡住也不会拖住退出。
const agentStopHardLimit = agentruntime.ShutdownTimeout + time.Second

// forcedExitDelay 是退出放行之后进程最多还能活多久:要盖住 agent 的 5 秒加上 Shutdown
// 的硬时限余量,再给原生退出和进程收尾留一点时间,但总时间仍有上限。
const forcedExitDelay = agentStopHardLimit + 2*time.Second

// stopAgents 结束本机所有 agent,最多等到第一次调用后 agentStopLimit:只结束一次,后来的
// 调用等同一次结束、共用同一个时限,不重新计时。agent 先于其余资源清理:此时连接还在,
// 收尾中的事件仍能送出去。
func (a *App) stopAgents(ctx context.Context) {
	a.agentStopOnce.Do(func() {
		a.agentStopStart = time.Now()
		a.agentStopDone = make(chan struct{})
		go func() {
			defer close(a.agentStopDone)
			a.shutdownAgents(ctx)
		}()
	})
	timer := time.NewTimer(a.agentStopLimit - time.Since(a.agentStopStart))
	defer timer.Stop()
	select {
	case <-a.agentStopDone:
		logger.Ctx(ctx).Info("app.stopAgents: agents stopped",
			zap.Duration("elapsed", time.Since(a.agentStopStart)))
	case <-timer.C:
		logger.Ctx(ctx).Warn("app.stopAgents: agent stop exceeded its hard limit",
			zap.Duration("limit", a.agentStopLimit))
	}
}

// cleanupResources starts best-effort resource cleanup after Wails has accepted
// the quit. Shutdown deliberately does not wait for this method: a stuck
// external process or connection must not keep the desktop process alive.

// cliSessionSweepInterval 是 idle CLI 会话清扫的巡检间隔。
const cliSessionSweepInterval = time.Minute

// waitAutomationPrimary 等本进程被 DomReady 确认是主实例；ctx 先结束就不等了。单测换掉它。
var waitAutomationPrimary = func(a *App, ctx context.Context) bool {
	select {
	case <-a.primaryConfirmed():
		return true
	case <-ctx.Done():
		return false
	}
}

// startAutomationScheduler 启动自动化的调度：重算下次运行、恢复未收尾的记录、按定时触发。
// 它会真的开会话、给运行记录收尾，所以必须等本进程被确认是主实例 —— Linux 上 Wails 在拿到
// 单实例锁之前就跑 OnStartup，第二个实例开局即退出，不能在这里读记录、开会话（见 DomReady）。
// 退出流程已经开始就不启动；启动与关停共用一把锁，启动途中退出也能立刻停掉它（上下文由这里
// 派生，退出先取消它，途中的重算 / 恢复跟着停）。锁不包住启动本身：它要读写库，退出不能等它。
func (a *App) startAutomationScheduler(ctx context.Context) {
	if !waitAutomationPrimary(a, ctx) {
		return
	}
	svc := automation_svc.Automation()
	if svc == nil {
		return
	}
	schedCtx, cancelAll := context.WithCancel(ctx)
	a.automationSchedulerMu.Lock()
	if a.automationSchedulerStopped {
		a.automationSchedulerMu.Unlock()
		cancelAll()
		return
	}
	// 先记下能取消的那个：启动里的重算 / 恢复可能正在读写库，退出要能打断它。
	a.automationSchedulerCancel = cancelAll
	a.automationSchedulerMu.Unlock()

	loopCancel := svc.StartScheduler(schedCtx)

	a.automationSchedulerMu.Lock()
	defer a.automationSchedulerMu.Unlock()
	if a.automationSchedulerStopped {
		loopCancel()
		return
	}
	a.automationSchedulerCancel = func() {
		cancelAll()
		loopCancel()
	}
}

// stopAutomationScheduler 停自动化的调度器与它所有的会话跟随器。可重复调用：退出路径先停一次
// （不让被结束的轮次写成终态），资源清理里再收一次尾。停过之后不再启动。
func (a *App) stopAutomationScheduler() {
	a.automationSchedulerMu.Lock()
	defer a.automationSchedulerMu.Unlock()
	a.automationSchedulerStopped = true
	if a.automationSchedulerCancel != nil {
		a.automationSchedulerCancel()
		a.automationSchedulerCancel = nil
	}
}

func (a *App) cleanupResources(ctx context.Context) {
	a.stopInboundPeer(ctx)
	bootstrap.ModelCatalogShutdown()
	// 关闭全部出站对端中继连接（R19：本端退出即结束接入，对端会话不受影响）。
	if err := a.peerClose(); err != nil {
		logger.Ctx(ctx).Warn("app.Shutdown: close outbound peer relay", zap.Error(err))
	}
	a.stopAutomationScheduler()
	if a.ccUsageStop != nil {
		a.ccUsageStop()
		a.ccUsageStop = nil
	}
	// 关停 remote device watcher：让长连守护 goroutine 全部退出。
	if w := watcher.Default(); w != nil {
		w.StopAll()
	}
	// 关闭 device-shared ConnPool:guarantee 所有活 entry 的 client.Close 被调,
	// chat_svc / engine_profile_svc 持有的 lease 自动失效。
	if rd := remote_device_svc.Default(); rd != nil {
		if p := rd.Pool(); p != nil {
			if err := p.Close(); err != nil {
				logger.Ctx(ctx).Warn("conn pool close", zap.Error(err))
			}
		}
	}
	if a.terminalSvc != nil {
		a.terminalSvc.Shutdown()
	}
	a.closeReviewAttachments()
	// 优雅停止全部插件与本机程序应用子进程、事件发布器与回环监听，不留孤儿进程。
	_ = bootstrap.AppShutdown(ctx)
	_ = bootstrap.PluginShutdown(ctx)
	logger.Ctx(ctx).Info("app shutdown")
}

// OnBeforeClose is wired to wails OnBeforeClose; it fires on every quit path
// (macOS cmd+Q / menu, Windows close button / Alt+F4, programmatic Quit).
// Returning true prevents the quit. If active sessions exist it emits
// "app:quit-blocked" so the frontend can show a confirmation dialog.
//
// 放行的退出先拦下一次(beginQuit 收尾完再请求一次原生退出),第二次才真正放行;收尾期间
// 再来的退出请求直接拦下,不再数会话、不再弹确认。
func (a *App) OnBeforeClose(ctx context.Context) (prevent bool) {
	confirmed := a.quitConfirmed.Load()
	logger.Ctx(ctx).Info("app.OnBeforeClose: close requested", zap.Bool("quitConfirmed", confirmed))
	if a.quitReady.Load() {
		logger.Ctx(ctx).Info("app.OnBeforeClose: agents ended, letting the quit through")
		return false
	}
	if a.quitHeld.Load() {
		logger.Ctx(ctx).Info("app.OnBeforeClose: quit already ending agents, holding this request")
		return true
	}
	prevent = shouldPreventQuit(ctx, confirmed,
		countActiveSessions,
		func(n int) {
			logger.Ctx(ctx).Info("app.OnBeforeClose: quit blocked by active sessions", zap.Int("count", n))
			a.emit(a.ctx, "app:quit-blocked", map[string]any{"count": n})
		})
	logger.Ctx(ctx).Info("app.OnBeforeClose: close decision", zap.Bool("prevent", prevent))
	if !prevent {
		a.beginQuit(ctx)
	}
	return true
}

// beginQuit 在退出一经放行时运行,确认退出、直接退出和更新重启都经过这里(Wails 在
// 每条退出路上先问 OnBeforeClose)。主窗口立刻隐藏、不再开新轮次、装上强制退出的兜底,
// 然后在事件循环还在跑的时候结束 agent,结束后再请求一次原生退出。
//
// 不能放行后让 Shutdown 去等 agent:Wails 放行后就停掉主线程的事件循环,在同一条主线程上
// 跑 OnShutdown;隐藏窗口只是投递给那个循环的活,循环停了就没人执行,窗口会在屏幕上
// 停到进程退出。ctx 是 Wails 交给 OnBeforeClose 的那个,a.ctx 此时可能还没就绪。
func (a *App) beginQuit(ctx context.Context) {
	a.quitBeginOnce.Do(func() {
		logger.Ctx(ctx).Info("app.OnBeforeClose: quit allowed, hiding window and ending agents")
		a.quitHeld.Store(true)
		a.hideWindow(ctx)
		a.beginShutdown()
		a.armForcedExit()
		go func() {
			a.stopAgents(context.WithoutCancel(ctx))
			a.quitReady.Store(true)
			logger.Ctx(ctx).Info("app.beginQuit: agents ended, requesting the native quit again")
			a.finalQuit(ctx)
		}()
	})
}

// armForcedExit 保证进程在 forcedExitDelay 之内结束:原生退出卡住、或 Shutdown 之后
// 的收尾(关数据库等)卡住时,到点直接退出。只装一次,先装的那次算数。
func (a *App) armForcedExit() {
	a.forcedExitOnce.Do(func() {
		go func() {
			time.Sleep(a.forcedExitDelay)
			logger.Default().Warn("app.armForcedExit: forced exit fallback",
				zap.Int("code", 0), zap.Duration("delay", a.forcedExitDelay))
			a.forceExit(0)
		}()
	})
}

// countActiveSessions reports the running/waiting session count for the quit gate.
// Wails runs OnStartup in a goroutine concurrent with the window run loop (darwin /
// windows / linux all do), so OnBeforeClose can fire before Startup wires the chat
// service — in that window chat_svc.Chat() is still nil and there cannot yet be any
// session the user would lose. Treat the unregistered service as zero rather than
// dereferencing a nil interface: fail-open, never panic on the quit path.
func countActiveSessions(ctx context.Context) (int, error) {
	chat := chat_svc.Chat()
	if chat == nil {
		return 0, nil
	}
	return chat.CountActiveSessions(ctx)
}

// shouldPreventQuit decides whether to block the quit and notify the user.
//   - confirmed (user pressed "quit anyway", or auto-update restart) → allow
//   - count errors or is 0 → allow (fail-open: a count failure must never trap
//     the user in an app they cannot quit)
//   - count > 0 → emit the count and prevent
func shouldPreventQuit(ctx context.Context, confirmed bool,
	count func(context.Context) (int, error), emit func(n int)) bool {
	if confirmed {
		return false
	}
	n, err := count(ctx)
	if err != nil {
		logger.Ctx(ctx).Warn("app.shouldPreventQuit: count active sessions", zap.Error(err))
		return false
	}
	if n == 0 {
		return false
	}
	emit(n)
	return true
}

// ConfirmQuit is called from the frontend when the user confirms quitting with
// active sessions. It marks the quit as confirmed and triggers the real quit,
// which re-enters OnBeforeClose and is allowed through.
func (a *App) ConfirmQuit() {
	logger.Default().Info("app.ConfirmQuit: confirmed quit requested")
	a.quitConfirmed.Store(true)
	a.finalQuitOnce.Do(func() {
		a.armForcedExit()
		go func() {
			logger.Default().Info("app.ConfirmQuit: native quit started")
			a.finalQuit(a.ctx)
			logger.Default().Info("app.ConfirmQuit: native quit returned")
		}()
	})
}

// registerChatService wires the chat service singleton with a real wails-runtime
// emitter so chat_svc.Send-triggered chunks reach the frontend via EventsEmit.
func (a *App) registerChatService() {
	emitter := chat_svc.EmitterFunc(func(_ context.Context, name string, payload any) {
		wailsruntime.EventsEmit(a.ctx, name, payload)
	})
	// 合帧包一层:EventsEmit 每调一次就是一次 json.Marshal + 一次主线程 webview
	// evaluateJavaScript,而流式文本是一个 token 一条。合帧只在高频时生效,不改变
	// 事件的相对顺序(见 chat_svc.NewCoalescingEmitter)。
	// 只包真正接 Wails 的这一处 —— 注入假 emitter 的单测仍逐条看到原始事件。
	// 最外层再包扇出:ctl_svc 的 /ctl/v1/stream(agrctl acp 消费)订阅同一份 chat_svc
	// 原始事件;扇出非阻塞投递,慢订阅者绝不拖住 runTurn。
	chat_svc.RegisterChat(chat_svc.NewChat(chat_svc.NewFanoutEmitter(chat_svc.NewCoalescingEmitter(emitter))))

	// 注入 orgtool_svc 依赖:必须在 RegisterChat 之后执行,因为 chat_svc.Chat()
	// 在此之前为 nil(chat 服务是懒注册的)。
	// department_svc.Department() 同时满足 OrgQuery + DeptCommand 两个窄接口。
	orgtool_svc.Default().RegisterDeps(
		department_svc.Department(), department_svc.Department(),
		agent_svc.Agent(), agent_repo.Agent(), chat_svc.Chat(),
	)

	// subagent_svc 同样需 chat_svc.Chat() 非 nil(起子 agent 轮),故也在 RegisterChat 之后接线。
	// agent_repo.Agent() 直接满足 AgentGateway(Find/FindByName/List)。
	subagent_svc.Default().RegisterDeps(agent_repo.Agent(), subagent_svc.ChatSvcGateway())
	// 派发关系登记(spec 2026-11-24 决策 21):agent 派发与 agrctl send 共用 chat_svc 的登记服务。
	subagent_svc.Default().RegisterDispatchRecorder(chat_svc.Dispatch())

	// ctl_svc 控制 API 的 chat 依赖也必须在 RegisterChat 之后:ctl_svc 直接持有
	// chat_svc.Chat(),不再懒解析(bootstrap 里只挂 ControlHandler,这里补齐 deps)。
	ctl_svc.Default().RegisterDeps(agent_repo.Agent(), ctl_svc.ProjectSvcGateway(), ctl_svc.ChatSvcGateway())
	// send --wait 的子代理卡端口同样取自 chat_svc 单例,同一时机接线。
	ctl_svc.Default().RegisterSubagentCards(ctl_svc.ChatSubagentCards())
	ctl_svc.Default().RegisterDispatchRecorder(chat_svc.Dispatch())

	// automationtool_svc 的审批卡同样挂在会话里(chat_svc.Chat() 非 nil 才拿得到),
	// 故也在 RegisterChat 之后接线;automation_svc 的实现由 bootstrap 装配。
	automationtool_svc.Default().RegisterDeps(
		automation_svc.Automation(), agent_repo.Agent(), chat_svc.Chat(),
	)

	// plugin_svc 的聊天端口（插件工具审批 + plugin_page / plugin_notice 落块）同样在 RegisterChat 之后注入。
	if p := plugin_svc.Plugin(); p != nil {
		p.RegisterChatPort(chat_svc.Chat())
	}
}

// Info returns app build and runtime metadata.
func (a *App) Info() AppInfo {
	info := AppInfo{
		Name:        "agentre",
		Version:     configs.Version,
		Commit:      buildinfo.ShortCommitID(),
		Env:         string(configs.DEV),
		RuntimeMode: a.runtimeMode,
	}
	// 标记非法的构建在启动期就被拒绝，走不到这里；取不到时留空，前端按未知渠道处理。
	if channel, err := paths.CurrentChannel(); err == nil {
		info.Channel = channel
	}

	if runtime := bootstrap.Default(); runtime != nil && runtime.Config() != nil {
		cfg := runtime.Config()
		info.Name = cfg.AppName
		info.Version = cfg.Version
		info.Env = string(cfg.Env)
	}

	return info
}

// SelectDirectory 弹出系统目录选择器并返回用户选中的绝对路径；用户取消时返回空串。
//
// 用于新建项目模态 / 设置抽屉的「浏览…」按钮。沿用 wails 自带 runtime API，
// 不引入额外 CGO 依赖；macOS / Windows / Linux 行为一致。
func (a *App) SelectDirectory(title string) (string, error) {
	if strings.TrimSpace(title) == "" {
		title = "选择项目目录"
	}
	return wailsruntime.OpenDirectoryDialog(a.ctx, wailsruntime.OpenDialogOptions{
		Title:                title,
		CanCreateDirectories: true,
	})
}

// ExportFileResult 是 ExportData 的返回值。
type ExportFileResult struct {
	Path     string         `json:"path"`
	Canceled bool           `json:"canceled"`
	Summary  map[string]int `json:"summary,omitempty"`
}

// ExportData 收集所选 scopes，弹保存对话框，写入用户选择的路径。
func (a *App) ExportData(req data_svc.ExportRequest) (*ExportFileResult, error) {
	ctx := a.ctx
	res, err := data_svc.Default().Export(ctx, &req)
	if err != nil {
		return nil, codedError(err)
	}
	defaultName := "agentre-export-" + time.Now().Format("20060102-150405") + ".json"
	path, err := wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		Title:           "导出 Agentre 数据",
		DefaultFilename: defaultName,
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "JSON (*.json)", Pattern: "*.json"},
		},
	})
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(path) == "" {
		return &ExportFileResult{Canceled: true}, nil
	}
	if err := os.WriteFile(path, res.JSON, 0o600); err != nil {
		logger.Ctx(ctx).Error("app.ExportData: write file failed", zap.String("path", path), zap.Error(err))
		return nil, codedError(i18n.NewError(ctx, code.DataExportWriteFailed))
	}
	return &ExportFileResult{Path: path, Summary: res.Summary}, nil
}

// PreviewImportData 弹打开对话框，读文件，缓存 path，返回 preview。
// 用户取消 → 返回 (nil, nil)。
func (a *App) PreviewImportData() (*data_svc.ImportPreview, error) {
	ctx := a.ctx
	path, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title:   "选择 Agentre 导出文件",
		Filters: []wailsruntime.FileFilter{{DisplayName: "JSON (*.json)", Pattern: "*.json"}},
	})
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	return a.previewImportFile(path)
}

// previewImportFile 读 path 并预览；成功后缓存 path 供 ApplyImportData 重载。
func (a *App) previewImportFile(path string) (*data_svc.ImportPreview, error) {
	ctx := a.ctx
	//nolint:gosec // G304: path is user-selected via OS open dialog
	raw, err := os.ReadFile(path)
	if err != nil {
		logger.Ctx(ctx).Warn("app.PreviewImportData: read failed", zap.String("path", path), zap.Error(err))
		return nil, codedError(i18n.NewError(ctx, code.DataImportReadFailed))
	}
	pv, err := data_svc.Default().PreviewImport(ctx, raw)
	if err != nil {
		return nil, codedError(err)
	}
	a.lastImportPathMu.Lock()
	a.lastImportPath = path
	a.lastImportPathMu.Unlock()
	return pv, nil
}

// ApplyImportFrontendRequest 是 ApplyImportData 的请求体。
type ApplyImportFrontendRequest struct {
	Actions          map[string]data_svc.ItemAction `json:"actions"`
	FallbackStrategy data_svc.ItemAction            `json:"fallbackStrategy"`
}

// ApplyImportData 读取缓存 path，重载文件，调用 ApplyImport。
func (a *App) ApplyImportData(req ApplyImportFrontendRequest) (*data_svc.ApplyImportResult, error) {
	ctx := a.ctx
	a.lastImportPathMu.Lock()
	path := a.lastImportPath
	a.lastImportPathMu.Unlock()
	if strings.TrimSpace(path) == "" {
		return nil, codedError(i18n.NewError(ctx, code.DataImportReadFailed))
	}
	//nolint:gosec // G304: path was previously cached from a user-selected OS open dialog
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, codedError(i18n.NewError(ctx, code.DataImportReadFailed))
	}
	res, err := data_svc.Default().ApplyImport(ctx, &data_svc.ApplyImportRequest{
		Raw:              raw,
		Actions:          req.Actions,
		FallbackStrategy: req.FallbackStrategy,
	})
	if err != nil {
		return nil, codedError(err)
	}
	return res, nil
}
