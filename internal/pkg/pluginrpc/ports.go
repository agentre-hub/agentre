package pluginrpc

import (
	"context"
	"encoding/json"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// PluginDefinition 是本机已同步到的单个插件定义视图（不含任何密钥值），
// 供处理器校验插件存在性、密钥键名声明、放置归属、启用状态、agent 授权与工具档位。
type PluginDefinition struct {
	SyncID               string
	Key                  string
	Enabled              bool
	Placement            syncwire.PluginPlacement
	Manifest             syncwire.PluginManifest
	ToolModes            map[string]string
	AgentSyncIDs         []string
	AutoGrant            bool
	ExcludedAgentSyncIDs []string
}

// ToolCallRequest 描述一次跨设备转发的插件工具调用请求。
type ToolCallRequest struct {
	PluginSyncID   string
	Tool           string
	Arguments      json.RawMessage
	ConversationID string
	AgentSyncID    string
}

// PageCallRequest 描述一次由前端插件页面发起的同插件工具调用请求。
type PageCallRequest struct {
	ConversationID string
	PluginSyncID   string
	CallID         string
	Tool           string
	Arguments      json.RawMessage
}

// ToolCallResult 描述一次工具调用（转发或页面发起）的返回值。
type ToolCallResult struct {
	ResultJSON []byte
	IsError    bool
	// HTML 可选记录与本次调用关联的插件页面内容，用于上限守卫（≤ 1 MiB）。
	HTML string
	// Page 在跨设备工具调用（PLUGIN_CALL_TOOL）携带插件页面时返回，供 plugingate.Router 直接透传。
	Page *pluginhost.PageResource
}

// OAuthStartResult 是 PLUGIN_OAUTH_START 的类型化返回值。
type OAuthStartResult struct {
	AuthorizeURL string
	State        string
	ExpiresAt    int64
}

// CatalogResult 是 PLUGIN_CATALOG 的类型化返回值。
type CatalogResult struct {
	CatalogJSON []byte
	FetchedAt   int64
	Error       string
}

// PluginHost 抽象单台设备上的插件连接宿主；*pluginhost.Host 直接满足该端口。
type PluginHost interface {
	Status(syncID string) pluginhost.Status
	Retry(ctx context.Context, syncID string) pluginhost.Status
	Log(syncID string) string
	OAuthStart(ctx context.Context, syncID, redirectURI string) (authorizeURL, state string, expiresAt time.Time, err error)
	OAuthFinish(ctx context.Context, syncID, state, code, errText string) (pluginhost.Status, error)
	Call(ctx context.Context, syncID, tool string, args json.RawMessage) (*pluginhost.Result, error)
	ReadResource(ctx context.Context, syncID, uri string) (*pluginhost.PageResource, error)
	Deliver(ctx context.Context, syncID string, batch pluginhost.EventBatch) ([]string, error)
}

// AppHost 抽象单台设备上的程序应用管理器；*apphost.Manager 直接满足该端口。
type AppHost interface {
	List() []apphost.App
	Get(appID string) (apphost.App, error)
	Install(ctx context.Context, req apphost.InstallRequest) (apphost.App, error)
	Control(ctx context.Context, appID string, action apphost.Action) (apphost.App, error)
	Update(ctx context.Context, appID string, req apphost.UpdateRequest) (apphost.App, error)
	SetSecrets(ctx context.Context, appID string, values map[string]string, remove []string) (apphost.App, error)
	Log(appID string) (string, error)
	Open(ctx context.Context, appID string) (apphost.OpenInfo, error)
}

// Store 抽象插件/应用来源获取与市场目录缓存；*pluginstore.Store 直接满足该端口。
type Store interface {
	Fetch(ctx context.Context, src pluginstore.Source) (pluginstore.Fetched, error)
	Catalog(ctx context.Context, ref pluginstore.SourceRef, refresh bool) (*pluginstore.Catalog, error)
}

// Bindings 抽象插件一次性 6 位绑定码状态机；*extidentity.Bindings 直接满足该端口。
type Bindings interface {
	BindStart(pluginSyncID string) (extidentity.BindChallenge, error)
	Status(pluginSyncID, code string) extidentity.BindStatus
	Confirm(pluginSyncID, code string) (extidentity.Person, error)
	Cancel(pluginSyncID, code string) bool
}

// AccessRequests 抽象程序应用使用 agent 授权弹窗的等待协调器；*extidentity.AccessRequests 直接满足该端口。
type AccessRequests interface {
	Answer(appID string, allow bool, agentSyncIDs []string) (extidentity.AccessDecision, bool)
	Pending(appID string) bool
}

// PluginStore 读取本机已同步到的插件定义，用于存在性、密钥声明与调用权限校验。
type PluginStore interface {
	LookupPlugin(ctx context.Context, syncID string) (*PluginDefinition, bool, error)
}

// BindPersister 在 PLUGIN_BIND_STATUS confirm 成功后把确认的外部账号持久化到插件定义。
type BindPersister interface {
	AddBoundPerson(ctx context.Context, pluginSyncID string, person extidentity.Person) error
}

// PageCaller 是前端插件页面调用工具时进入会话工具闸门的最小端口（由 plugingate 实现）。
type PageCaller interface {
	CallFromPage(ctx context.Context, req PageCallRequest) (*ToolCallResult, error)
}

// EventAcceptor 是固定设备接收远端执行端投递事件的最小端口（由 pluginevents 实现）。
type EventAcceptor interface {
	Accept(ctx context.Context, pluginSyncID string, events []pluginhost.Event) ([]string, error)
}

// AppUpgrader 是 AppHost 的可选升级端口（*apphost.Manager 直接满足），
// 供入站 APP_INSTALL 在目标已安装受管市场应用时就地升级。
type AppUpgrader interface {
	Upgrade(ctx context.Context, appID string, req apphost.UpgradeRequest) (apphost.App, error)
}

// WebAppInstaller 是可选端口（桌面端提供），用于在入站 APP_INSTALL 收到 kind=web 目录或市场包时
// 创建或更新同步网页应用；agentred 不注入此端口，按原样拒绝 kind=web。
type WebAppInstaller interface {
	InstallWebApp(ctx context.Context, dir string, manifest *pluginspec.App) (apphost.App, error)
}

// AppStartedSession 描述一条由程序应用发起过的会话摘要。
type AppStartedSession struct {
	ConversationID string
	Title          string
	AgentSyncID    string
	AgentName      string
	State          string
	CreatedAt      int64
}

// AppSessionLister 是可选端口，列出指定程序应用在本机发起过的会话（按创建时间倒序，最多 50 条）。
type AppSessionLister interface {
	ListAppSessions(ctx context.Context, appID string) ([]AppStartedSession, error)
}

var (
	_ PluginHost     = (*pluginhost.Host)(nil)
	_ AppHost        = (*apphost.Manager)(nil)
	_ AppUpgrader    = (*apphost.Manager)(nil)
	_ Store          = (*pluginstore.Store)(nil)
	_ Bindings       = (*extidentity.Bindings)(nil)
	_ AccessRequests = (*extidentity.AccessRequests)(nil)
)
