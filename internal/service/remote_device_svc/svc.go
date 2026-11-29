package remote_device_svc

import (
	"context"

	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

//go:generate mockgen -source svc.go -destination mock_remote_device_svc/mock_svc.go

// ProviderSummary describes a single LLM provider configured on a remote daemon.
// Populated from health.ping responses; wire types are translated at the watcher layer.
// 非敏感：只含稳定 key + 展示名 + 类型 + 默认模型 key + 模型摘要，绝不含凭证。
type ProviderSummary struct {
	Key             string         `json:"key"`
	Name            string         `json:"name"`
	Type            string         `json:"type"`
	DefaultModelKey string         `json:"defaultModelKey,omitempty"`
	Models          []ModelSummary `json:"models,omitempty"`
}

// ModelSummary 是 daemon 目录里一条模型的非敏感摘要（task 6 多模型）。
type ModelSummary struct {
	Key     string `json:"key"`
	ModelID string `json:"modelId"`
	Name    string `json:"name,omitempty"`
	Enabled bool   `json:"enabled"`
}

// AddRequest 是 Add 的入参。DisplayName 可空，svc 自动派生。
type AddRequest struct {
	URL         string `json:"url"`
	PairingCode string `json:"pairingCode"`
	DisplayName string `json:"displayName,omitempty"`
	TLSMode     string `json:"tlsMode"`
	TLSCertPEM  string `json:"tlsCertPEM,omitempty"`
}

// DeviceView 返回给前端的视图（不含 keychain 秘密）。
type DeviceView struct {
	ID                int64            `json:"id"`
	Name              string           `json:"name"`
	URL               string           `json:"url"`
	DaemonFingerprint devicefp.Carrier `json:"daemonFingerprint"`
	InstanceUUID      string           `json:"instanceUUID"`
	TLSMode           string           `json:"tlsMode"`
	TLSCertPEM        string           `json:"tlsCertPEM,omitempty"`
	PairedAt          int64            `json:"pairedAt"`
	LastSeenAt        int64            `json:"lastSeenAt"`
	LastError         string           `json:"lastError"`
	Online            bool             `json:"online"`
	// SupportsLLMModelTarget 说明这台 daemon 是否公布 llm-model-target-v1 能力位
	// （决策 11）：不支持时远端 Picker 必须禁用 fixed-model，避免旧 daemon 静默降级。
	// 来自 watcher 最近一次 health.ping 的能力位,进程内缓存,不落库。
	SupportsLLMModelTarget bool `json:"supportsLLMModelTarget,omitempty"`
	// DaemonVersion / DaemonCommit 是远端 agentred 自报的构建标识,来自 watcher 最近
	// 一次 health.ping(与能力位同一条路:进程内缓存,不落库 —— 它描述的是当前那个
	// daemon 进程,机器换了版本下一次心跳就覆盖)。
	//
	// 两者分开而不是一个展示串(决策 4):版本号要能比较,短 commit 为空才是「非发布
	// 构建」的判据(决策 5) —— 未注入版本的构建自称 1.0.0,比任何 0.x 正式版都「新」,
	// 缺了这道闸就会把本地构建的机器判成最新、把正式版判成过期。
	DaemonVersion string `json:"daemonVersion,omitempty"`
	DaemonCommit  string `json:"daemonCommit,omitempty"`
	// DaemonOS 是远端 agentred 心跳自报的系统,写成 GOOS/GOARCH(与桌面端报给 server 的
	// platform 同一种写法)。未登录账号时设备行没有账号清单可读,系统只能从这里来;同为
	// 进程内缓存。旧 daemon 不报时为空。
	DaemonOS string `json:"daemonOS,omitempty"`
	// RevokesOnRemove 说明「解除配对」会不会先请这台 agentred 解除对本机的配对
	// (auth.revoke)。只有 LAN 配对的行才会;收编来的纯中转行与来自账号的直连行不会,
	// 解除只清本机的 token 与信任。与 Remove 共用 hasLANPairing 一处判定,前端据此选对话框文案。
	RevokesOnRemove bool `json:"revokesOnRemove"`
}

// RemoveResult 是解除配对的结果。AgentredStillPaired 为 true:本机已经删了,但没能请那台
// agentred 解除对这台桌面端的配对(连不上或被拒),它那边的配对与这台桌面端随各轮附带的
// 租约要在那台机器上解除才会作废。
type RemoveResult struct {
	AgentredStillPaired bool `json:"agentredStillPaired"`
}

// RemoteDeviceSvc 单例接口。
type RemoteDeviceSvc interface {
	List(ctx context.Context) ([]*DeviceView, error)
	Get(ctx context.Context, id int64) (*DeviceView, error)
	Add(ctx context.Context, req AddRequest) (*DeviceView, error)
	// AdoptAccountDevices 收编账号里已有、本机没有本地记录的 agentred（见 adopt.go）。
	AdoptAccountDevices(ctx context.Context, devices []AccountDevice) (int, error)
	// EnsureFromAccount 拉一次账号设备清单并收编（AdoptAccountDevices 的编排壳，
	// 见 ensure_from_account.go），带回账号清单里「本机自己」（IsThisDevice）那
	// 一行的展示名。App.ServerListDevices（前端刷新设备面板）与 ctl 解析
	// --device 找不到本地记录时共用这一处实现，互不各自重复翻译。
	EnsureFromAccount(ctx context.Context) (selfName string, ok bool, err error)
	// AdoptListedDevices 收编一份已经拉到手的账号设备清单（EnsureFromAccount 的后半段，
	// 见 ensure_from_account.go）。App.ServerListDevices 手里本来就有清单，调它而不是
	// EnsureFromAccount，一次刷新只向 server 拉一次。
	AdoptListedDevices(ctx context.Context, devices []server_svc.Device) (selfName string, ok bool, err error)
	// DiscardAdoptedDevices 去掉全部收编来的行，返回台数。登出时调用：那些行的依据
	// 就是「账号说有这台机器」，账号断了依据就没了（见 adopt.go）。
	DiscardAdoptedDevices(ctx context.Context) (int, error)
	// RecordAccountDirect 记录一次账号握手下发的自动直连内容（D3/D6）：按 daemon
	// 指纹落地为「来自账号的直连」的设备行——保存下发的全部地址与 pin-cert 模式的
	// 证书，凭据存进系统钥匙串。已有的账号直连行按新下发内容整体覆盖（换证书/换
	// 地址的场景，如 D16）；已有的手动配对行原样不动，手动永远赢（D14 的另一半）；
	// 这台机器被用户手动移除过时（今天的移除记录），拒绝落地，同 AdoptAccountDevices
	// 的墓碑判据（D15）。见 record_account_direct.go。
	RecordAccountDirect(ctx context.Context, d AccountDirectDelivery) error
	// RecordDirectSuccess 记录一次直连成功所用的地址，供设备面板"地址位"展示最近
	// 一次直连成功的地址（D6）。只对「来自账号的直连」行生效，且地址必须在这一行
	// 下发的地址列表内；其余情况静默忽略。
	RecordDirectSuccess(ctx context.Context, deviceID int64, address string) error
	// ClearAccountDirect 登出时把全部「来自账号的直连」行清回收编行的形状（D10）：
	// 地址、证书与钥匙串里的本地直连凭据一并清掉，行本身留着，此后按 IsRelayOnly
	// 的收编行处理。返回本次清掉的台数。见 clear_account_direct.go。
	ClearAccountDirect(ctx context.Context) (int, error)
	// Remove 解除本机与一台 agentred 的配对(见 remove.go)。本机一定删;RemoveResult 说明
	// 那台 agentred 上这台桌面端的配对是不是还在。
	Remove(ctx context.Context, id int64) (*RemoveResult, error)
	// ListRemoved 按指纹列出本机的移除记录（D15），每台机器一条。见 restore.go。
	ListRemoved(ctx context.Context) ([]RemovedDevice, error)
	// Restore 删掉一台机器的全部移除记录，让收编把仍在账号里的它请回来（D15）。见 restore.go。
	Restore(ctx context.Context, fingerprint devicefp.Carrier) error
	UpdateTLS(ctx context.Context, id int64, mode, pem string) (*DeviceView, error)
	Refresh(ctx context.Context, id int64) (*DeviceView, error)
	Rename(ctx context.Context, id int64, name string) error
	// DeviceFingerprint 交出本机设备指纹(agentre-device-fingerprint keychain 账号),
	// 与 LAN 配对 / 账号登录共用同一指纹(R5 硬不变量)。前端拿它与消息上的 sourceDevice
	// 比对,相等就不渲染来源标识(R17 本机不带)。keychain 缺失时惰性生成(与 Add 同源)。
	DeviceFingerprint() (devicefp.Carrier, error)
	// SetWatcher 注入 watcher port。生产由 bootstrap 在 watcher_svc 就绪后调用;
	// nil 注入也允许(单测里不关心 watcher 时跳过)。
	SetWatcher(w WatcherPort)
	// Pool 返回 chat_svc / agent_backend_svc 共享的 per-device 连接池。
	// 借出后必须 defer Lease.Release();池子负责 idle 回收 / daemon drop evict。
	Pool() ConnPool
	// RecordDeviceProviders overwrites the in-memory provider cache for deviceID.
	// Called by the watcher on each successful health.ping.
	RecordDeviceProviders(deviceID int64, ps []ProviderSummary)
	// ListDeviceProviders returns the cached provider list for deviceID.
	// Returns nil if no data has been recorded yet. Safe for concurrent use.
	ListDeviceProviders(deviceID int64) []ProviderSummary
	// RecordDeviceCapabilities overwrites the in-memory daemon capability list for
	// deviceID（决策 11）。Called by the watcher on each successful health.ping.
	RecordDeviceCapabilities(deviceID int64, caps []string)
	// SupportsLLMModelTarget reports whether deviceID's daemon advertises the
	// llm-model-target-v1 capability（fixed-model 可被安全选择）。未探过 → false。
	SupportsLLMModelTarget(deviceID int64) bool
	// RecordDeviceBuild overwrites the in-memory build identity for deviceID
	// （版本号 + 短 commit,来自 health.ping）。Called by the watcher on each
	// successful heartbeat. commit 为空串是有意义的取值(非发布构建),不当成缺失。
	RecordDeviceBuild(deviceID int64, version, commit string)
	// DeviceBuild returns the cached build identity for deviceID.
	// 未探过 → 两个空串（界面据此什么都不说,而不是编一个版本）。
	DeviceBuild(deviceID int64) (version, commit string)
	// RecordDeviceOS overwrites the in-memory OS (GOOS/GOARCH) the daemon reported
	// on its last heartbeat; empty from a daemon that predates the field.
	RecordDeviceOS(deviceID int64, os string)
	// Upgrade triggers the remote one-click upgrade RPC on deviceID(spec「远程
	// 一键升级」)。渠道不再由调用方传入,而是取桌面端自己的构建渠道
	// (paths.CurrentChannel,决策 10:设置删除后这是唯一的渠道来源):正式版 /
	// Beta / Nightly 发送自身渠道;Dev 没有发布(决策 9),在借连接之前拒绝且不
	// 发任何请求;渠道标记非法时同样拒绝(启动期本应已挡住,这里是最后一道)。
	// force 越过活跃轮次闸门,必须由调用方在得到 UpgradeRejectActiveTurns 之后、
	// 经过一次显式确认才能置真(决策 8/21:二次确认承担拦截,主动作本身不禁用)。
	// 应答只回受理结果,升级过程由调用方从版本号变化推断(不在这次调用里等重启)。
	Upgrade(ctx context.Context, deviceID int64, force bool) (*UpgradeResult, error)
}

var defaultSvc RemoteDeviceSvc

// Default 返回默认实现单例。
func Default() RemoteDeviceSvc { return defaultSvc }

// SetDefault 由 bootstrap 注入实现。
func SetDefault(s RemoteDeviceSvc) { defaultSvc = s }
