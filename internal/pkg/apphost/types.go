// Package apphost 管理单台设备上程序应用（kind=program）的完整生命周期：
// 市场安装与本地目录登记、端口与数据目录分配、30 秒 HTTP 启动判定、进程守护与崩溃上限、
// 配置/密钥/权限设置更新、日志读取、端口映射打开、删除清理以及重启后恢复。
//
// 本包位于 internal/pkg，不依赖 service/repository/app；持久化、密钥、专用身份与
// 端口映射均由宿主通过端口接口注入。网页应用（kind=web）不归本包管理。
package apphost

import (
	"errors"
	"maps"
	"slices"

	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// State 表示应用在当前设备上的运行状态，与同步契约 syncwire.AppState* 保持一致。
type State string

const (
	StateRunning  State = syncwire.AppStateRunning
	StateStarting State = syncwire.AppStateStarting
	StateStopped  State = syncwire.AppStateStopped
	StateFailed   State = syncwire.AppStateFailed
)

// Reason 是应用进入 failed 状态时的机器可读原因码，界面与事件据此分流展示。
type Reason string

const (
	ReasonNeedsConfig     Reason = "needs_config"
	ReasonStartTimeout    Reason = "start_timeout"
	ReasonCommandNotFound Reason = "command_not_found"
	ReasonStartFailed     Reason = "start_failed"
	ReasonExited          Reason = "exited"
	ReasonGaveUp          Reason = "gave_up"
	ReasonInvalidManifest Reason = "invalid_manifest"
)

// Action 是 Control 方法接受的控制动作，与设备协议 APP_CONTROL 对齐。
type Action string

const (
	ActionStart   Action = "start"
	ActionStop    Action = "stop"
	ActionRestart Action = "restart"
	ActionDelete  Action = "delete"
	ActionRetry   Action = "retry"
)

// 领域哨兵错误，供调用方通过 errors.Is 区分失败原因。
var (
	ErrNotFound          = errors.New("apphost: app not found")
	ErrAlreadyExists     = errors.New("apphost: app id already exists")
	ErrUnsupportedKind   = errors.New("apphost: only program apps are supported")
	ErrMissingConfig     = errors.New("apphost: missing required config")
	ErrSecretInConfig    = errors.New("apphost: secret key cannot be stored in plain config")
	ErrStartTimeout      = errors.New("apphost: app did not respond to HTTP probe before timeout")
	ErrGaveUp            = errors.New("apphost: app exited too many times and stopped restarting")
	ErrNotRunning        = errors.New("apphost: app is not running")
	ErrInvalidAction     = errors.New("apphost: invalid control action")
	ErrInvalidCommand    = errors.New("apphost: invalid app command")
	ErrClosed            = errors.New("apphost: manager is closed")
	ErrNotManaged        = errors.New("apphost: only managed apps can be upgraded")
	ErrIDMismatch        = errors.New("apphost: upgrade manifest id does not match app id")
	ErrUpgradeRolledBack = errors.New("apphost: upgrade failed and rolled back")
)

// AgentAccess 记录应用使用 agent 的授权状态，由宿主持久化。
type AgentAccess struct {
	Enabled      bool     `json:"enabled"`
	AgentSyncIDs []string `json:"agent_sync_ids,omitempty"`
	DeniedUntil  int64    `json:"denied_until,omitempty"`
	Decided      bool     `json:"decided,omitempty"`
}

// Record 是持久化到宿主存储（桌面端 SQLite / agentred state.json）的应用记录。
// Config 只存非密钥配置项，绝不保存任何密钥值。
type Record struct {
	ID          string            `json:"id"`
	Source      string            `json:"source,omitempty"`
	Dir         string            `json:"dir"`
	Managed     bool              `json:"managed"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Icon        string            `json:"icon,omitempty"`
	Version     string            `json:"version,omitempty"`
	Autostart   bool              `json:"autostart"`
	Config      map[string]string `json:"config,omitempty"`
	AgentAccess AgentAccess       `json:"agent_access"`
	LastPort    int               `json:"last_port,omitempty"`
	CreatedAt   int64             `json:"created_at"`
}

// App 是应用记录、清单信息与实时运行状态的合并快照。
// SecretsSet 只包含已存密钥的键名，绝不包含密钥明文。
type App struct {
	ID            string                   `json:"id"`
	Name          string                   `json:"name"`
	Description   string                   `json:"description,omitempty"`
	Icon          string                   `json:"icon,omitempty"`
	Version       string                   `json:"version,omitempty"`
	Kind          string                   `json:"kind"`
	Source        string                   `json:"source,omitempty"`
	Dir           string                   `json:"dir"`
	DataDir       string                   `json:"data_dir"`
	Managed       bool                     `json:"managed"`
	Entry         string                   `json:"entry"`
	Autostart     bool                     `json:"autostart"`
	UsesAgents    bool                     `json:"uses_agents"`
	VisitorAware  bool                     `json:"visitor_aware"`
	Panel         syncwire.AppPanel        `json:"panel"`
	Shareable     bool                     `json:"shareable"`
	ConfigSchema  []pluginspec.ConfigField `json:"config_schema,omitempty"`
	Config        map[string]string        `json:"config,omitempty"`
	SecretsSet    []string                 `json:"secrets_set,omitempty"`
	MissingConfig []string                 `json:"missing_config,omitempty"`
	AgentAccess   AgentAccess              `json:"agent_access"`
	State         State                    `json:"state"`
	Reason        Reason                   `json:"reason,omitempty"`
	Detail        string                   `json:"detail,omitempty"`
	Port          int                      `json:"port,omitempty"`
	CreatedAt     int64                    `json:"created_at"`
}

// InstallRequest 描述一次程序应用的安装或本地目录登记请求。
type InstallRequest struct {
	// Dir 是应用所在目录：Managed 为 true 时复制到受管目录，为 false 时原地使用。
	Dir string
	// Source 记录应用来源标识（如市场来源地址或 "directory"）。
	Source string
	// Managed 标记文件是否归 Agentre 托管：市场安装为 true，本地目录登记为 false。
	Managed bool
	// Autostart 可选覆盖清单默认 autostart；nil 时沿用 app.json 的声明。
	Autostart *bool
	// Config 是安装时填入的非密钥配置项。
	Config map[string]string
	// Secrets 是安装时填入的密钥配置项，仅写入 SecretStore。
	Secrets map[string]string
}

// UpdateRequest 描述对应用设置的部分更新，nil 字段表示保持原值。
type UpdateRequest struct {
	Autostart *bool
	// Config 非 nil 时替换全部非密钥配置项（空 map 表示清空）。
	Config      map[string]string
	AgentAccess *AgentAccess
}

// UpgradeRequest 描述一次受管程序应用的升级请求。
type UpgradeRequest struct {
	// Dir 是新版本应用所在目录，将先校验再复制到同级暂存目录并原子切换。
	Dir string
	// Source 可选更新应用来源标识；为空时沿用原记录的 Source。
	Source string
}

// OpenInfo 是打开运行中应用时返回的端口映射与入口信息。
type OpenInfo struct {
	MappingID int64  `json:"mapping_id"`
	LocalPort int    `json:"local_port"`
	Path      string `json:"path"`
}

func cloneRecord(r Record) Record {
	out := r
	if r.Config != nil {
		out.Config = maps.Clone(r.Config)
	}
	out.AgentAccess = cloneAgentAccess(r.AgentAccess)
	return out
}

func cloneAgentAccess(a AgentAccess) AgentAccess {
	out := a
	if a.AgentSyncIDs != nil {
		out.AgentSyncIDs = slices.Clone(a.AgentSyncIDs)
	}
	return out
}

func cloneAppPanel(p syncwire.AppPanel) syncwire.AppPanel {
	p.Permissions = slices.Clone(p.Permissions)
	return p
}

func cloneConfigSchema(fields []pluginspec.ConfigField) []pluginspec.ConfigField {
	if len(fields) == 0 {
		return nil
	}
	out := make([]pluginspec.ConfigField, len(fields))
	for i, f := range fields {
		cp := f
		if f.Options != nil {
			cp.Options = slices.Clone(f.Options)
		}
		if f.Header != nil {
			h := *f.Header
			cp.Header = &h
		}
		out[i] = cp
	}
	return out
}
