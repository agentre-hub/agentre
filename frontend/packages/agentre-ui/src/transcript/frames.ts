/**
 * `reduceFrames`：wire 事件帧 → 本包的 `TranscriptMessage[]`。
 *
 * 这是两个宿主与桌面聊天页之间**唯一**的形态差：桌面端自己的会话由 Go 侧
 * `chat_svc` 落库时把块算好、经 Wails 零转换喂进包；而拿得到的只是 wire 事件流的
 * 那些面（agentre-server 的 relay、桌面端的 Peer Tab）要在浏览器里补上同一次投影。
 *
 * 名字不是新造的 —— `dto.ts` 开头就写着这件事该由 `reduceFrames()` 做。
 *
 * ## 归属：为什么这份实现在包里
 *
 * 同一套归约此前两个宿主各写了一份，而且**更完整的那份在消费方仓库**：
 * agentre-server 的 `lib/transcriptFrames.ts` 归约到本包的 DTO（canonical 工具卡 /
 * plan / exec-approval / compact 边界一应俱全），桌面端 Peer Tab 的
 * `peer-transcript.ts` 只有五种块、其余一律落自造的 `raw` —— 而本包的行模型根本没有
 * `raw` 这一档，那些块最终渲染成一行 `(debug) unimplemented block type: raw`，
 * 载荷连看都看不到。所以合一的方向是反向搬运：实现进包，两个宿主此后只保留各自的
 * **帧来源**（server 的 relay socket、桌面端的 `peer_svc` Wails 事件）。
 *
 * ## 每个 kind 的归宿
 *
 * 照着桌面端 `chat_svc/dispatcher_wiring.go` 那张表钉 —— 那边每个 kind 都注册了
 * handler，**一个都没丢，也一个都没当未知事件印 JSON**：
 *
 *   正文块        text_delta / thinking_delta / user_message /
 *                 steer_consumed（轮次在跑时插进来的那句话，一条 steer 一条用户
 *                 消息）/ tool_use_start / tool_result / compact_boundary /
 *                 plan_updated
 *   交互卡        ask_user_question / tool_permission_request /
 *                 exec_approval_requested（带 canonical，包的卡才渲染得出来）/
 *                 tool_approval_requested（agent 内置写工具的审批卡，只由历史投影产出）
 *   **回填原卡**  ask_user_question_answered / tool_permission_resolved /
 *                 exec_approval_resolved / tool_approval_resolved —— 决议是那张卡的
 *                 终态，不是新的一条
 *   消息级        usage（token 列）/ error（errorText）/ done（结束本条）
 *   不进正文      context_window_updated / runtime_status /
 *                 permission_mode_changed（都是会话级）、tool_use_end（新 API 无
 *                 对应事件）、retry（桌面端明写「只 emit 不落 block」）
 *   真·未知       词表外的字符串 → notice 块 + 原样 raw（R8）
 *
 * 「不进正文」不等于丢弃，是**另有归宿**：`reduceSessionState` 把这一档单独归约一遍，
 * 交给正文之外的那些显示面 —— 上下文窗口与权限模式归 Composer 底栏，retry 归转录末行
 * 那一行 `RetryIndicator`（桌面端明写「只 emit 不落 block」，说的正是这件事：看得见，
 * 但不在正文里留下一段）。仍然没有承载面的（runtime_status 的「正在压缩上下文…」）
 * 才是已知缺口 —— 缺的是显示面，不是数据。
 */
import type {
  RetryNotice,
  ToolApprovalDecisionDTO,
  TranscriptBlock,
  TranscriptBlockExecApproval,
  TranscriptBlockSubagent,
  TranscriptBlockToolApproval,
  TranscriptMessage,
  TranscriptTurnOrigin,
} from "./dto";
import type { SurfaceReply } from "../surfaces/history";
import { AGRCTL_ORIGIN, isAgrctlSpawn } from "./canonical-tool/agrctl";
import type { CanonicalDTO } from "./canonical-tool/types";
import { storedNoticeBlock } from "./stored-notice";
import {
  EventAskUserQuestion,
  EventAskUserQuestionAnswered,
  EventCompactBoundary,
  EventContextWindowUpdated,
  EventDone,
  EventError,
  EventExecApprovalRequested,
  EventExecApprovalResolved,
  EventPermissionModeChanged,
  EventPlanUpdated,
  EventOutputActivity,
  EventRetry,
  EventRuntimeStatus,
  EventSteerConsumed,
  EventSubagentDone,
  EventSubagentModel,
  EventSubagentProgress,
  EventSubagentStarted,
  EventTextDelta,
  EventThinkingDelta,
  EventToolPermissionRequest,
  EventToolPermissionResolved,
  EventToolApprovalRequested,
  EventToolApprovalResolved,
  EventPluginPage,
  EventPluginNotice,
  EventToolResult,
  EventToolUseEnd,
  EventToolUseStart,
  EventImage,
  EventUsage,
  EventUsageRecorded,
  EventUnrecognizedBlock,
  EventUnsupportedRequestNotice,
  EventUserMessage,
  type EventKind,
} from "../event-kinds.gen";

/**
 * 一帧 relay 事件。`event` 在 Go 侧是 json.RawMessage，对 wire 完全不透明。
 *
 * **会话身份不在这里**：帧流只描述「发生了什么」，它属于哪条会话由调用方在
 * `reduceFrames(frames, sessionId)` / `createTranscriptProjector(sessionId)` 时说。
 * 每帧都带一份会话号时，只能拿到 wire 帧的那两个面（server 的 relay、桌面端 Peer Tab）
 * 就得为一个它们根本没有的本机会话号编一个值去满足形状。
 */
export interface TranscriptFrame {
  event?: unknown;
  seq?: number;
  /**
   * 这一帧在**原点**发生的时刻（Unix 毫秒）。开启一条消息的那一帧把它交给那条消息
   * 的 `createtime`，也就是转录上那个 `HH:mm` 的唯一来源 —— 拿帧的这两个面没有本地
   * 消息表可读（桌面端自己的会话读 `chat_messages.createtime`）。
   *
   * 缺省/0 = 那一端没报过。留 0，不就地补 `Date.now()`：补齐是成批到达的，
   * 一条离线两天的对话会被整段盖上今天的时间，而 0 在下游读作「不知道」，
   * 时间戳如实不显示。
   */
  createtime?: number;
}

// ── 载荷读取：全部是「读不到就当没有」，坏帧不许把整段转录带崩 ──────────────

function obj(v: unknown): Record<string, unknown> | undefined {
  return typeof v === "object" && v !== null
    ? (v as Record<string, unknown>)
    : undefined;
}

/**
 * 事件载荷里的判别值。这里只能**断言**成 EventKind 而不是校验：运行期照样可能
 * 来一个词表外的字符串（比本仓新的 daemon、坏帧）。兜住它的是 switch 的 default。
 */
function kindOf(ev: unknown): EventKind | undefined {
  const k = obj(ev)?.kind;
  return typeof k === "string" ? (k as EventKind) : undefined;
}

function str(ev: unknown, key: string): string | undefined {
  const v = obj(ev)?.[key];
  return typeof v === "string" ? v : undefined;
}

function bool(ev: unknown, key: string): boolean | undefined {
  const v = obj(ev)?.[key];
  return typeof v === "boolean" ? v : undefined;
}

function num(ev: unknown, key: string): number | undefined {
  const v = obj(ev)?.[key];
  return typeof v === "number" ? v : undefined;
}

function record(ev: unknown, key: string): Record<string, unknown> {
  return obj(obj(ev)?.[key]) ?? {};
}

function list(ev: unknown, key: string): unknown[] {
  const v = obj(ev)?.[key];
  return Array.isArray(v) ? v : [];
}

function strings(ev: unknown, key: string): string[] | undefined {
  const v = list(ev, key).filter((x): x is string => typeof x === "string");
  return v.length > 0 ? v : undefined;
}

/** 有值才出这一格：缺席 / 空值不凭空变成 `key: undefined`。 */
function present<K extends string, V>(
  key: K,
  value: V | undefined,
): Partial<Record<K, V>> {
  return value ? ({ [key]: value } as Record<K, V>) : {};
}

/**
 * 审批请求帧 → 审批块。后端无关：`approvalKind` 说明产生方填了哪几格已脱敏内容，
 * 这里逐格照搬、缺席的不补（与桌面端 omitempty 的块同形）。帧里的
 * `approvalKind` 落到块的 `kind` —— 帧顶层的 `kind` 已是事件判别值。
 */
function approvalFromWire(ev: unknown): TranscriptBlockExecApproval {
  return {
    id: str(ev, "id") ?? "",
    ...present("kind", str(ev, "approvalKind")),
    commandText: str(ev, "commandText") ?? "",
    ...present("commandPreview", str(ev, "commandPreview")),
    ...present("description", str(ev, "description")),
    ...present("toolName", str(ev, "toolName")),
    ...present("pluginName", str(ev, "pluginName")),
    ...present("warnings", strings(ev, "warnings")),
    ...present("actionCategory", str(ev, "actionCategory")),
    ...present("messageTargets", strings(ev, "messageTargets")),
    ...present("recipientCount", num(ev, "recipientCount")),
    ...present("paymentAmount", str(ev, "paymentAmount")),
    ...present("paymentPayee", str(ev, "paymentPayee")),
    ...present("publishTarget", str(ev, "publishTarget")),
    ...present("publishVisibility", str(ev, "publishVisibility")),
    ...present("automationName", str(ev, "automationName")),
    ...present("allowedDecisions", strings(ev, "allowedDecisions")),
    ...present("host", str(ev, "host")),
    ...present("nodeId", str(ev, "nodeId")),
    ...present("agentId", str(ev, "agentId")),
    ...present("createdAtMs", num(ev, "createdAtMs")),
    ...present("expiresAtMs", num(ev, "expiresAtMs")),
    status: str(ev, "status") ?? "pending",
  };
}

/** 未知载荷的可读形态。序列化失败（循环引用等）时退回 String，不抛。 */
function pretty(v: unknown): string {
  try {
    return JSON.stringify(v, null, 2) ?? String(v);
  } catch {
    return String(v);
  }
}

/**
 * 一条空消息。用量 / 计时 / 时间戳的零值不是占位，是包里有意义的输入：
 * `durationMs > 0` 才渲染 meta footer、`createtime` 为 0 时时间戳渲染成空串。
 * 填零 = 不显示，而不是显示成 0。
 *
 * 这一层一个数都不编。用量与计时由链路自己送过来：usage 帧逐跳喂 token 列，
 * 终态帧（runtime.runResultDone）带这一轮的模型与计时 —— 后者由 agentred 就着
 * 它扇出的同一条事件流量出来，口径与桌面端 chat_svc 共用 internal/pkg/turnstats。
 * 送不到的（createtime 就是一例）仍旧留零。
 */
function emptyMessage(
  id: number,
  role: string,
  sessionId: number,
  createtime = 0,
): TranscriptMessage {
  return {
    id,
    sessionId,
    role,
    blocks: [],
    model: "",
    promptTokens: 0,
    completionTokens: 0,
    cachedTokens: 0,
    cacheCreationTokens: 0,
    reasoningTokens: 0,
    totalInputTokens: 0,
    durationMs: 0,
    errorText: "",
    seq: id,
    createtime,
  };
}

/**
 * 归约状态。刻意是一个可变的局部对象而不是纯函数折叠：整段流每来一帧就重算一次
 * （见文件末尾对 id 稳定性的说明），一次 O(n) 的可变累积比 n 次数组拷贝便宜得多，
 * 而对外仍是纯函数 —— 入参不被碰，出参每次都是新对象。
 */
interface State {
  messages: TranscriptMessage[];
  /** 当前还能继续吸收块的那条助手消息。user 消息与 done 之后置空。 */
  open: TranscriptMessage | null;
  /**
   * 这一轮的那条助手消息 —— 终态帧带来的 meta（模型 / 计时 / 用量）盖在它身上。
   *
   * 与 `open` 分开，因为两者的寿命不同：`error` 会把 `open` 收掉（错误卡挂在末行，
   * 继续追加块会让它漂到后来的正文之后），而终态帧紧随其后 —— 只认 `open` 的话，
   * 报错的那一轮就永远没有模型与耗时，而那恰恰是最需要看这两个数的时候。
   * 用户消息开启新一轮时置空：没有助手消息的一轮不该把 meta 倒挂到上一轮头上。
   * 插进这一轮的消息不算新一轮（见 openUserRow）：它后面没有正文时，收场的帧说的仍是
   * 它前面那条回复。
   */
  turn: TranscriptMessage | null;
  /** `turn` 那条回复收过 `done` 没有。 */
  settled: boolean;
  /** 最近一条 `error` 的号，以及已经收过终态通知的那条失败回复，见 foldRepeatedFailure。 */
  errorSeq: number | undefined;
  reported: TranscriptMessage | null;
  /**
   * 当前还能继续吸收附件块的那条**用户**消息。
   *
   * 帧是块级的(一块一帧),而一条带附件的用户消息因此占好几帧:两个宿主的块序都是
   * [文本, 附件...],所以附件帧紧跟在它自己那条 `user_message` 之后。没有这一格的话
   * 每一帧都会新建一条消息,同一句话画成两个气泡。
   *
   * 与 `open` 严格对称,寿命也对称:`openUserRow` 开它,`openAssistant` 关它。正文开始之后
   * 才到的附件见 imageRow。
   */
  openUser: TranscriptMessage | null;
  nextId: number;
  /** 正在处理的这一帧报的发生时刻；新建消息时盖上去。见 applyFrame 里的说明。 */
  frameAt: number;
  /**
   * 本批帧改动过的消息。增量投影据此只给它们换新身份，其余保持引用不变
   * （见 createTranscriptProjector）。整段重算的 reduceFrames 用不到它，但它跟着
   * State 走比额外开一条路径便宜。
   */
  touched: Set<TranscriptMessage>;
}

function newState(): State {
  return {
    messages: [],
    open: null,
    turn: null,
    settled: false,
    errorSeq: undefined,
    reported: null,
    openUser: null,
    nextId: 1,
    frameAt: 0,
    touched: new Set(),
  };
}

function openAssistant(st: State, sessionId: number): TranscriptMessage {
  // 一轮的正文开始了,上一条用户消息就不再吸收附件 —— 与 openUserRow 关掉
  // `st.open` 严格对称。放在两条 return 之前:复用既有 open 的那条路同样要关。
  st.openUser = null;
  // 拿到它就是要改它：消息级字段（usage / model / errorText）与块都从这里进。
  if (st.open) {
    st.touched.add(st.open);
    return st.open;
  }
  // 时刻取**开启这条消息**的那一帧：createtime 说的是「这条消息从什么时候开始」，
  // 与桌面端 chat_messages 那一列同义。后续帧只追加块，不改它。
  const msg = emptyMessage(st.nextId++, "assistant", sessionId, st.frameAt);
  st.messages.push(msg);
  st.open = msg;
  st.turn = msg;
  st.settled = false;
  st.touched.add(msg);
  return msg;
}

/**
 * 把一份 usage 落到消息的 token 列上。
 *
 * completion / reasoning 是**累加**的：一轮里每个内部 API call 都发一条 usage 帧，
 * 而这两项是那一跳自己的产出，覆盖等于只留最后一跳。桌面端 usageWriterAdapter
 * 用的正是 `+=`，此前这里两个都是覆盖，多跳的一轮在控制台上只报得出最后一跳的
 * 接收量。prompt / cached / cacheCreation 相反：它们是「这一跳送进去多少」，取最新。
 *
 * `final` 是终态帧那一次 —— 它带的 usage 是**最后一跳**的值，不是合计，所以此时
 * 累加的两项一个都不碰（turn_run.go 那段注释是同一条规矩）。它只补齐从来不发
 * usage 帧的那些后端：那种情况下累加值是 0，正好由它兜底。
 */
function applyUsage(
  msg: TranscriptMessage,
  usage: Record<string, unknown>,
  opts?: { final?: boolean },
): void {
  const take = (key: string, into: keyof TranscriptMessage) => {
    const v = usage[key];
    if (typeof v === "number") (msg[into] as number) = v;
  };
  const add = (key: string, into: keyof TranscriptMessage) => {
    const v = usage[key];
    if (typeof v !== "number") return;
    if (opts?.final) {
      if ((msg[into] as number) === 0) (msg[into] as number) = v;
      return;
    }
    (msg[into] as number) += v;
  };
  take("promptTokens", "promptTokens");
  take("cachedTokens", "cachedTokens");
  take("cacheCreationTokens", "cacheCreationTokens");
  add("completionTokens", "completionTokens");
  add("reasoningTokens", "reasoningTokens");
}

/**
 * 找到某个 requestId 对应的那张卡。**从后往前**找：同一个 requestId 理论上只会
 * 出现一次，但真出现重复时，回填最近的那张才是用户正在看的那张。
 */
function findBlock(
  st: State,
  match: (b: TranscriptBlock) => boolean,
): TranscriptBlock | undefined {
  for (let i = st.messages.length - 1; i >= 0; i--) {
    const blocks = st.messages[i].blocks;
    for (let j = blocks.length - 1; j >= 0; j--) {
      if (match(blocks[j])) {
        // 回填改的是**先前**某条消息里的块，那条消息因此也变了——不标记的话
        // 下游的行缓存会继续交出回填之前的那一份。
        st.touched.add(st.messages[i]);
        return blocks[j];
      }
    }
  }
  return undefined;
}

/** 追加正文/思考增量：同类型且紧邻就并进去，否则另起一个块。 */
function appendText(msg: TranscriptMessage, type: string, text: string): void {
  const last = msg.blocks[msg.blocks.length - 1];
  if (last && last.type === type) {
    last.text = `${last.text ?? ""}${text}`;
    return;
  }
  msg.blocks.push({ type, text });
}

/**
 * 内层工具块的归属：父 tool_use 与 run id。两个字段都是「有才带」——
 * protobuf 的空串读作「不是内层」，写成空串会让 buildRenderItems 把顶层工具也
 * 当成子代理内层块摘走（它只判 `b.parentToolUseId` 真不真）。
 */
function attachNesting(block: TranscriptBlock, ev: unknown): void {
  const parent = str(ev, "parentToolCallId");
  if (parent) block.parentToolUseId = parent;
  const runId = str(ev, "subagentRunId");
  if (runId) block.subagentRunId = runId;
}

/**
 * 一个工具块该落进哪条消息。内层块（带父调用）归父调用所在的那条：后台子代理的步骤
 * 在父轮 `done` 之后才写进原消息，帧号因此排在 `done` 之后，而 `done` 已经关上了那条
 * 消息 —— 照常 openAssistant 会把步骤落进一条只装着内层块的新消息，父卡的 STEPS
 * 是空的（Go 侧同一件事由 writeBackEarlierCard 写回原卡）。父调用不在转录里时照旧。
 */
function messageForBlock(
  st: State,
  sessionId: number,
  block: TranscriptBlock,
): TranscriptMessage {
  const parent = block.parentToolUseId;
  if (parent) {
    for (let i = st.messages.length - 1; i >= 0; i--) {
      const msg = st.messages[i];
      if (msg === st.open) break;
      if (
        msg.blocks.some((b) => b.type === "tool_use" && b.toolUseId === parent)
      ) {
        st.touched.add(msg);
        return msg;
      }
    }
  }
  return openAssistant(st, sessionId);
}

/**
 * kind → `CanonicalDTO` 上承载它的那个属性名。与 Go 侧
 * `view.CanonicalDTO` 的 json 标签一一对应（chat_svc/view/chat_block.go）——
 * 桌面端喂进来的就是那个结构体，两边必须同名，否则同一张卡一侧读得到一侧读不到。
 */
const CANONICAL_SLOTS: Readonly<Record<string, string>> = {
  "file.write": "fileWrite",
  "file.edit": "fileEdit",
  "user.ask": "userAsk",
  "plan.update": "planUpdate",
  "plan.approve_request": "planApprove",
  "agent.spawn": "agentSpawn",
  "tool.permission": "toolPermission",
};

/**
 * wire 上的 canonical 是**扁平**的 `{kind, ...字段}`（Go 侧 canonical.MarshalTool
 * 把 Kind 与内嵌结构一起 marshal），而本包的 `CanonicalDTO` 是**嵌套**的
 * `{kind, fileEdit:{…}}`（卡片读的是后者）。这里做那一次转换。
 *
 * 除掉 kind 之后不需要逐字段搬：`view.CanonicalDTO` 的内层就是扁平化之前的那个
 * 结构体本身，字段名逐字相同。
 *
 * 词表外的 kind（比本仓新的对端）**不挂 canonical**，退回裸工具卡 —— 入参照样
 * 在，如实呈现（R8）。编一个空壳出来只会让 CanonicalToolRouter 画一张读不出内容
 * 的卡，比普通工具卡更糟。
 */
function canonicalFromWire(ev: unknown): CanonicalDTO | undefined {
  const flat = obj(obj(ev)?.canonical);
  const kind = typeof flat?.kind === "string" ? flat.kind : "";
  const slot = CANONICAL_SLOTS[kind];
  if (!flat || !slot) return undefined;
  const { kind: _kind, ...rest } = flat;
  return { kind, [slot]: rest } as CanonicalDTO;
}

/**
 * 找到该由谁承载这条 subagent 帧的 overlay。
 *
 * **先按 task_id 找**：CLI 恢复一个子代理（SendMessage）时沿用同一个 task_id、
 * 换一个 tool_use_id 重发整套帧，只按 tool call 找会给恢复段另起一张卡 —— 而承载它
 * 的那次调用（SendMessage）不是 agent.spawn 工具名，那张卡永远没人渲染。Go 侧
 * handlers/subagent.go 的 adoptResumedSubagent 是同一条规矩。
 *
 * 只认已经有 overlay 的块：前台 bash 在 started 时就被跳过了，后续 progress/done
 * 不该反过来给它补一个（那会污染后台任务面板）。
 */
function findSubagentHost(
  st: State,
  toolCallId: string,
  taskId: string,
): TranscriptBlock | undefined {
  if (taskId) {
    const byTask = findBlock(
      st,
      (b) => b.subagent?.taskId === taskId && b.type === "tool_use",
    );
    if (byTask) return byTask;
  }
  return findBlock(
    st,
    (b) => b.toolUseId === toolCallId && b.type === "tool_use" && !!b.subagent,
  );
}

/**
 * 这次派遣是不是后台的。两种工具的默认相反（判据与 Go 侧 isBackgroundSubagent、
 * 前端 background-tasks/derive.ts 同源，读的都是发起它的 tool_use 入参）：
 *   - local_agent（Agent）：默认后台，只有显式 run_in_background===false 才是前台；
 *   - local_bash（Bash）：默认前台，只有显式 run_in_background===true 才是后台。
 * 其它 kind（含空 kind）一律按前台处理。
 */
/**
 * 给 toolCallId 那条 tool_use 挂上 subagent overlay，并把 info 里的累计并进去。
 * started 与「没有先行 started 的 done 快照」共用这一处，所以「前台 bash 不建
 * overlay」只有这一道闸门。
 */
function attachSubagentOverlay(
  st: State,
  toolCallId: string,
  info: Record<string, unknown>,
  status: string,
): void {
  const host = findBlock(
    st,
    (b) => b.toolUseId === toolCallId && b.type === "tool_use",
  );
  if (!host) return;
  const kind = typeof info.kind === "string" ? info.kind : "";
  // 真实 CLI 对*每一次* Bash 都发 local_bash 帧，但只有 run_in_background 的那些
  // 才是后台任务；给普通前台 bash 挂 overlay 会污染后台任务面板。
  // agrctl send 升级的 overlay 例外：它是我们自己绑定上去的，不是 CLI 的 bash 帧。
  if (
    kind === "local_bash" &&
    info.origin !== AGRCTL_ORIGIN &&
    host.toolInput?.run_in_background !== true
  ) {
    return;
  }
  host.subagent = {
    taskId: typeof info.taskId === "string" ? info.taskId : "",
    kind: kind || undefined,
    taskDescription:
      typeof info.taskDescription === "string"
        ? info.taskDescription
        : undefined,
    status,
  };
  mergeSubagentCounters(host.subagent, info);
}

function isBackgroundSubagent(block: TranscriptBlock): boolean {
  // agrctl 升级的卡由子任务的真实结果收尾，父轮结束不能把它翻成已取消(与 Go 侧同源)。
  if (isAgrctlSpawn(block)) return true;
  const explicit = block.toolInput?.run_in_background;
  const bg = typeof explicit === "boolean" ? explicit : undefined;
  switch (block.subagent?.kind) {
    case "local_agent":
      return bg !== false;
    case "local_bash":
      return bg === true;
    default:
      return false;
  }
}

/**
 * 一轮正常收尾时，把仍挂在 waiting/running 的**前台**派遣翻成 canceled。
 *
 * 只翻前台：后台任务（默认后台的 Agent / run_in_background 的 Bash）本就有权活过
 * 发起它的那一轮，跟着翻会让卡片显示「已停止」而任务其实还在跑（桌面端 sess-3275
 * 就是这个）。不翻的话另一头也不行：等不到 done 的前台卡会永远转下去。
 */
function cancelRunningForegroundSubagents(st: State): void {
  for (const msg of st.messages) {
    for (const b of msg.blocks) {
      const sa = b.subagent;
      if (!sa || (sa.status !== "running" && sa.status !== "waiting")) continue;
      if (isBackgroundSubagent(b)) continue;
      sa.status = "canceled";
      st.touched.add(msg);
    }
  }
}

/** 数字/文本累计态的零值守卫：0 与空串读作「这一帧没上报」，不覆盖已记录值。 */
function mergeSubagentCounters(
  into: TranscriptBlockSubagent,
  info: Record<string, unknown>,
): void {
  // 刻意不叫 `t` —— 包里 `t("…")` 是 i18n 取文案的写法,i18n.test.tsx 的静态扫描
  // 会把这里的局部取值当成翻译键,报「缺 zh-CN / 缺 en」。
  const numOf = (key: string) =>
    typeof info[key] === "number" ? (info[key] as number) : 0;
  const textOf = (key: string) =>
    typeof info[key] === "string" ? (info[key] as string) : "";
  if (numOf("toolUses")) into.toolUses = numOf("toolUses");
  if (numOf("totalTokens")) into.totalTokens = numOf("totalTokens");
  if (numOf("durationMs")) into.durationMs = numOf("durationMs");
  if (textOf("lastToolName")) into.lastToolName = textOf("lastToolName");
  if (textOf("origin")) into.origin = textOf("origin");
  // agrctl 卡的结论在 finalText；CLI 对这条 shell 调用发的 summary 是退出码文本，不写。
  if (textOf("summary") && into.origin !== AGRCTL_ORIGIN) {
    into.summary = textOf("summary");
  }
  if (numOf("childSessionId")) into.childSessionId = numOf("childSessionId");
  if (info.isolated === true) into.isolated = true;
  if (textOf("finalText")) into.finalText = textOf("finalText");
  if (textOf("mode")) into.mode = textOf("mode");
  if (!into.taskId && textOf("taskId")) into.taskId = textOf("taskId");
  if (Array.isArray(info.runs) && info.runs.length > 0) {
    into.runs = info.runs as TranscriptBlockSubagent["runs"];
  }
}

// ── 各 kind 的落点 ─────────────────────────────────────────────────────────

const VALID_APPROVAL_DECISIONS = new Set<ToolApprovalDecisionDTO>([
  "once",
  "session",
  "always",
  "deny",
]);

function parseTurnOrigin(raw: unknown): TranscriptTurnOrigin | undefined {
  const o = obj(raw);
  if (!o) return undefined;
  const kind = str(o, "kind");
  const name = str(o, "name");
  if (!kind || !name) return undefined;
  const person = str(o, "person");
  return person ? { kind, name, person } : { kind, name };
}

/** wire 上的 `values` 是 JSON 的 UTF-8 字节，经桌面端转成 JSON 的帧里已经是对象。 */
function parseReplyValues(raw: unknown): unknown {
  if (!ArrayBuffer.isView(raw)) return raw;
  try {
    return JSON.parse(new TextDecoder().decode(raw));
  } catch {
    return undefined;
  }
}

function parseSurfaceReplies(ev: unknown): SurfaceReply[] {
  return list(ev, "surfaceReplies").flatMap((raw) => {
    const surface = str(raw, "surface");
    const digest = str(raw, "digest");
    if (!surface || !digest) return [];
    return [
      {
        message: num(raw, "message") ?? 0,
        surface,
        index: num(raw, "index") ?? 0,
        digest,
        values: parseReplyValues(obj(raw)?.values),
        text: str(raw, "text") ?? "",
      },
    ];
  });
}

function parseApprovalOffers(
  raw: unknown,
): ToolApprovalDecisionDTO[] | undefined {
  if (!Array.isArray(raw)) return undefined;
  const parsed = raw.filter(
    (item): item is ToolApprovalDecisionDTO =>
      typeof item === "string" &&
      VALID_APPROVAL_DECISIONS.has(item as ToolApprovalDecisionDTO),
  );
  return parsed.length > 0 ? parsed : undefined;
}

/** 一条用户消息除正文之外的那几格，各种帧拼法不同，由 userRowFields / steerRowFields 读出来。 */
interface UserRowFields {
  /** 发起端指纹。buildSourceByMessageId 拿它跟本机指纹比对：本机发出的那条不标来源。 */
  device?: string;
  /** 发起端的显示名。报不出来就留空，不编一个。 */
  deviceName?: string;
  /** 见 TranscriptMessage.note。 */
  note?: string;
  /** 这条消息回答的界面内容。 */
  surfaceReplies?: SurfaceReply[];
}

/**
 * 往流里推一条用户消息。它自成一条，且**不吸收**后续正文 —— 后面的思考/工具属于助手。
 *
 * `inserted` 说的是它插在当前这一轮里，而不是开启新的一轮，差别只在 State.turn。带注记的
 * 必然是插入的：注记只在一轮收尾时才有。
 */
function openUserRow(
  st: State,
  sessionId: number,
  fields: UserRowFields = {},
  inserted = false,
): TranscriptMessage {
  const msg = emptyMessage(st.nextId++, "user", sessionId, st.frameAt);
  if (fields.device) msg.sourceDevice = fields.device;
  if (fields.deviceName) msg.sourceDeviceName = fields.deviceName;
  if (fields.note) msg.note = fields.note;
  if (fields.surfaceReplies?.length) msg.surfaceReplies = fields.surfaceReplies;
  st.messages.push(msg);
  st.open = null;
  const opensTurn = !fields.note && (st.settled || !inserted);
  if (opensTurn) st.turn = null;
  // 它后面紧跟着的附件帧属于这一条(块序 [文本, 附件...])。
  st.openUser = msg;
  st.touched.add(msg);
  return msg;
}

function userTextBlock(text: string, ev: unknown): TranscriptBlock {
  const origin = parseTurnOrigin(obj(ev)?.origin);
  return {
    type: "text",
    text,
    ...(origin ? { origin } : {}),
  };
}

/** `user_message` 帧与「一条消息从这张图开始」的 `image` 帧。 */
function userRowFields(ev: unknown): UserRowFields {
  return {
    device: str(ev, "sourceDevice"),
    deviceName: str(ev, "sourceDeviceName"),
    note: str(ev, "note"),
    surfaceReplies: parseSurfaceReplies(ev),
  };
}

/** `steer_consumed` 里的一条。 */
function steerRowFields(steer: unknown): UserRowFields {
  return {
    device: str(steer, "sourcePeer"),
    deviceName: str(steer, "sourceName"),
    note: str(steer, "note"),
    surfaceReplies: parseSurfaceReplies(steer),
  };
}

/**
 * 载荷里的一张图 → 图片块；两格来源都空时没有图可画。
 *
 * 块里存的是媒体类型加 base64 两段，而 `ImageBlockView` 读的是一个可以直接塞进
 * `<img src>` 的串，`dataUrl` 在这里拼。来源有两种摆法：经中继来的嵌在 `source` 里
 * （protobuf 的形状），桌面端 Peer Tab 经 Wails 来的直接平铺（Go 事件自己的 JSON）。
 */
function imageBlock(ev: unknown): TranscriptBlock | undefined {
  const mediaType = str(ev, "mediaType") ?? "";
  const source = obj(ev)?.source ?? ev;
  const inline = str(source, "inline");
  const dataUrl =
    str(source, "url") ||
    (inline && mediaType ? `data:${mediaType};base64,${inline}` : "");
  return dataUrl ? { type: "image", image: { dataUrl, mediaType } } : undefined;
}

/** 最近一条这个角色的消息，`except` 那条不算。 */
function lastMessage(
  st: State,
  role: string,
  except?: TranscriptMessage,
): TranscriptMessage | undefined {
  for (let i = st.messages.length - 1; i >= 0; i--) {
    const msg = st.messages[i];
    if (msg.role === role && msg !== except) return msg;
  }
  return undefined;
}

/**
 * 一帧图片该落进哪条用户消息。
 *
 *   - 标了 `startsMessage`：一条没有文字的消息从这里开始，来源与注记也在这一帧上；
 *   - 紧跟在一条用户消息后面：它的附件；
 *   - AI 已经开口、这一轮还没收场：图片大、线路慢，它比回复到得晚，仍属于最近那条用户
 *     消息。只补进那条，正在写的回复接着写；
 *   - 其余自成一条。0.11.0 之前的宿主不标开头，只贴图不打字的那条就是这样来的。
 */
function imageRow(
  st: State,
  sessionId: number,
  ev: unknown,
): TranscriptMessage {
  if (bool(ev, "startsMessage")) {
    return openUserRow(st, sessionId, userRowFields(ev));
  }
  const late = st.turn !== null && !st.settled;
  const row = st.openUser ?? (late ? lastMessage(st, "user") : undefined);
  if (!row) return openUserRow(st, sessionId);
  st.touched.add(row);
  return row;
}

/**
 * 同一次失败说第二遍时，撤掉为它另起的那一行。
 *
 * 出错的一轮，宿主还会把终态通知翻成 `error` + `done` 两帧（共用那条通知的号）。AI 读到
 * 插话、随即出错时，那条插话排在回复之后、又没有注记，看着和新提问一样，第二遍 `error`
 * 于是另起了一行。凭「号相同」认出这是终态通知，凭「那条回复还没收过终态通知」认出说的
 * 是它；真是新的一轮又以同样的原因失败时，后一条不成立。
 */
function foldRepeatedFailure(st: State, frame: TranscriptFrame): void {
  const row = st.turn;
  if (!row || !frame.seq || frame.seq !== st.errorSeq) return;
  const failed =
    row.blocks.length === 0 ? lastMessage(st, "assistant", row) : undefined;
  if (
    failed &&
    failed !== st.reported &&
    failed.errorText === row.errorText &&
    st.messages.at(-1) === row
  ) {
    st.messages.pop();
    st.turn = failed;
  }
  st.reported = st.turn;
}

function applyFrame(
  st: State,
  frame: TranscriptFrame,
  sessionId: number,
): void {
  const ev = frame.event;
  const kind = kindOf(ev);
  // 这一帧的时刻放进状态而不是逐个传参：`openAssistant` 有二十来个调用点，而它们
  // 关心的都是「拿到当前这条助手消息」，不是时刻。只有真的新建一条消息时才用得上。
  st.frameAt = frame.createtime ?? 0;

  switch (kind) {
    case EventTextDelta: {
      const text = str(ev, "text") ?? "";
      if (text) appendText(openAssistant(st, sessionId), "text", text);
      return;
    }

    case EventThinkingDelta: {
      const text = str(ev, "text") ?? "";
      if (text) appendText(openAssistant(st, sessionId), "thinking", text);
      return;
    }

    case EventUserMessage: {
      openUserRow(st, sessionId, userRowFields(ev)).blocks.push(
        userTextBlock(str(ev, "text") ?? "", ev),
      );
      return;
    }

    case EventSteerConsumed: {
      // 轮次在跑时插进来的那句话。它**没有** user_message 帧：`runtime.steer` 只把
      // 文本排进 inbox，被后端消费时对端才发这一条，文本与提交方都在这里面
      // （wire 的 ConsumedSteer）。不认它，拿帧渲染的那两个面（浏览器控制台、
      // 桌面端 Peer Tab）就永远画不出这句话 —— 用户看得见回答，看不见自己问了什么。
      //
      // 落点逐条照搬桌面端 chat_svc 的 createSteerRows：一条 steer 一条用户消息（不合并
      // —— 合并是「轮末残留另起一轮」那条路的事）、各带各的来源，空的跳过。消费点同时
      // 收口当前这条助手消息：后面的正文属于新的一段，接着往旧段里写会把插话前后糊成一条。
      for (const steer of list(ev, "steers")) {
        const text = str(steer, "text") ?? "";
        // 只有占位的图（见 wire 的 ConsumedSteer.images）不画：图随这条消息的持久帧到。
        const images = list(steer, "images").flatMap(
          (img) => imageBlock(img) ?? [],
        );
        if (!text && images.length === 0) continue;
        openUserRow(st, sessionId, steerRowFields(steer), true).blocks.push(
          ...(text ? [userTextBlock(text, steer)] : []),
          ...images,
        );
      }
      return;
    }

    case EventToolUseStart: {
      const block: TranscriptBlock = {
        type: "tool_use",
        toolUseId: str(ev, "id") ?? "",
        toolName: str(ev, "name") ?? "",
        toolInput: record(ev, "input"),
      };
      // 内层（子代理里跑的）工具带父调用与 run id。带上它们，buildRenderItems 才会
      // 把这些块从同级正文里摘走、归进父派遣卡的 STEPS —— 不带就是几十张裸工具卡
      // 平铺在正文里，而派遣卡是空的。
      attachNesting(block, ev);
      const c = canonicalFromWire(ev);
      if (c) block.canonical = c;
      messageForBlock(st, sessionId, block).blocks.push(block);
      return;
    }

    case EventToolResult: {
      // 按 toolUseId 配对：一条助手消息可以同时起 Read + Grep，只看「最后一张
      // 未完成的卡」会把 Read 的输出挂到 Grep 上。包的 buildRenderItems 也是按
      // toolUseId 把入参与输出合成同一张卡的。
      const block: TranscriptBlock = {
        type: "tool_result",
        toolUseId: str(ev, "toolCallId") ?? "",
        text: str(ev, "content") ?? "",
        isError: bool(ev, "isError") ?? false,
      };
      attachNesting(block, ev);
      messageForBlock(st, sessionId, block).blocks.push(block);
      return;
    }

    case EventAskUserQuestion: {
      const requestId = str(ev, "requestId") ?? "";
      const questions = Array.isArray(obj(ev)?.questions)
        ? (obj(ev)?.questions as NonNullable<
            TranscriptBlock["askUserQuestion"]
          >["questions"])
        : [];
      openAssistant(st, sessionId).blocks.push({
        type: "ask_user_question",
        askUserQuestion: { requestId, questions },
        // canonical 是本包那些交互卡渲染的前提：没有它 CanonicalToolRouter 回落
        // 到 RawToolCard，端口也永远调不到。
        canonical: { kind: "user.ask", userAsk: { requestId, questions } },
      });
      return;
    }

    case EventAskUserQuestionAnswered: {
      // 回填那一张提问卡。找不到就什么都不做 —— 造一张只有答案没有问题的空卡
      // 比不画更糟（桌面端 Mutate 命中不了同样直接 return）。
      const requestId = str(ev, "requestId");
      const block = findBlock(
        st,
        (b) => b.askUserQuestion?.requestId === requestId,
      );
      if (!block?.askUserQuestion) return;
      const answers = obj(ev)?.answers;
      // 没人答就作废的(引擎撤回,或那一轮已经结束)不是「已回答」。
      if (bool(ev, "expired")) {
        block.askUserQuestion.expired = true;
        if (block.canonical?.userAsk) block.canonical.userAsk.expired = true;
        return;
      }
      block.askUserQuestion.answered = true;
      if (Array.isArray(answers)) block.askUserQuestion.answers = answers;
      if (bool(ev, "skipped")) block.askUserQuestion.skipped = true;
      if (block.canonical?.userAsk) {
        block.canonical.userAsk.answered = true;
        if (Array.isArray(answers)) block.canonical.userAsk.answers = answers;
      }
      return;
    }

    case EventToolPermissionRequest: {
      const requestId = str(ev, "requestId") ?? "";
      const toolName = str(ev, "toolName") ?? "";
      const toolInput = record(ev, "input");
      openAssistant(st, sessionId).blocks.push({
        type: "tool_permission_request",
        toolPermission: { requestId, toolName, toolInput },
        canonical: {
          kind: "tool.permission",
          toolPermission: { requestId, toolName, toolInput },
        },
      });
      return;
    }

    case EventToolPermissionResolved: {
      // **这就是用户看到「未知事件 · tool_permission_resolved」的那一条。**
      // 它是自己刚点下的那一下的回执，桌面端 ToolPermissionResolvedHandler 用
      // turn.Mutate 回同一条块把卡切成只读态，不新增任何东西。
      const requestId = str(ev, "requestId");
      const block = findBlock(
        st,
        (b) => b.toolPermission?.requestId === requestId,
      );
      if (!block?.toolPermission) return;
      const allowed = bool(ev, "allowed") ?? false;
      const alwaysAllow = bool(ev, "alwaysAllow");
      const expired = bool(ev, "expired");
      block.toolPermission.resolved = true;
      block.toolPermission.allowed = allowed;
      if (alwaysAllow !== undefined) {
        block.toolPermission.alwaysAllow = alwaysAllow;
      }
      if (expired) block.toolPermission.expired = true;
      if (block.canonical?.toolPermission) {
        block.canonical.toolPermission.resolved = true;
        block.canonical.toolPermission.allowed = allowed;
        if (alwaysAllow !== undefined) {
          block.canonical.toolPermission.alwaysAllow = alwaysAllow;
        }
        if (expired) block.canonical.toolPermission.expired = true;
      }
      return;
    }

    case EventExecApprovalRequested: {
      openAssistant(st, sessionId).blocks.push({
        type: "exec_approval",
        execApproval: approvalFromWire(ev),
      });
      return;
    }

    case EventExecApprovalResolved: {
      const id = str(ev, "id");
      const block = findBlock(st, (b) => b.execApproval?.id === id);
      if (!block?.execApproval) return;
      block.execApproval.status = str(ev, "status") ?? "resolved";
      const decision = str(ev, "decision");
      if (decision) block.execApproval.decision = decision;
      const resolvedBy = str(ev, "resolvedBy");
      if (resolvedBy) block.execApproval.resolvedBy = resolvedBy;
      const resolvedAtMs = num(ev, "resolvedAtMs");
      if (resolvedAtMs) block.execApproval.resolvedAtMs = resolvedAtMs;
      return;
    }

    case EventToolApprovalRequested: {
      // 与桌面端自己的会话落同一种块（chat_svc 的 tool_approval ChatBlock）：
      // transcript-rows 按 block.type 路由到 ToolApprovalCard，ctl 再分到变更清单卡。
      // 请求帧不带状态 —— 终态由下面那一帧回填。
      const toolKey = str(ev, "toolKey") ?? "";
      const pluginSyncId = str(ev, "pluginSyncId");
      const pluginName = str(ev, "pluginName");
      const pluginIcon = str(ev, "pluginIcon");
      const explicitOffers = parseApprovalOffers(obj(ev)?.offers);
      const isPlugin = Boolean(pluginSyncId || toolKey === "plugin");
      const approval: TranscriptBlockToolApproval = {
        toolKey,
        requestId: str(ev, "requestId") ?? "",
        toolName: str(ev, "toolName") ?? "",
        toolInput: record(ev, "toolInput"),
        status: "pending",
        ...(pluginSyncId ? { pluginSyncId } : {}),
        ...(pluginName ? { pluginName } : {}),
        ...(pluginIcon ? { pluginIcon } : {}),
        ...(explicitOffers
          ? { offers: explicitOffers }
          : isPlugin
            ? { offers: ["once", "session", "always", "deny"] }
            : {}),
      };
      openAssistant(st, sessionId).blocks.push({
        type: "tool_approval",
        toolApproval: approval,
      });
      return;
    }

    case EventToolApprovalResolved: {
      const requestId = str(ev, "requestId");
      const block = findBlock(
        st,
        (b) => b.toolApproval?.requestId === requestId,
      );
      if (!block?.toolApproval) return;
      const status = str(ev, "status");
      if (status) block.toolApproval.status = status;
      const result = str(ev, "result");
      if (result) block.toolApproval.result = result;
      const decision = str(ev, "decision");
      if (decision) block.toolApproval.decision = decision;
      const answeredBy = str(ev, "answeredBy");
      if (answeredBy) block.toolApproval.answeredBy = answeredBy;
      return;
    }

    case EventPluginPage: {
      const rawDomains = obj(ev)?.domains;
      const domains = Array.isArray(rawDomains)
        ? rawDomains.filter((d): d is string => typeof d === "string")
        : undefined;
      const pluginIcon = str(ev, "pluginIcon");
      openAssistant(st, sessionId).blocks.push({
        type: "plugin_page",
        pluginPage: {
          pluginSyncId: str(ev, "pluginSyncId") ?? "",
          pluginName: str(ev, "pluginName") ?? "",
          ...(pluginIcon ? { pluginIcon } : {}),
          tool: str(ev, "tool") ?? "",
          callId: str(ev, "callId") ?? "",
          html: str(ev, "html") ?? "",
          ...(obj(ev)?.resultJson !== undefined
            ? { resultJson: obj(ev)?.resultJson }
            : {}),
          ...(domains && domains.length > 0 ? { domains } : {}),
        },
      });
      return;
    }

    case EventPluginNotice: {
      const pluginIcon = str(ev, "pluginIcon");
      const reason = str(ev, "reason");
      openAssistant(st, sessionId).blocks.push({
        type: "plugin_notice",
        pluginNotice: {
          pluginSyncId: str(ev, "pluginSyncId") ?? "",
          pluginName: str(ev, "pluginName") ?? "",
          ...(pluginIcon ? { pluginIcon } : {}),
          state: str(ev, "state") ?? "",
          ...(reason ? { reason } : {}),
        },
      });
      return;
    }

    case EventPlanUpdated: {
      openAssistant(st, sessionId).blocks.push({
        type: "plan",
        canonical: {
          kind: "plan.update",
          planUpdate: {
            text: str(ev, "text"),
            steps: Array.isArray(obj(ev)?.steps)
              ? (obj(ev)?.steps as { step: string; status: string }[])
              : undefined,
          },
        },
      });
      return;
    }

    case EventCompactBoundary: {
      // 与下面那一批相反：桌面端 CompactBoundaryHandler 是**落 block** 的，
      // 本包里也就有 CompactBoundaryDivider 在等着它。
      openAssistant(st, sessionId).blocks.push({
        type: "compact_boundary",
        compact: {
          preTokens: num(ev, "preTokens"),
          trigger: str(ev, "trigger"),
          at: num(ev, "at") ?? 0,
        },
      });
      return;
    }

    case EventUnsupportedRequestNotice: {
      // 桌面端 UnsupportedRequestNoticeHandler 落一块结构化 NoticeBlock
      // （blocks.EncodeUnsupportedRequestNotice 同形）——这里投影出同一形状：
      // noticeKind 认出这条提示，noticePurpose 是只读的用途分类，从不是协议
      // 方法名或原始参数（spec 2026-09-17 "Unsupported Hermes requests"）。
      // 具体文案（含哪种用途）由渲染层按 noticePurpose 走 i18n 拼出。
      openAssistant(st, sessionId).blocks.push({
        type: "notice",
        level: "info",
        noticeKind: "hermes_unsupported_request",
        noticePurpose: str(ev, "purpose"),
      });
      return;
    }

    case EventUsage: {
      // 消息级，不是块。桌面端 UsageUpdateHandler 也是 patch 到 assistantMsg。
      // 插话之后没有正文、只剩用量的，用量属于插话前面那条回复，不为它另开一条空的。
      const reply = st.openUser && !st.settled ? st.turn : null;
      const msg = reply ?? openAssistant(st, sessionId);
      st.touched.add(msg);
      applyUsage(msg, record(ev, "usage"));
      // totalInputTokens 是 UsageUpdate 自己的字段，不在嵌套的 Usage 里
      // （event_wire.go 的 UsageUpdate.MarshalJSON 把它与 usage 平级写出）。
      // 从 usage 里取等于永远取不到，Composer 的「已用上下文」就一直是 0。
      const totalInput = num(ev, "totalInputTokens");
      if (totalInput !== undefined) msg.totalInputTokens = totalInput;
      const model = str(ev, "model");
      if (model) msg.model = model;
      return;
    }

    case EventError: {
      // 本包在消息级有 errorText（末行渲染 ErrorCard），这就是 error 的对应物。
      // 落位后结束该条：errorText 挂在末行，继续追加块会让错误卡漂到后来的正文之后。
      //
      // 落点与 `done` 同一条（`st.turn`，寿命见 State.turn），而不是 `openAssistant()`：
      // 出错的一轮在 wire 上把停止原因说**两遍** —— runtime 自己 emit 一条 `ErrorEvent`
      // （openclaw 的 `activeTurn.finish`、piagent 的 `drainStream` 都是「`result.StopErr`
      // 落好之后再 `out <- ErrorEvent{...}`」，agentred 的 fanout 原样转发），
      // agentred 又把同一个 `StopErr` 盖在终态帧的 `stopErrMsg` 上，由宿主合成一条 `error`
      // 交进来。后面这条不能省：对端**启动就失败**的那一轮事件流里一条助手事件都没有，
      // 不合成整轮就静默消失。
      //
      // 于是真跑起来才失败的那一轮连着来两条 `error`，而第一条刚把 `st.open` 收掉 ——
      // 走 `openAssistant()` 的话第二条会**新起一条助手消息**：同一句报错画成两条消息、
      // 两张错误卡，终态帧的 meta 还挂到那条凭空多出来的消息上。认 `st.turn` 则第二条
      // 落回同一条，说第二遍不多出一条消息。
      //
      // `st.turn` 为空才新起：那正是「一条助手事件都没有」的失败轮次，它需要这条消息。
      const msg = st.turn ?? openAssistant(st, sessionId);
      st.touched.add(msg);
      msg.errorText = str(ev, "message") ?? "error";
      st.errorSeq = frame.seq;
      st.open = null;
      return;
    }

    case EventDone: {
      // 一轮的 meta：模型、本轮计时、以及没有 usage 帧的后端的用量兜底。
      //
      // 这些不是本包编出来的，两个生产者各用自己填得起的载体送过来，落点是这里：
      //   - 桌面端 chat_svc 在 runtime **之上**收口，算完落库时手里就有，直接填在
      //     `done` 事件上（`agentruntime.Done` 的四个字段）；
      //   - agentred 在事件流**之上**量表（口径与 chat_svc 共用
      //     `internal/pkg/turnstats`），知道结果时 `done` 早转发出去了，于是盖在
      //     `runtime.runResultDone` 终态帧上，由宿主随一条合成的 `done` 交进来。
      //
      // 零值一律跳过：它读作「这一端没上报」，不是「这一轮零耗时」。runtime 自己
      // emit 的 `Done` 四格全空，同一段流里它可能排在带数的那条之后 —— 不跳过就会
      // 把已经填好的数抹掉。
      //
      // 落点是 `st.turn` 而不是 `st.open`：见 State.turn 的注释。
      foldRepeatedFailure(st, frame);
      const msg = st.turn;
      st.settled = true;
      if (msg) {
        st.touched.add(msg);
        const model = str(ev, "model");
        if (model) msg.model = model;
        const durationMs = num(ev, "durationMs");
        if (durationMs) msg.durationMs = durationMs;
        const firstTokenMs = num(ev, "firstTokenMs");
        if (firstTokenMs) msg.firstTokenMs = firstTokenMs;
        const tokensPerSec = num(ev, "tokensPerSec");
        if (tokensPerSec) msg.tokensPerSec = tokensPerSec;
        applyUsage(msg, record(ev, "usage"), { final: true });
      }
      cancelRunningForegroundSubagents(st);
      st.open = null;
      return;
    }

    // ── 认得，但归宿不在转录正文里 ─────────────────────────────────────────
    //
    // 这些**不是**「不认识」。桌面端每一条都有 handler，只是落点在会话状态或
    // Composer 上，不在正文。拿 wire 事件的那两个面还没有那层承载面，所以此刻是记而不显 ——
    // 缺的是显示面，不是数据。把它们铺成 JSON 卡是此前那条老路最响的症状。
    case EventContextWindowUpdated: // → 会话的上下文窗口（桌面端 Composer 进度条）
    case EventRuntimeStatus: // → 过渡态，桌面端 handler 明写「不落 block」
    case EventPermissionModeChanged: // → 会话的 permission_mode
    case EventToolUseEnd: // → 新 API 里没有对应 Event
    case EventRetry: // → 桌面端 RetryHandler 明写「只 emit 不落 block」
    case EventUsageRecorded: // → 用量账本，由宿主在帧入口记账，与每条消息的 token 无关
    case EventOutputActivity: // → 纯计时信号（记首 token），本身没有正文
      // output_activity 按「认得但不落正文」处理 —— 与两个宿主今日的可观察行为一致；
      // 真正的落点（比如首 token 之前的等待呈现）不在归约器里定。
      return;

    // subagent 生命周期：累计进外层那张 tool_use 卡的 `subagent`，由
    // AgentSpawnCard 与桌面端读同一份字段。规则照搬 Go 侧
    // chat_svc/handlers/subagent.go：前台 bash 不建 overlay、零值不覆盖、
    // 模型 first-wins、同 task_id 换 tool call 归一到原卡。
    case EventSubagentStarted: {
      const toolCallId = str(ev, "toolCallId") ?? "";
      const info = record(ev, "info");
      const taskId = typeof info.taskId === "string" ? info.taskId : "";
      const status =
        (typeof info.status === "string" && info.status) || "running";

      // 恢复重开：同一个 task 换了 tool call，认领回原卡，不另起一张。被覆盖的
      // 那一段终态收进 resumes —— 归一不等于把「失败发生过」抹掉。
      const resumed = taskId
        ? findBlock(
            st,
            (b) => b.subagent?.taskId === taskId && b.toolUseId !== toolCallId,
          )
        : undefined;
      if (resumed?.subagent) {
        resumed.subagent.resumes = [
          ...(resumed.subagent.resumes ?? []),
          {
            status: resumed.subagent.status ?? "",
            summary: resumed.subagent.summary,
          },
        ];
        resumed.subagent.status = status;
        resumed.subagent.summary = undefined;
        return;
      }

      attachSubagentOverlay(st, toolCallId, info, status);
      return;
    }

    case EventSubagentProgress: {
      const info = record(ev, "info");
      const host = findSubagentHost(
        st,
        str(ev, "toolCallId") ?? "",
        typeof info.taskId === "string" ? info.taskId : "",
      );
      if (!host?.subagent) return;
      if (typeof info.status === "string" && info.status) {
        host.subagent.status = info.status;
      }
      mergeSubagentCounters(host.subagent, info);
      return;
    }

    case EventSubagentDone: {
      const toolCallId = str(ev, "toolCallId") ?? "";
      const info = record(ev, "info");
      const status =
        (typeof info.status === "string" && info.status) || "completed";
      const host = findSubagentHost(
        st,
        toolCallId,
        typeof info.taskId === "string" ? info.taskId : "",
      );
      if (!host?.subagent) {
        // 落库的卡投影成帧时只有这一帧 done（整张卡的终态快照，见
        // internal/pkg/transcript/projection.go）。Go 侧落空时去翻库里的原卡；
        // 本包从帧现折、没有原卡可翻，就从快照把卡建出来（闸门与 started 相同）。
        attachSubagentOverlay(st, toolCallId, info, status);
        return;
      }
      host.subagent.status = status;
      mergeSubagentCounters(host.subagent, info);
      return;
    }

    case EventSubagentModel: {
      const model = str(ev, "model");
      if (!model) return;
      const host = findSubagentHost(st, str(ev, "toolCallId") ?? "", "");
      // first-wins：模型一经记录，后续内部帧（子代理内部用小模型做摘要那种）
      // 不再改写。
      if (!host?.subagent || host.subagent.model) return;
      host.subagent.model = model;
      return;
    }

    case EventImage: {
      // 取不到的图按 R8 落成 notice，如实说这里本来有一张 —— 没有 dataUrl 的图片块在屏幕
      // 上什么都不是。仍落在用户那条上：取不到的那张也是用户贴的。
      const payload = {
        mediaType: str(ev, "mediaType") ?? "",
        source: obj(ev)?.source ?? {},
      };
      imageRow(st, sessionId, ev).blocks.push(
        imageBlock(ev) ?? { type: "notice", text: `image ${pretty(payload)}` },
      );
      return;
    }

    case EventUnrecognizedBlock: {
      // 发送方读不懂的块。它与 default 分支的区别只在**是谁读不懂**:这一条是
      // 发送方明说「我投射不出这一块」并把原件带过来了,不是收到一个词表外
      // 的判别值。落点相同(notice 才画得出载荷),但文案要照实说清楚是哪一档。
      const raw = {
        blockType: str(ev, "blockType") ?? "",
        data: obj(ev)?.data,
      };
      // 持久 notice(会话设置切换 / 供应商回退 / 实际模型偏离)的结构化负载在块的
      // text 里:宿主折帧只认 Hermes 那一种,其余原件过来。解回桌面端同一份 DTO,
      // 否则负载 JSON 会原样印进正文。
      const notice =
        raw.blockType === "notice" ? storedNoticeBlock(raw.data) : undefined;
      if (notice) {
        openAssistant(st, sessionId).blocks.push(notice);
        return;
      }
      openAssistant(st, sessionId).blocks.push({
        type: "notice",
        text: `${raw.blockType || "?"} ${pretty(raw.data ?? null)}`,
        raw,
      });
      return;
    }

    case undefined:
    default: {
      // 类型上这里已经是 never（上面覆盖了 EventKind 的全部取值），所以 Go 那边
      // 新增一个 kind 时这一句会立刻变红，逼一次「它该落到哪」的决定。
      // 但 default 分支本身要留着：kindOf 是断言不是校验，运行期照样可能收到
      // 词表外的字符串，那时如实呈现（R8）比抛错或吞掉正确。
      if (kind !== undefined) {
        const _unhandledEventKind: never = kind;
        void _unhandledEventKind;
      }
      // 落 `notice` 而不是 `unknown`，是为了让载荷**画得出来**。
      //
      // 本包 `unknown` 那一档只渲染一行 `(debug) unimplemented block type: …`，
      // 压根不读 `raw` —— DTO 上有这个字段，渲染层没用它。用 `unknown` 就等于
      // 把载荷藏了，正是 R8（不识别的如实呈现，不隐藏）要拦的那件事。
      // `notice` 原样渲染 block.text，宽度 max-w-measure（在对话列内）、底色
      // muted 不抢正文，是此刻唯一能既如实又不出列的落点。
      //
      // `raw` 照样填上：它是给消费方的结构化载荷，而且本包哪天让 unknown 读它，
      // 这里换回去就是一行的事。
      const raw = obj(ev) ?? { event: ev };
      openAssistant(st, sessionId).blocks.push({
        type: "notice",
        text: `${kind ?? "?"} ${pretty(raw)}`,
        raw,
      });
      return;
    }
  }
}

/**
 * 整段帧流 → 消息列表。
 *
 * 消息 id 由**出现顺序**决定，不是从帧里派生：SessionDetail 每来一条实时帧就把
 * 整段流重新归约一次，前缀相同则 id 逐个相同，行 key 因此稳定。id 一漂就是整段
 * unmount/remount —— 文本选中被清掉、滚动锚点丢失，块越多重建越贵。
 */
export function reduceFrames(
  frames: readonly TranscriptFrame[],
  sessionId: number,
): TranscriptMessage[] {
  const st = newState();
  for (const frame of frames) applyFrame(st, frame, sessionId);
  return st.messages;
}

/**
 * 增量投影器：只归约新到的那几帧，并且**只给被改到的那条消息换新身份**。
 *
 * `reduceFrames` 每次都从空状态重建全部消息对象。id 是稳定的（见它自己的注释），
 * 但引用不是，而下游吃的正是引用：
 *
 *   - 本本包的 `TranscriptRowView` 是 `React.memo`，行对象来自一个以
 *     `TranscriptMessage` 为键的 WeakMap 缓存。每帧换一批新对象 = 每帧全表 miss =
 *     整段行组件重渲染；
 *   - 助手正文在流式期间每来一个 token 就整段重新解析 markdown（remark-gfm +
 *     highlight.js 的语言自动探测），总工作量 O(n²)。
 *
 * 内部状态是可变累积，对外仍然是纯的：入参不被碰，返回的数组与其中变过的消息都是
 * 新对象，没变的那些原样交还。
 */
export interface TranscriptProjector {
  /**
   * 投影一段帧流。frames 是上一次那一段的**延长**时只归约新增部分，否则整段重算。
   * 同一个数组重复调用是幂等的（StrictMode 下 useMemo 的工厂会跑两次）。
   */
  project(frames: readonly TranscriptFrame[]): TranscriptMessage[];
}

export function createTranscriptProjector(
  sessionId: number,
): TranscriptProjector {
  let st = newState();
  let output: TranscriptMessage[] = [];
  let consumed = 0;
  let tail: TranscriptFrame | undefined;

  return {
    project(frames) {
      // 「是上一段的延长」的判据取 O(1) 的两条：长度没缩短，且上一次消费到的最后
      // 一帧仍是同一个对象。首屏加载、切会话、镜像日志被裁剪都会整段换掉，那时
      // 两条至少有一条不成立，退回整段重算。
      const extended =
        frames.length >= consumed &&
        (consumed === 0 || frames[consumed - 1] === tail);
      if (!extended) {
        st = newState();
        output = [];
        consumed = 0;
        tail = undefined;
      }
      if (frames.length === consumed) return output;
      for (let i = consumed; i < frames.length; i++) {
        applyFrame(st, frames[i], sessionId);
      }
      consumed = frames.length;
      tail = frames[consumed - 1];
      output = commit(st, output);
      return output;
    },
  };
}

/**
 * 把可变的归约状态定格成一份对外的快照：变过的消息换新身份，没变的原样交还。
 *
 * blocks 只做浅拷贝。块对象本身是被 applyFrame 就地改的，但会被就地改的块只可能
 * 属于 touched 里的消息——没被标记的消息，它的块这一批一个都没碰过。
 */
function commit(st: State, previous: TranscriptMessage[]): TranscriptMessage[] {
  let changed = previous.length !== st.messages.length;
  const next = previous.slice(0, st.messages.length);
  for (let i = 0; i < st.messages.length; i++) {
    const working = st.messages[i];
    if (next[i] !== undefined && !st.touched.has(working)) continue;
    next[i] = { ...working, blocks: [...working.blocks] };
    changed = true;
  }
  st.touched.clear();
  return changed ? next : previous;
}

/**
 * 会话级状态：不进转录正文，但另有显示面的那几样。
 *
 * `applyFrame` 里对这些 kind 的处理是 `return`（记而不显），那段注释写得很直白 ——
 * 「桌面端每一条都有 handler，只是落点在会话状态或 Composer 上……缺的是显示面，
 * 不是数据」。这里就是把那份数据取出来的地方；`reduceFrames` 一个字都不改（正文与
 * 会话级状态是两件事）。
 *
 * 显示面不止一处：上下文窗口与权限模式归 Composer 底栏，`retry` 归转录末行那张卡。
 * 归约器只管**算出这几个事实**，挂到哪、此刻还信不信这一轮在跑，都归宿主。
 *
 * 权限模式只接受 runtime 已经上报的稳定字符串；选项能力仍由 Composer 宿主决定，
 * 归约器不猜合法模式清单。
 */
export interface SessionRuntimeState {
  /** 模型可用的上下文窗口（tokens）。0 = 还没探到，界面据此整块不显示。 */
  contextWindow: number;
  /** runtime 当前权限模式；空串表示尚未上报。 */
  permissionMode: string;
  /**
   * 此刻还没被正文盖掉的那一次重试。null = 没有在等的重试。
   *
   * 它的显示面是转录末行那一行 `RetryIndicator`（不是底栏），寿命规则见
   * `nextRetry`。宿主只负责把它挂到哪一行、以及自己还信不信这一轮在跑。
   */
  retry: RetryNotice | null;
}

/**
 * 重试提示**熬得过**的那些 kind。
 *
 * 写成补集而不是「哪些帧清空」的白名单，是因为两边的错法不对称：漏登一个内容帧，
 * 卡片会在模型早就开口之后还挂着（用户看着「正在重试」，正文在下面照常长）；而
 * 漏登一个遥测帧，卡片会在真正连上之前就消失。前者由白名单产生、后者由补集产生，
 * 但只有补集是**封闭**的 —— 遥测与会话级信号就这几条，日后 Go 侧新增的 kind
 * 几乎必然是内容，缺省清空才是对的那一边。
 *
 * `retry` 自己不在这里：它走 `nextRetry` 的点亮分支。
 */
const RETRY_SURVIVES: ReadonlySet<string> = new Set<EventKind>([
  // 纯计时信号：「开始产出一个输出块」不等于模型开口（桌面端 output_activity
  // 分支的原话是「没有内容、不清 retry chip」）。
  EventOutputActivity,
  // 每次 API call 一条的用量快照。重试等待期间照样来。
  EventUsage,
  EventContextWindowUpdated,
  EventRuntimeStatus,
  EventPermissionModeChanged,
  // 新 API 里没有对应事件，留在这里只为词表完整。
  EventToolUseEnd,
]);

/**
 * 一帧过后重试提示的去向。
 *
 * 桌面端把这条规则摊在 `chat-streams-host` 十来处 `clearLiveRetry` 调用里 ——
 * 那一侧收的是 Wails 的事件名，跟 wire 词表不是一套，所以两边共享的是**规则**
 * 而不是代码。这里是 wire 这一侧唯一的一处。
 */
function nextRetry(
  current: RetryNotice | null,
  kind: EventKind | undefined,
  ev: unknown,
  frame: TranscriptFrame,
): RetryNotice | null {
  if (kind === EventRetry) {
    return {
      attempt: num(ev, "attempt") ?? 0,
      // wire 的 `Retry` 叫 `max`，卡片读的是 `maxAttempts`。
      maxAttempts: num(ev, "max") ?? 0,
      message: str(ev, "message") ?? "",
      details: str(ev, "details") ?? "",
      // 帧发生的时刻，不是此刻：补齐是成批到达的，就地补 now 会给一条两天前的
      // 重试盖上今天的时间。0 在卡片里读作「不知道」，如实不显示。
      at: frame.createtime ?? 0,
    };
  }
  return kind && RETRY_SURVIVES.has(kind) ? current : null;
}

export function reduceSessionState(
  frames: readonly TranscriptFrame[],
): SessionRuntimeState {
  const st: SessionRuntimeState = {
    contextWindow: 0,
    permissionMode: "",
    retry: null,
  };
  for (const frame of frames) {
    const ev = frame.event;
    const kind = kindOf(ev);
    st.retry = nextRetry(st.retry, kind, ev, frame);
    switch (kind) {
      case EventPermissionModeChanged: {
        const mode = str(ev, "mode");
        if (mode) st.permissionMode = mode;
        break;
      }
      case EventContextWindowUpdated: {
        // Tokens=0 且不带模型是什么也没说，不是「窗口为 0」——拿它覆盖已经探到的值会
        // 让底栏那条进度条凭空消失。带着模型则是「换到这个模型，后端没有它的数字」，
        // 先前那个作废（Go 侧 ContextWindowUpdated 的约定）。
        const tokens = num(ev, "tokens");
        if (tokens && tokens > 0) st.contextWindow = tokens;
        else if (str(ev, "model")) st.contextWindow = 0;
        break;
      }
      case EventUsage: {
        // usage 帧上也带 contextWindow（omitempty）：没有单独那条帧的后端由它兜住。
        // 与 totalInputTokens 一样，它是 UsageUpdate 自己的字段而非嵌套 Usage
        // 的字段 —— 从 usage 里取永远取不到，这条兜底就等于不存在。
        const win = num(ev, "contextWindow");
        if (win !== undefined && win > 0) st.contextWindow = win;
        break;
      }
      default:
        break;
    }
  }
  return st;
}

/**
 * 转录**自己已经渲染出可点卡片**的那些 requestId。
 *
 * 用途只有一个：跟 `runtime.session.pendingWaiters` 那份清单去重。
 *
 * 两份清单来源不同，都不能删：转录里的卡来自事件流（浏览器手上有那一帧才画得
 * 出来），waiters 来自一次 RPC（那台机器此刻真正阻塞着的是哪些）。镜像日志被
 * 裁剪、或浏览器从中途接进来时，会有「waiters 里有、事件流里没有」的待决 ——
 * 那种只有 DecisionPanel 兜得住。反过来两边都有的，就该只显示转录里那张，
 * 否则同一个审批在屏幕上出现两次。
 *
 * 只算**未决**的：已决议的卡是只读态，不再占 waiters。
 */
export function interactiveRequestIds(
  messages: readonly TranscriptMessage[],
): Set<string> {
  const ids = new Set<string>();
  for (const msg of messages) {
    for (const b of msg.blocks) {
      const perm = b.toolPermission;
      if (perm && !perm.resolved) ids.add(perm.requestId);
      const ask = b.askUserQuestion;
      if (ask && !ask.answered && !ask.skipped && !ask.expired) {
        ids.add(ask.requestId);
      }
    }
  }
  return ids;
}

/**
 * 这一帧会不会让**助手那一条**开口。
 *
 * 「新一轮跑起来了，但对端还一个字都没回」这个空窗要靠一枚占位消息撑住（转录的
 * `pendingAssistant`），而撤掉占位的判据只能是「助手真的开口了」。此前用的判据是
 * 「这条会话又来帧了」—— 而一轮的**第一帧**恰恰是 daemon 把用户自己那句话回声
 * 回来（agentred 的 run 日志里那一轮的 kinds 就写着 `map[UserMessage:1]`）。占位
 * 因此在对端还没开口时就被撤掉，这一轮再没有别的东西能把三点点亮。
 *
 * 判据不另立一张 kind 表：直接把这一帧**单独**归约一遍，看它自己能不能长出一条
 * 助手消息。归宿表只有 `applyFrame` 那一份，这里跟着它走，不会各自漂移。
 *
 * 回填类的帧（决议、回答）单独归约时找不到那张卡，因此为 false —— 这是对的：
 * 卡本来就是助手先画出来的，那时占位早已撤掉。
 */
export function opensAssistantMessage(
  frame: TranscriptFrame,
  sessionId: number,
): boolean {
  return reduceFrames([frame], sessionId).some((m) => m.role === "assistant");
}
