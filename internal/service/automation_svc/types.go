// Package automation_svc 是「自动化」的服务层：定义读写（列表 / 读取 / 新建 / 更新 /
// 删除 / 启停）、数据源脚本执行与试运行（spec docs/specs/2026-12-10-automation.md
// 「自动化的组成」「数据源脚本」）。触发管线、运行记录与调度另外接在它上面。
package automation_svc

import (
	"encoding/json"

	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// EnvVar 是数据源脚本的一个环境变量。密钥的值只存在执行设备上，读出来是占位
// Placeholder；Missing 只在该变量是密钥、本机就是执行设备且没有值时为 true
// （界面据此提示「需在 <设备名> 上填写」）。
type EnvVar struct {
	Key     string `json:"key"`
	Value   string `json:"value"`
	Secret  bool   `json:"secret"`
	Missing bool   `json:"missing,omitempty"`
}

// AutomationExecutionDevice 是一条自动化的执行设备（只有它跑定时 / 拉远程事件 / 跑
// 数据源脚本）。未登录账号时整个字段为 null（执行设备就是本机，界面不显示）。
// NameKnown 为 false 表示没读到账号的设备清单：Name 为空时那是「不知道」而不是
// 「已移除」，界面不能声称有人没人跑。
type AutomationExecutionDevice struct {
	Fingerprint devicefp.Carrier `json:"fingerprint"`
	Name        string           `json:"name"`
	NameKnown   bool             `json:"nameKnown"`
	Online      bool             `json:"online"`
	IsCurrent   bool             `json:"isCurrent"`
}

// AutomationSchedule 定时触发。cron 是 5 段表达式，时间按 Timezone 解释。
type AutomationSchedule struct {
	Enabled  bool   `json:"enabled"`
	Cron     string `json:"cron"`
	Timezone string `json:"timezone"`
}

// AutomationSource 数据源脚本。
type AutomationSource struct {
	Enabled         bool     `json:"enabled"`
	Interpreter     string   `json:"interpreter"`
	InterpreterPath string   `json:"interpreterPath"`
	Script          string   `json:"script"`
	Env             []EnvVar `json:"env"`
}

// AutomationAction 是「调用 Agent」的执行归属，与任务卡同一组字段；0 / 空 = 跟随。
type AutomationAction struct {
	ProjectID         int64            `json:"projectId"`
	AgentID           int64            `json:"agentId"`
	EngineProfileID   int64            `json:"engineProfileId"`
	DeviceFingerprint devicefp.Carrier `json:"deviceFingerprint"`
	LLMProviderKey    string           `json:"llmProviderKey"`
	LLMModelKey       string           `json:"llmModelKey"`
	PermissionMode    string           `json:"permissionMode"`
	Prompt            string           `json:"prompt"`
}

// AutomationLastRun 是列表 / 头部展示的「上次运行」：最近一条运行记录的状态与触发时间。
type AutomationLastRun struct {
	Status string `json:"status"`
	At     int64  `json:"at"`
}

// AutomationItem 是自动化的完整定义（Wails 绑定直接用这份 DTO）。
type AutomationItem struct {
	ID      int64  `json:"id"`
	SyncID  string `json:"syncId"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	// ExecutionDevice 未登录账号时为 null。
	ExecutionDevice *AutomationExecutionDevice `json:"executionDevice"`
	Schedule        AutomationSchedule         `json:"schedule"`
	WebhookEnabled  bool                       `json:"webhookEnabled"`
	Source          AutomationSource           `json:"source"`
	Action          AutomationAction           `json:"action"`
	NextRunAt       int64                      `json:"nextRunAt"`
	LastCheckedAt   int64                      `json:"lastCheckedAt"`
	LastRun         *AutomationLastRun         `json:"lastRun"`
}

// SaveAutomationRequest 是新建 / 更新的入参（ID 只在更新时有意义）。
// ExecutionDeviceFingerprint 为空即「本机」；Secret 变量的 Value 传占位串表示保留
// 已存的值（见 ReadPlaceholder）。
type SaveAutomationRequest struct {
	ID                         int64              `json:"id"`
	Name                       string             `json:"name"`
	Enabled                    bool               `json:"enabled"`
	ExecutionDeviceFingerprint devicefp.Carrier   `json:"executionDeviceFingerprint"`
	Schedule                   AutomationSchedule `json:"schedule"`
	WebhookEnabled             bool               `json:"webhookEnabled"`
	Source                     AutomationSource   `json:"source"`
	Action                     AutomationAction   `json:"action"`
}

// TriggerEvent 是本次合并进来的一个远程 / Webhook 触发事件，原样进脚本 stdin。
type TriggerEvent struct {
	ID         string            `json:"id"`
	Source     string            `json:"source"`
	ReceivedAt int64             `json:"receivedAt"`
	Headers    map[string]string `json:"headers"`
	Body       json.RawMessage   `json:"body"`
}

// SourceItem 是一条条目。Seen 表示这条自动化之前（或这同一批里更早）已经交给过
// Agent 同一个 dedupeKey，界面在试运行里标「已处理过」。
type SourceItem struct {
	Title     string          `json:"title"`
	DedupeKey string          `json:"dedupeKey,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	Seen      bool            `json:"seen"`
}

// SourceResult 是一次数据源执行（或「没有数据源时的条目推导」）的结果。它本身不带
// 任何写操作：state / 去重 / 运行记录都由触发管线在派发成功后落。
type SourceResult struct {
	// Ran 表示这次真的跑了脚本；没有数据源时 false，其余字段只有条目有意义。
	Ran        bool   `json:"ran"`
	ExitCode   int    `json:"exitCode"`
	TimedOut   bool   `json:"timedOut"`
	DurationMs int64  `json:"durationMs"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	ParseError string `json:"parseError"`
	Truncated  bool   `json:"truncated"`
	// Failed 是「这次不能派发」：非零退出、超时、输出被截断、stdout 不是合法 JSON。
	Failed bool   `json:"failed"`
	Reason string `json:"reason"`
	// State 是下一次要保存的 state（脚本省略时沿用上一次的）。
	State string `json:"state"`
	// Items 是全部条目（含已处理过的），NewItems 是这次算新条目的那些。
	Items    []SourceItem `json:"items"`
	NewItems []SourceItem `json:"newItems"`
}

// DryRunRequest 是试运行入参：AutomationID > 0 时用它解析占位密钥与 state（草稿
// 可能还没保存过，那时两者都为空）。
type DryRunRequest struct {
	AutomationID int64                  `json:"automationId"`
	Draft        *SaveAutomationRequest `json:"draft"`
}

// DryRunResult 是试运行结果。试运行什么也不写：不改 state、不写去重、不写运行记录、
// 不调用 Agent。
type DryRunResult struct {
	ExitCode   int          `json:"exitCode"`
	DurationMs int64        `json:"durationMs"`
	TimedOut   bool         `json:"timedOut"`
	Failed     bool         `json:"failed"`
	Reason     string       `json:"reason"`
	Stdout     string       `json:"stdout"`
	Stderr     string       `json:"stderr"`
	ParseError string       `json:"parseError"`
	Truncated  bool         `json:"truncated"`
	Items      []SourceItem `json:"items"`
	NewCount   int          `json:"newCount"`
	// Prompt 是按草稿模板与这次的新条目渲染出的提示词。
	Prompt string `json:"prompt"`
}

// AutomationWebhook 是 Webhook 管理界面的那一份数据：地址一直可见，HasSecret 只说设没设
// 签名密钥 —— 密钥本身从不下发、也不进日志。
type AutomationWebhook struct {
	URL       string `json:"url"`
	HasSecret bool   `json:"hasSecret"`
}

// InterpreterOption 是某解释器在本机的可用性，供前端下拉过滤 / 置灰 / 占位。
type InterpreterOption struct {
	Key       string `json:"key"`
	Path      string `json:"path"`
	Installed bool   `json:"installed"`
}

// 触发结果（Trigger 的 Outcome），是「这次触发最后落在哪里」的词表。
const (
	TriggerOutcomeStarted        = "started"
	TriggerOutcomeQueued         = "queued"
	TriggerOutcomeMerged         = "merged"
	TriggerOutcomeNoItems        = "no_items"
	TriggerOutcomeSkipped        = "skipped"
	TriggerOutcomeScriptFailed   = "script_failed"
	TriggerOutcomeDispatchFailed = "dispatch_failed"
	// TriggerOutcomeSent 表示这条自动化由另一台设备执行：触发事件已经交给 server 收件箱，
	// 这台机器上没有开任何会话。
	TriggerOutcomeSent = "sent"
)

// TriggerRequest 是一次触发。Events 是收件箱交来的远程 / Webhook 事件（定时与本机
// 手动为空）。
type TriggerRequest struct {
	AutomationID int64          `json:"automationId"`
	Source       string         `json:"source"`
	Events       []TriggerEvent `json:"events"`
}

// TriggerResult 交回这次触发的结果。Outcome 是上面的词表，Status 是运行记录状态
// （没有记录时等于 Outcome），RunID 为 0 表示这次没有留下记录，Reason 是给人看的原因。
type TriggerResult struct {
	Outcome string `json:"outcome"`
	RunID   int64  `json:"runId"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	// DeviceName / DeviceOnline 只在 Outcome = sent 时有值：界面据此写「已发送给 <设备名>」，
	// 离线时提示设备上线后执行。
	DeviceName   string `json:"deviceName,omitempty"`
	DeviceOnline bool   `json:"deviceOnline,omitempty"`
}

// RunItem 是运行记录里的一条条目（payload 只进提示词，不在列表里重复回传）。
type RunItem struct {
	Title     string `json:"title"`
	DedupeKey string `json:"dedupeKey,omitempty"`
}

// RunSession 是运行记录关联的会话；没有会话时为 null。
type RunSession struct {
	ID                int64            `json:"id"`
	ConversationID    string           `json:"conversationId"`
	Title             string           `json:"title"`
	DeviceFingerprint devicefp.Carrier `json:"deviceFingerprint"`
	DeviceName        string           `json:"deviceName"`
}

// AutomationRunItem 是一条运行记录（Wails 绑定直接用这份 DTO）。
type AutomationRunItem struct {
	ID         int64       `json:"id"`
	Status     string      `json:"status"`
	Trigger    string      `json:"trigger"`
	FiredAt    int64       `json:"firedAt"`
	StartedAt  int64       `json:"startedAt"`
	FinishedAt int64       `json:"finishedAt"`
	DurationMs int64       `json:"durationMs"`
	Items      []RunItem   `json:"items"`
	ItemCount  int         `json:"itemCount"`
	Prompt     string      `json:"prompt"`
	Reason     string      `json:"reason"`
	Session    *RunSession `json:"session"`
}
