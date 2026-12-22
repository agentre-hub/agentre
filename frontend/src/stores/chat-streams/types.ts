// 流式会话状态的词汇:一条在流长什么样(LiveStream)、它挂在哪些块上、以及 store 的
// state / actions 形状。
//
// 纯类型,没有实现。

import type {
  ChatStreamEvent,
  ChatStreamUsage,
  TurnEndEvent,
} from "@/hooks/use-chat-stream";

import type { chat_svc, view } from "../../../wailsjs/go/models";

// ChatBlockData 是 Wails 生成的 chat_svc.ChatBlock 的「纯数据形态」——去掉自动注入的
// convertValues 方法，方便前端用对象字面量构造 / 在 store 内拼装。Wails 实际下行的
// ChatBlock 实例（含 convertValues）也结构性满足这个类型，因此渲染路径同时接受两者。
export type ChatBlockData = Omit<chat_svc.ChatBlock, "convertValues">;

export type ChatBlockSubagentData = Omit<
  chat_svc.ChatBlockSubagent,
  "convertValues"
>;

export type LiveToolUseInput = Omit<ChatBlockData, "type" | "subagent"> & {
  subagent?: ChatBlockSubagentData;
};

// ToolApprovalData 是 agent 内置写工具(org / hook / ctl 等)审批卡片的纯
// 数据形态,逐字对齐后端 chat_svc.ChatBlockToolApproval(去掉 wails 注入的 convertValues)。
// 流事件 payload 与持久化/overlay block.toolApproval 都是这个形状,store/card 共用一份类型。
export type ToolApprovalData = Omit<
  chat_svc.ChatBlockToolApproval,
  "convertValues"
>;

// ExecApprovalData mirrors the presentation-safe OpenClaw Gateway approval
// projection. It deliberately contains no token, environment, or systemRunPlan.
export type ExecApprovalData = Omit<
  chat_svc.ChatBlockExecApproval,
  "convertValues"
>;

export type RetryNotice = {
  attempt: number;
  maxAttempts: number;
  message: string;
  details: string;
  at: number;
};

// LiveStream 是「该 session 当前正在跑的一轮 turn 的全部前端可见状态」。
// 把它放到全局 store(而不是 ChatPanel 内部 state)的原因:
//   - 组件自管的 state 随组件卸载销毁、事件订阅一并 EventsOff,后端继续推但前端
//     再收不到。
//   - 流式期间到达的 tool_use / tool_result 必须有个地方落,否则切回来时即使重新订阅也丢历史。
//
// 字段含义:
//   - name: Wails 事件流名(后端 SendResponse.Stream),供 ChatStreamsHost 挂 EventsOn。
//   - liveDelta: 尾部还没冻结成 TextBlock 的文字。遇到 tool_use 时整段冻进 liveBlocks,清空。
//   - liveBlocks: 已按真实顺序冻结的文字 / tool_use / tool_result。渲染时摆在 persisted blocks
//     之后、liveDelta 之前。
//   - liveThinking: 单独累计的思考链。Anthropic 协议要求 thinking 一轮一个,在 turn 开头,
//     所以前端也不穿插,统一让 renderer 摆到 liveBlocks 前面。
export type LiveStream = {
  name: string;
  sessionId: number;
  assistantMessageId: number;
  streamStartedAt: number;
  // startsEmpty:开流的那一刻这条 assistant 消息刚建出、持久化正文还是空的(自主续轮
  // 起手)。手上没有这条消息的旧副本时(tab 首次挂载),库里正文与 liveBlocks 是同一段,
  // 正文据此冻在空上(见 use-chat-session 的 retainLiveMessageBlocks)。
  startsEmpty?: boolean;
  // needsSnapshot:开流时这一轮已经跑了一段(中途打开会话),订阅上之前的内容不在手里。
  // ChatStreamsHost 订阅好之后据此向后端要一份快照,收到(applyLiveSnapshot)即清掉。
  needsSnapshot?: boolean;
  // background:这条流不是一轮在跑,而是后台 subagent 在一条**早已收尾**的发起消息上
  // 继续干活(subagent_activity_started 开的流)。它只负责把内层工具调用实时画进派遣卡;
  // 「这个会话此刻有轮次在跑」的会话级读数(typing 指示器 / 停止 / 回车排队)与那条消息
  // 的实时页脚都不认它(sess-4932)。同一条消息上再开用户轮的流会整条覆盖掉这个标记。
  background?: boolean;
  liveDelta: string;
  liveThinking: string;
  liveBlocks: ChatBlockData[];
  liveRetry: RetryNotice | null;
  // liveUsage 由后端 usage 事件推上来：turn 内每次模型 API call 边界一条，
  // 携带 当前 assistant 消息的 per-call token 快照。Composer 进度条优先用它
  // 覆盖 messages 扫描结果，实现 turn 内随工具循环阶梯式刷新「已用上下文」。
  // stream 结束销毁 entry 后回落到 messages-based 计算（持久化 token 列已是
  // 最终值）。
  liveUsage: ChatStreamUsage | null;
  // liveContextWindow 是 runtime 在 turn 内探到的模型窗口。usage 事件可与
  // liveUsage 原子写入；独立 session_status patch 仍用于非 usage 来源与轮末刷新。
  // LoadSession 初始 contextWindow 可能为 0；这里让 Composer 在 turn 内显示真实窗口。
  liveContextWindow: number;
  // liveCompacting 由后端 runtime_status 事件驱动:claudecode CLI 在 /compact 启动
  // (manual 或 auto) 时推 status:"compacting",chat_svc 翻译成 RuntimeStatus
  // {compacting:true}。前端据此把 typing indicator 替换为"正在压缩上下文…" chip。
  // 在 appendLiveCompactBoundary / finishStream / consumeSteer 自动清回 false,
  // 不依赖 CLI 再推一帧 status:"" 来清旗。
  liveCompacting: boolean;
  // 本轮计时（与后端 turn/timing.go 同口径）：firstTokenAt 第一次 chunk/thinking
  // （TTFT）；burstStartedAt 非 null 表示计时正在走，值是本次开表时刻；generationMs
  // 是已经停表的各段之和；pendingTools 是正在执行、把表按住的外层工具。
  // 分母 = 整轮耗时 − 工具执行空档；等首 token 的排队/prefill 计入。
  firstTokenAt: number | null;
  burstStartedAt: number | null;
  generationMs: number;
  pendingTools: string[];
  // turnCompletionTokens / turnReasoningTokens 按 usage 帧累加（每帧是该次 API call
  // 的快照，不是增量）。liveUsage 仍是最近一帧，Composer 上下文条读它的 totalInputTokens。
  turnCompletionTokens: number;
  turnReasoningTokens: number;
};

// State.streams 是 **两层** Map:sessionId → (assistantMessageId → LiveStream)。
//
// 一个会话在同一时刻合法地可以有多条流并存,它们各自绑定不同的 assistant 消息:
//   - 用户轮        —— doSend 拿到 SendChatMessage.stream 后 openStream;
//   - 自主续轮      —— 后台任务完成,CLI 自主跑的一轮(chat:autonomous 旁路);
//   - 后台 subagent 活动轮 —— 绑在**已存在**的发起消息上。
// 后两者由后台任务驱动、与用户操作无关,随时可能与用户轮重叠。早先这里是单层
// `Map<sessionId, LiveStream>`,openStream 无条件覆盖 —— 用户在自主续轮流式中再发
// 一条消息就会把自主轮已经流到屏幕、尚未落库的内容整段抹掉(用户可见症状:「已输出
// 内容清空回退」),订阅也被切走导致该轮后续事件无人接收(sess-1950)。
//
// 嵌套而非 `Map<`${sid}:${mid}`, LiveStream>` 复合键:会话级 selector
// (`s.streams.get(sessionId)`)保持 O(1) 且引用稳定 —— 别的会话在流不会让本
// panel 重渲染。

// State.streams 是 **两层** Map:sessionId → (assistantMessageId → LiveStream)。
//
// 一个会话在同一时刻合法地可以有多条流并存,它们各自绑定不同的 assistant 消息:
//   - 用户轮        —— doSend 拿到 SendChatMessage.stream 后 openStream;
//   - 自主续轮      —— 后台任务完成,CLI 自主跑的一轮(chat:autonomous 旁路);
//   - 后台 subagent 活动轮 —— 绑在**已存在**的发起消息上。
// 后两者由后台任务驱动、与用户操作无关,随时可能与用户轮重叠。早先这里是单层
// `Map<sessionId, LiveStream>`,openStream 无条件覆盖 —— 用户在自主续轮流式中再发
// 一条消息就会把自主轮已经流到屏幕、尚未落库的内容整段抹掉(用户可见症状:「已输出
// 内容清空回退」),订阅也被切走导致该轮后续事件无人接收(sess-1950)。
//
// 嵌套而非 `Map<`${sid}:${mid}`, LiveStream>` 复合键:会话级 selector
// (`s.streams.get(sessionId)`)保持 O(1) 且引用稳定 —— 别的会话在流不会让本
// panel 重渲染。
export type StreamsState = {
  streams: Map<number, Map<number, LiveStream>>;
};

export type State = StreamsState & {
  // endedTurns：后端宣布过结束的轮（应用级终态，见 endTurn），会话 → assistant 消息 id。它让
  // 后到的、重复的终态不再收口一次，并拦住晚到的开流（终态先于 Send 的响应、旧快照还报着流名）——
  // 那样的流再也等不到终态。只认应用级终态：后台 subagent 活动可能与在跑的那一轮共用一条流，
  // 流上的 done 不一定是那一轮的。消息 id 不复用，条目不清。
  endedTurns: ReadonlyMap<number, ReadonlySet<number>>;
};

export type Actions = {
  openStream: (
    s: Omit<
      LiveStream,
      | "liveDelta"
      | "liveThinking"
      | "liveBlocks"
      | "liveRetry"
      | "liveUsage"
      | "liveContextWindow"
      | "liveCompacting"
      | "firstTokenAt"
      | "burstStartedAt"
      | "generationMs"
      | "pendingTools"
      | "turnCompletionTokens"
      | "turnReasoningTokens"
    >,
  ) => void;
  closeStream: (sessionId: number, assistantMessageId: number) => void;
  /** 测试钩子:0 = 每次追加立即落库(旧行为);>0 = delta 提交节流窗口 ms。 */
  __setDeltaFlushMs: (ms: number) => void;
  appendLiveText: (
    sessionId: number,
    assistantMessageId: number,
    delta: string,
  ) => void;
  appendLiveThinking: (
    sessionId: number,
    assistantMessageId: number,
    delta: string,
  ) => void;
  // noteOutputActivity 记首 token：后端 output_activity 事件（模型开始产出一个输出
  // 块，含工具入参这类看不见的输出）。只记表不动表，见下方 noteFirstToken。
  noteOutputActivity: (sessionId: number, assistantMessageId: number) => void;
  // 接受不带 type 的 partial:action 会统一 stamp 成 "tool_use" / "tool_result",
  // 避免每个 caller 都重复填同样的字段。
  appendLiveToolUse: (
    sessionId: number,
    assistantMessageId: number,
    block: LiveToolUseInput,
  ) => void;
  appendLiveToolResult: (
    sessionId: number,
    assistantMessageId: number,
    block: Omit<ChatBlockData, "type">,
  ) => void;
  // appendLivePlanUpdate 在 stream 上插入或更新 Codex/Cli runtime 上报的计划。
  // 只保留本轮 turn 的最新一张 plan block,避免 update_plan/plan delta 多次到达
  // 时刷出一串重复计划卡。
  appendLivePlanUpdate: (
    sessionId: number,
    assistantMessageId: number,
    text: string,
    canonical?: view.CanonicalDTO,
  ) => void;
  // mergeSubagentMeta 把 subagent_started/progress/done/model 事件携带的元数据合并到
  // 对应外层 Agent tool_use block 上（按 toolUseId 匹配 liveBlocks 里最近一个）。
  // 字段做浅 merge；runs 是完整快照，出现时整段替换，undefined/省略时保留旧值。
  // subagent_model 只带 model 一个字段，避免其它空字段清掉已累计进度。
  mergeSubagentMeta: (
    sessionId: number,
    assistantMessageId: number,
    toolUseId: string,
    meta: ChatBlockSubagentData,
  ) => void;
  // appendLiveAskUserQuestion 在 stream 上插入 AskUserQuestion 卡片：与 tool_use
  // 类似先 flush liveDelta 把文字定型，再追加一个 type:"ask_user_question" block。
  // canonical 由后端 dispatcher_emitter 同步附上(canonical.UserAsk),让
  // CanonicalToolRouter 在 live 路径与 replay 路径走同一份卡片。
  appendLiveAskUserQuestion: (
    sessionId: number,
    assistantMessageId: number,
    payload: chat_svc.ChatBlockAskUserQuestion,
    canonical?: view.CanonicalDTO,
  ) => void;
  // markAskUserQuestionAnswered 按 requestId 找到对应 block（live 或重渲染历史），
  // 更新 Answered/Answers/Skipped 字段。用户提交答案时调用，做乐观更新。
  markAskUserQuestionAnswered: (
    sessionId: number,
    assistantMessageId: number,
    payload: chat_svc.ChatBlockAskUserQuestion,
    canonical?: view.CanonicalDTO,
  ) => void;
  // appendLiveToolPermissionRequest 在 stream 上插入工具审批卡片，与
  // appendLiveAskUserQuestion 同款 flushText 流程。
  // canonical 必须随 payload 一起落到 block 上,否则 CanonicalToolRouter 不认识
  // kind=tool.permission 会 fallback 到 RawToolCard (空标题"tool" + 简化 overlay)。
  appendLiveToolPermissionRequest: (
    sessionId: number,
    assistantMessageId: number,
    payload: chat_svc.ChatBlockToolPermission,
    canonical?: view.CanonicalDTO,
  ) => void;
  // markToolPermissionResolved 按 requestId 找到对应 block 更新决策态。
  // 用户点 Allow/Deny 时调用做乐观更新；后端确认到来时再次调以兜底。
  // canonical 可选:乐观更新路径没有完整 canonical 也能跑(store 内部按 existing
  // canonical 合成 resolved/allowed 标志);后端 echo 路径直接传整份新 canonical。
  markToolPermissionResolved: (
    sessionId: number,
    assistantMessageId: number,
    payload: chat_svc.ChatBlockToolPermission,
    canonical?: view.CanonicalDTO,
  ) => void;
  // appendLiveToolApproval 在 stream 上插入内置写工具审批卡片(status:"pending"),
  // 与 appendLiveToolPermissionRequest 同款 flushText 流程。审批卡不走
  // CanonicalToolRouter,直接按 block.type==="tool_approval" 由 transcript 路由。
  appendLiveToolApproval: (
    sessionId: number,
    assistantMessageId: number,
    payload: ToolApprovalData,
  ) => void;
  // markToolApprovalResolved 按 toolApproval.requestId 找到对应 block 覆盖 status/result。
  // 后端 emit approved/denied/expired 决议更新(同 requestId)时调用;未知 requestId no-op。
  markToolApprovalResolved: (
    sessionId: number,
    assistantMessageId: number,
    payload: ToolApprovalData,
  ) => void;
  appendLivePluginPage: (
    sessionId: number,
    assistantMessageId: number,
    payload: Omit<chat_svc.ChatBlockPluginPage, "convertValues">,
  ) => void;
  // 轮中的持久提示（安全拦截切换模型）：先冲掉在途文本，再接在当前位置。
  appendLiveNotice: (
    sessionId: number,
    assistantMessageId: number,
    notice: ChatBlockData,
  ) => void;
  appendLivePluginNotice: (
    sessionId: number,
    assistantMessageId: number,
    payload: Omit<chat_svc.ChatBlockPluginNotice, "convertValues">,
  ) => void;
  // OpenClaw exec approvals are a lifecycle separate from tool completion.
  // Requested cards flush pending text; terminal events merge by Gateway id.
  appendLiveExecApproval: (
    sessionId: number,
    assistantMessageId: number,
    payload: ExecApprovalData,
  ) => void;
  markExecApprovalResolved: (
    sessionId: number,
    assistantMessageId: number,
    payload: ExecApprovalData,
  ) => void;
  // patchLiveUsage 把后端推来的 per-call usage 快照写到 LiveStream.liveUsage 上；
  // usage.contextWindow>0 时同一次 state 更新写入 liveContextWindow，保证收到的任一
  // usage 都有匹配分母。turn 结束 entry 被销毁后回落到 messages 扫描。无 stream
  // entry 时静默丢弃；Pi 会在每个 usage 快照重带 contextWindow，后续帧可兜回。
  patchLiveUsage: (
    sessionId: number,
    assistantMessageId: number,
    usage: ChatStreamUsage,
  ) => void;
  // appendLiveCompactBoundary 把后端 compact_boundary 事件落成一个 live block。
  // 先 flush liveDelta(让边界前已经流出的文本固化为 text block),再插入
  // type=compact_boundary 块,之后流出的内容会落在边界之后。
  appendLiveCompactBoundary: (
    sessionId: number,
    assistantMessageId: number,
    compact: { preTokens?: number; trigger?: "auto" | "manual"; at: number },
  ) => void;
  // patchLiveContextWindow 写入 runtime mid-turn 探到的模型窗口大小。
  patchLiveContextWindow: (
    sessionId: number,
    assistantMessageId: number,
    contextWindow: number,
  ) => void;
  // setLiveCompacting 设置/清空 liveCompacting 旗。chat-streams-host 在收到
  // runtime_status 事件时按 ev.runtimeStatus.compacting 调用。无 stream entry 时
  // 静默丢弃,避免 race (status 帧先于 openStream)。
  setLiveCompacting: (
    sessionId: number,
    assistantMessageId: number,
    compacting: boolean,
  ) => void;
  setLiveRetry: (
    sessionId: number,
    assistantMessageId: number,
    retry: RetryNotice,
  ) => void;
  // clearLiveRetry 把 liveRetry 置空。retry 是「正在等下次尝试」的瞬时态,下一个非 retry
  // 的进展事件(chunk/thinking/tool_use 等)到达 = 重试已成功 = 状态过期。由 ChatStreamsHost
  // 在那些事件入口顺手调一次,避免回复内容已经流出来了 RetryIndicator 还挂着。
  // 无 stream 或 liveRetry 本就是 null 时是 referential no-op,不触发 zustand 重渲染。
  clearLiveRetry: (sessionId: number, assistantMessageId: number) => void;
  // applyLiveSnapshot 用后端交来的整份内容替换这条流已有的一切,并让库里的那份正文让位
  // (startsEmpty)。快照属于另一行(开流之后这一轮已经插过话、换了行)时,流一并挪过去。
  applyLiveSnapshot: (
    sessionId: number,
    assistantMessageId: number,
    event: ChatStreamEvent,
  ) => void;
  // finishStream 统一处理 done/error/closed:写入 lastDoneEvent 缓存、bump tick、删掉**这一条**
  // stream entry;该会话再无流在跑时才清空排队。给 host 一处调用,避免散落多分支。
  finishStream: (
    sessionId: number,
    assistantMessageId: number,
    event: ChatStreamEvent,
  ) => void;
  // endTurn 按应用级终态收口一轮，幂等：这一轮的流还开着就收掉它；流从没开过、也没收过它自己
  // 的终态时补记一次结束。会话状态只在没有更新的一轮时写。
  endTurn: (event: TurnEndEvent) => void;
  // consumeSteer 处理后端确认已消费的排队消息：清掉对应 queue chip，
  // 把 live stream 切到新的 assistant 占位，并 bump tick 让 ChatPanel reload 消息段。
  consumeSteer: (
    sessionId: number,
    assistantMessageId: number,
    event: ChatStreamEvent,
  ) => void;
};

// flushLiveSegment 把当前段(thinking → text)冻成 block。thinking 先于 text ——
// 与流序(thinking_delta... text_delta...)一致,同段内 thinking 永远在 text 前。
// 过去只 flush liveDelta(text),liveThinking 是独立字段由 renderer 统一抬到
// liveBlocks 前 —— 工具循环里后几轮的 thinking 被全堆到最顶(用户可见症状:
// 「思考完成过程都在最顶部叠加」)。这里改为在 tool_use/plan/ask 等边界一并
// 把 liveThinking 落成 thinking block,让 liveBlocks 保持真实时间顺序。
// noteVisibleToken 记首 token，并在表被按住时重新开表：模型开口说话 = 工具空档必然
// 已经结束。这同时是「工具结果因中断/过滤没回来」时的自愈，免得表被永久按住、分母
// 塌回几十毫秒。
