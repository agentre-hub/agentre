package automation_svc

import (
	"context"
	"errors"
	"net/http"

	"github.com/agentre-hub/agentre/internal/pkg/scriptexec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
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
	// DesktopDevices 账号里的桌面端设备；未登录时为空，读不到时交回错误
	// （空清单只表示账号里确实没有桌面端，不能拿来代替「读不到」）。
	DesktopDevices(ctx context.Context) ([]AccountDevice, error)
	// CurrentAccountID 是当前登录账号在本机的账号键（sync_accounts.id）；未登录为 0。
	// 运行记录上报按它筛掉别的账号留下的行（换账号不能把上一个账号的运行记录传上去）。
	CurrentAccountID(ctx context.Context) (int64, error)
}

// ErrAccountServerUnreachable 表示账号侧请求连不上 server（桌面端适配器把
// server_svc.ErrServerUnreachable 翻成它）。界面显示本地化的「Server 不可达」。
var ErrAccountServerUnreachable = errors.New("automation: account server unreachable")

// ServerError 是 server 明确拒绝了一次账号侧请求：HTTP 状态、业务码与它自己的消息。
// 上报据此分辨「坏请求（拆成逐条重发）」与「可重试（整轮停下，下个节奏再来）」；用户可见的
// 动作据此把 server 的原话交出去。Err 保留原始错误供日志定位。
type ServerError struct {
	StatusCode int
	Code       int
	Message    string
	Err        error
}

func (e *ServerError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return "automation: server rejected the request"
}

func (e *ServerError) Unwrap() error { return e.Err }

// BadRequest 报告这是 server 判定请求本身有问题，而且重试一次也不会变：只有 400（格式 /
// 字段不合法）、413（太大）与 422（校验不过）算。上报把这样的批量拆成逐条重发，单条
// 仍被拒就跳过。
//
// 其余 4xx 一律不算：404 / 405 是 server 还没有这个接口（桌面端与 server 配对发布，旧
// server 会先撞上），408 / 429 是稍后再试，401 / 403 是登录态，都不是这条记录的问题。
// 把它们当成坏请求会把记录标成已上报，而 server 从来没收到过 —— 那些记录就永远丢了。
func (e *ServerError) BadRequest() bool {
	if e == nil {
		return false
	}
	switch e.StatusCode {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return true
	default:
		return false
	}
}

// Inbox 是 server 触发收件箱的取 / 确认口（生产实现转 server_svc.AutomationClient）。
// 只有本机是执行设备的自动化的事件会被交回。
type Inbox interface {
	// Claim 认领一批事件；limit <= 0 按共享上限。
	Claim(ctx context.Context, limit int) (*syncwire.AutomationInboxClaim, error)
	// Ack 确认已经持久处理的事件；认领后未确认的事件在租约到期后重新可取。
	Ack(ctx context.Context, eventIDs []string) error
}

// RunReporter 是运行记录的账号侧读写口：执行设备上报记录，别的设备与网页端从 server 读。
type RunReporter interface {
	// Report 上报一批记录，交回 accepted / gone。
	Report(ctx context.Context, runs []syncwire.AutomationRunReport) (*syncwire.AutomationRunsResult, error)
	// ListRuns 读一条自动化在 server 上的运行记录（新的在前）。
	ListRuns(ctx context.Context, automationSyncID string, limit int) ([]syncwire.AutomationRunReport, error)
	// ListLastRuns 读每条自动化最近一次运行的状态与触发时刻。
	ListLastRuns(ctx context.Context) ([]syncwire.AutomationLastRun, error)
}

// RemoteAutomations 是「这条自动化由另一台设备执行」时走 server 的三个动作：立即运行、
// 查看 / 重新生成 Webhook 地址、设置签名密钥。
type RemoteAutomations interface {
	RequestRun(ctx context.Context, automationSyncID string) (*syncwire.AutomationRunResult, error)
	OpenWebhook(ctx context.Context, automationSyncID string) (*syncwire.AutomationWebhook, error)
	RotateWebhook(ctx context.Context, automationSyncID string) (*syncwire.AutomationWebhook, error)
	SetWebhookSecret(ctx context.Context, automationSyncID, secret string) (*syncwire.AutomationWebhook, error)
}

// ChangeNotifier 把本地定义的变化交给同步层（生产实现转 sync_svc.NotifyLocalChange）。
// 只在写库成功之后调用；通知失败不能回滚、也不能让这次写入失败，所以不返回错误。
type ChangeNotifier interface {
	Created(ctx context.Context, syncID string)
	Updated(ctx context.Context, syncID string)
	Deleted(ctx context.Context, syncID string)
}

// ScriptRunner 执行一次数据源脚本；生产实现是 scriptexec.NewOSRunner()。
type ScriptRunner interface {
	Run(ctx context.Context, spec scriptexec.RunSpec) (*scriptexec.RunResult, error)
}

// Clock 交回当前时刻（unix 毫秒），下次运行时间与{{date}}都以它为准。
type Clock interface {
	Now() int64
}

// SessionPhase 是一轮会话在运行记录里的状态；running / waiting 还会变化，其余是终态。
type SessionPhase string

const (
	SessionPhaseRunning   SessionPhase = "running"
	SessionPhaseWaiting   SessionPhase = "waiting"
	SessionPhaseCompleted SessionPhase = "completed"
	SessionPhaseFailed    SessionPhase = "failed"
	SessionPhaseStopped   SessionPhase = "stopped"
)

// IsTerminal 报告这个阶段是否已经收尾。
func (p SessionPhase) IsTerminal() bool {
	switch p {
	case SessionPhaseCompleted, SessionPhaseFailed, SessionPhaseStopped:
		return true
	default:
		return false
	}
}

// SessionState 是会话订阅口交回的一次相位变化。Error 只在 failed 时有值。
type SessionState struct {
	Phase SessionPhase
	Error string
}

// StartRequest 是「开一个新会话并起一轮」的全部输入（执行归属 + 标题 + 提示词）。
type StartRequest struct {
	AgentID           int64
	ProjectID         int64
	EngineProfileID   int64
	DeviceFingerprint devicefp.Carrier
	LLMProviderKey    string
	LLMModelKey       string
	PermissionMode    string
	Title             string
	Prompt            string
}

// StartedSession 是一次成功派发的结果。Outcome 在派发时就已订阅好（先订阅再起轮，
// 否则很快结束的一轮会丢），调用方只负责跟着它走。
type StartedSession struct {
	SessionID         int64
	ConversationID    string
	Title             string
	DeviceFingerprint devicefp.Carrier
	DeviceName        string
	Outcome           <-chan SessionState
}

// SessionStarter 创建会话并起一轮。返回的错误是给用户看的原因（没有能运行的设备、
// Agent 已删除、引擎配置失效等）。
type SessionStarter interface {
	Start(ctx context.Context, req StartRequest) (*StartedSession, error)
}

// ErrSessionGone 表示上一次运行留下的会话已经不存在了（恢复时收为「出错」）。
var ErrSessionGone = errors.New("automation_svc: session no longer exists")

// SessionWatcher 让上一次进程留下的运行中 / 等你处理的记录继续跟随它的会话。
type SessionWatcher interface {
	Resume(ctx context.Context, sessionID int64) (<-chan SessionState, error)
}

// Publisher 在运行记录或定义发生变化后通知界面刷新（生产实现是 Wails 事件）。
type Publisher interface {
	AutomationChanged(automationID int64)
}
