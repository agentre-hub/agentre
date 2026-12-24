package agentruntime

import (
	"context"
	"encoding/json"

	"github.com/cago-frame/agents/provider"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/canonical"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// Event 是 sealed interface,所有 typed event case 必须实现 isEvent()。
// chat_svc 用 type switch 处理;不再有"Kind discriminator + 15 个可选字段"的胖 struct。
//
// 旧 RuntimeEvent 胖 struct 已删除;新代码统一通过 Event 直流。
type Event interface {
	isEvent()
}

// TextDelta 流式纯文本片段。
type TextDelta struct{ Text string }

// ThinkingDelta 流式思考片段(Anthropic 协议把它放在 turn 开头并保住 signature)。
type ThinkingDelta struct{ Text string }

// OutputActivity「模型开始产出一个输出块」的纯计时信号,不带内容。turn 内可以来
// 多条(每个输出块一条),chat_svc 只拿它记首 token(TTFT),不进 accumulator、不落库、
// 不推 UI 内容。
//
// 存在理由:TextDelta / ThinkingDelta 只覆盖**看得见**的输出。一跳「一句话不吐、
// 直接甩工具调用」时,模型早就在产出 token(工具入参),但没有任何可见增量事件 ——
// 首 token 于是一路推迟到模型终于说正文那一刻(sess-3241:190s 的一轮报出 166s
// 的首 token,前面 23 跳工具全程无人记表)。
//
// 当前唯一生产者是 claudecode(SSE content_block_start,见 pkg/claudecode 的
// EventContentBlockStart);codex / piagent 没有等价帧,由 ToolCall 兜底记表 ——
// 精度略差(merged 帧要等整块生成完才到),但同样不会再漏整跳。
type OutputActivity struct{}

// ToolCall 携带原始工具名 + input;Canonical 在 translator 识别成功时填,nil 表示
// 非 canonical (走 raw tool_use 路径)。同 ToolCallID 多次 emit 视为增量更新
// (canonical 增量),accumulator 用 mutateIndex 覆盖。subagent 子调用同时携带外层
// ParentToolCallID 与可选稳定 SubagentRunID；缺失 run ID 仍须保留为父调用 fallback
// step，两者都为空才表示主 agent 自己的工具。Input 仅跨 runtime wire、UI block 与
// blocks_json 边界流转，禁止作为 operational log 字段记录。
type ToolCall struct {
	ID               string
	Name             string
	Input            json.RawMessage
	Canonical        canonical.CanonicalTool
	ParentToolCallID string
	SubagentRunID    string
	// Cwd 是执行侧(本机进程或 agentred)产生这次调用时 AI 所在的目录;空 = 执行侧
	// 没有这项信息(尚未产出它的后端),消费方回落到会话工作目录。
	Cwd string
}

// ToolResult 工具调用结果。Meta 携带 backend 在 tool_result 旁吐的结构化元数据
// (claudecode 走 CLI 顶层 tool_use_result;codex 当前不发),原始 JSON 字节;
// chat_svc 落 ChatBlock,前端按工具语义 Unmarshal。无 meta 留 nil。
//
// ParentToolCallID:当前 tool_result 属于 subagent 内部工具时指向外层 Agent.tool_use_id;
// SubagentRunID 再区分同一外层 parallel/chain 的输入槽；缺失时保持为空并由 UI fallback
// 分组，不能丢弃或猜测归属。Content/Meta 只供 wire、UI/persistence 与正常模型工具语义
// 使用，不得复制到 operational logs。
type ToolResult struct {
	ToolCallID       string
	Content          string
	IsError          bool
	ParentToolCallID string
	SubagentRunID    string
	Meta             json.RawMessage
	// Cwd 同 ToolCall.Cwd:产生这条结果时 AI 所在的目录,空 = 未知。
	Cwd string
}

// SteerConsumed mid-turn 用户消息被 backend 注入到当前 turn(claudecode user 块 /
// codex turn/steer)。Steers 是 FIFO 顺序的批次,chat_svc 据此把对应 queued
// chat_message 状态推进到 consumed。
type SteerConsumed struct{ Steers []ConsumedSteer }

// UserAskRequest backend 检测到 AskUserQuestion 控制请求时 emit。
// ToolCallID race 时(control_request 比 tool_use 先到)允许为空,前端按 RequestID merge。
// ParentToolCallID:subagent 内部 AskUserQuestion 时指向外层 Agent.tool_use_id。
type UserAskRequest struct {
	RequestID        string
	ToolCallID       string
	ParentToolCallID string
	Questions        []AskQuestion
}

// UserAskResolved backend 完成 SubmitAnswer 反向投回后 emit。Skipped=true 表示用户跳过。
// ParentToolCallID 与对应 UserAskRequest 一致,便于前端 merge 后仍落在子卡上。
// Expired=true 表示没人回答它就作废了:引擎撤回了提问,或这一轮已经结束。
type UserAskResolved struct {
	RequestID        string
	ParentToolCallID string
	Answers          []AskAnswer
	Skipped          bool
	Expired          bool
}

// ToolPermissionRequest backend 收到 can_use_tool(除 AskUserQuestion 以外)时 emit。
type ToolPermissionRequest struct {
	RequestID  string
	ToolCallID string
	ToolName   string
	Input      json.RawMessage
}

// ToolPermissionResolved backend 完成 SubmitToolPermission 反向投回后 emit。
// Expired=true 表示没人决定它就作废了(同 UserAskResolved),此时 Allowed 恒为 false。
type ToolPermissionResolved struct {
	RequestID   string
	Allowed     bool
	AlwaysAllow bool
	DenyReason  string
	Expired     bool
}

// Approval kinds. One approval lifecycle serves every backend; the kind tells
// the card which redacted content fields the producer filled.
const (
	ApprovalKindExec        = "exec"         // OpenClaw exec: CommandText, Warnings
	ApprovalKindPlugin      = "plugin"       // OpenClaw plugin: PluginName, ToolName, Description
	ApprovalKindSystemAgent = "system-agent" // OpenClaw system agent: ActionCategory and its scope
	ApprovalKindHermes      = "hermes"       // Hermes: CommandText, Description, ToolName
)

// Approval decisions, normalized across backends. A producer maps its native
// vocabulary onto these (Hermes once/session/always/deny) and lists only the
// ones its backend accepts in AllowedDecisions.
const (
	ApprovalDecisionAllowOnce    = "allow-once"
	ApprovalDecisionAllowSession = "allow-session"
	ApprovalDecisionAllowAlways  = "allow-always"
	ApprovalDecisionDeny         = "deny"
)

// IsApprovalDecision reports whether decision is one of the normalized approval
// decisions. Whether the pending request allows it is the runtime's check.
func IsApprovalDecision(decision string) bool {
	switch decision {
	case ApprovalDecisionAllowOnce, ApprovalDecisionAllowSession, ApprovalDecisionAllowAlways, ApprovalDecisionDeny:
		return true
	default:
		return false
	}
}

// System-agent action categories; each pairs with its own scope fields.
const (
	ApprovalActionMessage    = "message"    // MessageTargets, RecipientCount
	ApprovalActionPayment    = "payment"    // PaymentAmount, PaymentPayee
	ApprovalActionPublish    = "publish"    // PublishTarget, PublishVisibility
	ApprovalActionAutomation = "automation" // AutomationName, CommandText
)

// ExecApprovalRequested is the backend-neutral, presentation-safe approval
// request (the name predates Hermes / plugin / system-agent kinds). Producers
// copy only already-redacted display fields; the Gateway's systemRunPlan is
// never copied into a resolve request, AgentRE returns only ID + Decision.
type ExecApprovalRequested struct {
	ID                string
	ApprovalKind      string
	CommandText       string
	CommandPreview    string
	Description       string
	ToolName          string
	PluginName        string
	Warnings          []string
	ActionCategory    string
	MessageTargets    []string
	RecipientCount    int
	PaymentAmount     string
	PaymentPayee      string
	PublishTarget     string
	PublishVisibility string
	AutomationName    string
	AllowedDecisions  []string
	Host              string
	NodeID            string
	AgentID           string
	SessionKey        string
	CreatedAtMs       int64
	ExpiresAtMs       int64
}

// ExecApprovalResolved is an approval terminal state, distinct from the
// lifecycle of the command/tool it authorized. Status is resolved or expired.
type ExecApprovalResolved struct {
	ID           string
	Status       string
	Decision     string
	ResolvedBy   string
	ResolvedAtMs int64
}

// ToolApprovalRequested 一张 agent 内置写工具(org / hook / ctl …)的服务端审批卡。
//
// 与上面那些由 runtime 产出的事件不同,它**只由历史投影产出**
// (transcript.ProjectMessages 折落库的 tool_approval 块):审批卡是宿主 chat_svc
// 自己登记的,不经过 runtime 事件流,所以 turn dispatcher 上没有它的 handler。它的
// 用处是让拿 wire 帧的那些面(控制台、远端 Peer Tab)画得出审批卡,而不是一条
// unrecognized_block 提示。ToolInput 是块里 tool_input 的原始 JSON。
type ToolApprovalRequested struct {
	ToolKey      string
	RequestID    string
	ToolName     string
	ToolInput    json.RawMessage
	PluginSyncID string
	PluginName   string
	PluginIcon   string
	Offers       []string
}

// ToolApprovalResolved 审批卡的终态(approved / denied / expired),回填同一张
// ToolApprovalRequested 卡。Result 只在 approved 后有值(执行结果或业务错误摘要)。
type ToolApprovalResolved struct {
	RequestID  string
	Status     string
	Result     string
	Decision   string
	AnsweredBy string
}

// PluginPage 是插件工具返回自带页面时落进转录的持久帧。
type PluginPage struct {
	PluginSyncID string
	PluginName   string
	PluginIcon   string
	Tool         string
	CallID       string
	HTML         string
	ResultJSON   json.RawMessage
	Domains      []string
}

// PluginNotice 是会话开始时某个已授权插件不可用的行内提示帧。
type PluginNotice struct {
	PluginSyncID string
	PluginName   string
	State        string
	Reason       string
}

// TurnOrigin 标记一条用户消息或一轮对话由哪个应用或插件回调发起。
type TurnOrigin struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Person string `json:"person,omitempty"`
}

// SuppressesUISkills 报告以该来源发起的会话是否没有界面显示（消息类插件或应用），
// 因而不能提供或读取依赖界面的插件技能。
func (o *TurnOrigin) SuppressesUISkills() bool {
	return o != nil && IsNonUIOriginKind(o.Kind)
}

// IsNonUIOriginKind 报告会话来源类型是否属于无界面显示的消息类插件或应用。
func IsNonUIOriginKind(kind string) bool {
	return kind == "plugin" || kind == "app"
}

// AppendPromptSection 把一段附加提示词（如记忆快照、插件技能清单）接在 base 之后，
// 任一侧为空时直接返回另一侧，避免产生多余空行。
func AppendPromptSection(base, section string) string {
	switch {
	case section == "":
		return base
	case base == "":
		return section
	default:
		return base + "\n\n" + section
	}
}

// SurfaceReply 说明一条用户消息回答了哪一段由界面插件显示的内容，随用户消息落转录。那一段是否
// 定格由之后的用户消息里有没有认得出它的 SurfaceReply 推出，不另存状态。
type SurfaceReply struct {
	// Message 从这条用户消息往前数，它与第几条含有同一段内容（Surface、Index、Digest 都相同）的
	// 回答对应，0 是最近的一条。不用消息 ID：每台设备的消息 ID 各编各的。
	Message int `json:"message"`
	// Surface 是接管位置与名称，例如 "tag:名称"。
	Surface string `json:"surface"`
	// Index 是同一条回答里同一项接管的第几段，从 0 开始。
	Index  int    `json:"index"`
	Digest string `json:"digest"`
	// Values 是用户填写的值，一个 JSON 对象；含义只有插件知道。
	Values json.RawMessage `json:"values,omitempty"`
	// Text 是插件给出的可读文字。
	Text string `json:"text"`
}

// PermissionModeChanged CLI 通报自身 permission_mode 已变更。
type PermissionModeChanged struct{ Mode string }

// SubagentStarted / Progress / Done 是 backend-neutral subagent 生命周期。ToolCallID
// 指向外层 Task / Agent 工具调用；Info 可携带单运行元数据（claudecode），或 Pi
// runtime 维护的 mode + runs 全量快照。Info 中的 task/summary/error 等内容只进入 runtime
// wire 与 UI/persistence 边界，不得序列化进 operational logs。
type SubagentStarted struct {
	ToolCallID string
	Info       SubagentInfo
}
type SubagentProgress struct {
	ToolCallID string
	Info       SubagentInfo
}
type SubagentDone struct {
	ToolCallID string
	Info       SubagentInfo
}

// SubagentModel 携带 subagent 内部帧解析出的实际模型（R2）。ToolCallID 指向外层
// Agent/Task 工具的调用 id，与 SubagentStarted/Progress/Done 的 ToolCallID 同一
// 命名空间。独立事件类型，不复用 SubagentProgress——那条事件的消费方对
// ToolUses/TotalTokens/LastToolName 是无条件赋值，塞一个只带模型的 SubagentInfo
// 会把已累计的进度清零；模型改走本事件，只更新模型字段，不清空既有累计态（R4）。
type SubagentModel struct {
	ToolCallID string
	Model      string
}

// Retry 非终止 backend 重试通知。
type Retry struct {
	Message string
	Details string
	Attempt int
	Max     int
}

// UsageUpdate per-API-call usage 上报。TotalInputTokens 由各 runtime translator
// 按 family 聚合(Anthropic = prompt + cached + cacheCreation;OpenAI = prompt),
// 供 chat_svc 直接 patch assistantMsg 与 emit StreamUsage,前端不再做家族判断。
// ContextWindow 可选；runtime 已探到时与 usage 同帧携带，避免独立窗口事件在
// 前端订阅建立前丢失后留下「有 usage、无分母」的状态。
type UsageUpdate struct {
	Usage            *provider.Usage
	TotalInputTokens int
	ContextWindow    int
}

// UsageReported 后端报出一笔或几笔已经花掉的 token,供宿主记账(usage_svc)。
//
// 它与 UsageUpdate 是两件事,刻意分成两个事件:UsageUpdate 说的是「模型此刻看到多大的
// 上下文」,是可以丢的预览、每条消息投影成一帧;这里说的是「花了多少」,一笔都不能丢,
// 而且子代理、ACP、累计值结算这些来源根本没有对应的上下文占用可报。
//
// 消费口径:宿主在事件循环入口就把它取走,**不进** dispatcher、不推界面、不当预览帧发给
// 对端。它没有 EventKind,也过不了 wire:执行方先把它入账,再以 UsageRecorded 逐笔转发。
type UsageReported struct{ Entries []usage.Entry }

// UsageRecorded 是执行端账本里的一笔,原样转给发起会话的那台机器。
//
// 它只以带序号的持久帧出现:断线时补得回来,重放时带同一个去重标识。时刻、归属与由谁上报
// 都在执行端记账那一刻定下,收到的一侧照抄,不补时间、不重新结算。收到的一侧同样在事件入口
// 取走它,不进 dispatcher、不影响任何显示。
type UsageRecorded struct {
	// Entry 是已经结算过的一笔,Reading 恒为 nil。
	Entry usage.Entry
	// RecordedAtMs 是执行端入账的时刻(毫秒),决定这一笔算在哪一天。
	RecordedAtMs  int64
	AgentSyncID   string
	ProjectSyncID string
	BackendType   string
	ProviderKey   string
	// ReportedBy 是向账号上报这一笔的执行端;空 = 由发起会话的桌面端上报。
	ReportedBy devicefp.Carrier
}

// UsageLaneState 是一条线(主线或子代理)的用量上报状态。
type UsageLaneState string

const (
	// UsageLaneReported 已接入:逐笔发 UsageReported,并通过 runtimes/usagetest 的契约用例。
	UsageLaneReported UsageLaneState = "reported"
	// UsageLaneNotReported 明确不上报:后端给不出,或并在另一条线里分不开。Reason 说明为什么。
	UsageLaneNotReported UsageLaneState = "not_reported"
)

// UsageLane 是一条线的声明;State 不是 UsageLaneReported 时 Reason 必填。
type UsageLane struct {
	State  UsageLaneState
	Reason string
}

// UsageReporting 是一个 runtime 对用量上报的声明。
type UsageReporting struct {
	Main     UsageLane
	Subagent UsageLane
}

// UsageReporter 由每个注册的 runtime 实现。它不参与运行:没有声明的 runtime 会让
// runtimes/usagetest 的契约测试失败,新后端因此不可能悄悄漏记用量。
type UsageReporter interface {
	UsageReporting() UsageReporting
}

// ContextWindowUpdated 后端报出它自己实际用的上下文窗口时 emit。
// Codex 读 app-server modelContextWindow；Claude Code 只报用户在 CLI 自己的设置里定下的；
// Pi Agent 用 Pi RPC get_state.model.contextWindow 启动，并由
// get_session_stats.contextUsage.contextWindow 校正。
//
// 只报后端自己的数字：Agentre 随启动参数下发的那个（供应商模型上填的，或从模型资料查到的）
// 被后端原样报回来不算 —— 它会随配置与资料变，存成实测值就再也跟不上了。
//
// Tokens=0 且 Model 非空表示：这一轮跑的是 Model，后端没有自己的数字。之前报过的作废，由
// 宿主按「供应商模型上填的 → 模型资料」取。Tokens=0 且 Model 为空什么也没说。
type ContextWindowUpdated struct {
	Tokens int
	Model  string
}

// PlanUpdated runtime 上报的计划更新(claudecode TodoWrite / codex update_plan +
// plan delta)。Plan 携带 canonical 化的步骤 + 完整 Markdown,chat_svc 走 canonical
// 投影到 PlanBlock / PlanUpdateCard,不必再各自适配 wire 格式。
type PlanUpdated struct{ Plan canonical.PlanUpdate }

// CompactBoundary runtime 上报的会话上下文压缩边界(claudecode 的
// system{subtype:"compact_boundary"} 帧;codex 的 contextCompaction item /
// thread/compacted notification)。chat_svc 据此持久化一条
// role=system 的边界 message + emit StreamCompactBoundary,前端折叠旧上下文。
//
// 任一字段为零值表示 CLI 没下发对应 compact_metadata 字段,
// 前端按零值退化展示(不显示数字 / trigger label / 耗时)。
type CompactBoundary struct {
	PreTokens  int
	PostTokens int    // 压缩后保留的 token 数 (摘要 + 必要历史)
	Trigger    string // "auto" | "manual"
	DurationMs int    // 压缩耗时,毫秒
}

// RuntimeStatus runtime 上报的会话级运行状态字符串。当前 claudecode 用它表达
// "compacting" / "requesting" 等带状态的过渡阶段 —— /compact 启动到 compact_boundary
// 之间这段时间持续生效,chat_svc 据此推送 stream event,前端 Composer 替换 typing
// indicator 为 "正在压缩上下文…" chip。
//
// 空 Status 视为"清理/重置"信号,runtime translator 自己决定是否 emit;chat_svc 只
// 关心最后一次非空 Status 和后续 done/error/compact_boundary 之间的窗口。
type RuntimeStatus struct {
	Status string
}

// UserMessageEvent (R18):一轮的用户消息,携带该轮的用户文本与提交方设备身份
// (指纹 + 显示名)。它由宿主的用户消息行投影而来,以**持久帧**的身份出去一次 ——
// 消费方据它在转录里落成一行用户消息 + 来源标识(「来自 <设备名>」),并据它区分
// 「别人发起的一轮」与「自主续轮」(纯 assistant,没有这一帧)。
//
// 只有一个来源:宿主不另注入同样内容的**预览标记** —— 拿帧重建转录的消费方对每条
// user_message 都新建一条用户消息、不去重,两个来源就会把同一句话画成两条。本机(桌面端)
// 自己发的那一句不带 SourceDevice,不盖来源,单端界面零变化。
// SourceDeviceName 缺失时保持空,前端回退到指纹。
type UserMessageEvent struct {
	Text             string
	SourceDevice     devicefp.Initiator
	SourceDeviceName string
	Origin           *TurnOrigin
	// SurfaceReplies 有多份时，这一条由几条排队的回话合并而成。
	SurfaceReplies []SurfaceReply
	// Note 见 SteerNote。
	Note SteerNote
}

// UnrecognizedBlock 一条发送方投射不出来的转录块,原样往下送(见
// EventUnrecognizedBlock)。BlockType 是存储层记的块类型,Data 是它的载荷字节 ——
// 两者都不解释、不重新序列化:发送方读不懂的东西,只有原样传下去才有被读懂的机会。
type UnrecognizedBlock struct {
	BlockType string
	Data      json.RawMessage
}

// ImageBlockEvent 一条用户消息里的图片附件(见 EventImage)。
//
// 形状照 cago 的 blocks.ImageBlock:媒体类型,加上互斥的两格字节来源。**不重新编码**
// —— 内联那一格装的就是块里存着的那些字节,原样过线。
//
// 两格都空是合法的坏数据:画不出图,但事件照发。消费方据此说得出「这里有一张取不到
// 的图」,而不是让转录里凭空少一块(与 UnrecognizedBlock 同一条纪律)。
type ImageBlockEvent struct {
	MediaType string
	// Inline 是图片字节本身。过 protobuf 时它是 bytes,wireview 的 messageMap 按
	// BytesKind 投成裸 base64 —— 这正是要的:图片字节从来不是 JSON,走 putRawJSON
	// 只会白包一层 {"$b64": ...}。
	Inline []byte
	// URL 是外部引用那一格。今天没有任何产生方填它,消费方仍要认:填了就按它取图,
	// 而不是当作缺失。
	URL string

	// 以下几格只在一条**没有文字**的用户消息的第一张图上填:这样的消息没有 UserMessageEvent,
	// 首张图就替它带着那几件事。StartsMessage 标出消息从这里开始 —— 没有它,这张图会被读成
	// 上一条用户消息的附件。
	StartsMessage    bool
	SourceDevice     devicefp.Initiator
	SourceDeviceName string
	Note             SteerNote
}

// Done turn 正常结束,并带上这一轮的统计。
//
// 四个字段由**收口这一轮的那一层**填,而不是 runtime:桌面端 chat_svc 在 finishTurn
// 里算完(口径见 internal/pkg/turnstats)顺手落库,同一份数一并送给对端订阅者;
// runtime 自己 emit 的 Done 一律留零,而零读作「没上报」,不是「零耗时」。
//
// agentred 把同样四个数填在 RunResultDoneFrame 上而不是这里:它在事件流之上量表,
// 知道结果时 Done 早就转发出去了。两个生产者各用自己填得起的载体,落点(共享包
// 转录投影器的 done 分支)是同一个。
type Done struct {
	Model        string
	DurationMs   int
	FirstTokenMs int
	TokensPerSec float64
}

// ErrorEvent turn 因错误中止;Err 携带原因。
type ErrorEvent struct{ Err error }

// UnsupportedRequestPurpose is the closed vocabulary of "what the backend was
// trying to do" categories for UnsupportedRequestNotice. It is intentionally
// not the protocol method name: spec 2026-09-17 "Unsupported Hermes requests"
// requires the transcript to read like "Hermes 请求了〈用途〉…", never a raw
// method or param, and the UI resolves the sentence through i18n keyed on
// these values (agentre-ui never renders a backend-supplied string here).
type UnsupportedRequestPurpose string

const (
	UnsupportedRequestSudoPassword   UnsupportedRequestPurpose = "sudo_password"
	UnsupportedRequestSecret         UnsupportedRequestPurpose = "secret"
	UnsupportedRequestVaultUnlock    UnsupportedRequestPurpose = "vault_unlock"
	UnsupportedRequestVaultSaveLogin UnsupportedRequestPurpose = "vault_save_login"
	UnsupportedRequestVaultCode      UnsupportedRequestPurpose = "vault_code"
	UnsupportedRequestTerminalRead   UnsupportedRequestPurpose = "terminal_read"
	UnsupportedRequestPreviewRead    UnsupportedRequestPurpose = "preview_read"
	UnsupportedRequestWindowRead     UnsupportedRequestPurpose = "window_read"
	UnsupportedRequestPreviewAct     UnsupportedRequestPurpose = "preview_act"
	UnsupportedRequestTour           UnsupportedRequestPurpose = "tour"
	// UnsupportedRequestUnknown is a reverse request whose method Agentre does
	// not recognize at all (answered "method not found").
	UnsupportedRequestUnknown UnsupportedRequestPurpose = "unknown"
)

// UnsupportedRequestNotice is emitted when a backend reverse request has no
// answering capability in Agentre and was already answered immediately at the
// transport boundary (design decision 4; see hermes/frame.go's
// unsupportedServerRequests). It carries only the closed Purpose vocabulary —
// never the protocol method name or raw params, which must never reach an
// event, the transcript or a log line.
type UnsupportedRequestNotice struct {
	Purpose UnsupportedRequestPurpose
}

// ModelFallback 模型的安全机制拦下了这条回复,CLI 当场把会话换到另一个模型(claudecode 的
// system.model_refusal_fallback 帧)。From / To 是模型 id,Reason 是拦截类别(如 "cyber"),
// 未给时为空。
type ModelFallback struct {
	From   string
	To     string
	Reason string
}

func (TextDelta) isEvent()                {}
func (ThinkingDelta) isEvent()            {}
func (OutputActivity) isEvent()           {}
func (ToolCall) isEvent()                 {}
func (ToolResult) isEvent()               {}
func (SteerConsumed) isEvent()            {}
func (UserAskRequest) isEvent()           {}
func (UserAskResolved) isEvent()          {}
func (ToolPermissionRequest) isEvent()    {}
func (ToolPermissionResolved) isEvent()   {}
func (ExecApprovalRequested) isEvent()    {}
func (ExecApprovalResolved) isEvent()     {}
func (PermissionModeChanged) isEvent()    {}
func (SubagentStarted) isEvent()          {}
func (SubagentProgress) isEvent()         {}
func (SubagentDone) isEvent()             {}
func (SubagentModel) isEvent()            {}
func (Retry) isEvent()                    {}
func (UsageUpdate) isEvent()              {}
func (UsageReported) isEvent()            {}
func (UsageRecorded) isEvent()            {}
func (ContextWindowUpdated) isEvent()     {}
func (PlanUpdated) isEvent()              {}
func (CompactBoundary) isEvent()          {}
func (RuntimeStatus) isEvent()            {}
func (UserMessageEvent) isEvent()         {}
func (UnrecognizedBlock) isEvent()        {}
func (ImageBlockEvent) isEvent()          {}
func (Done) isEvent()                     {}
func (ErrorEvent) isEvent()               {}
func (ToolApprovalRequested) isEvent()    {}
func (ToolApprovalResolved) isEvent()     {}
func (PluginPage) isEvent()               {}
func (PluginNotice) isEvent()             {}
func (UnsupportedRequestNotice) isEvent() {}
func (ModelFallback) isEvent()            {}

type ExecApprovalResolution struct {
	Status   string
	Decision string
}

// ExecApprovalSink resolves a pending Gateway exec approval for the active
// AgentRE chat session. Implementations must validate Decision against the
// request's allowedDecisions before producing any side effect.
type ExecApprovalSink interface {
	ResolveExecApproval(ctx context.Context, sessionID int64, approvalID, decision string) (ExecApprovalResolution, error)
}
