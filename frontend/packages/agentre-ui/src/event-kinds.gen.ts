/**
 * agentruntime.EventKind 词表:EventFrame.event 载荷里 kind 判别值的全部取值。
 *
 * 本文件由 Go 生成器产出,**不要手改** —— 手改会被下一次重新生成覆盖,
 * 而且 TestGeneratedTSFresh 会立刻变红。
 *
 * 真理源:  internal/pkg/agentruntime 的 EventKind 常量
 *          (runner.go 是主表,event_wire.go 另有补登的 discriminator)
 * 生成器:  internal/pkg/agentruntime/runtimes/remote/wire/tsgen_test.go
 * 重新生成:
 *
 *   WIRE_TS_WRITE=1 go test ./internal/pkg/agentruntime/runtimes/remote/wire/ -run TestWriteTSCodec
 *
 * 两处产物:同一张词表在本仓写到两个包 —— @agentre-hub/agentre-wire 的
 * src/event-kinds.gen.ts(给 wire 编解码的消费方,与 codec / constants 同包),
 * 以及本文件(@agentre-hub/agentre-ui 自己的一份)。理由是这个包的消费方式:
 *
 * agentre-server 通过 git 依赖只取 frontend/packages/agentre-ui 这**一个子目录**,
 * 抽出来的 tarball 里没有兄弟包。所以这个包不能 import @agentre-hub/agentre-wire:
 * 那个包没有发布到 npm,消费方装不上;即便绕过安装,包自己的 tsc 构建也会报
 * TS2307。而 packageExtensions / overrides / patch 全都发生在抓取之后,消费方
 * 那侧没有任何补救手段。这个包必须脱离 workspace 单独构建得起来。
 *
 * 两份不是手抄:值都由同一个 Go 生成器从同一张 Go 常量表写出,
 * TestGeneratedTSFresh 对两处产物逐字节比对,漂移在机械上不可能发生 ——
 * 这也正是允许存在第二份的唯一理由。跨包比较因此永远是两组相同字符串之间的
 * 字符串相等,不依赖引用同一性。
 *
 * 边界例外:词表本身越出 wire 包的理由(EventFrame.event 是 json.RawMessage、
 * kind 是整条事件流里唯一有类型意义的判别值)见 agentre-wire 里的同名产物,
 * 那里写着完整论证。例外到此为止:这不是「凡是 agentruntime 的东西都生成」的先例。
 *
 * 格式:生成器直接输出 Prettier(printWidth 80,本仓默认配置)的形态,
 * 与手写代码同一套 ESLint 规则,没有整文件豁免。格式化是产物的一部分 ——
 * 若放到生成之后当外部工序,「重新生成 → 逐字节比对」的守卫会永久误报。
 */

export const EventTextDelta = "text_delta";

export const EventThinkingDelta = "thinking_delta";

/**
 * EventOutputActivity 模型开始产出一个输出块(含工具入参这类不可见输出)。
 * 纯计时信号,只用于记首 token,见 event.go 的 OutputActivity。
 */
export const EventOutputActivity = "output_activity";

export const EventToolUseStart = "tool_use_start";

export const EventToolUseEnd = "tool_use_end";

export const EventToolResult = "tool_result";

export const EventSteerConsumed = "steer_consumed";

/**
 * subagent 生命周期（claudecode 与 Pi runtime 产生；codex 不发）。
 * Pi 的 stateful drain 在这里承载 parallel/chain 的 mode + runs 全量快照；
 * claudecode 是单运行生产者，不填 Runs。
 */
export const EventSubagentStarted = "subagent_started";

export const EventSubagentProgress = "subagent_progress";

export const EventSubagentDone = "subagent_done";

/**
 * EventSubagentModel claudecode 从 subagent 内部帧解析出的实际模型（R2：实际执行
 * 覆盖调用意图）。独立事件类型，刻意不复用 EventSubagentProgress ——
 * SubagentProgressHandler 对 ToolUses/TotalTokens/LastToolName 是无条件赋值，混进
 * 一个只带模型的 SubagentInfo 会把已累计的进度清零（R4）。chat_svc 把它并入对应
 * 派遣的 subagent 累计态，只更新模型字段。first-wins（R3，同一子代理只认第一次）
 * 由 chat_svc 累计态负责；claudecode 侧每次遇到都如实产出，不做去重。
 */
export const EventSubagentModel = "subagent_model";

/**
 * EventAskUserQuestion backend 检测到 ask_user_question 类型的工具调用
 * 时 emit（Claude Code 的内置 AskUserQuestion、Codex / 内置 Agent
 * 后续注册的同语义 function tool 都翻译到这里）。service 接住后 push
 * 给前端渲染卡片；用户答完后通过 AskAnswerSink 反向投回给具体 backend，
 * 由 backend 各自实现"同 turn 注入答案"的协议细节。
 */
export const EventAskUserQuestion = "ask_user_question";

/**
 * EventAskUserQuestionAnswered backend 完成 SubmitAnswer 反向投回后 emit。
 * 用于把 Answered/Skipped/Answers 状态写回 acc 里那条 AskUserQuestionBlock,
 * 这样 turn finalize 时 SetBlocks 落盘的 chat_messages.blocks 就是终态;
 * service 同时 forward 一条 StreamAskUserQuestion 给前端做兜底 merge。
 */
export const EventAskUserQuestionAnswered = "ask_user_question_answered";

/**
 * EventPlanUpdated carries Codex collaboration plan updates. It is separate
 * from EventToolUseStart because the UI needs a visible assistant plan even
 * when Codex does not emit normal text in plan mode.
 */
export const EventPlanUpdated = "plan_updated";

/**
 * EventToolPermissionRequest backend 收到 can_use_tool（除 AskUserQuestion 以外）
 * 时 emit。service 推前端渲染审批卡，用户决定 allow/deny 后通过
 * ToolPermissionSink 反向投回 backend。前端可以读 Input 自己 pretty-print。
 */
export const EventToolPermissionRequest = "tool_permission_request";

/**
 * EventToolPermissionResolved backend 完成 SubmitToolPermission 反向投回后 emit。
 * service 把终态 patch 回 acc 里那条 ToolPermissionRequestBlock，并 forward
 * 一条 StreamToolPermissionResolved 给前端做兜底 merge。
 */
export const EventToolPermissionResolved = "tool_permission_resolved";

/**
 * EventExecApprovalRequested / Resolved model the OpenClaw Gateway exec
 * approval lifecycle. Approval resolution is not tool execution completion.
 */
export const EventExecApprovalRequested = "exec_approval_requested";

export const EventExecApprovalResolved = "exec_approval_resolved";

/**
 * EventToolApprovalRequested / Resolved 是 agent 内置写工具与插件工具
 * 服务端审批卡(tool_approval 块)的持久帧:请求一帧,终态再回填一帧。只由历史
 * 投影产出,见 event.go 的 ToolApprovalRequested。
 */
export const EventToolApprovalRequested = "tool_approval_requested";

export const EventToolApprovalResolved = "tool_approval_resolved";

/** EventPluginPage 是插件工具返回自带界面时落进转录的持久帧。 */
export const EventPluginPage = "plugin_page";

/** EventPluginNotice 是会话开始时某个已授权插件不可用的行内提示帧。 */
export const EventPluginNotice = "plugin_notice";

/**
 * EventPermissionModeChanged claudecode CLI 通报自身 permission mode 已变更
 * （被动 ExitPlanMode 流程 / 主动 set_permission_mode 回执）。
 * chat_svc 接住后落 chat_sessions.permission_mode 并推 StreamSessionStatus patch。
 */
export const EventPermissionModeChanged = "permission_mode_changed";

export const EventRetry = "retry";

/**
 * EventUsage backend 在 turn 中途上报「本次 API call 之后模型当前看到的输入大小」。
 * claudecode 每个主 agent assistant 帧、codex 的 token_count notification 各产一条。
 * chat_svc 接住后更新 assistantMsg 的 token 列 + 落库 + emit StreamUsage 给前端，
 * 让 Composer 进度条在 turn 内随工具循环阶梯式刷新。Usage 字段必填，其它字段留空。
 */
export const EventUsage = "usage";

export const EventCompactBoundary = "compact_boundary";

/**
 * EventRuntimeStatus backend 通报会话级运行状态字符串 (compacting / requesting ...)。
 * 与 EventPermissionModeChanged 同源帧但承载独立信号 —— chat_svc 推一条 stream
 * event,前端在 Composer / typing indicator 处显示 "正在压缩上下文…" 等过渡 chip。
 */
export const EventRuntimeStatus = "runtime_status";

export const EventError = "error";

export const EventDone = "done";

/**
 * EventUserMessage (R18):一轮的用户消息(见 event.go 的 UserMessageEvent)。宿主
 * 把用户那一行落库后当场作为**持久帧**投影发布,它因此走既有的 runtime.event 通知
 * 与补齐,不需要额外的通知通道。它只有这一个来源 —— 同一句话发两遍,拿帧重建转录
 * 的消费方就画出两条。
 */
export const EventUserMessage = "user_message";

/**
 * EventUnrecognizedBlock 携带一条发送方投射不出来的转录块,原样。
 *
 * 它存在是为了让「我投射不出这一块」本身过得了 wire,而不是被悄悄丢掉:
 * 历史合成的投影器只覆盖它认得的那几种块,而落库的块类型比它多(nested_tool_use /
 * nested_tool_result 今天就走这条路),摆一块不透明的内容好过转录里凭空少一段(R8)。
 *
 * 只有历史合成会产出它 —— 实时事件流里的一切本来就是密封事件。
 */
export const EventUnrecognizedBlock = "unrecognized_block";

/**
 * EventImage 一条用户消息里的图片附件(见 event.go 的 ImageBlockEvent)。
 *
 * 它与 EventUnrecognizedBlock 的分工是「认得出 / 认不出」:图片块要是走后者兜底,
 * 消费方那一侧只画得出一段 base64 文本、还挂在助手名下。有了自己的判别值,消费方才
 * 认得出「这是一张图,而且是用户贴的」。
 *
 * 判别值与块类型同名(cago blocks.ImageBlock.Type() == "image"):两张词表本就不同,
 * 而同一样东西在两处叫同一个名字,比为了避嫌另起一个更不容易读错。
 */
export const EventImage = "image";

/**
 * EventContextWindowUpdated 给 ContextWindowUpdated 事件做 wire discriminator。
 * 老 RuntimeEvent 时 ContextWindow 走 RunResult,因此 runner.go 的 EventKind 列表里
 * 没这个常量,这里补上。
 */
export const EventContextWindowUpdated = "context_window_updated";

/**
 * EventUnsupportedRequestNotice backend 自己无卡承接的反向请求已在传输层立即
 * 答复(如 Hermes sudo/secret/vault.* — 见 hermes/frame.go 的
 * unsupportedServerRequests)后 emit,只携带一个只读用途分类(event.go 的
 * UnsupportedRequestPurpose),从不携带协议方法名或原始参数(spec 2026-09-17
 * "Unsupported Hermes requests")。chat_svc 据此在转录里插入一条提示。
 */
export const EventUnsupportedRequestNotice = "unsupported_request_notice";

/** EventUsageRecorded 是执行端转来的一笔用量。它不影响任何显示,界面词表认得它只为忽略它。 */
export const EventUsageRecorded = "usage_recorded";

/**
 * 全部 kind 的联合类型(= Go 的 agentruntime.EventKind)。
 *
 * 消费方把手上的 kind 收窄成这个类型之后,在 switch 的 default 分支写一句
 * const _: never = kind,「Go 新增了一个 kind」就成了消费方的编译期错误。载荷
 * 本身是 json.RawMessage、无从校验,kind 是这条链路上唯一能被类型系统接住的东西。
 */
export type EventKind =
  | typeof EventTextDelta
  | typeof EventThinkingDelta
  | typeof EventOutputActivity
  | typeof EventToolUseStart
  | typeof EventToolUseEnd
  | typeof EventToolResult
  | typeof EventSteerConsumed
  | typeof EventSubagentStarted
  | typeof EventSubagentProgress
  | typeof EventSubagentDone
  | typeof EventSubagentModel
  | typeof EventAskUserQuestion
  | typeof EventAskUserQuestionAnswered
  | typeof EventPlanUpdated
  | typeof EventToolPermissionRequest
  | typeof EventToolPermissionResolved
  | typeof EventExecApprovalRequested
  | typeof EventExecApprovalResolved
  | typeof EventToolApprovalRequested
  | typeof EventToolApprovalResolved
  | typeof EventPluginPage
  | typeof EventPluginNotice
  | typeof EventPermissionModeChanged
  | typeof EventRetry
  | typeof EventUsage
  | typeof EventCompactBoundary
  | typeof EventRuntimeStatus
  | typeof EventError
  | typeof EventDone
  | typeof EventUserMessage
  | typeof EventUnrecognizedBlock
  | typeof EventImage
  | typeof EventContextWindowUpdated
  | typeof EventUnsupportedRequestNotice
  | typeof EventUsageRecorded;
