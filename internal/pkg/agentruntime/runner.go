package agentruntime

//go:generate mockgen -source runner.go -destination mock_agentruntime/mock_runner.go

import (
	"context"
	"encoding/json"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/agents/provider"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// EventKind 统一事件离散类型。chat_svc 按这个枚举做 switch。
type EventKind string

const (
	EventTextDelta     EventKind = "text_delta"
	EventThinkingDelta EventKind = "thinking_delta"
	// EventOutputActivity 模型开始产出一个输出块(含工具入参这类不可见输出)。
	// 纯计时信号,只用于记首 token,见 event.go 的 OutputActivity。
	EventOutputActivity EventKind = "output_activity"
	EventToolUseStart   EventKind = "tool_use_start"
	EventToolUseEnd     EventKind = "tool_use_end"
	EventToolResult     EventKind = "tool_result"
	EventSteerConsumed  EventKind = "steer_consumed"
	// subagent 生命周期（claudecode 与 Pi runtime 产生；codex 不发）。
	// Pi 的 stateful drain 在这里承载 parallel/chain 的 mode + runs 全量快照；
	// claudecode 是单运行生产者，不填 Runs。
	EventSubagentStarted  EventKind = "subagent_started"
	EventSubagentProgress EventKind = "subagent_progress"
	EventSubagentDone     EventKind = "subagent_done"
	// EventSubagentModel claudecode 从 subagent 内部帧解析出的实际模型（R2：实际执行
	// 覆盖调用意图）。独立事件类型，刻意不复用 EventSubagentProgress ——
	// SubagentProgressHandler 对 ToolUses/TotalTokens/LastToolName 是无条件赋值，混进
	// 一个只带模型的 SubagentInfo 会把已累计的进度清零（R4）。chat_svc 把它并入对应
	// 派遣的 subagent 累计态，只更新模型字段。first-wins（R3，同一子代理只认第一次）
	// 由 chat_svc 累计态负责；claudecode 侧每次遇到都如实产出，不做去重。
	EventSubagentModel EventKind = "subagent_model"
	// EventAskUserQuestion backend 检测到 ask_user_question 类型的工具调用
	// 时 emit（Claude Code 的内置 AskUserQuestion、Codex / 内置 Agent
	// 后续注册的同语义 function tool 都翻译到这里）。service 接住后 push
	// 给前端渲染卡片；用户答完后通过 AskAnswerSink 反向投回给具体 backend，
	// 由 backend 各自实现"同 turn 注入答案"的协议细节。
	EventAskUserQuestion EventKind = "ask_user_question"
	// EventAskUserQuestionAnswered backend 完成 SubmitAnswer 反向投回后 emit。
	// 用于把 Answered/Skipped/Answers 状态写回 acc 里那条 AskUserQuestionBlock,
	// 这样 turn finalize 时 SetBlocks 落盘的 chat_messages.blocks 就是终态;
	// service 同时 forward 一条 StreamAskUserQuestion 给前端做兜底 merge。
	EventAskUserQuestionAnswered EventKind = "ask_user_question_answered"
	// EventPlanUpdated carries Codex collaboration plan updates. It is separate
	// from EventToolUseStart because the UI needs a visible assistant plan even
	// when Codex does not emit normal text in plan mode.
	EventPlanUpdated EventKind = "plan_updated"
	// EventToolPermissionRequest backend 收到 can_use_tool（除 AskUserQuestion 以外）
	// 时 emit。service 推前端渲染审批卡，用户决定 allow/deny 后通过
	// ToolPermissionSink 反向投回 backend。前端可以读 Input 自己 pretty-print。
	EventToolPermissionRequest EventKind = "tool_permission_request"
	// EventToolPermissionResolved backend 完成 SubmitToolPermission 反向投回后 emit。
	// service 把终态 patch 回 acc 里那条 ToolPermissionRequestBlock，并 forward
	// 一条 StreamToolPermissionResolved 给前端做兜底 merge。
	EventToolPermissionResolved EventKind = "tool_permission_resolved"
	// EventExecApprovalRequested / Resolved model the OpenClaw Gateway exec
	// approval lifecycle. Approval resolution is not tool execution completion.
	EventExecApprovalRequested EventKind = "exec_approval_requested"
	EventExecApprovalResolved  EventKind = "exec_approval_resolved"
	// EventToolApprovalRequested / Resolved 是 agent 内置写工具与插件工具
	// 服务端审批卡(tool_approval 块)的持久帧:请求一帧,终态再回填一帧。只由历史
	// 投影产出,见 event.go 的 ToolApprovalRequested。
	EventToolApprovalRequested EventKind = "tool_approval_requested"
	EventToolApprovalResolved  EventKind = "tool_approval_resolved"
	// EventPluginPage 是插件工具返回自带界面时落进转录的持久帧。
	EventPluginPage EventKind = "plugin_page"
	// EventPluginNotice 是会话开始时某个已授权插件不可用的行内提示帧。
	EventPluginNotice EventKind = "plugin_notice"
	// EventPermissionModeChanged claudecode CLI 通报自身 permission mode 已变更
	// （被动 ExitPlanMode 流程 / 主动 set_permission_mode 回执）。
	// chat_svc 接住后落 chat_sessions.permission_mode 并推 StreamSessionStatus patch。
	EventPermissionModeChanged EventKind = "permission_mode_changed"
	EventRetry                 EventKind = "retry"
	// EventUsage backend 在 turn 中途上报「本次 API call 之后模型当前看到的输入大小」。
	// claudecode 每个主 agent assistant 帧、codex 的 token_count notification 各产一条。
	// chat_svc 接住后更新 assistantMsg 的 token 列 + 落库 + emit StreamUsage 给前端，
	// 让 Composer 进度条在 turn 内随工具循环阶梯式刷新。Usage 字段必填，其它字段留空。
	EventUsage           EventKind = "usage"
	EventCompactBoundary EventKind = "compact_boundary"
	// EventRuntimeStatus backend 通报会话级运行状态字符串 (compacting / requesting ...)。
	// 与 EventPermissionModeChanged 同源帧但承载独立信号 —— chat_svc 推一条 stream
	// event,前端在 Composer / typing indicator 处显示 "正在压缩上下文…" 等过渡 chip。
	EventRuntimeStatus EventKind = "runtime_status"
	EventError         EventKind = "error"
	EventDone          EventKind = "done"
	// EventUserMessage (R18):一轮的用户消息(见 event.go 的 UserMessageEvent)。宿主
	// 把用户那一行落库后当场作为**持久帧**投影发布,它因此走既有的 runtime.event 通知
	// 与补齐,不需要额外的通知通道。它只有这一个来源 —— 同一句话发两遍,拿帧重建转录
	// 的消费方就画出两条。
	EventUserMessage EventKind = "user_message"
	// EventUnrecognizedBlock 携带一条发送方投射不出来的转录块,原样。
	//
	// 它存在是为了让「我投射不出这一块」本身过得了 wire,而不是被悄悄丢掉:
	// 历史合成的投影器只覆盖它认得的那几种块,而落库的块类型比它多(nested_tool_use /
	// nested_tool_result 今天就走这条路),摆一块不透明的内容好过转录里凭空少一段(R8)。
	//
	// 只有历史合成会产出它 —— 实时事件流里的一切本来就是密封事件。
	EventUnrecognizedBlock EventKind = "unrecognized_block"
	// EventImage 一条用户消息里的图片附件(见 event.go 的 ImageBlockEvent)。
	//
	// 它与 EventUnrecognizedBlock 的分工是「认得出 / 认不出」:图片块要是走后者兜底,
	// 消费方那一侧只画得出一段 base64 文本、还挂在助手名下。有了自己的判别值,消费方才
	// 认得出「这是一张图,而且是用户贴的」。
	//
	// 判别值与块类型同名(cago blocks.ImageBlock.Type() == "image"):两张词表本就不同,
	// 而同一样东西在两处叫同一个名字,比为了避嫌另起一个更不容易读错。
	EventImage EventKind = "image"
	// EventUnsupportedRequestNotice backend 自己无卡承接的反向请求已在传输层立即
	// 答复(如 Hermes sudo/secret/vault.* — 见 hermes/frame.go 的
	// unsupportedServerRequests)后 emit,只携带一个只读用途分类(event.go 的
	// UnsupportedRequestPurpose),从不携带协议方法名或原始参数(spec 2026-09-17
	// "Unsupported Hermes requests")。chat_svc 据此在转录里插入一条提示。
	EventUnsupportedRequestNotice EventKind = "unsupported_request_notice"
)

// SubagentInfo 是 runtime 层的 backend-neutral subagent 快照，由 EventSubagent*
// 事件以及外层 Agent 工具的 ToolUseEvent 携带。TaskID / SubagentType / Summary 这几格
// 镜像 claudecode.SubagentMeta；Mode/Runs 承载 Pi 的 normalized 单/并行/链式运行模型。
// Runs 是全量快照：消费者在非 nil 时整片替换，nil 表示这一档没有 runs（claudecode /
// local_bash 的卡就是这样）、不得清空已有 runs。Status 是所有 runs 的 aggregate 状态，
// 单个 run 状态保存在 Runs[i]。
type SubagentInfo struct {
	TaskID          string        `json:"taskId,omitempty"`
	SubagentType    string        `json:"subagentType,omitempty"`
	Kind            string        `json:"kind,omitempty"` // local_bash | local_agent | agrctl_send（区分后台 bash、subagent 与前台 agrctl send 卡；空=未知）
	TaskDescription string        `json:"taskDescription,omitempty"`
	Prompt          string        `json:"prompt,omitempty"`
	LastToolName    string        `json:"lastToolName,omitempty"`
	ToolUses        int           `json:"toolUses,omitempty"`
	TotalTokens     int           `json:"totalTokens,omitempty"`
	DurationMs      int           `json:"durationMs,omitempty"`
	Status          string        `json:"status,omitempty"` // aggregate: waiting | running | completed | partial | failed | canceled | skipped | unknown
	Mode            string        `json:"mode,omitempty"`
	Runs            []SubagentRun `json:"runs,omitempty"`
	// Summary 是该 task 收尾时生产者给出的整体结论:claudecode 的
	// task_notification.summary(成功时是子代理交回的报告全文,失败时是中断原因,
	// 如 "Agent terminated early due to an API error: ...")。不填 Runs 的单运行
	// 生产者只有这一处承载结论。
	Summary string `json:"summary,omitempty"`

	// 以下四个字段只由 agrctl 绑定的注入方填写(见 SubagentOriginAgrctl),CLI / 各
	// runtime 的 task 帧从不带它们。
	//
	// Origin 标出这一帧的来源:空 = 生产者(CLI / runtime)自己发的 task 帧;
	// SubagentOriginAgrctl = 注入方把 agrctl send(带 --wait 或异步 send)的子会话镜像到
	// 父 shell 调用上。
	// 绑定过的 overlay 按它分辨写入分工(嵌套步骤 / 用量 / 工具数 / 最终文本归注入方,
	// 后台卡的状态归 CLI)。
	Origin string `json:"origin,omitempty"`
	// ChildSessionID 是 send 建出的子会话 ID,卡片据此跳转到子会话。
	ChildSessionID int64 `json:"childSessionId,omitempty"`
	// Isolated 子会话是 `--isolated` 一次性会话(不在侧栏里),卡片不提供跳转入口。
	Isolated bool `json:"isolated,omitempty"`
	// FinalText 是子轮的最终文本 —— 也就是父 agent 从 agrctl stdout 拿到的那一段。
	// 与 Summary 分开存放:后台 Bash 的 task_notification.summary 是退出码文本
	// (「Background command completed (exit code 0)」),不能把它覆盖掉。
	FinalText string `json:"finalText,omitempty"`
}

// SubagentInfo.Kind 的取值。local_bash / local_agent 是 Claude CLI task_type 的原值;
// SubagentKindAgrctl 是前台 `agrctl send --wait` 绑定出来的子代理卡专用的 kind ——
// 它既不能用 local_bash(前台 local_bash 在 Started 时就被丢弃),也不能用
// local_agent(会被当成默认后台的任务)。后台(run_in_background)的 agrctl 卡保留
// local_bash,后台面板 / 停止按钮 / 轮结束保护都依赖这个 kind。
//
// SubagentKindAgrctlAsync 是不带 --wait 的异步 send 绑定出来的子代理卡:它的状态只归
// 注入方(跟着子会话那一轮),与父轮无关 —— CLI 为同一条 shell 调用发的 local_bash 帧
// (后台 Bash 跑完就完成)一律不改它。
const (
	SubagentKindLocalBash   = "local_bash"
	SubagentKindLocalAgent  = "local_agent"
	SubagentKindAgrctl      = "agrctl_send"
	SubagentKindAgrctlAsync = "agrctl_async"
)

// SubagentOriginAgrctl 是 SubagentInfo.Origin / SubagentStateBlock.Origin 的取值:
// 这张卡(或这一帧)来自 agrctl send(带 --wait 或异步 send)的绑定注入方。
const SubagentOriginAgrctl = "agrctl"

// SubagentRun is one normalized child execution scoped by the outer tool call.
// Claude Code producers leave SubagentInfo.Runs empty: that runtime has no runs.
type SubagentRun struct {
	ID             string `json:"id"`
	Index          int    `json:"index"`
	Agent          string `json:"agent,omitempty"`
	Profile        string `json:"profile,omitempty"`
	AgentSource    string `json:"agentSource,omitempty"`
	Task           string `json:"task"`
	RequestedModel string `json:"requestedModel,omitempty"`
	Model          string `json:"model,omitempty"`
	Status         string `json:"status"`
	LastToolName   string `json:"lastToolName,omitempty"`
	ToolUses       int    `json:"toolUses,omitempty"`
	Summary        string `json:"summary,omitempty"`
	ErrorMessage   string `json:"errorMessage,omitempty"`
}

// ConsumedSteer is a queued mid-turn user message that the backend has now
// incorporated into the active conversation.
//
// R17: daemon 在收到这条 steer 的 Steer RPC 时,把**提交方**对端设备指纹 / 设备名盖到
// SourcePeer / SourceName 上,随 SteerConsumed 密封事件一路带到桌面端。桌面端拿
// SourcePeer 与本机指纹比对,相等就不渲染来源标识(本机不带);SourceName 是渲染
// 「来自 <设备名>」的文案(空 = 无可用名字,前端回退到指纹/通用文案)。
// 本机 builtin 后端产生的 steer 没有这两个字段(空),呈现与今天完全一致。
type ConsumedSteer struct {
	QueuedID string
	Text     string
	// 新增字段走 lowerCamelCase(QueuedID/Text 无 tag,线上就是 PascalCase;给它们补
	// tag 会改掉这两个字段的线上名)。
	SourcePeer devicefp.Initiator `json:"sourcePeer,omitempty"`
	SourceName string             `json:"sourceName,omitempty"`
	CardAnswer *CardAnswer        `json:"cardAnswer,omitempty"`
}

// ToolPermissionSink 由具体 backend runner 在 Run 启动时把 session-scoped 句柄
// 注入到 service；service 拿到前端 AnswerToolPermission 请求后调
// SubmitToolPermission 把决策投回该 session 当前阻塞的 control 协议。
//
// 各 backend 实现细节：
//   - claudecode：构造 PermissionResult 写一帧 control_response 到子进程 stdin；
//     allow 时 UpdatedInput 用原 input 解析的 map；alwaysAllow=true 时附加
//     updatedPermissions=[{type:"addRules", rules:[{toolName}], behavior:"allow",
//     destination:"session"}]，由 CLI SDK 自己维护后续 allow rules。
//
// denyReason 仅 allow=false 时生效：写入 PermissionResult.Message，CLI 把它
// 作为 tool_result 回灌给 LLM 让 AI 拿到具体反馈。空字符串走默认文案。
// allow=true 时忽略。
//
// 当前只有 claudecode 走这条；其它 backend 还没有等价工具审批协议，留接口扩展。
type ToolPermissionSink interface {
	SubmitToolPermission(ctx context.Context, sessionID int64, requestID string, allow, alwaysAllowSession bool, denyReason string) error
}

// AskAnswerSink 由具体 backend runner 在 Run 启动时把 session-scoped
// 句柄注入到 service；service 拿到前端 AnswerUserQuestion 请求后
// 调 SubmitAnswer 把答案投回该 session 当前阻塞的 control 协议。
//
// 各 backend 实现细节：
//   - claudecode：写一帧 control_response 到子进程 stdin，updatedInput.answers
//     按 question 文本聚合 csv labels（OtherAnswerLabel 已替换为 OtherText）
//   - codex：响应 app-server 的 item/tool/requestUserInput JSON-RPC 请求，
//     answers 按 Codex question id 聚合
//   - 内置 Agent：直接走 in-process chan
//
// skipped == true 表示用户跳过：各 backend 应回 deny 让 LLM 优雅看到拒答信号，
// 而不是 allow 一个空 map（会让 turn 静默挂死，见 hapi gotcha #4）。
type AskAnswerSink interface {
	SubmitAnswer(ctx context.Context, sessionID int64, requestID string, questions []AskQuestion, answers []AskAnswer, skipped bool) error
}

// PendingToolPermission is one still-blocked (non-AskUserQuestion) tool
// approval waiter, carrying the same fields ToolPermissionRequest raised it
// with the first time (RequestID / ToolName / Input) — enough for a
// reconnecting client to rebuild the approval card without a second,
// parallel payload shape.
//
// Input is json.RawMessage, not []byte, for the same reason
// ToolPermissionRequest.Input is: encoding/json renders []byte as base64,
// so the reconnect payload would carry the tool input in a different shape
// than the live event frame and the client would need two parsers for one
// card.
type PendingToolPermission struct {
	RequestID string
	ToolName  string
	Input     json.RawMessage
}

// PendingAskUserQuestion is one still-blocked AskUserQuestion waiter,
// carrying the same fields AskUserQuestionEvent raised it with the first
// time (RequestID / Questions) — enough to rebuild the question card.
type PendingAskUserQuestion struct {
	RequestID string
	Questions []AskQuestion
}

// WaiterSnapshot is the full set of a session's currently-blocked waiters,
// returned by WaiterLister.PendingWaiters. Either slice may be empty; a
// session with nothing pending returns the zero value.
type WaiterSnapshot struct {
	ToolPermissions  []PendingToolPermission
	AskUserQuestions []PendingAskUserQuestion
}

// WaiterLister is implemented by backend runtimes whose control protocol can
// enumerate its own currently-blocked waiters — the read half of
// ToolPermissionSink / AskAnswerSink's submit-by-requestID write half.
//
// Declared as its own narrow interface (ISP) rather than a third method
// bolted onto ToolPermissionSink / AskAnswerSink: the common caller only
// ever wants to answer one already-known requestID and should not have to
// also satisfy an enumeration method to do that, and a backend with no
// approval protocol at all should not have to stub one out just to keep
// implementing the sinks it does support.
//
// 实现者是有审批协议的那些 backend —— 今天是 claudecode（runtimes/claudecode/
// control.go）与 codex（runtimes/codex/runtime.go）两家。没有审批协议的 backend
// 不实现它；consumer 对它们 type-assert 失败后回落空 WaiterSnapshot，不是接口
// 本身返回错误（R7）。
//
// No error return: PendingWaiters is a synchronous snapshot read of
// in-memory state (mirrors SteerDrainer.DrainPending), not an I/O call.
// sessionID unknown to this runner (never spawned / already evicted) yields
// the zero-value WaiterSnapshot, same as "nothing pending right now" — R9
// forbids any waiter timeout, so there is no separate "expired" case to
// report either.
type WaiterLister interface {
	PendingWaiters(ctx context.Context, sessionID int64) WaiterSnapshot
}

// HistoryMessage builtin 用，CLI runner 忽略（它们的 history 在 cliagent Session 内）。
type HistoryMessage struct {
	Role   string
	Blocks []blocks.ContentBlock
}

// MCPServerSpec 一个注入给 runtime 的 MCP tool server(http transport)。
type MCPServerSpec struct {
	Name    string            // server 名; claude tool 暴露为 mcp__<Name>__<tool>
	URL     string            // http MCP endpoint(如 http://127.0.0.1:<port>/mcp/group/)
	Headers map[string]string // 鉴权/scope header(如 {"Authorization":"Bearer <token>"})
	Tools   []string          // 允许的 tool 名(进 --allowedTools 为 mcp__<Name>__<tool>); 按角色裁剪
}

// CLIModelSetter 切换会话常驻进程的 CLI 模型；空串回到 CLI 默认。
// 轮中只记录选择，下一轮由 RunRequest 应用；进程不在时返回 ErrNoActiveTurn。
type CLIModelSetter interface {
	SetCLIModel(ctx context.Context, sessionID int64, value string) error
}

// CLIModelState 是会话自己上报的模型与应用失败，不使用设备目录的默认解析。
type CLIModelState struct {
	Active       bool
	AppliedValue string
	ModelID      string
	Error        string
}

type CLIModelStateReader interface {
	CLIModelState(ctx context.Context, sessionID int64) CLIModelState
}

// RunRequest 一次 Send 的入参。
type RunRequest struct {
	// ConversationID 是这条对话的全局身份（chat_sessions.conversation_id）。CLI 子进程
	// 以它作 AGENTRE_SESSION 标记，宿主靠标记认领会话留下的进程与端口。
	// 空 = 没有对话身份（探测类调用点），不写标记。
	ConversationID string
	// CLIModelMode/CLIModel 是会话三态选择，仅 native 模式消费，不进入启动身份。
	CLIModelMode string
	CLIModel     string
	Backend      *engine_profile_entity.Backend
	// EngineProfileID 是这一轮钉住的引擎配置（spec 2026-11-25 决策 10）；Backend 此时是它摊成
	// 的后端视图。读它的有远端 runtime（runtime.run 带引擎配置）与 OpenClaw（头一轮按它推导
	// 网关会话 key，后端视图的 ID 恒为零）。
	EngineProfileID int64
	Provider        *llm_provider_entity.LLMProvider // 可为 nil（CLI 后端走自身 login）
	// Effective 是本轮执行侧唯一解析结果（EffectiveLLMConfig v1 seam）。
	// chat_svc 通过 ResolveTarget 解析产生；runtime 读取它决定实际 ModelID，
	// 不再各自从 Provider 旧单模型字段取值。native（无供应商）时为 nil 或
	// Mode=native 的配置。
	Effective *EffectiveLLMConfig
	AgentID   int64 // Agent 工作目录 key：<AppDataDir>/agents/<agentID>
	// SessionID 是这一轮在**本进程内**的会话身份：runner 的会话表（子进程缓存 /
	// waiter / 自主续轮通道）全按它索引，控制类接口（Steerer / Aborter /
	// ToolPermissionSink / WaiterLister …）收到的 sessionID 也是它。
	//
	// 桌面端进程里它就是 chat_sessions.ID（还兼作 provider session resume /
	// builtin conv id 的 key）。agentred 里**不是**：那里同时服务多台设备，而会话 id
	// 是各设备本地自增的、必然重号，daemon 因此在调 runner 前把对端指纹揉进这个值
	// （见 internal/daemon/handlers.runtimeSessionID）。runner 只需把它当成一个不透明的
	// 进程内唯一键，不要反解成 chat_sessions.ID、也不要拿它去查库。
	SessionID int64
	// Cwd 非空时直接用作 runner 工作目录；为空时各 runner 回退到 AgentCwd(AgentID)
	// 兜底（保留老的 Agent 级目录行为）。chat_svc 在拼 RunRequest 时调
	// project_svc.ResolveSessionCwd 解析 project 维度的 cwd 注入此字段，避免
	// agentruntime 反向依赖 project_svc。
	Cwd string
	// Title 是该会话此刻的标题（R7）。桌面端每轮携带当前值，远端 daemon 幂等覆盖；
	// 本地 runner 不用它。改名后最多滞后一轮生效。
	Title string
	// AgentSyncID 是该会话所属 Agent 的账号级同步标识（块 1 决策 3 的 ULID，不是本地
	// 自增 agent_id）。远端 daemon 落库并在会话列表里回传（R5 / R7）；本地 runner 不用它。
	AgentSyncID string
	// ProjectSyncID 是该会话所属项目的账号级同步标识。只有远端 runtime 用得上：它
	// 随一轮过线，让对端把项目记进自己的会话行（本地 runtime 的会话行就在本机，
	// 项目归属查得到，不需要携带）。空串 = 自由会话或项目还没认领标识。
	ProjectSyncID     string
	SystemPrompt      string
	ProviderSessionID string // 空 = 新建；非空 = resume
	// FreshSession 声明这一轮**必须起全新会话**(挂账修复 2026-08-11):即使远端 daemon
	// 在自家落库里存了这条会话的 provider_session_id,也不许续。决策 8 之后「空
	// ProviderSessionID」被重载成「用落库那份续话」,而 regenerate 无锚点 / provider 会话
	// 失效恢复这两条路径的空字段本意是「全新」—— 两者在 wire 上不可区分,daemon 拿旧 id
	// 顶掉就失效。chat_svc 在本地 sess.ProviderSessionID 为空(即没有可续的原生会话)时置
	// true;本地 runner 忽略它,只有远端 daemon 的续话逻辑读它。
	FreshSession bool
	UserText     string
	UserBlocks   []blocks.ContentBlock // 非空时为本轮用户输入权威 blocks；UserText 仅保留文本索引/兼容
	CardAnswer   *CardAnswer           // 由对话卡片按钮发起本轮时附带，随用户消息落转录
	History      []HistoryMessage      // 仅 builtin
	GatewayURL   string                // 关联 provider 的 CLI 后端要；builtin 不用
	GatewayToken string                // 同上，一次性 token
	Compact      bool                  // Codex 原生 compact turn；不创建普通 user prompt

	// MCPServers 非空 = 给本轮 CLI 注入额外 MCP tool server。仅声明 CapMCPTools
	// 的 runtime(claudecode/codex)消费; 其它 runtime 忽略。org/subagent/hook 等工具经此注入。
	MCPServers []MCPServerSpec

	// EnabledPlugins 非空 = 给本轮 CLI 注入 plugin/skill-pack 覆盖(仅 agent 的显式
	// 覆盖:强制开=true / 强制关=false;未列出的 plugin 沿用全局 CLI 配置=继承)。
	// 仅声明 CapSkills 的 runtime 消费:claudecode 渲进 --settings,codex 渲进 --config;
	// 其它 runtime 忽略。
	EnabledPlugins map[string]bool

	// UIEnabled 控制本轮是否允许 agent 在对话里画卡片：
	// Claude Code / Codex / Pi 在为 true 时注入 AGENTRE_UI=1；
	// Claude Code 在为 false 时额外通过 --disallowedTools 禁用画卡片技能；其余后端忽略。
	UIEnabled bool

	// DisableNativeAutoMemory = true 时,claudecode 新启动的进程在 --settings 里带
	// autoMemoryEnabled:false,关掉 Claude Code 自带的 auto-memory。零值 = 保留。
	// 只在新进程 spawn 时生效(复用中的进程不变);其它 runtime 忽略。由 chat_svc
	// 仅对本机执行目标置位,远程执行不带。
	DisableNativeAutoMemory bool

	// ForkAnchor 是 provider 会话里的**分叉点**（空 = 会话开头 / 整段，见 ForkSession）：
	// 两条路径共用这一格 ——「重新生成 / 编辑」和 ForkSession 的分支派生。各 runtime 的
	// 取值口径不同：
	//
	//   - claudecode: anchor 是 JSONL 里 user msg 的 parentUuid（来自上一轮 RunResult.UserAnchor）。
	//     runner 用 `--resume <ProviderSessionID> --resume-session-at <ForkAnchor> --fork-session`
	//     一次性完成 rewind + 新 turn；返回新的 ProviderSessionID（fork 出来的 sid）。
	//     ForkSession 且 anchor 为空时不带 --resume-session-at（分叉点就是原会话末尾）。
	//   - codex: anchor 是十进制 numTurns；「重新生成」路径先调用 `thread/rollback`，
	//     再 resume 同一个 thread 发起新 turn。
	//   - builtin: 不使用 ForkAnchor；chat_svc 截 DB 后从 history 重建。
	ForkAnchor string

	// ForkSession = true 时本轮从 ProviderSessionID 派生出一个**新的 provider 会话**
	// 来跑这一轮，原会话（Claude Code 的 jsonl、Codex 的 thread、Pi 的 session 文件）
	// 不得被改写；ForkAnchor 为分叉点，空 = 原会话的全部内容。只在分支对话的首轮置位。
	//
	// 与只有 ForkAnchor 的「重新生成」区分开：那条路允许原地截断，本条是硬约束的
	// 派生语义（哪怕分叉点就在会话末尾，也绝不能把这一轮追加进原会话）。
	ForkSession bool

	// PermissionMode 仅 claudecode runner 在 spawn 新 CLI 子进程时透传给
	// --permission-mode；命中 LRU cache 的复用路径不重传（运行时切换走
	// PermissionModeSetter 接口的 control_request）。空串 = 不附 flag，让
	// pkg/claudecode args.go 的默认值 (acceptEdits) 生效。chat_svc.runTurn 从
	// chat_sessions.permission_mode 取值填入。
	PermissionMode string

	// CollaborationMode 仅 codex runner 使用，传给 app-server turn/start 的
	// collaborationMode.mode。合法值 default / plan；空串 = 不发字段，保留旧行为。
	CollaborationMode string

	// LLMProviderKey 是 desktop 端关联的 provider stable key（UUID）。
	// 远端 backend 场景下透传给 daemon，daemon 用 ProviderLookup.FindByKey
	// 解出本机 state 里的 provider，不需要 desktop 每个 turn 传 APIKey。
	// 本地 backend 场景下此字段不使用。
	LLMProviderKey string
}

// EffectiveProviderKey 返回本轮 Provider 的 key：无 effective provider（CLI 自身
// 登录态）返回空串,否则返回解析结果的 ProviderKey。
//
// 这是 chat_svc.providerKeyOf(prov) 在 runtime 层的同源取值 —— turn 入口已把
// 「会话 provider_key > agent 绑定」的解析结果（含缺失/停用回退）装进 req.Effective,
// claudecode / codex 的 CLI env/config 网关门控与 evict 比对键（spec 2026-08-10
// 决策 4/6）都应读这同一个值,不各自解析一遍导致漂移。
func (req RunRequest) EffectiveProviderKey() string {
	if req.Effective != nil {
		return req.Effective.ProviderKey
	}
	if req.Provider != nil {
		return req.Provider.ProviderKey
	}
	return ""
}

// EffectiveModelID 返回本轮解析出的实际模型 id（provider-default 每轮解析当前默认）；
// native（无供应商）时返回空串。runtime 用它替代旧 req.Provider.Model。
func (req RunRequest) EffectiveModelID() string {
	if req.Effective == nil {
		return ""
	}
	return req.Effective.ModelID
}

// RunResult 由 runner 在事件流 close 后填充；chat_svc 在 drain 完 channel 后读。
type RunResult struct {
	ProviderSessionID string
	Usage             *provider.Usage
	StopErr           error

	// TurnToken 是这一轮的 per-turn token(本会话内的递增序号,0 表示 runner 未
	// 生成)。Abort 携带它做精确寻址:非 0 时仅当该轮仍是当前活跃轮才中断,否则
	// stale no-op(决策 1)。claudecode / codex / builtin / piagent / openclaw
	// 在每轮入口递增一次;remote 侧由 daemon 生成后经 wire 透传回来。
	TurnToken uint64

	// ProcessID 是跑这一轮的本机 agent 进程(见 ProcessID)。Run 返回前填好;0 = runner
	// 不报进程身份(远端、内置、网关等)。
	ProcessID ProcessID
	// ProcessExit 报这个进程何时退出、它的各类流何时交完(见 ProcessExitSource),与
	// ProcessID 一起在 Run 返回前填好;nil = runner 不报(ProcessID 为 0 时总是 nil)。
	ProcessExit *ProcessExitSource

	// UserAnchor 是 provider 端对本轮 user prompt 的稳定标识，用于将来
	// 「重新生成 assistant N」时反向定位到 user N 之前的会话点。
	//
	// 仅 claudecode 当前会填（读 ~/.claude/projects/<slug>/<sid>.jsonl 的 message uuid）；
	// codex / builtin 留空 —— codex 的 thread/rollback 数量由 chat_svc 按 user 消息数计算；
	// builtin 不存在 provider 端 session，重生由 chat_messages 自己截断。
	UserAnchor string

	// Model 本轮实际调用的模型 id：
	//   - builtin：解析出的 ModelID（chat_svc 已写过 message.Model，runner 不必再填）；
	//   - claudecode：从 system.init.model 抓，CLI login / 显式 --model 两条路径都走得通；
	//   - codex：取启动时的 spec.model，CLI 自身 login 时回退 Agentre 的默认模型。
	// 空字符串表示 runner 没办法可靠探到模型，调用方按自己的回退策略处理。
	Model string

	// ContextWindow 是后端自己实际用的上下文窗口（tokens），与轮内的 ContextWindowUpdated
	// 同一个数、同一条规则：Agentre 随启动参数下发的不算。
	//   - codex：从 thread/tokenUsage/updated 通知的 modelContextWindow 字段抓；
	//   - piagent：Pi RPC get_state.model.contextWindow 启动，再由
	//     get_session_stats.contextUsage.contextWindow 校正；
	//   - claudecode：协议不报，只有用户在 CLI 自己的设置里定下窗口时才有；
	//   - builtin：不报。
	// 0 表示后端没有自己的数字，由宿主按「供应商模型上填的 → 模型资料」取。
	ContextWindow int

	// LaunchPermissionMode 是 runtime spawn CLI 子进程时实际下发的
	// --permission-mode 值（claudecode 专用,其它 runtime 留空）。runner 在
	// Run() 返回前同步填好,chat_svc 拿到后写入 session.PermissionModeAtLaunch。
	//
	// 历史:旧实现 runtime 直接 chat_repo.Session().UpdatePermissionModeAtLaunch,
	// 在 agentred daemon(不 bootstrap chat_repo)里触发 nil panic。把状态回吐
	// 给 chat_svc 持久化,避免 runtime 层反向依赖 repository。
	LaunchPermissionMode string

	// ProviderFallbackKey 是决策 9 的回退信号(仅远端 remote runtime 会填):daemon 按
	// wire 的 effectiveProviderKey 自解失败(会话 provider_key 缺失/非 active)时回退
	// agent 绑定执行,并把被回退的 key 经 ack 透到这里。chat_svc 据此追加一条持久
	// notice(与本地 Q3 一致)。空串 = 未回退。
	ProviderFallbackKey string
}

// Steerer is implemented by Runtimes that support mid-turn message
// injection. Steer is called by chat_svc.Enqueue when the user sends a
// follow-up message while a turn is in flight. queuedID is generated by
// chat_svc per Enqueue call and is the handle used by SteerCanceler to
// withdraw a specific queued message before it's consumed.
//
// The compact command (IsCompactCommand) only works as a turn of its own, so an
// implementation must never inject it — nor anything queued behind it — into
// the running turn; they come back through SteerDrainer instead. The same goes
// for anything the backend cannot take right now (codex and pi while compacting).
type Steerer interface {
	Steer(ctx context.Context, sessionID int64, queuedID, text string) error
}

// CardAnswerSteerer 是支持随插话附带卡片答案的 Steerer 扩展（远端执行端经 wire 透传）。
type CardAnswerSteerer interface {
	SteerWithCardAnswer(ctx context.Context, sessionID int64, queuedID, text string, answer *CardAnswer) error
}

// SteerCanceler is implemented by BackendRunners that allow withdrawing
// a previously enqueued Steer message before the runner has consumed it
// (i.e. the AI hasn't yet seen it). Defined as a separate interface so a
// runner can support Steer but not Cancel. A runner where only some queued
// messages can still be withdrawn also implements SteerCancelProber.
//
// queuedID matches the ID passed to Steer.
//
//   - empty queuedID = clear all pending entries for sessionID.
//   - returns the list of IDs actually removed in FIFO order (empty slice
//     when queuedID was non-empty but no entry matched).
//   - ErrSteerNotFound when queuedID is non-empty and not in the queue
//     (already consumed by the runtime or never existed).
type SteerCanceler interface {
	CancelSteer(ctx context.Context, sessionID int64, queuedID string) ([]string, error)
}

// SteerCancelProber says whether one queued message can still be withdrawn.
// codex and pi need it: what they already handed to the CLI is gone (turn/steer
// and pi's steer have no withdraw verb), what they hold for the next turn isn't.
type SteerCancelProber interface {
	SteerCancellable(sessionID int64, queuedID string) bool
}

// CanCancelSteer answers it for any runner: no SteerCanceler means never, no
// SteerCancelProber means every queued message can be.
func CanCancelSteer(rt any, sessionID int64, queuedID string) bool {
	if _, ok := rt.(SteerCanceler); !ok {
		return false
	}
	if p, ok := rt.(SteerCancelProber); ok {
		return p.SteerCancellable(sessionID, queuedID)
	}
	return true
}

// SteerDrainer is implemented by BackendRunners that keep an in-memory queue
// of mid-turn steer messages waiting to be consumed by the model. After a turn
// ends — a user turn or an autonomous one — its driver calls DrainPending to
// take the next batch and replay it as an auto-started next turn. A batch is
// either plain messages (merged into the user prompt) or a single compact
// command, which must be run as a compaction; whatever is queued behind stays
// for the turn after that. A claudecode Stop hook with
// decision=block is not used for this: it surfaces as a red "Stop hook error"
// banner in Claude's TUI and drops messages that arrive during the hook's own
// execution.
//
// Returns nil/empty when there is nothing pending, no active session for
// sessionID, or the backend is already running another turn that will take the
// queue itself. Implementations must remove the returned batch from their
// internal queue — Drain semantics, not Peek.
//
// **Side effect (race-fix)**: when the returned slice is non-empty, the
// implementation MUST atomically mark the session as "still in turn" again,
// so user Steer calls arriving between this DrainPending and the next
// runner.Run still succeed (otherwise they fall through to Send → lock held
// → ChatSendInFlight and the message is dropped). Caller MUST follow up with
// another Run for the merged text — failing to do so leaves the session
// stuck in active state until LRU evict / next manual Send.
type SteerDrainer interface {
	DrainPending(ctx context.Context, sessionID int64) []ConsumedSteer
}

// AbortOutcome 描述一次 Abort 的结果:被中断的那一轮的类型。
//
// TurnKind == TurnKindNone 只随 ErrNoActiveTurn / stale no-op 返回(没有实际中断任何轮);
// 成功中断时带具体类型。
type AbortOutcome struct {
	TurnKind TurnKind
}

// TurnKind 标识被中断的那一轮的类型。
type TurnKind string

const (
	// TurnKindNone 没有中断任何轮(无活跃轮 / stale token no-op)。
	TurnKindNone TurnKind = "none"
	// TurnKindUser 被中断的是用户轮(Run)。
	TurnKindUser TurnKind = "userTurn"
	// TurnKindAutonomous 被中断的是自主续轮(AutonomousTurn)。
	TurnKindAutonomous TurnKind = "autonomous"
	// TurnKindSubagentActivity 被中断的是后台 subagent 活动轮(SubagentActivity)。
	TurnKindSubagentActivity TurnKind = "subagentActivity"
)

// Aborter is implemented by BackendRunners that support stopping the in-flight
// turn (user clicks "停止"). chat_svc.Stop calls Abort to unblock the runner's
// blocking I/O — claudecode writes a control_request{interrupt} frame, codex
// sends turn/interrupt RPC, builtin cancels turnCtx. Implementations MUST be
// idempotent and MUST be safe to call concurrently with the runner's own
// drain goroutine.
//
// turnToken 是调用方想中断的那一轮的 per-turn token(随 RunResult /
// AutonomousTurn / SubagentActivity 暴露):
//   - 0 = 中断该会话当前活跃的那一轮(等价于旧行为,用户点停止的语义不变);
//   - 非 0 = 仅当该轮仍是当前活跃轮时才中断,否则视为 stale、返回 (AbortOutcome{}, nil)
//     no-op,不触碰任何其它轮 —— 迟到的带 token 中断不会杀掉新起的轮。
//
// 返回 AbortOutcome 携带被中断轮的类型(TurnKindUser / TurnKindAutonomous /
// TurnKindSubagentActivity;无轮可中断或 stale no-op 时 TurnKindNone)。
//
// Returns ErrNoActiveTurn when there is no in-flight turn for sessionID
// (already finished, never started, or unknown to this runner). chat_svc
// translates that to code.ChatStopNoActive.
//
// Defined as a separate interface (like SteerCanceler) so a backend can be
// added without abort support if needed; all three current runners implement it.
type Aborter interface {
	Abort(ctx context.Context, sessionID int64, turnToken uint64) (AbortOutcome, error)
}

// BackgroundTaskStopper is implemented by BackendRunners that support stopping a
// single background task (run_in_background Bash / subagent) by CLI task_id —
// used by the "停止" button on a background-task panel row / AgentSpawn card.
// Distinct from Aborter: a background task outlives the turn that spawned it, so
// implementations MUST NOT require an in-flight turn; they only need the still-
// alive backend session. claudecode writes a control_request{stop_task}. The CLI
// then emits a background task_notification (status canceled/failed) that flips
// the subagent_state block to a terminal state through the existing autonomous-
// turn path; chat_svc additionally flips it to "canceled" on success (idempotent).
//
// Returns ErrNoActiveTurn when the session is unknown to this runner (subprocess
// evicted / never spawned) — chat_svc treats that as "task already gone".
// Implementations MUST be idempotent and safe to call concurrently with the
// runner's own drain goroutine.
//
// Defined as a separate interface (like Aborter) so a backend can be added
// without stop-task support; only claudecode implements it today (codex/builtin
// have no background-task concept), which auto-hides the button via capability.
type BackgroundTaskStopper interface {
	StopBackgroundTask(ctx context.Context, sessionID int64, taskID string) error
}

// BackgroundTaskResolver 由「自己知道某张派遣卡此刻对应哪个后台任务」的 runner 实现:
// 把 transcript 上的 tool_use id 反查成 StopBackgroundTask 认得的后台任务标识。
//
// 这是「活着的子进程此刻真能停什么」的第一手来源 —— claudecode 由 CLI 的
// system{subtype:"task_started"} 帧(同时带 tool_use_id 与 task_id)填出这张表,比持久化
// 的 subagent_state overlay 权威:overlay 可能压根没写(帧丢了 / 会话没走过派遣卡),也可能留着上一个
// 子进程的旧值。chat_svc.StopBackgroundTask 先问这里,拿不到才退回 overlay。
//
// 声明成独立的窄接口(ISP)而不是塞进 BackgroundTaskStopper:能停任务与能反查 tool_use
// 是两件事,remote / 未来的 backend 可能只具备前者;不实现本接口的 runner 一律退回
// overlay 那条既有路径,行为不变。
//
// 返回 ErrBackgroundTaskUnknown 表示这个 runner 认不出该 tool_use id(不是后台任务、
// 子进程从没报过它、或子进程已 evict)。实现**不得**用空字符串 + nil error 表达
// 「不认识」,那会让调用方拿一个空标识去下发 stop。
type BackgroundTaskResolver interface {
	ResolveBackgroundTask(ctx context.Context, sessionID int64, toolUseID string) (taskID string, err error)
}

// PermissionModeSetter 由支持运行时切换 permission mode 的 runner 实现。
// 当前只有 claudecode runner 实现；codex / builtin 不参与权限门概念。
//
// 调用语义：mode 取 {default, acceptEdits, plan, bypassPermissions}，对 sessionID
// 对应的常驻 CLI 子进程下发 control_request{set_permission_mode}。CLI 在两个
// Turn 之间应用，后续 turn 立即生效。
//
// 返回错误：
//   - ErrNoActiveTurn：sessionID 在 runner 的 LRU 缓存里找不到（还没起过 turn
//     或子进程已被 evict）。chat_svc 翻译给上层。
//   - 其它 error：mode 非法 / I/O 失败 / CLI 拒绝。
type PermissionModeSetter interface {
	SetPermissionMode(ctx context.Context, sessionID int64, mode string) error
}

// AutonomousTurnSource 由「会自发产生 turn」的 runtime 实现 —— 当前仅 claudecode:
// CLI 在 run_in_background Bash 任务完成后,自主注入 <task-notification> 并跑完整
// 一轮(列目录之类)。这是唯一的「前向」子接口(backend→host),区别于 Steerer /
// Aborter / ToolPermissionSink 等全是「反向」(host→backend)的控制通道。
//
// chat_svc 每会话订阅一次:AutonomousTurns(sessionID) 返回一个 channel,每当 backend
// 自主起一轮就吐一个 AutonomousTurn。返回的 channel 在该会话子进程退出 / evict 时
// close;sessionID 未知(未 spawn 或已 evict)时返回一个立即 close 的 channel。
//
// 调用约束:同一 sessionID 的 AutonomousTurns 事件流必须与 Run 的事件流**串行
// drain**(consumer 侧保证)—— 二者复用同一个 backend session 的翻译/control 状态,
// 不允许并发。chat_svc 用会话级 turn 锁满足这一点。
type AutonomousTurnSource interface {
	AutonomousTurns(sessionID int64) <-chan AutonomousTurn
}

// AutonomousTurn 是一轮 backend 自发的 turn:事件流 + 异步填充的 RunResult。
// Events 与 Run 的事件流同形;消费方 drain 完 Events(close)后才可读 Result。
type AutonomousTurn struct {
	Events  <-chan Event
	Result  *RunResult
	Trigger string // "background_task"
	// TurnToken 是本自主轮的 per-turn token,供 Abort 精确寻址(决策 1)。
	TurnToken uint64
	// ProcessID 是自主跑出这一轮的进程,同 RunResult.ProcessID。
	ProcessID ProcessID
	// CompletedTask 镜像 claudecode.CompletedBackgroundTask:触发本自主轮的后台命令身份。
	CompletedTask *CompletedBackgroundTask
}

// CompletedBackgroundTask 见 AutonomousTurn.CompletedTask。
type CompletedBackgroundTask struct {
	ToolCallID string
	TaskID     string
	Status     string // "completed" | "failed"; 空 → 视为 completed（见 pkg/claudecode.CompletedBackgroundTask）
	Summary    string // CLI task_notification.summary 透传；空 = CLI 没下发或 remote 路径暂不携带
}

// SubagentActivitySource 由能在轮间(空闲)产生「后台 subagent 内部活动流」的 runtime 实现
// —— 当前仅 claudecode。事件流与 Run 同形,ToolCallID 是发起该 subagent 的 Agent 工具 tool_use_id。
type SubagentActivitySource interface {
	SubagentActivity(sessionID int64) <-chan SubagentActivity
}

// SubagentActivity 镜像 claudecode.SubagentActivity:一轮后台 subagent 内部活动的事件流。
type SubagentActivity struct {
	ToolCallID string
	Events     <-chan Event
	// TurnToken 是本活动轮的 per-turn token,供 Abort 精确寻址(决策 1)。
	TurnToken uint64
	// ProcessID 是产出这段活动的进程,同 RunResult.ProcessID。
	ProcessID ProcessID
}

// SubagentCardSource 由「子代理比派出它的那一轮活得久,而且轮外的进展不走自主续轮」的 runtime
// 实现(codex)。派出子代理的那一轮里,卡片的一切照常随那一轮的事件流走;那条流关闭之后,同一批
// 卡片的步骤、进展、收尾与重新叫起从这里交出。
//
// 每个进程的更新只交给一个订阅者:会话没有驻留进程、或它的更新已有人在收时返回 nil。进程退出并
// 交完最后的收尾之后 channel 关闭。消费方可以慢,不会挡住读进程输出。
type SubagentCardSource interface {
	SubagentCardUpdates(sessionID int64) <-chan SubagentCardUpdate
}

// SubagentCardUpdate 是一张卡片按发生顺序的一批事件:SubagentStarted / Progress / Done 与挂在它
// 下面的 ToolCall / ToolResult。
//
// 派出它的那条流虽已关闭,宿主可能还没处理完那一轮:找不到卡片时要等那一轮落库再找。
type SubagentCardUpdate struct {
	ToolCallID string
	Events     []Event
}

// Errors live in errors.go; registry / RuntimeFor / RegisterRuntime / SwapRuntimeForTest live in registry.go.
