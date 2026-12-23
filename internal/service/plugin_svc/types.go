// Package plugin_svc 提供桌面端插件域应用服务：插件定义持久化与宿主收敛、
// 市场来源与目录缓存、每日更新检查、钥匙串密钥管理、OAuth 回环中转、
// 会话工具闸门与 TurnMCPProvider 接线、事件发布/接收以及入站 RPC 端口。
package plugin_svc

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo"
	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/pluginspec/bundled"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

const (
	// PluginsChangedEvent 是桌面端通过 Wails 事件总线推送给前端的唯一插件变更事件名。
	PluginsChangedEvent = "plugins:changed"
	// OfficialSourceSyncID 是内置官方来源的固定标识，不可删除。
	OfficialSourceSyncID = "official"
	// DefaultOfficialSourceURL 是内置官方插件与市场来源的默认地址。
	DefaultOfficialSourceURL = pluginspec.OfficialSourceURL
)

// ── 前端视图 DTO（与 @agentre-hub/agentre-ui/src/plugins/types.ts 对齐） ──────

type PluginConfigHeaderSpec struct {
	Name   string `json:"name"`
	Prefix string `json:"prefix,omitempty"`
}

type PluginConfigFieldSpec struct {
	Key         string                  `json:"key"`
	Title       string                  `json:"title"`
	Description string                  `json:"description,omitempty"`
	Type        string                  `json:"type"`
	Options     []string                `json:"options,omitempty"`
	Secret      bool                    `json:"secret,omitempty"`
	Required    bool                    `json:"required,omitempty"`
	Default     string                  `json:"default,omitempty"`
	Header      *PluginConfigHeaderSpec `json:"header,omitempty"`
}

type PluginServerSummary struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	URL     string   `json:"url,omitempty"`
}

type PluginUIClaimView struct {
	Placement string `json:"placement"`
	Name      string `json:"name"`
}

type PluginManifestUIView struct {
	API                   int                 `json:"api"`
	Supported             bool                `json:"supported"`
	Claims                []PluginUIClaimView `json:"claims,omitempty"`
	Actions               []string            `json:"actions,omitempty"`
	Domains               []string            `json:"domains,omitempty"`
	UnsupportedPlacements []string            `json:"unsupportedPlacements,omitempty"`
}

type PluginClaimConflictView struct {
	SyncID string              `json:"syncId"`
	Name   string              `json:"name"`
	Claims []PluginUIClaimView `json:"claims"`
}

type PluginSurfaceView struct {
	SyncID    string              `json:"syncId"`
	Key       string              `json:"key"`
	Version   string              `json:"version"`
	EntryHash string              `json:"entryHash"`
	Claims    []PluginUIClaimView `json:"claims"`
	Actions   []string            `json:"actions,omitempty"`
	Domains   []string            `json:"domains,omitempty"`
	Assets    map[string]string   `json:"assets,omitempty"`
	Config    map[string]string   `json:"config,omitempty"`
	LocalOnly bool                `json:"localOnly,omitempty"`
}

type PluginManifestView struct {
	DisplayName string                  `json:"displayName,omitempty"`
	Icon        string                  `json:"icon,omitempty"`
	Publisher   string                  `json:"publisher,omitempty"`
	Categories  []string                `json:"categories,omitempty"`
	Placement   string                  `json:"placement,omitempty"`
	Permissions []string                `json:"permissions,omitempty"`
	Domains     []string                `json:"domains,omitempty"`
	Config      []PluginConfigFieldSpec `json:"config,omitempty"`
	Events      []string                `json:"events,omitempty"`
	EventBody   bool                    `json:"eventBody,omitempty"`
	Callbacks   []string                `json:"callbacks,omitempty"`
	Servers     []PluginServerSummary   `json:"servers,omitempty"`
	Skills      []string                `json:"skills,omitempty"`
	OAuth       bool                    `json:"oauth,omitempty"`
	Homepage    string                  `json:"homepage,omitempty"`
	BotHandle   string                  `json:"botHandle,omitempty"`
	UI          *PluginManifestUIView   `json:"ui,omitempty"`
}

type PluginOriginView struct {
	Type         string `json:"type"`
	URL          string `json:"url,omitempty"`
	Ref          string `json:"ref,omitempty"`
	Commit       string `json:"commit,omitempty"`
	Path         string `json:"path,omitempty"`
	Archive      string `json:"archive,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
	SourceSyncID string `json:"sourceSyncId,omitempty"`
	SourceName   string `json:"sourceName,omitempty"`
	LocalOnly    bool   `json:"localOnly,omitempty"`
	Official     bool   `json:"official,omitempty"`
}

type PluginToolView struct {
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	ReadOnly    bool   `json:"readOnly,omitempty"`
	Hidden      bool   `json:"hidden,omitempty"`
	HoldOpen    bool   `json:"holdOpen,omitempty"`
}

type PluginDeviceStateView struct {
	Fingerprint    string           `json:"fingerprint"`
	Name           string           `json:"name"`
	Kind           string           `json:"kind,omitempty"`
	Online         bool             `json:"online"`
	State          string           `json:"state"`
	Reason         string           `json:"reason,omitempty"`
	ReasonCode     string           `json:"reasonCode,omitempty"`
	MissingConfig  []string         `json:"missingConfig,omitempty"`
	MissingCommand string           `json:"missingCommand,omitempty"`
	SecretsSet     []string         `json:"secretsSet,omitempty"`
	Account        string           `json:"account,omitempty"`
	Version        string           `json:"version,omitempty"`
	Tools          []PluginToolView `json:"tools,omitempty"`
	NeedsUpgrade   bool             `json:"needsUpgrade,omitempty"`
}

type PluginBoundPersonView struct {
	ExternalID string `json:"externalId"`
	Name       string `json:"name"`
	BoundAt    int64  `json:"boundAt"`
}

type PluginLinkCapabilitiesView struct {
	Reply   bool `json:"reply"`
	Approve bool `json:"approve"`
	Create  bool `json:"create"`
}

type PluginLinkView struct {
	Events             map[string]bool            `json:"events"`
	IncludeBody        bool                       `json:"includeBody"`
	Can                PluginLinkCapabilitiesView `json:"can"`
	CreateAgentSyncIDs []string                   `json:"createAgentSyncIds"`
	DefaultAgentSyncID string                     `json:"defaultAgentSyncId,omitempty"`
	People             []PluginBoundPersonView    `json:"people"`
}

type PluginPlacementView struct {
	Mode              string `json:"mode"`
	DeviceFingerprint string `json:"deviceFingerprint,omitempty"`
}

type PluginUpdateDiffChange struct {
	Kind   string `json:"kind"`
	Action string `json:"action"`
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
}

type PluginUpdateAvailableView struct {
	Version      string                    `json:"version"`
	Commit       string                    `json:"commit,omitempty"`
	ConfirmToken string                    `json:"confirmToken,omitempty"`
	Changes      []PluginUpdateDiffChange  `json:"changes"`
	Conflicts    []PluginClaimConflictView `json:"conflicts,omitempty"`
}

type PluginView struct {
	SyncID      string `json:"syncId"`
	Key         string `json:"key"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
	Enabled     bool   `json:"enabled"`
	LocalOnly   bool   `json:"localOnly,omitempty"`
	// DeviceOnlyReason 是账号 server 装不了它、因而只在这台设备上使用的原因码；可以重试。
	DeviceOnlyReason string `json:"deviceOnlyReason,omitempty"`
	// HeldBy 是接管着同样内容、使它停用的插件的名字。
	HeldBy               []string                   `json:"heldBy,omitempty"`
	Source               PluginOriginView           `json:"source"`
	Manifest             PluginManifestView         `json:"manifest"`
	Config               map[string]string          `json:"config"`
	Placement            PluginPlacementView        `json:"placement"`
	ToolModes            map[string]string          `json:"toolModes"`
	AgentSyncIDs         []string                   `json:"agentSyncIds"`
	AutoGrant            bool                       `json:"autoGrant"`
	ExcludedAgentSyncIDs []string                   `json:"excludedAgentSyncIds"`
	Link                 *PluginLinkView            `json:"link,omitempty"`
	Devices              []PluginDeviceStateView    `json:"devices"`
	UpdateAvailable      *PluginUpdateAvailableView `json:"updateAvailable,omitempty"`
	UpdatedAt            int64                      `json:"updatedAt,omitempty"`
}

type PluginDeviceOption struct {
	Fingerprint  string `json:"fingerprint"`
	Name         string `json:"name"`
	Kind         string `json:"kind,omitempty"`
	Online       bool   `json:"online"`
	IsCurrent    bool   `json:"isCurrent,omitempty"`
	NeedsUpgrade bool   `json:"needsUpgrade,omitempty"`
}

type PluginAgentOption struct {
	SyncID           string `json:"syncId"`
	Name             string `json:"name"`
	AvatarColor      string `json:"avatarColor,omitempty"`
	AvatarDataUrl    string `json:"avatarDataUrl,omitempty"`
	IconKey          string `json:"iconKey,omitempty"`
	BackendSupported bool   `json:"backendSupported"`
	BackendName      string `json:"backendName,omitempty"`
}

type MarketSourceView struct {
	SyncID    string `json:"syncId"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	Ref       string `json:"ref,omitempty"`
	Official  bool   `json:"official,omitempty"`
	Error     string `json:"error,omitempty"`
	ErrorCode string `json:"errorCode,omitempty"`
	FetchedAt int64  `json:"fetchedAt,omitempty"`
	Stale     bool   `json:"stale,omitempty"`
}

type MarketCatalogItemView struct {
	ID                 string                     `json:"id"`
	Kind               string                     `json:"kind"`
	Key                string                     `json:"key"`
	Name               string                     `json:"name"`
	Version            string                     `json:"version"`
	Description        string                     `json:"description"`
	Icon               string                     `json:"icon,omitempty"`
	Publisher          string                     `json:"publisher,omitempty"`
	Categories         []string                   `json:"categories"`
	SourceSyncID       string                     `json:"sourceSyncId"`
	SourceName         string                     `json:"sourceName"`
	Official           bool                       `json:"official"`
	Homepage           string                     `json:"homepage,omitempty"`
	RunsSummary        string                     `json:"runsSummary,omitempty"`
	RunsSubprocess     bool                       `json:"runsSubprocess,omitempty"`
	UsesAgents         bool                       `json:"usesAgents,omitempty"`
	NeedsConfigSummary string                     `json:"needsConfigSummary,omitempty"`
	Permissions        []string                   `json:"permissions"`
	Domains            []string                   `json:"domains,omitempty"`
	Callbacks          []string                   `json:"callbacks,omitempty"`
	Events             []string                   `json:"events,omitempty"`
	Tools              []PluginToolView           `json:"tools,omitempty"`
	PlacementRequired  string                     `json:"placementRequired,omitempty"`
	AppKind            string                     `json:"appKind,omitempty"`
	InstalledSyncID    string                     `json:"installedSyncId,omitempty"`
	InstalledVersion   string                     `json:"installedVersion,omitempty"`
	UpdateAvailable    *PluginUpdateAvailableView `json:"updateAvailable,omitempty"`
	UI                 *PluginManifestUIView      `json:"ui,omitempty"`
	Conflicts          []PluginClaimConflictView  `json:"conflicts,omitempty"`
	SourceSpec         PluginOriginView           `json:"sourceSpec"`
}

type MarketCatalogResult struct {
	Items       []MarketCatalogItemView `json:"items"`
	FetchedAt   int64                   `json:"fetchedAt,omitempty"`
	Stale       bool                    `json:"stale,omitempty"`
	Error       string                  `json:"error,omitempty"`
	ErrorCode   string                  `json:"errorCode,omitempty"`
	OfflineOnly bool                    `json:"offlineOnly,omitempty"`
}

type AddPluginInput struct {
	Type    string            `json:"type"`
	Name    string            `json:"name,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Command string            `json:"command,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Ref     string            `json:"ref,omitempty"`
	// Commit 是预览时看到的提交；给出时装的就是它，不再取 Ref 的最新。
	Commit         string               `json:"commit,omitempty"`
	Path           string               `json:"path,omitempty"`
	Placement      *PluginPlacementView `json:"placement,omitempty"`
	ReplaceSyncIDs []string             `json:"replaceSyncIds,omitempty"`
}

type InspectPluginSourceInput struct {
	Type string `json:"type"`
	URL  string `json:"url,omitempty"`
	Ref  string `json:"ref,omitempty"`
	Path string `json:"path,omitempty"`
}

type PluginInspectPreview struct {
	Key               string                    `json:"key"`
	Name              string                    `json:"name"`
	Version           string                    `json:"version"`
	Commit            string                    `json:"commit,omitempty"`
	Description       string                    `json:"description,omitempty"`
	Publisher         string                    `json:"publisher,omitempty"`
	Official          bool                      `json:"official,omitempty"`
	RunsSummary       string                    `json:"runsSummary,omitempty"`
	RunsSubprocess    bool                      `json:"runsSubprocess,omitempty"`
	NeedsConfig       []string                  `json:"needsConfig"`
	Permissions       []string                  `json:"permissions"`
	Domains           []string                  `json:"domains,omitempty"`
	Callbacks         []string                  `json:"callbacks,omitempty"`
	Events            []string                  `json:"events,omitempty"`
	PlacementRequired string                    `json:"placementRequired,omitempty"`
	UI                *PluginManifestUIView     `json:"ui,omitempty"`
	Conflicts         []PluginClaimConflictView `json:"conflicts,omitempty"`
	Source            PluginOriginView          `json:"source"`
}

type InstallMarketInput struct {
	Item              MarketCatalogItemView `json:"item"`
	DeviceFingerprint string                `json:"deviceFingerprint,omitempty"`
	ReplaceSyncIDs    []string              `json:"replaceSyncIds,omitempty"`
}

type InstallMarketResult struct {
	SyncID string `json:"syncId,omitempty"`
	AppID  string `json:"appId,omitempty"`
}

type PluginUpdatePreview struct {
	HasUpdate    bool                      `json:"hasUpdate"`
	Version      string                    `json:"version,omitempty"`
	Commit       string                    `json:"commit,omitempty"`
	ConfirmToken string                    `json:"confirmToken,omitempty"`
	Changes      []PluginUpdateDiffChange  `json:"changes,omitempty"`
	Conflicts    []PluginClaimConflictView `json:"conflicts,omitempty"`
}

type PluginPatchInput struct {
	Enabled              *bool                `json:"enabled,omitempty"`
	Config               map[string]string    `json:"config,omitempty"`
	Placement            *PluginPlacementView `json:"placement,omitempty"`
	ToolModes            map[string]string    `json:"toolModes,omitempty"`
	AgentSyncIDs         *[]string            `json:"agentSyncIds,omitempty"`
	AutoGrant            *bool                `json:"autoGrant,omitempty"`
	ExcludedAgentSyncIDs *[]string            `json:"excludedAgentSyncIds,omitempty"`
	Link                 *PluginLinkView      `json:"link,omitempty"`
	ReplaceSyncIDs       []string             `json:"replaceSyncIds,omitempty"`
}

// changesSettings 报告补丁里除启停之外有没有要改的设置。
func (p PluginPatchInput) changesSettings() bool {
	return p.Config != nil || p.Placement != nil || p.ToolModes != nil || p.AgentSyncIDs != nil ||
		p.AutoGrant != nil || p.ExcludedAgentSyncIDs != nil || p.Link != nil
}

type SetPluginSecretsInput struct {
	Secrets            map[string]string `json:"secrets,omitempty"`
	Remove             []string          `json:"remove,omitempty"`
	DeviceFingerprints []string          `json:"deviceFingerprints"`
}

type PluginOAuthStartResult struct {
	AuthorizeURL string `json:"authorizeUrl,omitempty"`
	State        string `json:"state,omitempty"`
	ExpiresAt    int64  `json:"expiresAt,omitempty"`
}

type PluginBindStartResult struct {
	Code      string `json:"code"`
	ExpiresAt int64  `json:"expiresAt"`
	BotHandle string `json:"botHandle,omitempty"`
}

type PluginBindStatusResult struct {
	State      string `json:"state"`
	ExternalID string `json:"externalId,omitempty"`
	Name       string `json:"name,omitempty"`
}

type AddSourceInput struct {
	Name string `json:"name,omitempty"`
	URL  string `json:"url"`
	Ref  string `json:"ref,omitempty"`
}

type CallPluginPageInput struct {
	ConversationID    string          `json:"conversationId"`
	PluginSyncID      string          `json:"pluginSyncId,omitempty"`
	CallID            string          `json:"callId"`
	Tool              string          `json:"tool"`
	Arguments         json.RawMessage `json:"arguments,omitempty"`
	DeviceFingerprint string          `json:"deviceFingerprint,omitempty"`
}

type CallPluginPageResult struct {
	ResultJSON json.RawMessage `json:"resultJson,omitempty"`
	IsError    bool            `json:"isError,omitempty"`
}

// ── 外部窄端口（DIP：服务层只依赖接口，单测全部可替） ────────────────────────

// SessionRepoPort 是 plugin_svc 对 chat_repo.SessionRepo 的窄视图。
type SessionRepoPort interface {
	Find(ctx context.Context, id int64) (*chat_entity.Session, error)
	FindByConversationID(ctx context.Context, conversationID string) (*chat_entity.Session, error)
}

// MessageRepoPort 是 plugin_svc 对 transcript_repo.MessageRepo 的窄视图。
type MessageRepoPort interface {
	List(ctx context.Context, sessionID int64) ([]*transcript_entity.Message, error)
}

// ChatPort 是 plugin_svc 对 chat_svc 的审批与转录块写入窄接口。
type ChatPort interface {
	RequestPluginApproval(ctx context.Context, sessionID int64, req agenttool.PluginApprovalRequest) (agenttool.Decision, error)
	AppendPluginPage(ctx context.Context, sessionID int64, page blocks.PluginPageBlock) error
	AppendPluginNotice(ctx context.Context, sessionID int64, notice blocks.PluginNoticeBlock) error
}

// DeviceFactsPort 是 plugin_svc 对 device_facts_svc 的只读视图。
type DeviceFactsPort interface {
	List(ctx context.Context) ([]*device_facts_svc.DeviceFactsView, error)
}

// RemoteDeviceSummary 屏蔽 remote_device_svc 具体 DTO 耦合，便于单测构造设备列表。
type RemoteDeviceSummary struct {
	ID                int64
	Name              string
	DaemonFingerprint devicefp.Carrier
	Online            bool
	RevokesOnRemove   bool
	LeftAccount       bool
	LastError         string
}

// RemoteDevicesPort 是 plugin_svc 对 remote_device_svc 的窄视图。
type RemoteDevicesPort interface {
	DeviceFingerprint() (devicefp.Carrier, error)
	List(ctx context.Context) ([]*RemoteDeviceSummary, error)
}

// SyncNotifier 屏蔽 sync_svc 包级通知函数，便于单测断言本地同步与 local_only 隔离。
type SyncNotifier interface {
	NotifyCreate(ctx context.Context, kind string, localID int64, meta syncmeta_entity.SyncMeta)
	NotifyUpdate(ctx context.Context, kind string, localID int64, meta syncmeta_entity.SyncMeta)
	NotifyDelete(ctx context.Context, kind string, localID int64, meta syncmeta_entity.SyncMeta)
	NotifyConfigChanged(kinds ...string)
}

// AccountDeviceSummary 是账号服务端返回的同账号设备摘要（含中继在线态）。
type AccountDeviceSummary struct {
	Fingerprint  devicefp.Carrier
	Name         string
	Kind         string
	Online       bool
	IsThisDevice bool
}

// AccountDevicesPort 抽象账号服务端设备列表（server_svc.ListDevices），避免 plugin_svc 反向依赖 server_svc。
type AccountDevicesPort interface {
	ListDevices(ctx context.Context) ([]AccountDeviceSummary, error)
}

// Deps 注入构造 Service 所需的全部端口与运行参数。
type Deps struct {
	Plugins plugin_repo.PluginRepo
	Sources plugin_repo.PluginSourceRepo
	// Bundled 是随程序附带的插件，Preinstalls 记录其中哪些已经在这台设备上预装过。
	Bundled        []bundled.Plugin
	Preinstalls    plugin_repo.PreinstallRepo
	Agents         agent_repo.AgentRepo
	Sessions       SessionRepoPort
	Messages       MessageRepoPort
	Tx             TxRunner
	Keychain       keychain.Keychain
	Store          *pluginstore.Store
	Host           *pluginhost.Host
	Identity       pluginhost.IdentityIssuer
	Bindings       *extidentity.Bindings
	Dialer         pluginrpc.Dialer
	DeviceFacts    DeviceFactsPort
	RemoteDevices  RemoteDevicesPort
	AccountDevices AccountDevicesPort
	// AccountPlugins 与 AccountSync 一起给出或一起省略；省略时一律在本机管理。
	AccountPlugins          AccountPluginsPort
	AccountSync             AccountSyncPort
	Chat                    ChatPort
	PendingStillOpen        func(conversationID, requestID string) bool
	ConsoleURL              func(ctx context.Context) string
	SessionOrigin           func(ctx context.Context, conversationID string) *pluginevents.Origin
	AgentBackendType        func(ctx context.Context, a *agent_entity.Agent) string
	ExtraStoreKeysInUse     func(ctx context.Context) (map[string]struct{}, error)
	OnNotified              func(pluginSyncID, conversationID string)
	Hostname                func() (string, error)
	SyncNotify              SyncNotifier
	DataDir                 string
	OfficialSourceURL       string
	EmitChanged             func()
	OnFactsChanged          func()
	Now                     func() time.Time
	WaitSettledTimeout      time.Duration
	UpdateCheckInterval     time.Duration
	InitialUpdateCheckDelay time.Duration
	OAuthTimeout            time.Duration
	AccountDevicesCacheTTL  time.Duration
	AccountDevicesTimeout   time.Duration
	FetchRetryBase          time.Duration
}

// ── 服务接口与单例注册 ──────────────────────────────────────────────────────

// PluginSvc 是桌面端插件应用服务的对外契约。
type PluginSvc interface {
	Start(ctx context.Context)
	Close(ctx context.Context) error
	SetEmitter(emit func())
	RegisterChatPort(chat ChatPort)
	SetGatewayBaseURL(baseURL string)
	MCPHandler() http.Handler
	ShouldPublishSessionEvents(ctx context.Context, sess *chat_entity.Session) bool
	PublishSessionEvent(ctx context.Context, sess *chat_entity.Session, ev pluginevents.Event)
	NotePluginTurn(conversationID, pluginSyncID, externalID string) func()
	OnSyncApplied(ctx context.Context, kinds []string)
	OnAccountLogin(ctx context.Context, accountID string)
	OnAccountLogout(ctx context.Context)
	OnAccountCaughtUp(ctx context.Context, accountID int64)
	DeviceFactsPlugins(ctx context.Context) []syncwire.DevicePlugin
	InboundPluginPort() wireinbound.PluginPort
	Publisher() *pluginevents.Publisher
	Inbox() *pluginevents.Inbox
	Gate() *plugingate.Gate

	ListPlugins(ctx context.Context) ([]PluginView, error)
	GetPlugin(ctx context.Context, syncID string) (*PluginView, error)
	ListDevices(ctx context.Context) ([]PluginDeviceOption, error)
	ListAgents(ctx context.Context) ([]PluginAgentOption, error)

	InspectPluginSource(ctx context.Context, req InspectPluginSourceInput) (*PluginInspectPreview, error)
	AddPlugin(ctx context.Context, req AddPluginInput) (*PluginView, error)
	InstallFromMarket(ctx context.Context, req InstallMarketInput) (*InstallMarketResult, error)
	PreviewUpdate(ctx context.Context, syncID string) (*PluginUpdatePreview, error)
	UpdatePlugin(ctx context.Context, syncID, confirmToken string, replaceSyncIDs ...string) (*PluginView, error)
	UninstallPlugin(ctx context.Context, syncID string) error
	RetryAccountInstall(ctx context.Context, syncID string) (*PluginView, error)
	PatchPlugin(ctx context.Context, syncID string, patch PluginPatchInput) (*PluginView, error)
	ListEffectiveSurfaces(ctx context.Context) ([]PluginSurfaceView, error)
	ReadPluginUIFile(ctx context.Context, pluginKey, sha256Hex string) ([]byte, error)

	SetSecrets(ctx context.Context, syncID string, req SetPluginSecretsInput) error
	StartOAuth(ctx context.Context, syncID, deviceFingerprint string) (*PluginOAuthStartResult, error)
	LogoutOAuth(ctx context.Context, syncID, deviceFingerprint string) error
	RetryDevice(ctx context.Context, syncID, deviceFingerprint string) error
	GetDeviceLog(ctx context.Context, syncID, deviceFingerprint string) (string, error)

	StartBind(ctx context.Context, syncID string) (*PluginBindStartResult, error)
	PollBindStatus(ctx context.Context, syncID, code string, confirm, cancel bool) (*PluginBindStatusResult, error)
	UnbindPerson(ctx context.Context, syncID, externalID string) error

	ListSources(ctx context.Context) ([]MarketSourceView, error)
	AddSource(ctx context.Context, req AddSourceInput) (*MarketSourceView, error)
	RemoveSource(ctx context.Context, syncID string) error
	GetCatalog(ctx context.Context, refresh bool) (*MarketCatalogResult, error)
	GetCatalogItem(ctx context.Context, id string) (*MarketCatalogItemView, error)
	CheckUpdates(ctx context.Context)

	CallPluginPage(ctx context.Context, req CallPluginPageInput) (*CallPluginPageResult, error)
	AttachPluginCallPage() string
	OpenPluginCall(in OpenPluginCallInput, emit func(event string, payload PluginCallEvent)) (*OpenPluginCallResult, error)
	SendPluginCall(callID string, msg plugingate.CallMessage) error
	AckPluginCall(callID string, seq int64)
	CancelPluginCall(callID string, uiClosed bool)
}

var (
	defaultMu     sync.RWMutex
	defaultPlugin PluginSvc
)

// Plugin 返回当前注册的插件服务单例；未装配时返回 nil。
func Plugin() PluginSvc {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	return defaultPlugin
}

// RegisterPlugin 注入插件服务单例。
func RegisterPlugin(impl PluginSvc) {
	defaultMu.Lock()
	defaultPlugin = impl
	defaultMu.Unlock()
}

// Default 与 SetDefault 为 bootstrap 提供同口径别名。
func Default() PluginSvc        { return Plugin() }
func SetDefault(impl PluginSvc) { RegisterPlugin(impl) }
