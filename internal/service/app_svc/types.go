// Package app_svc 提供桌面端应用域应用服务：单文件网页应用 CRUD（同步、未登录可用）、
// 本机程序应用托管（apphost.Manager）、多设备聚合与远端控制、应用端口转发打开、
// 应用使用 agent 授权弹窗与会话清单、分享客户端以及入站 RPC 端口。
package app_svc

import (
	"context"
	"sync"
	"time"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/pkg/supervise"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/internal/repository/app_repo"
	"github.com/agentre-hub/agentre/internal/repository/port_forward_repo"
	"github.com/agentre-hub/agentre/internal/service/ctl_svc"
	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

const (
	// AppsChangedEvent 是桌面端通过 Wails 事件总线推送给前端的应用变更事件名。
	AppsChangedEvent = "apps:changed"
	// AppAgentAccessRequestEvent 是应用首次请求使用 agent 时触发授权弹窗的 Wails 事件名。
	AppAgentAccessRequestEvent = "apps:agent-access-request"
	// AppEntryOpenedEvent 在浏览器或内嵌框带着票据到达本机入口时推给前端，载荷是那次打开的 OpenID。
	// 它只说明地址打得开，与应用自己加载得快慢无关。
	AppEntryOpenedEvent = "apps:entry-opened"

	// ShareUnavailable* 对应前端 AppShareUnavailableReason。
	ShareUnavailableNotLoggedIn         = "not_logged_in"
	ShareUnavailableDomainNotConfigured = "domain_not_configured"
)

// ── 前端视图 DTO（与 @agentre-hub/agentre-ui/src/apps/types.ts 对齐） ─────────

type AppOriginView struct {
	Type                 string `json:"type"`
	Managed              bool   `json:"managed,omitempty"`
	Directory            string `json:"directory,omitempty"`
	URL                  string `json:"url,omitempty"`
	Ref                  string `json:"ref,omitempty"`
	Commit               string `json:"commit,omitempty"`
	SourceName           string `json:"sourceName,omitempty"`
	OriginConversationID string `json:"originConversationId,omitempty"`
}

type AppAgentOption struct {
	SyncID        string `json:"syncId"`
	Name          string `json:"name"`
	AvatarColor   string `json:"avatarColor,omitempty"`
	AvatarDataURL string `json:"avatarDataUrl,omitempty"`
	IconKey       string `json:"iconKey,omitempty"`
}

type AppAgentAccessView struct {
	Enabled               bool     `json:"enabled"`
	AgentSyncIDs          []string `json:"agentSyncIds"`
	Pending               bool     `json:"pending,omitempty"`
	DeviceUnauthenticated bool     `json:"deviceUnauthenticated,omitempty"`
}

type AppStartedSessionView struct {
	ConversationID string `json:"conversationId"`
	SessionID      int64  `json:"sessionId,omitempty"`
	Title          string `json:"title"`
	AgentName      string `json:"agentName,omitempty"`
	AgentSyncID    string `json:"agentSyncId,omitempty"`
	State          string `json:"state,omitempty"`
	UpdatedAt      int64  `json:"updatedAt,omitempty"`
}

type AppShareView struct {
	Enabled           bool   `json:"enabled"`
	URL               string `json:"url,omitempty"`
	HasPassword       bool   `json:"hasPassword"`
	Expiry            string `json:"expiry"`
	ExpiresAt         int64  `json:"expiresAt,omitempty"`
	OpenCount         int64  `json:"openCount"`
	ContentOutdated   bool   `json:"contentOutdated,omitempty"`
	UnavailableReason string `json:"unavailableReason,omitempty"`
}

// AppPanelView 是 syncwire.AppPanel 的前端形状，字段逐个相同，可以直接转换。
type AppPanelView struct {
	DefaultSlot string   `json:"defaultSlot"`
	Follow      bool     `json:"follow"`
	Permissions []string `json:"permissions,omitempty"`
}

type AppView struct {
	ID                 string                             `json:"id"`
	Name               string                             `json:"name"`
	Description        string                             `json:"description,omitempty"`
	Icon               string                             `json:"icon,omitempty"`
	Version            string                             `json:"version,omitempty"`
	Kind               string                             `json:"kind"`
	State              string                             `json:"state"`
	Reason             string                             `json:"reason,omitempty"`
	ReasonCode         string                             `json:"reasonCode,omitempty"`
	CrashLoopStopped   bool                               `json:"crashLoopStopped,omitempty"`
	DeviceFingerprint  string                             `json:"deviceFingerprint,omitempty"`
	DeviceName         string                             `json:"deviceName,omitempty"`
	DeviceOnline       bool                               `json:"deviceOnline,omitempty"`
	DeviceNeedsUpgrade bool                               `json:"deviceNeedsUpgrade,omitempty"`
	Source             AppOriginView                      `json:"source"`
	Autostart          bool                               `json:"autostart,omitempty"`
	Entry              string                             `json:"entry,omitempty"`
	HTML               string                             `json:"html,omitempty"`
	ConfigFields       []plugin_svc.PluginConfigFieldSpec `json:"configFields,omitempty"`
	Config             map[string]string                  `json:"config,omitempty"`
	SecretsSet         []string                           `json:"secretsSet,omitempty"`
	MissingConfig      []string                           `json:"missingConfig,omitempty"`
	Permissions        []string                           `json:"permissions,omitempty"`
	UsesAgents         bool                               `json:"usesAgents,omitempty"`
	VisitorAware       bool                               `json:"visitorAware,omitempty"`
	Panel              AppPanelView                       `json:"panel"`
	Shareable          bool                               `json:"shareable"`
	AgentAccess        *AppAgentAccessView                `json:"agentAccess,omitempty"`
	Share              *AppShareView                      `json:"share,omitempty"`
	Sessions           []AppStartedSessionView            `json:"sessions,omitempty"`
	UpdatedAt          int64                              `json:"updatedAt,omitempty"`
}

type AppAgentAccessUpdate struct {
	Enabled      bool     `json:"enabled"`
	AgentSyncIDs []string `json:"agentSyncIds"`
}

type AppUpdateInput struct {
	Autostart   *bool                 `json:"autostart,omitempty"`
	Config      map[string]string     `json:"config,omitempty"`
	AgentAccess *AppAgentAccessUpdate `json:"agentAccess,omitempty"`
}

type AppShareUpdateInput struct {
	Enabled                 bool    `json:"enabled"`
	Password                *string `json:"password,omitempty"`
	Expiry                  string  `json:"expiry,omitempty"`
	VisitorRiskAcknowledged bool    `json:"visitorRiskAcknowledged,omitempty"`
}

type AppRegisterDirectoryInput struct {
	Path              string `json:"path"`
	DeviceFingerprint string `json:"deviceFingerprint,omitempty"`
}

type CreateWebAppInput struct {
	SyncID               string `json:"syncId,omitempty"`
	Name                 string `json:"name"`
	Icon                 string `json:"icon,omitempty"`
	HTML                 string `json:"html"`
	OriginConversationID string `json:"originConversationId,omitempty"`
}

type UpdateWebAppInput struct {
	Name *string `json:"name,omitempty"`
	Icon *string `json:"icon,omitempty"`
	HTML *string `json:"html,omitempty"`
}

type InstallMarketAppInput struct {
	AppID             string             `json:"appId,omitempty"`
	Kind              string             `json:"kind,omitempty"`
	Source            pluginstore.Source `json:"source"`
	DeviceFingerprint string             `json:"deviceFingerprint,omitempty"`
	Config            map[string]string  `json:"config,omitempty"`
	Secrets           map[string]string  `json:"secrets,omitempty"`
}

// OpenApp 的用途：两种打开方式的会话不同，地址不能混用。
const (
	// OpenModeEmbed 放进界面里的内嵌框；这台电脑办不到时返回 ErrAppCannotEmbed。
	OpenModeEmbed = "embed"
	// OpenModeBrowser 交给系统浏览器。
	OpenModeBrowser = "browser"
	// OpenModeBrowserLoopback 同上，但用 127.0.0.1，并作废之前没用掉的票据：给显示「找不到服务器」的
	// 浏览器再试一次。
	OpenModeBrowserLoopback = "browser_loopback"
)

type OpenAppResult struct {
	Kind string `json:"kind"`
	// OpenID 标识这一次打开，对应 AppEntryOpenedEvent。
	OpenID    string `json:"openId,omitempty"`
	URL       string `json:"url,omitempty"`
	HTML      string `json:"html,omitempty"`
	MappingID int64  `json:"mappingId,omitempty"`
	Path      string `json:"path,omitempty"`
	IsRemote  bool   `json:"isRemote,omitempty"`
}

type AppAgentAccessPrompt struct {
	AppID             string `json:"appId"`
	AppName           string `json:"appName"`
	DeviceFingerprint string `json:"deviceFingerprint,omitempty"`
}

// ── 窄端口（DIP） ────────────────────────────────────────────────────────────

type SessionLookupPort interface {
	FindByConversationID(ctx context.Context, conversationID string) (*chat_entity.Session, error)
}

type AgentLookupPort interface {
	List(ctx context.Context) ([]*agent_entity.Agent, error)
}

type DeviceFactsPort interface {
	List(ctx context.Context) ([]*device_facts_svc.DeviceFactsView, error)
}

type RemoteDeviceSummary struct {
	ID                int64
	Name              string
	DaemonFingerprint devicefp.Carrier
	Online            bool
	LeftAccount       bool
	// RevokesOnRemove 为 true 表示仅局域网手动配对、不归属账号收编的 agentred。
	RevokesOnRemove bool
}

type RemoteDevicesPort interface {
	DeviceFingerprint() (devicefp.Carrier, error)
	List(ctx context.Context) ([]*RemoteDeviceSummary, error)
}

type AccountDeviceSummary struct {
	Fingerprint  devicefp.Carrier
	Name         string
	Kind         string
	Online       bool
	IsThisDevice bool
}

type AccountDevicesPort interface {
	ListDevices(ctx context.Context) ([]AccountDeviceSummary, error)
}

type SyncNotifier interface {
	NotifyCreate(ctx context.Context, kind string, localID int64, meta syncmeta_entity.SyncMeta)
	NotifyUpdate(ctx context.Context, kind string, localID int64, meta syncmeta_entity.SyncMeta)
	NotifyDelete(ctx context.Context, kind string, localID int64, meta syncmeta_entity.SyncMeta)
	NotifyConfigChanged(kinds ...string)
}

// EventPublisher 抽象插件事件发布口（*pluginevents.Publisher 直接满足）。
type EventPublisher interface {
	Publish(ev pluginevents.Event)
}

// AppForward 指名要在这台电脑上开入口的程序应用。
type AppForward struct {
	AppID             string
	DeviceFingerprint string
	// Local 表示应用就在这台电脑上。
	Local bool
	// RemoteDeviceID 是配对设备的编号，0 表示那台设备只能经账号中继到达。
	RemoteDeviceID int64
	MappingID      int64
	Path           string
	// Embedded 与 Loopback 见 OpenMode*。
	Embedded bool
	Loopback bool
	// SameProcess 报告应用是不是还在打开时的那个进程里；远端应用不知道，为 nil。
	SameProcess func() bool
}

// AppEntry 是开出来的入口：带一次性票据的地址，与标识这次打开的 OpenID。
type AppEntry struct {
	URL    string
	OpenID string
}

// AppForwarder 管理应用在这台电脑上的入口。CloseApp 关掉入口并让已有的会话失效，没开过就什么也不做。
type AppForwarder interface {
	OpenApp(ctx context.Context, forward AppForward) (AppEntry, error)
	CloseApp(deviceFingerprint, appID string)
}

// Deps 注入构造 Service 所需的全部端口与运行参数。
type Deps struct {
	WebApps        app_repo.WebAppRepo
	DeviceApps     app_repo.DeviceAppRepo
	AppSessions    app_repo.AppSessionRepo
	PortForwards   port_forward_repo.PortForwardRepo
	Sessions       SessionLookupPort
	Agents         AgentLookupPort
	Keychain       keychain.Keychain
	Store          *pluginstore.Store
	Identity       apphost.IdentityIssuer
	Access         *extidentity.AccessRequests
	Dialer         pluginrpc.Dialer
	DeviceFacts    DeviceFactsPort
	RemoteDevices  RemoteDevicesPort
	AccountDevices AccountDevicesPort
	ShareClient    server_svc.AppShareClient
	Events         EventPublisher
	SyncNotify     SyncNotifier

	Forwarder        AppForwarder
	EmitChanged      func()
	EmitAccessPrompt func(AppAgentAccessPrompt)
	OnFactsChanged   func()

	DataDir                string
	AgrctlDir              string
	Hostname               func() (string, error)
	Now                    func() time.Time
	StartTimeout           time.Duration
	ProbeInterval          time.Duration
	Clock                  supervise.Clock
	Backoff                func(attempt int) time.Duration
	AccountDevicesCacheTTL time.Duration
	AccountDevicesTimeout  time.Duration
}

// ── 服务接口与单例注册 ──────────────────────────────────────────────────────

type AppSvc interface {
	Start(ctx context.Context)
	Close(ctx context.Context) error
	SetEmitter(emit func())
	SetAccessPromptEmitter(emit func(AppAgentAccessPrompt))
	SetAppForwarder(forwarder AppForwarder)
	SetEventPublisher(pub EventPublisher)
	OnSyncApplied(ctx context.Context, kinds []string)

	DeviceFactsApps(ctx context.Context) []syncwire.DeviceApp
	InboundAppPort() wireinbound.AppPort
	InboundSetSecrets(ctx context.Context, req *agentrewire.PluginSetSecretsRequest) (*agentrewire.PluginSetSecretsResponse, error)
	CtlAppGateway() ctl_svc.AppGateway
	StoreKeysInUse(ctx context.Context) (map[string]struct{}, error)
	// RunningApp 交出本机应用此刻的进程、端口与访问凭据，只供端口转发写入请求头；结果不能返回给前端。
	RunningApp(appID string) (apphost.RunningApp, bool)
	// ServeLocalForward 让 conn 能打开这台电脑上的端口转发映射。只能交给桌面端自己的应用入口。
	ServeLocalForward(conn *protorpc.Conn)

	// 专用身份宿主端口消费的方法。
	GetAppGrant(appID string) (extidentity.AppGrant, bool)
	AppDisplayName(appID string) string
	RequestAppAccess(ctx context.Context, appID string) error
	PendingAgentAccessRequests(ctx context.Context) []AppAgentAccessPrompt

	ListApps(ctx context.Context) ([]AppView, error)
	GetApp(ctx context.Context, id, deviceFingerprint string) (*AppView, error)
	ListDevices(ctx context.Context) ([]plugin_svc.PluginDeviceOption, error)
	DeviceKind(ctx context.Context, deviceFingerprint string) string
	ListAgents(ctx context.Context) ([]AppAgentOption, error)

	CreateWebApp(ctx context.Context, input CreateWebAppInput) (*AppView, error)
	UpdateWebApp(ctx context.Context, syncID string, input UpdateWebAppInput) (*AppView, error)
	DeleteWebApp(ctx context.Context, syncID string) error

	RegisterDirectoryApp(ctx context.Context, input AppRegisterDirectoryInput) (*AppView, error)
	InstallFromMarket(ctx context.Context, input InstallMarketAppInput) (*AppView, error)
	UpgradeApp(ctx context.Context, appID string, src pluginstore.Source) (*AppView, error)

	ControlApp(ctx context.Context, id, deviceFingerprint, action string) (*AppView, error)
	DeleteApp(ctx context.Context, id, deviceFingerprint string) error
	UpdateApp(ctx context.Context, id, deviceFingerprint string, input AppUpdateInput) (*AppView, error)
	SetAppSecrets(ctx context.Context, id, deviceFingerprint string, secrets map[string]string, remove []string) error
	GetAppLog(ctx context.Context, id, deviceFingerprint string) (string, error)
	AnswerAgentAccess(ctx context.Context, id, deviceFingerprint string, allow bool, agentSyncIDs []string) (*AppView, error)
	ListAppSessions(ctx context.Context, appID, deviceFingerprint string) ([]AppStartedSessionView, error)
	OpenApp(ctx context.Context, id, deviceFingerprint, mode string) (*OpenAppResult, error)

	GetAppShare(ctx context.Context, id, deviceFingerprint string) (*AppShareView, error)
	UpdateAppShare(ctx context.Context, id, deviceFingerprint string, input AppShareUpdateInput) (*AppShareView, error)
	RotateAppShare(ctx context.Context, id, deviceFingerprint string) (*AppShareView, error)
	RefreshWebAppShare(ctx context.Context, id string) (*AppShareView, error)
}

var (
	defaultMu  sync.RWMutex
	defaultSvc AppSvc
)

func App() AppSvc {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	return defaultSvc
}

func RegisterApp(s AppSvc) {
	defaultMu.Lock()
	defaultSvc = s
	defaultMu.Unlock()
}
