// Package syncwire 是桌面端 ↔ server 工作区同步协议的线上契约:结构、词表、上限,
// 以及载荷守卫(guard.go)—— 两个宿主跑的是同一份守卫,而不是两份对齐的抄本。
//
// 桌面端 internal/pkg/syncwire 与本包同名,分工是清楚的:协议归本包,那边只做别名
// 再导出加上本端专属的东西(业务码的客户端表达、账号级实时通道的解码)。
//
// 字段的标签在这条协议里是**承重的**:PushItem.Payload 少一个 omitempty,墓碑就会带上
// JSON null,server 的 GuardPayload 判 ErrPayloadNotObject、把这一条单独拒掉,这次删除
// 就传不到别的设备。syncwire_test.go 把它钉住了。
//
// 一个结构同时承担两侧的角色,所以两套标签都要在:json 标签管桌面端的编码与服务端的
// 解码,binding 标签管服务端的入参校验。binding 标签是惰性的,只有 gin 绑定时才读,
// 本 module 因此零外部依赖。
package syncwire

import (
	"encoding/json"
	"slices"
)

// ── 对象类型词表 ────────────────────────────────────────────────────────────

// 同步组承载的对象类型,与 server 的 sync_entity 逐字一致。
const (
	KindProject         = "project"
	KindDepartment      = "department"
	KindAgent           = "agent"
	KindProjectAgent    = "project_agent"
	KindProjectLocation = "project_location"
	KindLLMProvider     = "llm_provider"
	// KindModelPrice 是自定义单价。自然键(供应商, 整理后的模型名或系列)由 ModelPriceKey
	// 算出,放在 ScopeSyncID 列。
	KindModelPrice = "model_price"
	// KindEngineProfile 是引擎配置(去设备的后端):载荷没有设备,也没有 cli_path。
	KindEngineProfile = "engine_profile"
	// KindDevicePref 是一台设备的账号级偏好(标签与在账号设备顺序里的位置);设备指纹在
	// 上行/下行项的 agentred_fingerprint 列上,是它的账号内自然键。
	KindDevicePref = "device_pref"
	// KindDeviceCLIPath 是某种运行时在某台设备上的 CLI 路径覆盖;自然键(运行时类型,
	// 设备指纹)在列上:ScopeSyncID 装运行时类型,AgentredFingerprint 装设备。
	KindDeviceCLIPath = "device_cli_path"
	// KindPluginSource / KindPlugin / KindWebApp 分别是自定义插件市场来源、已安装插件定义
	// （不含密钥值）与用户保存的单文件网页应用。插件引用市场来源与 Agent，因此三者排在
	// agent 之后、memory 之前，且 plugin_source 在 plugin 之前。
	KindPluginSource = "plugin_source"
	KindPlugin       = "plugin"
	KindWebApp       = "web_app"
	// KindMemory 是 Agent 记忆条目。归属(全局 / 部门 / agent / 项目)用同步标识引用,
	// 因此排在 department / agent / project 之后。
	KindMemory = "memory"
	// KindLabel / KindIssue / KindIssueLabel 是看板并入账号级同步组带来的三个类型。
	// 它们互相引用的方向是 label ← issue_label → issue,任务本身还引用项目、Agent
	// 与 backend —— 全部用同步标识表达,载荷里没有一个本地自增 ID。
	KindLabel      = "label"
	KindIssue      = "issue"
	KindIssueLabel = "issue_label"
	// KindSessionIssueLink 是会话 ↔ 任务的关联。自然键(会话, 任务)由 SessionIssueLinkKey
	// 算出,放在 ScopeSyncID 列;只有已保存到账号的会话才上行。
	KindSessionIssueLink = "session_issue_link"
	// KindSessionDispatch 是会话之间的派发记录。没有自然键;两端至少一端保存到账号才上行。
	KindSessionDispatch = "session_dispatch"
	// KindAutomation 是自动化定义（定时 / Webhook / 手动 / 远程触发后调用 Agent）。
	// 执行归属与任务同一套写法：项目 / Agent / 引擎配置用同步标识，设备用承载者指纹。
	KindAutomation = "automation"
	// KindReview / KindReviewActivity / KindReviewThread / KindReviewComment / KindReviewMark
	// 是审阅模块并入账号级同步组带来的五个类型。引用方向：review → project/agent/issue，
	// review_activity / review_thread / review_mark → review，
	// review_comment → review + 可选 thread（空表示概览普通评论）。
	KindReview         = "review"
	KindReviewActivity = "review_activity"
	KindReviewThread   = "review_thread"
	KindReviewComment  = "review_comment"
	KindReviewMark     = "review_mark"
)

// Kinds 是同步组的全部对象类型,按「被引用者在前」排列。
//
// 常量表与**成员资格**都只在这里:两个宿主要是各自枚举成员资格,任何一边漏掉一个新
// kind,那一类对象就在那一端整类静默不同步 —— 没有报错,只是没有。两个宿主都只引用它。
//
// 次序是承重的:认领(R12a)与任何需要遍历全部类型的地方都按它走,父行因此先入队、
// 先落地,R2a 的暂缓少绕一圈。追加新 kind 时按引用方向插进去,别随手贴到末尾。
var Kinds = []string{
	// 引擎配置被部门与 Agent 引用,排在它们之前;设备偏好与 CLI 覆盖不引用别的对象。
	KindEngineProfile,
	KindDevicePref,
	KindDeviceCLIPath,
	KindProject,
	KindDepartment,
	KindAgent,
	KindProjectAgent,
	KindProjectLocation,
	// 插件引用市场来源与 Agent；三者排在 agent 之后、memory 之前，市场来源在插件之前。
	KindPluginSource,
	KindPlugin,
	KindWebApp,
	// 自动化引用项目 / Agent / 引擎配置，三者都排在上面。
	KindAutomation,
	// 记忆引用部门 / Agent / 项目三者之一，三者都排在上面。
	KindMemory,
	KindLLMProvider,
	// 自定义单价只按 provider_key 对得上供应商,不是引用:供应商删掉之后它照样落地。
	KindModelPrice,
	// 看板：标签是任务的被引用者，任务又是关联行的被引用者；任务还引用项目、
	// Agent 与引擎配置，三者都排在上面。
	KindLabel,
	KindIssue,
	KindIssueLabel,
	// 会话关联只引用任务：会话在一台设备上没有时，关联照样落地。
	KindSessionIssueLink,
	// 派发记录不引用任何同步对象:两端会话都可以不在本机。
	KindSessionDispatch,
	// 审阅：审阅引用项目、Agent 与可选任务；动态、对话串与清单标记引用审阅；
	// 评论引用审阅与可选对话串。
	KindReview,
	KindReviewActivity,
	KindReviewThread,
	KindReviewComment,
	KindReviewMark,
}

// KindValid 报告某个对象类型是否属于同步组。取值域是闭合的:不认识的类型一律按
// 单条拒绝处置(PushRejectReasonKind),不会连累整批。
func KindValid(kind string) bool {
	return slices.Contains(Kinds, kind)
}

// ── 处置结果词表 ────────────────────────────────────────────────────────────

const (
	// PushStatusAccepted 基版本与该行当前版本相符,或该同步标识 server 从未见过。
	PushStatusAccepted = "accepted"
	// PushStatusConflict 基版本与当前版本不符,或基版本为空但同步标识已存在。
	// 本次上行按后到者胜照常生效,应答里回报被覆盖的版本与来源设备。
	PushStatusConflict = "conflict"
	// PushStatusRejected 这一条没有生效,原因见 Reason。
	PushStatusRejected = "rejected"
)

// 单条拒绝的原因。
//
// **凡是能拒掉一条的理由,都只拒那一条。** 整批拒是一个永久性的堵:上行端整批失败时
// 一行都不出队,下一轮再发同一批、再被同一条拒掉,那台机器的上行队列从此不动 —— 连
// 删除也传不出去。校验不通过的行以 rejected 回报,上行端据此把它移出队列并记进
// 「没能同步的改动」。
const (
	// PushRejectReasonDeleted 该对象在 server 上已是墓碑。删除不会被复活,恢复动作
	// 因此明确失败;界面据此提供「按这份内容新建」—— 那是一个新的同步标识。
	PushRejectReasonDeleted = "deleted"
	// PushRejectReasonKind 对象类型不属于同步组、与该同步标识已有行的类型不符,
	// 或缺少该类型必需的自然键。
	PushRejectReasonKind = "kind_invalid"
	// PushRejectReasonPayload 载荷过不了服务端 GuardPayload 的守卫。
	PushRejectReasonPayload = "payload_rejected"
)

// ── 业务码 ──────────────────────────────────────────────────────────────────

// CodeResyncRequired 是「设备距上次成功同步已超过墓碑保留窗口」的业务码。
const CodeResyncRequired = 30500

// CodeCursorUnknown 是「下行游标超出本账号版本序列的头」的业务码:那段历史 server
// 不认识 —— 库被重建,或用户换了一套自建服务端。
const CodeCursorUnknown = 30505

// ── 上限 ────────────────────────────────────────────────────────────────────

// MaxPushBatch / MaxPullLimit / MaxLocalPathItems 是三个请求的批量上限。
//
// 它们与 agentre-server 那三条 gin 标签里的字面量逐字相符 —— 标签写不了常量引用,
// 所以那一致性由消费仓自己的守卫盯着。桌面端一次实际发多少是它自己的选择,只要
// 不超过 MaxPushBatch。
const (
	MaxPushBatch      = 500
	MaxPullLimit      = 1000
	MaxLocalPathItems = 2000
)

// ── 线上结构 ────────────────────────────────────────────────────────────────

// PushItem 是一次上行里的一条改动。
type PushItem struct {
	Kind   string `json:"kind"    binding:"required,max=32"`
	SyncID string `json:"sync_id" binding:"required,max=128"`
	// BaseVersion 是发起端最后一次见到的同步版本号;本端新建、server 从未见过的行填 0。
	BaseVersion int64 `json:"base_version"`
	// UpdatedAt 是发起端的最后修改时间,只用于展示与 30 天窗口计算,不参与冲突裁决。
	UpdatedAt int64 `json:"updated_at"`
	// DeletedAt 非零表示这是一条墓碑,值是发起端记下的删除时刻(Unix 毫秒)。
	// 契约上是**时刻**而不是布尔:发起端库、线格式与 server 库三处都是时刻,压成布尔
	// 之后 server 落地只能另行编造一个删除时间(2026-08-27-schema-overhaul 决策 20)。
	DeletedAt           int64  `json:"deleted_at"`
	AgentredFingerprint string `json:"agentred_fingerprint" binding:"max=128"`
	// ScopeSyncID 装什么取决于 kind(project_location 装项目、device_cli_path
	// 装运行时类型、model_price 装 ModelPriceKey、session_issue_link 装 SessionIssueLinkKey),
	// 与 server 的 sync_objects.scope_sync_id 同义。
	ScopeSyncID string `json:"scope_sync_id" binding:"max=128"`
	// Payload 的 omitempty 是**承重的**:墓碑不带正文,而 json.RawMessage 的零值编出
	// 来是 JSON null —— null 不是对象,server 的 GuardPayload 会把这一条拒掉,这次删除
	// 就传不到别的设备。类型必须是 json.RawMessage 而不是 []byte,否则
	// encoding/json 会把整份文档编成 base64。
	Payload json.RawMessage `json:"payload,omitempty"`
}

// PushResult 是一条上行的处置结果。
//
// Overwritten* 只在 Status 为 conflict 时有值:被这次上行覆盖掉的是哪一版、来自哪台
// 机器、正文是什么。正文只有 server 有 —— 上行端手上那一份是**覆盖别人的**那一份,
// 「追回被覆盖的那一版」靠它。
//
// Merged* 只在自然键合并发生时有值:落败那一份的同步标识、版本与来源机器,它已在
// server 落墓碑。
type PushResult struct {
	SyncID string `json:"sync_id"`
	Kind   string `json:"kind"`
	// Version 是 server 为这次上行分配的新版本号;被拒时是 server 上的当前版本。
	Version                      int64           `json:"version"`
	Status                       string          `json:"status"`
	Reason                       string          `json:"reason,omitempty"`
	OverwrittenVersion           int64           `json:"overwritten_version,omitempty"`
	OverwrittenOriginFingerprint string          `json:"overwritten_origin_fingerprint,omitempty"`
	OverwrittenPayload           json.RawMessage `json:"overwritten_payload,omitempty"`
	MergedSyncID                 string          `json:"merged_sync_id,omitempty"`
	MergedVersion                int64           `json:"merged_version,omitempty"`
	// MergedOriginFingerprint 是落败那一份来自哪台机器(决策 14);空串 = 服务端直写。
	MergedOriginFingerprint string `json:"merged_origin_fingerprint,omitempty"`
}

// PullItem 是下行的一行,墓碑也在其中(DeletedAt > 0),删除靠它到达各端。
type PullItem struct {
	Kind                string          `json:"kind"`
	SyncID              string          `json:"sync_id"`
	ScopeSyncID         string          `json:"scope_sync_id,omitempty"`
	AgentredFingerprint string          `json:"agentred_fingerprint,omitempty"`
	Payload             json.RawMessage `json:"payload"`
	Version             int64           `json:"version"`
	UpdatedAt           int64           `json:"updated_at"`
	// OriginFingerprint 是最后一次修改来自哪台机器(决策 14:跨机引用一律用指纹,
	// 数值设备主键是 server 的本地键,桌面端离线创建的行没有它)。空串 = 服务端直写。
	OriginFingerprint string `json:"origin_fingerprint"`
	// DeletedAt 非零 = 墓碑,值是删除时刻(Unix 毫秒,决策 20)。
	DeletedAt int64 `json:"deleted_at"`
}

// PullPage 是一次下行的一页。
type PullPage struct {
	Items      []PullItem `json:"items"`
	NextCursor int64      `json:"next_cursor"`
	HasMore    bool       `json:"has_more"`
}

// LocalPathItem 是上报组的一条:某个项目在这台设备上的真实本机路径。
//
// 与同步组的那些表无关 —— 本机路径不在桌面端之间流动,只单向上报给 server,
// 按设备分命名空间存放。
type LocalPathItem struct {
	ProjectSyncID string `json:"project_sync_id" binding:"required,max=128"`
	Path          string `json:"path"            binding:"max=1024"`
}
