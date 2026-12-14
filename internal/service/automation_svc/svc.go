package automation_svc

import (
	"context"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/scriptexec"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

const (
	// readPlaceholder 是密钥值在界面上的占位：读出来是它，交回去表示「保留已存的值」。
	readPlaceholder = "********"
	defaultTimezone = "Asia/Shanghai"
	// runTimeout / runMaxOutputBytes 是数据源脚本的一次执行上限（spec「数据源脚本」）。
	runTimeout        = 30 * time.Second
	runMaxOutputBytes = 256 * 1024
)

// AutomationSvc 是自动化的服务契约（Wails 绑定直接用它的方法）。
type AutomationSvc interface {
	// List 列出全部自动化（含各自最近一次运行）。
	List(ctx context.Context) ([]*AutomationItem, error)
	Get(ctx context.Context, id int64) (*AutomationItem, error)
	Create(ctx context.Context, req *SaveAutomationRequest) (*AutomationItem, error)
	Update(ctx context.Context, req *SaveAutomationRequest) (*AutomationItem, error)
	Delete(ctx context.Context, id int64) error
	SetEnabled(ctx context.Context, id int64, enabled bool) (*AutomationItem, error)
	// DryRun 在执行设备上用编辑中的草稿试运行一次，零副作用。
	DryRun(ctx context.Context, req *DryRunRequest) (*DryRunResult, error)
	ProbeInterpreters(ctx context.Context) ([]InterpreterOption, error)
	// Trigger 触发一次运行（定时 / 手动 / 远程 / Webhook）；只有执行设备能触发。
	Trigger(ctx context.Context, req *TriggerRequest) (*TriggerResult, error)
	// RunNow 是执行设备上的「立即运行」，等同于手动触发（停用的自动化也可以手动运行）。
	RunNow(ctx context.Context, automationID int64) (*TriggerResult, error)
	// ListRuns 读一条自动化的运行记录（新的在前）：本机执行的在本地读，别的设备执行的从
	// server 读。
	ListRuns(ctx context.Context, automationID int64, limit int) ([]*AutomationRunItem, error)
	// PullInbox 立刻拉取一次触发收件箱（推送提醒到达时由上层调用）。单飞：拉取期间再来的
	// 请求会在这次结束后再跑一次。
	PullInbox(ctx context.Context) error
	// ReportRuns 立刻上报一次尚未上报的运行记录（同步节奏与改动后的防抖都调它）。
	ReportRuns(ctx context.Context) error
	// ListExecDevices 是账号里可做执行设备的桌面端（含在线状态与本机标记）；未登录时为 null，
	// 读不到时交回错误（界面按「清单未知」处理，不能当成空账号）。
	ListExecDevices(ctx context.Context) ([]*AutomationExecutionDevice, error)
	// GetWebhook 查看 / 开启一条自动化的 Webhook 地址（需要登录且已同步）。
	GetWebhook(ctx context.Context, automationID int64) (*AutomationWebhook, error)
	// RotateWebhook 重新生成 Webhook 地址，旧地址立即失效。
	RotateWebhook(ctx context.Context, automationID int64) (*AutomationWebhook, error)
	// SetWebhookSecret 设置 / 清除签名密钥（空串 = 清除）。
	SetWebhookSecret(ctx context.Context, automationID int64, secret string) (*AutomationWebhook, error)
	// StartScheduler 重算下次运行、恢复未收尾的记录，然后每 15 秒按定时触发，并在同一
	// 节奏上兜底拉收件箱、重试运行记录上报。
	StartScheduler(ctx context.Context) context.CancelFunc
}

type automationSvc struct {
	identity  DeviceIdentity
	notifier  ChangeNotifier
	runner    ScriptRunner
	clock     Clock
	starter   SessionStarter
	watcher   SessionWatcher
	publisher Publisher
	inbox     Inbox
	reporter  RunReporter
	remote    RemoteAutomations
	// scriptSem 限制同时跑的数据源脚本数（不同自动化可以并行，但最多 4 个）。
	scriptSem chan struct{}
	locks     automationLocks
	sched     schedulerState
	// retryWait 是收尾写库失败后的等待口；生产是带上下文取消的定时器，测试可注入即时返回。
	retryWait func(ctx context.Context, d time.Duration) bool

	// inboxMu 护着收件箱拉取的「单飞 + 期间有请求就再跑一次」状态。
	inboxMu    sync.Mutex
	inboxBusy  bool
	inboxAgain bool
	// reportMu 护着运行记录上报的单飞状态与改动后的防抖定时器。
	reportMu    sync.Mutex
	reportBusy  bool
	reportAgain bool
	reportTimer *time.Timer
}

// Option 定制 New 构造出的实例。
type Option func(*automationSvc)

// WithDeviceIdentity 注入「这台机器是谁、登录着吗、账号里有哪些桌面端」的来源。
func WithDeviceIdentity(d DeviceIdentity) Option { return func(s *automationSvc) { s.identity = d } }

// WithChangeNotifier 注入定义变化的通知口；不注入就静默（单机 / 单测）。
func WithChangeNotifier(n ChangeNotifier) Option { return func(s *automationSvc) { s.notifier = n } }

// WithScriptRunner 注入脚本执行器；默认是真起子进程的 scriptexec.NewOSRunner()。
func WithScriptRunner(r ScriptRunner) Option { return func(s *automationSvc) { s.runner = r } }

// WithClock 注入时钟；默认是系统时钟。
func WithClock(c Clock) Option { return func(s *automationSvc) { s.clock = c } }

// WithSessionStarter 注入「开新会话并起一轮」的端口。
func WithSessionStarter(st SessionStarter) Option { return func(s *automationSvc) { s.starter = st } }

// WithSessionWatcher 注入恢复运行中 / 等你处理记录时用的会话订阅口。
func WithSessionWatcher(w SessionWatcher) Option { return func(s *automationSvc) { s.watcher = w } }

// WithPublisher 注入运行记录 / 定义变化后的界面刷新口；不注入就静默。
func WithPublisher(p Publisher) Option { return func(s *automationSvc) { s.publisher = p } }

// WithInbox 注入 server 触发收件箱的取 / 确认口；不注入（单机 / 未登录）时拉取是空操作。
func WithInbox(i Inbox) Option { return func(s *automationSvc) { s.inbox = i } }

// WithRunReporter 注入运行记录的账号侧读写口；不注入时不上报、从本地读。
func WithRunReporter(r RunReporter) Option { return func(s *automationSvc) { s.reporter = r } }

// WithRemoteAutomations 注入「由另一台设备执行」时的立即运行与 Webhook 管理口。
func WithRemoteAutomations(r RemoteAutomations) Option {
	return func(s *automationSvc) { s.remote = r }
}

// New 构造实现。生产由 bootstrap 用真实端口装配。
func New(opts ...Option) AutomationSvc {
	s := &automationSvc{
		runner:    scriptexec.NewOSRunner(),
		clock:     systemClock{},
		scriptSem: make(chan struct{}, maxConcurrentScripts),
		retryWait: sleepRetry,
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

var defaultSvc AutomationSvc

// Automation 取默认实现；未装配时为 nil。
func Automation() AutomationSvc { return defaultSvc }

// SetDefault 由 bootstrap 注入实现。
func SetDefault(s AutomationSvc) { defaultSvc = s }

// ChangedEvent 是「定义或运行记录变了」在 Wails 事件总线上的名字。界面据此重拉列表与记录：
// 定时触发、远程触发与运行记录的状态变化都不经过用户操作，没有它就只能干等下一次交互。
const ChangedEvent = "automation:changed"

// SetPublisher 由 app 在 wails ctx 就绪后接上事件源；没接时（单测、单机构建）静默。
func SetPublisher(p Publisher) {
	if s, ok := defaultSvc.(*automationSvc); ok {
		s.publisher = p
	}
}

type systemClock struct{}

func (systemClock) Now() int64 { return time.Now().UnixMilli() }

// viewContext 是投影一条自动化时需要的「看它的这台机器」的视角。
type viewContext struct {
	self     devicefp.Carrier
	loggedIn bool
	devices  map[devicefp.Carrier]AccountDevice
	// devicesKnown 表示账号的设备清单读到了：读不到时只是「不知道」，不是「账号里没有设备」，
	// 所以不声称任何设备信息（不说名字，也不说已移除）；本机是不是执行设备仍只按指纹判定。
	devicesKnown bool
}

// loadViewContext 取本机视角；withDevices 为 true 且登录着时同时取账号里的桌面端清单
// （未登录时不发这次请求：R12「未登录 = 什么都不存在」）。
func (s *automationSvc) loadViewContext(ctx context.Context, withDevices bool) (*viewContext, error) {
	if s.identity == nil {
		logger.Ctx(ctx).Error("automation_svc.loadViewContext: DeviceIdentity is not configured")
		return nil, i18n.NewError(ctx, code.OperationFailed)
	}
	self, err := s.identity.SelfFingerprint(ctx)
	if err != nil {
		return nil, err
	}
	loggedIn, err := s.identity.LoggedIn(ctx)
	if err != nil {
		return nil, err
	}
	vc := &viewContext{self: self, loggedIn: loggedIn, devices: map[devicefp.Carrier]AccountDevice{}}
	if !withDevices || !loggedIn {
		return vc, nil
	}
	devices, err := s.identity.DesktopDevices(ctx)
	if err != nil {
		// 清单读不到不该让整个自动化列表不可用：那是「不知道有哪些设备」。
		logger.Ctx(ctx).Warn("automation_svc.loadViewContext: list account devices failed", zap.Error(err))
		return vc, nil
	}
	for _, d := range devices {
		vc.devices[d.Fingerprint] = d
	}
	vc.devicesKnown = true
	return vc, nil
}

// notify 把一次成功的写入通知同步层。通知失败不回滚、也不让这次写入失败。
func (s *automationSvc) notify(ctx context.Context, op, syncID string) {
	if s.notifier == nil || syncID == "" {
		return
	}
	switch op {
	case "created":
		s.notifier.Created(ctx, syncID)
	case "updated":
		s.notifier.Updated(ctx, syncID)
	case "deleted":
		s.notifier.Deleted(ctx, syncID)
	}
}

func (s *automationSvc) ProbeInterpreters(_ context.Context) ([]InterpreterOption, error) {
	avail := scriptexec.Probe(runtime.GOOS)
	out := make([]InterpreterOption, 0, len(avail))
	for _, a := range avail {
		out = append(out, InterpreterOption{Key: a.Key, Path: a.Path, Installed: a.Installed})
	}
	return out, nil
}

// effectiveExecutionDevice 是一条自动化实际落在哪台机器上：空表示「本机」。
func effectiveExecutionDevice(fp, self devicefp.Carrier) devicefp.Carrier {
	if fp == "" {
		return self
	}
	return fp
}

// isExecutionDevice 报告这台机器是不是这条自动化的执行设备。
func isExecutionDevice(fp, self devicefp.Carrier) bool {
	return fp == "" || fp == self
}

func orDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return strings.TrimSpace(v)
}

func orEmptyObject(s string) string {
	if strings.TrimSpace(s) == "" {
		return "{}"
	}
	return s
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// nextRunOf 从 now 算下次运行时刻：停用的自动化没有下次运行（不补跑错过的定时点）。
func nextRunOf(a *automation_entity.Automation, now int64) int64 {
	if !a.IsEnabled() {
		return 0
	}
	return a.NextRun(now)
}
