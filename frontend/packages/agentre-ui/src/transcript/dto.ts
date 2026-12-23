/**
 * 对话流的数据契约 —— 本包唯一的输入形态。
 *
 * 形状逐字对齐桌面端 Wails 生成的 `chat_svc.ChatMessage` / `chat_svc.ChatBlock`
 * （去掉 wails 注入的 `convertValues`，并把 `view.` / `canonical.` / `blocks.`
 * 三个 namespace 拍平）。这样桌面端把生成对象**零转换**直接喂进来即可；
 * agentre-server 那侧则由 `reduceFrames()` 把 relay 上来的 wire 帧归约成同一形态。
 *
 * 这里是手写的第二份声明，因此桌面端配了一条编译期可赋值性守卫
 * （frontend/src/components/agentre/__tests__/transcript-dto-contract.test.ts）：
 * 后端一旦改动生成类型而本文件没跟上，`tsc -b` 会直接红，而不是运行时才炸。
 */

// ─── canonical 工具投影 ──────────────────────────────────────────────────────

export interface DiffLine {
  op: string;
  old?: number;
  new?: number;
  text: string;
}

export interface DiffHunk {
  oldStart: number;
  oldLines: number;
  newStart: number;
  newLines: number;
  header?: string;
  lines: DiffLine[];
}

export interface FileEditPatch {
  path: string;
  kind: string;
  hunks: DiffHunk[];
  plus?: number;
  minus?: number;
  truncated?: boolean;
  replaceAll?: boolean;
}

export interface FileEdit {
  files: FileEditPatch[];
}

export interface FileWrite {
  path: string;
  content: string;
  lines: number;
  bytes: number;
  truncated?: boolean;
}

export interface PlanAction {
  id: string;
  kind: string;
  requiresFeedback?: boolean;
}

export interface PlanStep {
  id?: string;
  step: string;
  status: string;
}

export interface PlanUpdate {
  steps?: PlanStep[];
  text?: string;
  actions?: PlanAction[];
}

export interface PlanApproveRequest {
  requestId: string;
  planText: string;
  resolved?: boolean;
  allowed?: boolean;
  denyReason?: string;
  actions?: PlanAction[];
}

export interface AgentSpawnRun {
  id: string;
  index: number;
  agent?: string;
  profile?: string;
  agentSource?: string;
  task: string;
  requestedModel?: string;
}

export interface AgentSpawn {
  taskId: string;
  subagentType?: string;
  taskDescription?: string;
  prompt?: string;
  model?: string;
  mode?: string;
  runs?: AgentSpawnRun[];
  lastToolName?: string;
  toolUses?: number;
  totalTokens?: number;
  durationMs?: number;
  status?: string;
}

export interface ToolPermission {
  requestId: string;
  toolName: string;
  toolInput?: Record<string, unknown>;
  resolved?: boolean;
  allowed?: boolean;
  alwaysAllow?: boolean;
  /** 没人决定就作废了；此时 resolved 为真、allowed 为假。 */
  expired?: boolean;
}

export interface UserAsk {
  requestId: string;
  questions: unknown;
  answers?: unknown;
  answered?: boolean;
  skipped?: boolean;
  expired?: boolean;
}

/**
 * translator 识别成功时填。`kind` 是宽化的 string(生成类型如此)，收窄成联合类型
 * 的判定逻辑在 `canonical-tool/tier.ts`，不在类型层做。
 */
export interface CanonicalDTO {
  kind: string;
  fileWrite?: FileWrite;
  fileEdit?: FileEdit;
  userAsk?: UserAsk;
  planUpdate?: PlanUpdate;
  planApprove?: PlanApproveRequest;
  agentSpawn?: AgentSpawn;
  toolPermission?: ToolPermission;
}

// ─── 结构化 block 载荷 ───────────────────────────────────────────────────────

export interface AskOptionDTO {
  label: string;
  description?: string;
  preview?: string;
}

export interface AskQuestionDTO {
  id?: string;
  question: string;
  header?: string;
  multiSelect?: boolean;
  isOther?: boolean;
  isSecret?: boolean;
  /** 后端逐题关掉「其他」自由输入；无选项的题仍显示文本输入。缺省沿用总是提供。 */
  disallowOther?: boolean;
  options: AskOptionDTO[];
}

export interface AskAnswerDTO {
  questionIndex: number;
  labels: string[];
  otherText?: string;
}

export interface TranscriptBlockImage {
  name?: string;
  mediaType: string;
  dataUrl: string;
}

export interface SubagentRun {
  id: string;
  index: number;
  agent?: string;
  profile?: string;
  agentSource?: string;
  task: string;
  requestedModel?: string;
  model?: string;
  status: string;
  lastToolName?: string;
  toolUses?: number;
  summary?: string;
  errorMessage?: string;
}

export interface TranscriptBlockSubagent {
  taskId?: string;
  kind?: string;
  subagentType?: string;
  taskDescription?: string;
  prompt?: string;
  lastToolName?: string;
  toolUses?: number;
  totalTokens?: number;
  durationMs?: number;
  status?: string;
  summary?: string;
  mode?: string;
  runs?: SubagentRun[];
  /** 每一次「中断后被重开」时的既有终态,按发生顺序;长度即恢复次数。 */
  resumes?: SubagentInterruption[];
  model?: string;
  /**
   * 非空(目前只有 "agrctl")表示这张卡由 `agrctl send --wait` 把父转录里的 shell 调用
   * 升级而来：它按子代理卡渲染，即便块上没有 agent.spawn canonical。
   */
  origin?: string;
  /** send 建出的子会话 ID，「打开会话」的目标。 */
  childSessionId?: number;
  /** 子会话是 `--isolated` 一次性会话：不在侧栏里，不提供跳转入口。 */
  isolated?: boolean;
  /** 子轮的最终文本(父 agent 从 stdout 拿到的那段)，单独存放，不与 CLI 的 summary 混写。 */
  finalText?: string;
}

/** SubagentInterruption 是一次中断的证据:被覆盖前那一段的终态与它的结论文本。 */
export interface SubagentInterruption {
  status?: string;
  summary?: string;
}

export interface TranscriptBlockAskUserQuestion {
  requestId: string;
  questions: AskQuestionDTO[];
  answered?: boolean;
  answers?: AskAnswerDTO[];
  skipped?: boolean;
  expired?: boolean;
}

export interface TranscriptBlockToolPermission {
  requestId: string;
  toolName: string;
  toolInput: Record<string, unknown>;
  resolved?: boolean;
  allowed?: boolean;
  alwaysAllow?: boolean;
  /** 见 ToolPermission.expired。 */
  expired?: boolean;
}

/**
 * 后端无关的审批投影（名字沿用自最早的 OpenClaw exec 审批）：不含 token / 环境 /
 * systemRunPlan。`kind` 是 exec / plugin / system-agent（OpenClaw）或 hermes，
 * 说明产生方填了哪几格已脱敏内容；缺省按 exec 呈现。
 */
export interface TranscriptBlockExecApproval {
  id: string;
  kind?: string;
  commandText: string;
  commandPreview?: string;
  description?: string;
  toolName?: string;
  pluginName?: string;
  warnings?: string[];
  /** system-agent 的动作类别：message / payment / publish / automation。 */
  actionCategory?: string;
  messageTargets?: string[];
  recipientCount?: number;
  paymentAmount?: string;
  paymentPayee?: string;
  publishTarget?: string;
  publishVisibility?: string;
  automationName?: string;
  allowedDecisions?: string[];
  host?: string;
  nodeId?: string;
  agentId?: string;
  status: string;
  decision?: string;
  resolvedBy?: string;
  createdAtMs?: number;
  expiresAtMs?: number;
  resolvedAtMs?: number;
}

export type ToolApprovalDecisionDTO = "once" | "session" | "always" | "deny";

export interface TranscriptBlockToolApproval {
  toolKey: string;
  requestId: string;
  toolName: string;
  toolInput?: Record<string, unknown>;
  status: string;
  result?: string;
  /** 归属插件时的同步标识、显示名与图标。 */
  pluginSyncId?: string;
  pluginName?: string;
  pluginIcon?: string;
  /** 本次审批开放的决议选项（取值见 ToolApprovalDecisionDTO）；包含 session / always 时呈现四选卡。 */
  offers?: string[];
  /** 终态实际生效的决议："once" | "session" | "always" | "deny"。 */
  decision?: string;
  /** 由谁从何处处理（例如外部绑定成员经插件回复）。 */
  answeredBy?: string;
}

export interface TranscriptBlockPluginPage {
  pluginSyncId: string;
  pluginName: string;
  pluginIcon?: string;
  tool: string;
  callId: string;
  html: string;
  resultJson?: unknown;
  toolInput?: Record<string, unknown>;
  domains?: string[];
}

export interface TranscriptBlockPluginNotice {
  pluginSyncId: string;
  pluginName: string;
  pluginIcon?: string;
  state: string;
  reason?: string;
}

/** 标记一条用户消息或会话由哪个应用或插件回调发起。 */
export interface TranscriptTurnOrigin {
  kind: "app" | "plugin" | (string & {});
  name: string;
  person?: string;
}

/** 用户通过对话卡片按钮回话时附带的结构化答案（随用户消息落转录，用于推导卡片定格态）。 */
export interface TranscriptCardAnswer {
  digest: string;
  index: number;
  action?: string;
  buttonText?: string;
  /** 支持服务端落库的 JSON 字符串、已解析对象或 wire 原始字节。 */
  valuesJson?: unknown;
}

export interface TranscriptBlockCompactBoundary {
  preTokens?: number;
  trigger?: string;
  at: number;
}

// ─── 顶层 ───────────────────────────────────────────────────────────────────

export interface TranscriptBlock {
  type: string;
  text?: string;
  level?: string;
  providerKey?: string;
  providerName?: string;
  modelKey?: string;
  modelName?: string;
  noticeKind?: string;
  // noticeKind==="reasoning_effort" 那条切换 notice 切到的档位（spec 2026-09-01
  // 决策 7）。**空串 + 该 kind = 改回跟随后端配置**，所以判据是 kind 而不是这个
  // 字段是否非空；其它块恒为空。
  reasoningEffort?: string;
  cliModelMode?: string;
  cliModel?: string;
  actualModel?: string;
  // noticeKind==="model_fallback" 时的安全拦截类别（如 "cyber"）；此时 cliModel 是原模型，
  // actualModel 是换过去的模型。
  fallbackReason?: string;
  // noticeKind==="hermes_unsupported_request" 时携带的只读用途分类（spec
  // 2026-09-17 "Unsupported Hermes requests"，agentruntime.UnsupportedRequestPurpose
  // 镜像，如 "sudo_password" / "secret" / "terminal_read"）。渲染层按它走 i18n
  // 拼出提示句——从不是协议方法名或原始参数；其它块恒为空。
  noticePurpose?: string;
  image?: TranscriptBlockImage;
  toolUseId?: string;
  toolName?: string;
  toolInput?: Record<string, unknown>;
  isError?: boolean;
  toolResultMeta?: Record<string, unknown>;
  parentToolUseId?: string;
  subagentRunId?: string;
  // 工具卡（tool_use / tool_result）上产生它时 AI 所在的目录（spec
  // 2026-11-24-chat-right-toolwindows 决策 17）。缺省 = 没有这项记录，消费方回落
  // 到会话工作目录。
  cwd?: string;
  // 仅 tool_use 卡：这次调用跑完之后 AI 所在的目录（结果的记录）。派生视图只取
  // tool_use、不取 tool_result，靠它推出加载窗口之前 AI 最后在哪。缺省 = 没有记录。
  resultCwd?: string;
  subagent?: TranscriptBlockSubagent;
  askUserQuestion?: TranscriptBlockAskUserQuestion;
  toolPermission?: TranscriptBlockToolPermission;
  execApproval?: TranscriptBlockExecApproval;
  toolApproval?: TranscriptBlockToolApproval;
  pluginPage?: TranscriptBlockPluginPage;
  pluginNotice?: TranscriptBlockPluginNotice;
  /** 用户消息文本块附带的外部发起来源（应用或插件回调）。 */
  origin?: TranscriptTurnOrigin;
  /** 用户消息文本块附带的卡片回话结构化答案（推导对应卡片定格态，不作为正文展示）。 */
  cardAnswer?: TranscriptCardAnswer;
  canonical?: CanonicalDTO;
  compact?: TranscriptBlockCompactBoundary;
  raw?: Record<string, unknown>;
}

export interface TranscriptMessage {
  id: number;
  sessionId: number;
  role: string;
  blocks: TranscriptBlock[];
  model: string;
  promptTokens: number;
  completionTokens: number;
  cachedTokens: number;
  cacheCreationTokens: number;
  reasoningTokens: number;
  totalInputTokens: number;
  durationMs: number;
  firstTokenMs?: number;
  tokensPerSec?: number;
  errorText: string;
  seq: number;
  createtime: number;
  sourceDevice?: string;
  sourceDeviceName?: string;
  /**
   * 这条用户消息是在什么情况下写进对话的："unconfirmed"（引擎不给读取回执）|
   * "sent_before_stop"（停止或出错之前已送出、撤不回来）。缺省 = 引擎确认读到。
   */
  note?: string;
  /**
   * 这条 assistant 消息所属的那一轮是被什么起的:缺省 = 用户发起;
   * "background_task" / "catch_up" / "external"。
   *
   * 「是不是用户发起的」看结构就够(这条 assistant 前面有没有 user 消息),但
   * 「为什么」判不出来 —— 非用户发起的轮不止一种,而它们在转录里长得一模一样,
   * 要给用户看的交代却不同(sess-3797)。
   */
  turnTrigger?: string;
  /**
   * 这条消息的版本：任何一次改动它正文或元数据的写入都把它推到更大的值（包括轮次
   * 收尾很久以后才改写的旧消息块，如后台任务翻转）。宿主做增量 reload 时拿手上最大
   * 的版本当游标，只取版本更新的消息。没有增量读的宿主可以不填。
   */
  version?: number;
}

/** 流式期间尚未冻结成 block 的重试提示。 */
export interface RetryNotice {
  attempt: number;
  maxAttempts: number;
  message: string;
  details: string;
  at: number;
}

export type LocalCommandStatus = "running" | "done" | "failed" | "stopped";

/**
 * 本地 `!command` 执行条目在转录行模型里的形态。
 *
 * 条目的**产生**归宿主（桌面端是 `local-commands-store` 这个 zustand store，
 * 由 Wails 侧的 PTY 事件喂），包只按这个形状把它排进行里。所以这里是一份
 * 与宿主同形的声明，而不是 import 宿主的类型 —— 让包反向依赖 store 会拧反
 * 依赖方向，`boundary.test.ts` 也会当场拦下。
 *
 * 漂移由宿主的 `transcript-dto-contract.test.ts` 断言拦住。
 * 没有本地执行能力的宿主（agentre-server）恒定传空数组即可。
 */
export interface TranscriptLocalCommand {
  id: string;
  sessionId: number;
  command: string;
  createdAt: number;
  status: LocalCommandStatus;
  exitCode?: number;
  output: string;
  finishedAt?: number;
  expanded?: boolean;
}
