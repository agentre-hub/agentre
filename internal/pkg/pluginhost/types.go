// Package pluginhost 管理单台设备（桌面端或 agentred）上全部插件的 MCP 连接、
// 进程守护、状态机、OAuth 授权、插件页面资源、技能读取与事件投递。
package pluginhost

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/supervise"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Clock 复用 supervise.Clock，便于测试同时驱动退避、崩溃窗口、空闲停止与 OAuth 过期。
type Clock = supervise.Clock

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// State 表示插件在当前设备上的运行状态。
type State string

const (
	StateReady          State = "ready"
	StateNeedsConfig    State = "needs_config"
	StateNeedsLogin     State = "needs_login"
	StateMissingRuntime State = "missing_runtime"
	StateFailed         State = "failed"
	StateStopped        State = "stopped"
)

const (
	// OAuthSecretKey 是 OAuth 令牌与动态注册信息在 SecretStore 中的固定键名。
	OAuthSecretKey = "_oauth"
	// EventToolName 是插件用于接收宿主事件的隐藏 MCP 工具名。
	EventToolName = "agentre_events"
	// MaxResourceBytes 是 ui:// 插件页面资源的最大字节数（1 MiB）。
	MaxResourceBytes = 1 << 20
	// MaxSkillReadBytes 是插件技能单文件读取的最大字节数（256 KiB）。
	MaxSkillReadBytes = 256 << 10

	defaultIdleTimeout        = 10 * time.Minute
	defaultRestartWaitTimeout = 15 * time.Second
	defaultConnectTimeout     = 30 * time.Second
	// defaultOpenCallRestartGrace 见「界面插件」规格的「保持打开时」。
	defaultOpenCallRestartGrace = 30 * time.Second
	oauthPendingTTL             = 10 * time.Minute
	oauthRefreshLeeway          = 60 * time.Second
)

var (
	// ErrNotFound 表示请求的插件同步标识未被当前宿主管理。
	ErrNotFound = errors.New("pluginhost: plugin not found")
	// ErrUnavailable 表示插件当前不可调用（未就绪、已停用、重启等待超时或无事件入口）。
	ErrUnavailable = errors.New("pluginhost: plugin unavailable")
	// ErrToolNotFound 表示插件未暴露指定的工具名。
	ErrToolNotFound = errors.New("pluginhost: tool not found")
	// ErrResourceInvalid 表示资源 URI 不合法或不是 ui:// 协议。
	ErrResourceInvalid = errors.New("pluginhost: invalid resource uri")
	// ErrResourceTooLarge 表示 ui:// 资源内容超过 1 MiB 上限。
	ErrResourceTooLarge = errors.New("pluginhost: resource exceeds size limit")
	// ErrSkillNotFound 表示插件未声明该技能或目标文件不存在。
	ErrSkillNotFound = errors.New("pluginhost: skill not found")
	// ErrSkillPathEscape 表示技能读取路径试图越出技能目录（含符号链接逃逸）。
	ErrSkillPathEscape = errors.New("pluginhost: skill path escapes skill directory")
	// ErrSkillTooLarge 表示技能文件超过 256 KiB 上限。
	ErrSkillTooLarge = errors.New("pluginhost: skill file exceeds size limit")
	// ErrOAuthNoRegistration 表示授权服务器未提供动态客户端注册入口（RFC 7591）。
	ErrOAuthNoRegistration = errors.New("pluginhost: authorization server has no registration endpoint")
	// ErrOAuthStateInvalid 表示 OAuth state 不存在、已被使用或超过 10 分钟有效期。
	ErrOAuthStateInvalid = errors.New("pluginhost: oauth state invalid or expired")
	// ErrOAuthDenied 表示用户取消或授权服务器拒绝了授权。
	ErrOAuthDenied = errors.New("pluginhost: oauth authorization denied")
	// ErrOAuthInsecureURL 表示 OAuth 发行者或元数据地址既不是 https 也不是回环地址。
	ErrOAuthInsecureURL = errors.New("pluginhost: oauth url must use https or loopback")
	// ErrOAuthNotSupported 表示插件没有可供 OAuth 登录的远程 HTTP MCP 服务。
	ErrOAuthNotSupported = errors.New("pluginhost: plugin has no http server for oauth")
)

// UnavailableError 是带插件状态与原因的不可用错误，支持 errors.Is(err, ErrUnavailable)。
type UnavailableError struct {
	SyncID string
	State  State
	Reason string
	Cause  error
}

func (e *UnavailableError) Error() string {
	if e == nil {
		return ErrUnavailable.Error()
	}
	if e.Reason != "" {
		return fmt.Sprintf("plugin %s unavailable (%s): %s", e.SyncID, e.State, e.Reason)
	}
	if e.Cause != nil {
		return fmt.Sprintf("plugin %s unavailable (%s): %v", e.SyncID, e.State, e.Cause)
	}
	return fmt.Sprintf("plugin %s unavailable (%s)", e.SyncID, e.State)
}

func (e *UnavailableError) Is(target error) bool {
	return target == ErrUnavailable
}

func (e *UnavailableError) Unwrap() error {
	return e.Cause
}

// SecretStore 是宿主提供的本机密钥存取端口（桌面端钥匙串 / agentred 状态文件）。
type SecretStore interface {
	Get(syncID, key string) (string, bool, error)
	Set(syncID, key, value string) error
	Delete(syncID, key string) error
	Keys(syncID string) []string
}

// IdentityLease 表示为声明了回调能力的插件签发的本机专用身份环境与撤销钩子。
type IdentityLease struct {
	Env     []string
	Secrets []string
	Revoke  func()
}

// IdentityIssuer 为声明了回调能力的插件签发本机专用身份凭据。
type IdentityIssuer interface {
	Issue(syncID string) (IdentityLease, error)
}

// Definition 是调用方通过 Apply 下发的单个插件期望定义。
type Definition struct {
	SyncID   string
	Key      string
	Name     string
	Version  string
	Enabled  bool
	Dir      string
	DataDir  string
	Plugin   *pluginspec.Plugin
	Manifest *syncwire.PluginManifest
	Config   map[string]string
	Resident bool
}

// WithVersion 换成放在 dir 里的另一个版本，标识、名字与配置照旧。
func (d Definition) WithVersion(dir string, plugin *pluginspec.Plugin) Definition {
	manifest := pluginspec.Normalize(plugin)
	d.Version, d.Dir, d.Plugin, d.Manifest = plugin.Version, dir, plugin, &manifest
	d.Resident = len(manifest.Events) > 0 || len(manifest.Callbacks) > 0
	return d
}

// Tool 描述插件对外暴露的单个工具元数据。
type Tool struct {
	Name        string          `json:"name"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
	ReadOnly    bool            `json:"read_only,omitempty"`
	Hidden      bool            `json:"hidden,omitempty"`
	AppHidden   bool            `json:"app_hidden,omitempty"`
	HoldOpen    bool            `json:"hold_open,omitempty"`
	ResourceURI string          `json:"resource_uri,omitempty"`
}

// Status 描述单个插件在本机上的状态、缺失项、已存密钥键名与工具目录。
type Status struct {
	SyncID        string
	Key           string
	Version       string
	State         State
	Reason        string
	MissingConfig []string
	SecretsSet    []string
	Account       string
	Tools         []Tool
}

// Result 是 Call 调用工具返回的结果（保留原始内容块、结构化输出、UI 资源 URI 与原始 _meta）。
type Result struct {
	Content           []json.RawMessage `json:"content,omitempty"`
	StructuredContent json.RawMessage   `json:"structuredContent,omitempty"`
	IsError           bool              `json:"isError,omitempty"`
	ResourceURI       string            `json:"resourceUri,omitempty"`
	Meta              json.RawMessage   `json:"_meta,omitempty"`
}

// PageResource 是 ReadResource 读取的 ui:// 插件页面与 CSP 域名列表。
type PageResource struct {
	URI        string
	MIMEType   string
	HTML       string
	CSPDomains []string
}

// Skill 是插件附带技能的摘要信息。
type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// RequiresClaims 见 pluginspec.SkillRef。
	RequiresClaims []syncwire.PluginUIClaim `json:"requiresClaims,omitempty"`
}

// Event 是投递给插件隐藏工具 agentre_events 的单条宿主事件。
// Owned 表示会话由这个插件发起，或这一轮由它发来的消息触发；StartedBy 是对应的外部身份。
type Event struct {
	ID        string          `json:"id"`
	Kind      string          `json:"kind"`
	At        int64           `json:"at"`
	Owned     bool            `json:"owned,omitempty"`
	StartedBy string          `json:"startedBy,omitempty"`
	Raw       json.RawMessage `json:"-"`
}

// EventBatch 是 Deliver 投递给插件隐藏工具 agentre_events 的完整批次（事件列表与宿主当前事实上下文）。
type EventBatch struct {
	Events  []Event         `json:"events"`
	Context json.RawMessage `json:"context,omitempty"`
}

// Options 配置 Host 的依赖端口与超时参数。
type Options struct {
	Secrets            SecretStore
	Identity           IdentityIssuer
	Clock              Clock
	HTTPClient         *http.Client
	OnChange           func(syncID string)
	IdleTimeout        time.Duration
	RestartWaitTimeout time.Duration
	ConnectTimeout     time.Duration
	Backoff            func(attempt int) time.Duration
	// OpenCallRestartGrace 是插件重启前留给界面普通调用（OpenCall）的时间，默认 30 秒。
	OpenCallRestartGrace time.Duration
}
