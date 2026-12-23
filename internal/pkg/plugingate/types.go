// Package plugingate 为桌面端与 agentred 共享的插件会话 MCP 入口与工具权限闸门。
// 宿主差异（定义存储、审批交互、持久化、跨设备路由、页面落块、密钥存储）全部通过端口注入，
// 本包不依赖任何 service / repository / app 层。
package plugingate

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// 工具权限三档；未知或未配置工具缺省按 ToolModeAsk 处理。
const (
	ToolModeAllow = "allow"
	ToolModeAsk   = "ask"
	ToolModeOff   = "off"
)

// MCP 挂载路径与内置技能服务名称常量。
const (
	MCPPathPrefix    = "/mcp/plugin/"
	SkillsServerName = "plugin-skills"
	SkillsToolName   = "read_plugin_skill"
	SkillsPath       = "/mcp/plugin/_skills"
)

// DefaultMaxResultBytes 是单个工具调用结果允许返回的最大字节预算，
// 从 wirelimits.MaxPayloadBytes 扣除 JSON-RPC 与中继信封余量，防止超大响应拆断物理连接。
const DefaultMaxResultBytes = int(wirelimits.MaxPayloadBytes) - (256 << 10)

// DefaultMaxSkillsInstructionsBytes 是 plugin-skills initialize.instructions 的默认字节上限。
const DefaultMaxSkillsInstructionsBytes = 8 << 10

// NormalizeToolMode 把工具权限档位归一化为 allow / ask / off，未配置或未知值一律回落为 ask。
func NormalizeToolMode(mode string) string {
	switch strings.TrimSpace(mode) {
	case ToolModeAllow:
		return ToolModeAllow
	case ToolModeOff:
		return ToolModeOff
	default:
		return ToolModeAsk
	}
}

// ErrDeviceOffline 表示插件固定指向的目标设备当前不在线。
var ErrDeviceOffline = errors.New("plugingate: target device offline")

// DeviceOfflineError 携带目标设备展示名，用于向调用方返回「<设备名> 不在线」。
type DeviceOfflineError struct {
	Fingerprint string
	DeviceName  string
}

func (e *DeviceOfflineError) Error() string {
	if e != nil && strings.TrimSpace(e.DeviceName) != "" {
		return strings.TrimSpace(e.DeviceName) + " 不在线"
	}
	return "目标设备不在线"
}

func (e *DeviceOfflineError) Is(target error) bool {
	return target == ErrDeviceOffline
}

// Session 描述一轮会话的归属与后端能力，用于组装 MCP 服务、签发令牌与审批归属。
type Session struct {
	AgentSyncID        string
	AgentID            int64
	SessionID          int64
	ConversationID     string
	BackendSupportsMCP bool
	// SkillsRoute 声明引擎接收插件技能清单的唯一通道；空值表示不提供插件技能。
	SkillsRoute capability.PluginSkillsRoute
	// SuppressUISkills 为 true 表示会话由消息类插件或应用发起（无界面显示），
	// 省略依赖界面的技能并拒绝 read_plugin_skill 读取它们。
	SuppressUISkills bool
	// ReadOnly 为 true 表示会话已归档或不能操作，由 SessionLookup 填写；界面不能从中发起调用。
	ReadOnly bool
}

// Notice 表示会话开始时某个已授权插件在执行设备上未就绪的行内提示。
type Notice struct {
	PluginSyncID string
	PluginKey    string
	PluginName   string
	State        string
	Reason       string
}

// PluginGrant 是单条插件定义的实时只读视图（由宿主的 Grants 端口提供）。
type PluginGrant struct {
	SyncID               string
	Key                  string
	Name                 string
	Icon                 string
	Version              string
	Enabled              bool
	Placement            syncwire.PluginPlacement
	ToolModes            map[string]string
	AgentSyncIDs         []string
	AutoGrant            bool
	ExcludedAgentSyncIDs []string
}

// GrantedTo 报告该插件当前是否授权给指定 agentSyncID。
func (g PluginGrant) GrantedTo(agentSyncID string) bool {
	return syncwire.IsPluginGrantedToAgent(g.AutoGrant, g.AgentSyncIDs, g.ExcludedAgentSyncIDs, agentSyncID)
}

// ModeFor 返回指定工具当前的权限档位，未知工具缺省为 ToolModeAsk。
func (g PluginGrant) ModeFor(tool string) string {
	return NormalizeToolMode(g.ToolModes[tool])
}

// DisplayName 返回展示给用户的插件名称，优先 Name，其次 Key 与 SyncID。
func (g PluginGrant) DisplayName() string {
	if s := strings.TrimSpace(g.Name); s != "" {
		return s
	}
	if s := strings.TrimSpace(g.Key); s != "" {
		return s
	}
	return g.SyncID
}

// RemoteTarget 判断插件是否固定在另一台设备上运行；若固定在本机或跟随会话则返回 ("", false)。
func (g PluginGrant) RemoteTarget(localFingerprint string) (string, bool) {
	if g.Placement.Mode != syncwire.PluginPlacementDevice {
		return "", false
	}
	fp := strings.TrimSpace(g.Placement.DeviceFingerprint)
	if fp == "" {
		return "", true
	}
	if localFingerprint != "" && fp == localFingerprint {
		return "", false
	}
	return fp, true
}

// Host 是本机插件宿主端口，*pluginhost.Host 直接满足该接口。
type Host interface {
	Status(syncID string) pluginhost.Status
	Tools(syncID string) []pluginhost.Tool
	Call(ctx context.Context, syncID, tool string, args json.RawMessage) (*pluginhost.Result, error)
	ReadResource(ctx context.Context, syncID, uri string) (*pluginhost.PageResource, error)
	Skills(syncID string) []pluginhost.Skill
	ReadSkill(syncID, skill, relPath string) (string, error)
}

// Grants 是插件授权与工具档位的实时读取端口；每次调用都经它读取最新事实。
type Grants interface {
	ListGranted(ctx context.Context, agentSyncID string) ([]PluginGrant, error)
	Get(ctx context.Context, syncID string) (PluginGrant, bool, error)
}

// ApprovalRequest 是闸门向宿主发起一次插件工具审批时的完整请求。
type ApprovalRequest struct {
	Session Session
	Request agenttool.PluginApprovalRequest
}

// Approver 是宿主审批端口（桌面端 chat_svc 或 agentred CtlSessions 适配器）。
type Approver interface {
	Ask(ctx context.Context, req ApprovalRequest) (agenttool.Decision, error)
}

// Persist 把「以后都允许」写回插件定义并同步到所有设备。
type Persist interface {
	Always(ctx context.Context, syncID, tool string) error
}

// RemotePluginStatus 描述固定设备上的插件实时状态及设备在线情况。
type RemotePluginStatus struct {
	Online     bool
	DeviceName string
	Status     pluginhost.Status
}

// RouteCallRequest 是转发给固定设备执行的一次已过闸门的工具调用。
type RouteCallRequest struct {
	PluginSyncID   string
	Tool           string
	Arguments      json.RawMessage
	ConversationID string
	AgentSyncID    string
}

// RouteCallResult 是固定设备执行插件工具后的返回值；若结果带 _meta.ui.resourceUri 且远端读取成功，
// Page 随本次调用一并返回，调用方无需再发第二次跨设备请求。
type RouteCallResult struct {
	Result *pluginhost.Result
	Page   *pluginhost.PageResource
}

// RouteOpenCallRequest 是交给固定设备处理的一次界面调用；权限已由会话所在设备核对。
// 它不带 agent：界面调用不看 agent 有没有获得授权，固定设备也不能拿它拒绝。
type RouteOpenCallRequest struct {
	PluginSyncID   string
	CallID         string
	Tool           string
	Arguments      json.RawMessage
	ConversationID string
}

// Router 是插件固定在另一台设备时的跨设备路由端口。
type Router interface {
	Status(ctx context.Context, fingerprint, pluginSyncID string) (RemotePluginStatus, error)
	Call(ctx context.Context, fingerprint string, req RouteCallRequest) (*RouteCallResult, error)
	// OpenCall 在固定设备上打开一次界面调用；设备够不着时返回 DeviceOfflineError。
	OpenCall(ctx context.Context, fingerprint string, req RouteOpenCallRequest) (Call, error)
}

// PagePayload 是工具返回 _meta.ui.resourceUri 且读取页面成功后交由宿主落块的载荷。
type PagePayload struct {
	Session       Session
	PluginSyncID  string
	PluginName    string
	PluginIcon    string
	PluginVersion string
	Tool          string
	CallID        string
	HTML          string
	ResultJSON    json.RawMessage
	Domains       []string
}

// Pages 把插件工具返回的自带页面落进会话转录。
type Pages interface {
	Emit(ctx context.Context, page PagePayload) error
}

// SessionLookup 由宿主反查会话归属与能否操作；界面调用每次都查，插件自带页面只在会话不在内存时查。
type SessionLookup interface {
	LookupSession(ctx context.Context, conversationID string) (Session, bool, error)
}

// PageCallResult 是 CallFromPage 返回给插件页面的结果（与 wire PluginPageCallResponse 对齐）。
type PageCallResult struct {
	ResultJSON json.RawMessage
	IsError    bool
}

// Options 配置 Gate 的全部依赖端口与预算上限。
type Options struct {
	Host                       Host
	Grants                     Grants
	Approver                   Approver
	Persist                    Persist
	Router                     Router
	Pages                      Pages
	Secrets                    pluginhost.SecretStore
	SessionLookup              SessionLookup
	Calls                      CallHost
	Surfaces                   Surfaces
	LocalDeviceFingerprint     string
	MaxResultBytes             int
	MaxSkillsInstructionsBytes int
}
