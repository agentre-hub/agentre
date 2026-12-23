package sync_svc

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 出站队列的操作类型，与 syncqueue_entity 的常量同名同义。
const (
	OpCreate = "create"
	OpUpdate = "update"
	OpDelete = "delete"
)

// PollInterval 是下行轮询周期（R3：「最终」的上界是一个轮询周期加一次网络往返）。
const PollInterval = 30 * time.Second

// TombstoneWindow 是墓碑 / 暂缓行 / 「没能同步的改动」共用的 30 天保留窗口
// （R2a、R5、R6）。
const TombstoneWindow = 30 * 24 * time.Hour

// pushBatch 单次上行的最大条数（server 的 binding 上限是 500）。
const pushBatch = 200

// pullLimit 单页下行条数。
const pullLimit = 200

// maxPullPages 一次同步最多连翻多少页，避免全量重同步时无限循环。
const maxPullPages = 200

// Transport 是同步的网络出入口（消费方声明的窄接口，由 server_svc 实现、bootstrap
// 注入）。未注入 = 单机模式：一行也不会发出去。
type Transport interface {
	SyncPush(ctx context.Context, items []syncwire.PushItem) ([]syncwire.PushResult, error)
	SyncPull(ctx context.Context, cursor int64, limit int) (*syncwire.PullPage, error)
	// ReportLocalPaths 上报本机路径整份快照（R16）：与同步组无关的单向投影。
	ReportLocalPaths(ctx context.Context, items []syncwire.LocalPathItem) error
	// PutAvatar / GetAvatar 头像按内容哈希单独传（R16a），正文不进同步载荷。
	avatarTransport
}

// AccountChannelDialer 是账号级实时通道的**可选**出入口：Transport 的实现带上它，
// 引擎就在 30 秒轮询之外多一个下行触发源；不带（单机构建、单元测试里
// 的替身）就只剩轮询，而那本身是一个完整可用的形态。
//
// 刻意不并进 Transport：通道是优化，不是关键路径。把它写进 Transport 等于要求每一个
// 实现都提供它，也就等于宣称「没有通道就不算能同步」——恰恰是规格否掉的那个方向
// （「把通道整个关掉，所有功能仍然正确，只是变慢到 30 秒」）。
type AccountChannelDialer interface {
	// DialAccountChannel 建立一条账号级实时通道，返回信号流。
	//
	// 连接断开时实现方**关闭**返回的 channel——调用方据此重连，并在重连成功后
	// 主动 Pull 一次补齐断线期间的变更。ctx 结束时同样关闭。
	// 建不起来时返回错误，调用方退回轮询，不重试到底、不阻塞任何操作。
	DialAccountChannel(ctx context.Context) (<-chan localsync.AccountChannelFrame, error)
}

// AccountChannelObserver 是「连上账号中继」的旁听口,本包的引擎实现满足它。设备情况
// 在每一次(重)连上时整份上报一次(规格「设备与设备情况上报 › 上报时机」),由
// bootstrap 把它接上。刻意不并进 SyncSvc:那是一张宽接口,别处有逐方法的测试替身。
type AccountChannelObserver interface {
	// OnAccountChannelConnected 登记一个旁听者:账号级实时通道每一次拨号成功(首次与
	// 重连一视同仁)都在后台调它一次,拨号失败不调。fn 拿到的是引擎的长期 ctx。
	OnAccountChannelConnected(fn func(ctx context.Context))
}

// CadenceObserver 是同步节奏上的旁听口,本包的引擎实现满足它。每个轮询周期(通道在时还包括
// 每次通道触发的同步之外的那条兜底节奏)通知一次;自动化的收件箱兜底拉取与运行记录重试挂在
// 这里,而不是另起一个独立定时器(规格「触发收件箱」:漏了提醒最迟约 30 秒内取到)。
// 刻意不并进 SyncSvc:那是一张宽接口,别处有逐方法的测试替身。
type CadenceObserver interface {
	// OnCadence 登记一个旁听者:每个轮询周期在后台调它一次,它不能拖住同步。
	OnCadence(fn func(ctx context.Context))
}

// AccountCaughtUpObserver 是「账号的数据已经全部取回本机」的旁听口，本包的引擎实现满足它。带界面的
// 插件只能经 server 的接口新增，插件服务等这一刻才知道账号里有没有同一个。刻意不并进 SyncSvc：
// 那是一张宽接口，别处有逐方法的测试替身。
type AccountCaughtUpObserver interface {
	// OnAccountCaughtUp 登记一个旁听者：每一轮拉到头的同步结束之后在后台调它一次，此时不持有
	// 同步锁。accountID 是这一轮的账号键（同 ServerWriter.CurrentAccount）。
	OnAccountCaughtUp(fn func(ctx context.Context, accountID int64))
}

// DevicePresenceObserver 是 sync_svc 的可选能力：账号的设备清单变了时（有设备上线、
// 配对或移除，server 的 device_presence 信号）通知旁听者。它不代表同步版本变了，不触发下行。
type DevicePresenceObserver interface {
	OnDevicePresence(fn func())
}

// AutomationInboxObserver 是「账号告诉这些执行设备有自动化收件箱事件待拉取」的旁听口
// （server 的 automation_inbox 信号；帧里点名本机时才会叫醒）。本包的引擎实现满足它，
// 由 bootstrap 接到 automation_svc 的收件箱拉取上：sync_svc 不认识自动化服务，也不触发
// 同步下行。
//
// 刻意不并进 SyncSvc:那是一张宽接口,别处有逐方法的测试替身。
type AutomationInboxObserver interface {
	// OnAutomationInbox 登记一个旁听者:收件箱提醒点名本机时在后台调它一次。它不能
	// 拖住这条常连——拉收件箱可能要跑数据源脚本、开新会话;失败与漏帧由同步节奏上的
	// 兜底拉取兜住(规格「触发收件箱」:漏了提醒最迟约 30 秒内取到)。
	OnAutomationInbox(fn func(ctx context.Context))
}

// SyncVersionGate 是同步出入口的**可选**版本状态口（server_svc 实现它）。引擎只在
// 已暂停时用它做恢复：先问 healthz，一致就清掉暂停并照常跑这一轮。出入口没有它
// （单机构建、测试替身）就没有版本暂停。
type SyncVersionGate interface {
	SyncVersionMismatch() *syncwire.VersionMismatch
	CheckSyncVersion(ctx context.Context) (*syncwire.VersionMismatch, error)
}

// LocalPathSnapshotter 交出「本机为哪些项目配了路径」,本包的引擎实现满足它。两份清单
// 用的是与本机路径上报同一套过滤,不另写一份:
//
//   - LocalPathSnapshot 是**上报给 server** 的那份(规格「上报的内容」末项):与本机路径
//     上报同一条换账号边界(R13a),未登录时为空;
//   - ThisComputerLocalPaths 是这台电脑**显示自己**的那份(设备页「项目路径」):登录时与
//     上面同一份,未登录时没有账号可越界,本机全部配了路径的项目都在。
type LocalPathSnapshotter interface {
	LocalPathSnapshot(ctx context.Context) ([]syncwire.LocalPathItem, error)
	ThisComputerLocalPaths(ctx context.Context) ([]syncwire.LocalPathItem, error)
}

// LocalChange 是一次本地增删改的同步侧描述。域服务在改动**落库成功之后**交出它，
// 由同步层决定入队与上行；同步层的任何失败都不回传给域服务（R8）。
type LocalChange struct {
	// Kind 是 syncwire 的对象类型常量之一（syncKinds）。
	Kind string
	// LocalID 本地自增主键，只用于诊断与去重；成员关系没有自增主键，填 0。
	LocalID int64
	// Op 三选一：OpCreate / OpUpdate / OpDelete。
	Op string
	// Meta 是改动落库后这一行的同步元数据：同步标识必须已经生成（仓储层的
	// Create/Update 会 EnsureSyncID），基版本取 SyncVersion（R4a）。
	Meta syncmeta_entity.SyncMeta
	// Provisional 标出「这台电脑自动建的、用户还没碰过」的新建。未登录时建的这一类，
	// 登录后要先看过账号里有什么再决定留不留（provisional.go）；其余情形不起作用。
	Provisional bool
}

// SyncVersionMismatchView 是版本不一致在界面上的那一份数据：server 报告的版本与
// 这台电脑自己的版本。server 没报告时 ServerVersion 为空。
type SyncVersionMismatchView struct {
	ServerVersion string `json:"serverVersion"`
	ClientVersion string `json:"clientVersion"`
}

// Status 是设置里同步区要展示的状态（R5 的列表另有读口）。
type Status struct {
	// Enabled 为 false 时同步区整个不存在（R12：未登录）。
	Enabled   bool  `json:"enabled"`
	AccountID int64 `json:"accountID"`
	// Cursor 本端已经消费到的同步版本号。
	Cursor int64 `json:"cursor"`
	// LastSuccessAt 上次成功同步的时间（毫秒 epoch）。
	LastSuccessAt int64 `json:"lastSuccessAt"`
	// CaughtUp 本次运行期间已经把当前账号的历史拉到头。为 true 时才能说「账号里没有某样
	// 东西」；LastSuccessAt 每落一页就更新，首轮拉到一半也非零，不能这么用。
	CaughtUp bool `json:"caughtUp"`
	// PendingCount 待同步（出站队列 + 暂缓落地）的条数。
	PendingCount int `json:"pendingCount"`
	// DeferredCount 因引用目标未到达而暂缓落地的条数（R2a）。
	DeferredCount int `json:"deferredCount"`
	// LostChangeCount 「没能同步的改动」条数（R5）。
	LostChangeCount int `json:"lostChangeCount"`
	// LastError 上次同步失败的原因，只放错误文本，绝不放载荷 / 路径。
	LastError string `json:"lastError"`
	// BoardJoinNoticePending 看板首次并入同步组的那条一次性说明还欠着没给：界面
	// 据此弹一次说明，随后调 AcknowledgeBoardJoinNotice 把它销掉。
	BoardJoinNoticePending bool `json:"boardJoinNoticePending"`
	// VersionMismatch 非 nil = 与 server 的同步契约版本不一致，同步与上报已暂停。
	// 界面只读这个字段，不从 LastError 里猜。
	VersionMismatch *SyncVersionMismatchView `json:"versionMismatch,omitempty"`
}

// LostChangeView 是「没能同步的改动」列表的一行（R5）。
type LostChangeView struct {
	ID           int64  `json:"id"`
	EntityType   string `json:"entityType"`
	EntitySyncID string `json:"entitySyncID"`
	Reason       string `json:"reason"`
	// PayloadJSON 是那一版的内容正文，供展开查看与恢复。
	PayloadJSON  string `json:"payloadJSON"`
	OriginDevice string `json:"originDevice"`
	BaseVersion  int64  `json:"baseVersion"`
	OccurredAt   int64  `json:"occurredAt"`
}

// RestoreOutcome 是一次恢复的结果（R5a）。
type RestoreOutcome struct {
	// Restored 为 true 表示已按这份内容改回本地并正常上行。
	Restored bool
	// TargetDeleted 为 true 表示目标已在别处被删除：恢复不会让它回来，界面据此
	// 提供「按这份内容新建」。
	TargetDeleted bool
}

// outbound 是本地一行翻成的上行内容。
//
// **没有基版本**：R4a 的基版本是「本端**编辑时**见到的那一版」，由出站队列在入队时
// 记下（决策 27）。从行上现读一遍会拿到「此刻」的版本——编辑与出队之间落了一次他端
// 下行时那正好等于当前版本，冲突就判不出来了。
type outbound struct {
	SyncID              string
	UpdatedAt           int64
	ScopeSyncID         string
	AgentredFingerprint devicefp.Carrier
	Payload             json.RawMessage
}

// inbound 是一条下行项在落地前的样子；暂缓落地时存进入站队列（R2a，见 enqueueInbound）。
type inbound struct {
	Kind                string           `json:"kind"`
	SyncID              string           `json:"sync_id"`
	ScopeSyncID         string           `json:"scope_sync_id,omitempty"`
	AgentredFingerprint devicefp.Carrier `json:"agentred_fingerprint,omitempty"`
	Payload             json.RawMessage  `json:"payload,omitempty"`
	Version             int64            `json:"version"`
	UpdatedAt           int64            `json:"updated_at"`
	// OriginFingerprint 是最后一次修改来自哪台机器（决策 14）；空串 = server 直写。
	OriginFingerprint devicefp.LastWriter `json:"origin_fingerprint"`
	// DeletedAt 非零 = 墓碑，值是删除时刻（决策 20）。
	DeletedAt int64 `json:"deleted_at"`
	// Refetched 表示这一份是为了补落地专门重取的：本机同一版可能只落地了一半，版本守卫
	// 因此放行同版本，只挡更旧的。
	Refetched bool `json:"-"`
}

// IsTombstone 说这一行是不是墓碑。判据是删除时刻非零（决策 20）。
func (in *inbound) IsTombstone() bool { return in != nil && in.DeletedAt > 0 }

func inboundOf(it syncwire.PullItem) *inbound {
	return &inbound{
		Kind:                it.Kind,
		SyncID:              it.SyncID,
		ScopeSyncID:         it.ScopeSyncID,
		AgentredFingerprint: devicefp.Carrier(it.AgentredFingerprint),
		Payload:             json.RawMessage(it.Payload),
		Version:             it.Version,
		UpdatedAt:           it.UpdatedAt,
		OriginFingerprint:   devicefp.LastWriter(it.OriginFingerprint),
		DeletedAt:           it.DeletedAt,
	}
}

// relatedRow 是随某一行一并入队的从属行：只跟着该行写入路径变化的行随它一起上行，
// 删除时子行一并落墓碑（R6）。
type relatedRow struct {
	Kind    string
	LocalID int64
	SyncID  string
	Version int64
}

// 同步侧的语义错误。Wails 绑定层只把它们的文本交给前端。
var (
	// ErrNotLoggedIn 未登录：本规格引入的一切都不存在（R12）。
	ErrNotLoggedIn = errors.New("sync: not logged in")
	// ErrLostChangeNotFound 「没能同步的改动」里没有这一条（可能刚被别处清掉）。
	ErrLostChangeNotFound = errors.New("sync: lost change not found")
	// ErrAccountVersionPending 账号里这一行的当前版本还没在本机落地，此刻不能恢复它。
	ErrAccountVersionPending = errors.New("sync: the account's current version has not been applied on this device yet")
)
