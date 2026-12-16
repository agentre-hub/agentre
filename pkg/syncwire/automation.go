package syncwire

import (
	"encoding/json"
	"unicode/utf8"
)

// 本文件是桌面端（执行设备）与 server 之间「自动化」账号侧的 HTTP/JSON 契约:触发收件箱、
// 运行记录上报与读取、远程立即运行、Webhook 管理。server 不执行自动化、不跑脚本,只排队与
// 存记录;执行设备拉取事件后走与定时触发同一条本地管线。
//
// 与 devicefacts.go 同一套约定:snake_case 字段、标准 {"code","msg","data"} 信封、账号凭据认证。
// 运行记录上报里**没有**环境变量值、脚本正文、Webhook 请求体或签名 —— automation_test.go
// 的字段守卫钉住这一条。

// ── 触发收件箱（执行设备 → server）──────────────────────────────────────────

// PathAutomationInboxClaim 是执行设备认领收件箱事件的端点:POST AutomationInboxClaimRequest,
// 应答 AutomationInboxClaim。只交回调用设备是其执行设备的那些自动化的事件;认领后
// AutomationClaimLease 内不再交给别的请求。
const PathAutomationInboxClaim = "/v1/automations/inbox/claim"

// PathAutomationInboxAck 是执行设备确认已持久处理事件的端点:POST
// AutomationInboxAckRequest,应答空 data。
const PathAutomationInboxAck = "/v1/automations/inbox/ack"

// ── 运行记录（执行设备 ↔ server）─────────────────────────────────────────────

// PathAutomationRuns 是运行记录端点:POST AutomationRunsRequest 上报一批记录,应答
// AutomationRunsResult;GET ?automation_sync_id=&limit= 读取一条自动化的记录,应答
// AutomationRunsList。
const PathAutomationRuns = "/v1/automations/runs"

// PathAutomationLastRuns 是「每条自动化最近一次运行」端点:GET,应答
// AutomationLastRunsList。桌面端列表页与网页端都用它,避免为每条自动化各查一次。
const PathAutomationLastRuns = "/v1/automations/last-runs"

// ── 立即运行与 Webhook（任意一台桌面端 / 桌面端管理界面 → server）─────────────

// PathAutomationRun 是「在执行设备上立即运行」端点:POST AutomationRunRequest,应答
// AutomationRunResult。网页端、非执行设备与 agrctl 账号模式都走它。
const PathAutomationRun = "/v1/automations/run"

// PathAutomationWebhook 是查看 / 开启 Webhook 地址的端点:POST AutomationWebhookRequest,
// 应答 AutomationWebhook。第一次调用时 server 生成地址。
const PathAutomationWebhook = "/v1/automations/webhook"

// PathAutomationWebhookRotate 是「重新生成地址」的端点:POST AutomationWebhookRequest
// (只用到 automation_sync_id),旧地址立即失效,应答 AutomationWebhook。
const PathAutomationWebhookRotate = "/v1/automations/webhook/rotate"

// PathAutomationWebhookSecret 是设置 / 清除签名密钥的端点:POST
// AutomationWebhookSecretRequest(secret 为空 = 清除),应答 AutomationWebhook。
const PathAutomationWebhookSecret = "/v1/automations/webhook/secret" //nolint:gosec // G101: 这是 HTTP 路径常量,不是凭据。

// Webhook 事件的来源与运行记录的触发来源词表(与 pkg/wire 的跨端词表同一套)。
const (
	AutomationEventSourceRemote  = "remote"
	AutomationEventSourceWebhook = "webhook"
)

// 两端共享的上限。桌面端据此裁剪 / 分批,server 据此拒绝超限请求;数字写在一个地方,
// 两边不许各抄一份。
const (
	// AutomationEventBodyLimit 是一个 Webhook / 远程触发事件的请求体上限(字节)。
	AutomationEventBodyLimit = 256 * 1024
	// AutomationReportTextLimit 是运行记录里 prompt 与 reason 各自的上限(字节)。
	AutomationReportTextLimit = 256 * 1024
	// AutomationReportMaxRuns 是一次上报请求里最多的运行记录条数。
	AutomationReportMaxRuns = 20
	// AutomationReportRequestLimit 是一次上报请求的 JSON 正文上限(字节)。
	AutomationReportRequestLimit = 2 * 1024 * 1024
	// AutomationInboxClaimLimit 是一次认领最多交回的事件条数。
	AutomationInboxClaimLimit = 50
	// AutomationEventRetentionMs 是未认领事件在 server 上保留的时长(24 小时)。
	AutomationEventRetentionMs int64 = 24 * 60 * 60 * 1000
	// AutomationClaimLeaseMs 是一次认领的独占时长(10 分钟):未确认的事件租约到期后重新可取。
	AutomationClaimLeaseMs int64 = 10 * 60 * 1000
	// AutomationRunsKeptPerAutomation 是 server 为每条自动化保留的运行记录条数。
	AutomationRunsKeptPerAutomation = 200
)

// AutomationTruncatedMarker 是桌面端按 AutomationReportTextLimit 裁剪 prompt / reason 时
// 附在末尾的可见标记。裁剪点落在 rune 边界上,结果永远是合法 UTF-8。
const AutomationTruncatedMarker = "\n…[truncated]"

// TruncateAutomationReportText 把一段运行记录文本裁到 AutomationReportTextLimit 以内(含
// 标记),不切开多字节字符。未超限时原样返回。
func TruncateAutomationReportText(s string) string {
	if len(s) <= AutomationReportTextLimit {
		return s
	}
	keep := AutomationReportTextLimit - len(AutomationTruncatedMarker)
	if keep < 0 {
		keep = 0
	}
	cut := s[:keep]
	// 按字节截断可能切开一个多字节字符:只从末尾退到合法 UTF-8 边界。
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut + AutomationTruncatedMarker
}

// AutomationInboxClaimRequest 是一次收件箱认领。Limit <= 0 表示按
// AutomationInboxClaimLimit 处理。
type AutomationInboxClaimRequest struct {
	Limit int `json:"limit"`
}

// AutomationTriggerEvent 是收件箱里的一条远程 / Webhook 触发事件。Body 是请求体原样
// (JSON 保留结构,非 JSON 存为字符串);Headers 只含 server 裁剪后保留的少数请求头。
type AutomationTriggerEvent struct {
	EventID          string            `json:"event_id"`
	AutomationSyncID string            `json:"automation_sync_id"`
	Source           string            `json:"source"`
	ReceivedAt       int64             `json:"received_at"`
	Headers          map[string]string `json:"headers"`
	Body             json.RawMessage   `json:"body"`
}

// AutomationInboxClaim 是一次认领的应答。More 表示还有事件没交回,调用方可以接着认领。
type AutomationInboxClaim struct {
	Events []AutomationTriggerEvent `json:"events"`
	More   bool                     `json:"more"`
}

// AutomationInboxAckRequest 确认一批已经**持久处理**的事件:确认之后 server 不再交回它们。
type AutomationInboxAckRequest struct {
	EventIDs []string `json:"event_ids"`
}

// AutomationRunReportItem 是运行记录里的一条条目。payload 只进提示词,不跨端回传。
type AutomationRunReportItem struct {
	Title     string `json:"title"`
	DedupeKey string `json:"dedupe_key,omitempty"`
}

// AutomationRunReport 是一次运行在 server 上的一份快照。run_uid 是稳定标识:同一 uid
// 的上报幂等(按 revision 只前进不后退)。它是**追加型日志**,不是可编辑实体,不进
// sync_objects。
//
// 这个类型刻意不带任何执行环境:没有环境变量值、脚本正文、Webhook 请求体、请求头或签名。
type AutomationRunReport struct {
	RunUID           string `json:"run_uid"`
	Revision         int64  `json:"revision"`
	AutomationSyncID string `json:"automation_sync_id"`
	Status           string `json:"status"`
	Trigger          string `json:"trigger"`
	FiredAt          int64  `json:"fired_at"`
	StartedAt        int64  `json:"started_at"`
	FinishedAt       int64  `json:"finished_at"`
	DurationMs       int64  `json:"duration_ms"`
	ItemCount        int    `json:"item_count"`
	// Items 只带标题与去重键;整份条目(含 payload)留在执行设备本地。
	Items []AutomationRunReportItem `json:"items"`
	// Prompt 是这次发送给 Agent 的提示词,按 AutomationReportTextLimit 裁剪。
	Prompt string `json:"prompt"`
	// Reason 是给人看的原因(失败 / 跳过 / 排队),按 AutomationReportTextLimit 裁剪。
	Reason                   string `json:"reason"`
	ConversationID           string `json:"conversation_id"`
	SessionTitle             string `json:"session_title"`
	SessionDeviceFingerprint string `json:"session_device_fingerprint"`
	SessionDeviceName        string `json:"session_device_name"`
}

// AutomationRunsRequest 是一批运行记录上报。至多 AutomationReportMaxRuns 条、正文至多
// AutomationReportRequestLimit 字节。
type AutomationRunsRequest struct {
	Runs []AutomationRunReport `json:"runs"`
}

// AutomationRunsResult 是一批上报的结果:Accepted 是持久化的 run_uid;Gone 是 server
// 上自动化已不存在的 run_uid —— 客户端据此停止再上报这些记录。
type AutomationRunsResult struct {
	Accepted []string `json:"accepted"`
	Gone     []string `json:"gone"`
}

// AutomationRunsList 是读取运行记录的应答(新的在前)。
type AutomationRunsList struct {
	Runs []AutomationRunReport `json:"runs"`
}

// AutomationLastRun 是某条自动化最近一次运行的状态与触发时刻。
type AutomationLastRun struct {
	AutomationSyncID string `json:"automation_sync_id"`
	Status           string `json:"status"`
	FiredAt          int64  `json:"fired_at"`
}

// AutomationLastRunsList 是「每条自动化最近一次运行」的应答。
type AutomationLastRunsList struct {
	Runs []AutomationLastRun `json:"runs"`
}

// AutomationRunRequest 是「在执行设备上立即运行」:server 把它写成一条 remote 收件箱事件。
type AutomationRunRequest struct {
	AutomationSyncID string `json:"automation_sync_id"`
}

// AutomationRunDevice 是接收这次远程运行的执行设备(交回给界面写「已发送给 <设备名>」)。
type AutomationRunDevice struct {
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`
	Online      bool   `json:"online"`
}

// AutomationRunResult 是远程立即运行的应答。
type AutomationRunResult struct {
	EventID string              `json:"event_id"`
	Device  AutomationRunDevice `json:"device"`
}

// AutomationWebhookRequest 是查看 / 开启 / 重新生成 Webhook 地址的入参。
type AutomationWebhookRequest struct {
	AutomationSyncID string `json:"automation_sync_id"`
}

// AutomationWebhook 是 Webhook 管理界面的那一份数据:地址一直可见(不只在开启时显示一次),
// HasSecret 只说设没设签名密钥 —— 密钥本身从不下发。
type AutomationWebhook struct {
	URL       string `json:"url"`
	HasSecret bool   `json:"has_secret"`
}

// AutomationWebhookSecretRequest 设置 / 清除签名密钥(Secret 为空 = 清除)。
type AutomationWebhookSecretRequest struct {
	AutomationSyncID string `json:"automation_sync_id"`
	Secret           string `json:"secret"`
}
