package automation_svc

import (
	"context"
	"errors"

	"github.com/agentre-hub/agentre/internal/pkg/scriptexec"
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
