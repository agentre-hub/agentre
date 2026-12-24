// frontend/src/components/agentre/peer/peer-transcript.ts
//
// Peer Tab 的**帧来源**（R19 / R8）：对端桌面端经 peer_svc 推来的 canonical 事件帧
// （wire EventFrame 同形，带 fingerprint / conversationId / seq）在这里去重、累积，归约本身
// 交给共享包的 `reduceFrames`。
//
// 归约为什么不在这里：同一套 28 种 wire 事件的归约此前两个宿主各写了一份，更完整的
// 那份在 agentre-server（归约到共享 TranscriptMessage/TranscriptBlock，含 canonical
// 工具卡 / plan / exec-approval / compact 边界）。本文件从前只认五种块，其余一律落自造
// 的 `raw` —— 而共享包的行模型根本没有 `raw` 这一档，那些块最终渲染成一行
// `(debug) unimplemented block type: raw`，载荷连看都看不到。实现已搬进包
// （packages/agentre-ui/src/transcript/frames.ts），两侧此后只保留各自的帧来源：
// 本文件是 peer_svc 的 Wails 事件，agentre-server 那侧是它的 relay socket。
//
// 本文件因此只剩三件宿主自己的事：
//   1. seq 去重（pull 补齐与实时推送会重复投递同一帧）与帧序列的累积；
//   2. 预览帧：同一段内容对端先逐片段推一遍预览、落库后再推一份持久帧，两份都归约
//      正文就写了两遍，见 PREVIEWED_KINDS；
//   3. waitingForInput —— 「对端此刻在等我」这枚灯是 Peer Tab 自己的 UI 状态
//      （决定转录显不显示流式指示），不是转录内容。
//
// ask_user_question / tool_permission_request 归约出的那两种块**留在转录里**，由包里
// 的提问卡 / 授权卡渲染（与本机对话同一张）。那两张卡按下去会调 TranscriptPorts，
// 而 App 顶层注入的是**本机**会话的 Wails 绑定 —— 所以 Peer Tab 在自己这棵子树上
// 换了一份动作端口，答复走 peer 绑定、按对话身份寻址，见 peer-ports.ts。

import {
  createTranscriptProjector,
  type TranscriptFrame,
  type TranscriptMessage,
  type TranscriptProjector,
} from "@agentre-hub/agentre-ui";
import {
  EventAskUserQuestion,
  EventAskUserQuestionAnswered,
  EventDone,
  EventError,
  EventExecApprovalRequested,
  EventExecApprovalResolved,
  EventSubagentDone,
  EventSubagentModel,
  EventSubagentProgress,
  EventSubagentStarted,
  EventTextDelta,
  EventThinkingDelta,
  EventToolApprovalRequested,
  EventToolApprovalResolved,
  EventToolPermissionRequest,
  EventToolPermissionResolved,
  EventToolUseStart,
  EventUserMessage,
  type EventKind,
} from "@agentre-hub/agentre-wire";

export type PeerEventFrame = {
  fingerprint: string;
  /** 对话的全局身份（uuid 字符串），与 wire EventFrame 的 conversationId 逐字同义。 */
  conversationId: string;
  seq?: number;
  /** 逐片段的预览帧：不带 seq，同一段内容落库后还会作为持久帧再来一次。 */
  preview?: boolean;
  event: { kind: EventKind } & Record<string, unknown>;
};

/** Peer Tab 的消息就是共享包的 DTO —— 转录渲染器吃的正是这一份。 */
export type PeerChatMessage = TranscriptMessage;

export type PeerTranscriptState = {
  /** 去掉空消息后的转录，直接喂 ChatTranscript。 */
  messages: PeerChatMessage[];
  /** 已归约到的最高 seq；≤ 它的帧是重复投递，丢弃。 */
  cursor: number;
  waitingForInput: boolean;
  /** 去重后的持久帧序列。 */
  frames: readonly TranscriptFrame[];
  /** 最后一帧持久帧之后到的预览帧，接在 frames 后面一起投影；下一帧持久帧到了就作废。 */
  tail: readonly TranscriptFrame[];
  /**
   * 持久帧的增量投影器：只归约新到的那几帧，且只给被改到的那条消息换新身份。整段重算
   * （reduceFrames）每帧都会换掉全部消息对象，而下游 TranscriptRowView 的行缓存
   * 以消息对象为 WeakMap 键 —— 那等于每帧全表 miss。
   *
   * 首帧到达前不归约任何东西，因此惰性构造。
   */
  projector: TranscriptProjector | null;
  /** 持久帧加预览尾巴的投影，见 createTailProjection。 */
  tailProjection: TailProjection | null;
};

/**
 * 预览帧里画出来的那几种，值是认出「同一张卡」的字段名（空 = 不会凭空多出一块）。
 *
 * 持久帧只在关键处成批到达：正文、正在跑的工具、等着我的卡都得先靠预览画出来。其余的
 * （用户消息、工具结果、结束……）紧接着就有持久帧，等它。
 */
const PREVIEWED_KINDS: ReadonlyMap<EventKind, string> = new Map<
  EventKind,
  string
>([
  [EventTextDelta, ""],
  [EventThinkingDelta, ""],
  [EventToolUseStart, "id"],
  [EventAskUserQuestion, "requestId"],
  [EventAskUserQuestionAnswered, ""],
  [EventToolPermissionRequest, "requestId"],
  [EventToolPermissionResolved, ""],
  [EventExecApprovalRequested, "id"],
  [EventExecApprovalResolved, ""],
  [EventToolApprovalRequested, "id"],
  [EventToolApprovalResolved, ""],
  [EventSubagentStarted, ""],
  [EventSubagentProgress, ""],
  [EventSubagentModel, ""],
  [EventSubagentDone, ""],
]);

// peerLocalSessionID 是 Peer Tab 在**本机**的会话号 —— 不存在,恒为 0。
const peerLocalSessionID = 0;

export const createPeerTranscript = (): PeerTranscriptState => ({
  messages: [],
  cursor: 0,
  waitingForInput: false,
  frames: [],
  tail: [],
  projector: null,
  tailProjection: null,
});

export function reducePeerEvent(
  state: PeerTranscriptState,
  frame: PeerEventFrame,
): PeerTranscriptState {
  // 按 seq 去重：pull 补齐与实时推送可能重复投递同一帧（attach 到拉平之间落库的
  // 帧会被两路都带出来），已归约过的帧（seq ≤ 游标）直接丢弃。
  if (frame.seq != null && frame.seq > 0 && frame.seq <= state.cursor) {
    return state;
  }
  return advance(state, [frame]);
}

// reducePeerPullPage 把一页持久帧历史喂给同一归约器。每条 notification 的
// Params 是「不含 seq」的帧原样，须把那一条自己的 seq 盖上去（与浏览器同一约定）。
export function reducePeerPullPage(
  state: PeerTranscriptState,
  notifications: Array<{
    seq: number;
    params: { conversationId: string; event: unknown };
  }>,
): PeerTranscriptState {
  const fresh: PeerEventFrame[] = [];
  for (const n of notifications ?? []) {
    const raw = n.params as unknown as {
      conversationId?: string;
      event?: { kind: string };
    };
    if (n.seq > 0 && n.seq <= state.cursor) continue;
    // 这里只能**断言**成 EventKind 而不是校验:这一页来自对端,运行期照样可能
    // 送来一个词表外的字符串(比本仓新的桌面端、坏行)。兜住它的是共享归约器
    // switch 的 default —— 那一档如实落 notice,不吞掉也不抛。
    fresh.push({
      fingerprint: "",
      conversationId: raw?.conversationId ?? "",
      seq: n.seq,
      event: (raw?.event ?? { kind: "" }) as PeerEventFrame["event"],
    });
  }
  if (fresh.length === 0) return state;
  return advance(state, fresh);
}

function advance(
  state: PeerTranscriptState,
  incoming: PeerEventFrame[],
): PeerTranscriptState {
  // 共享归约器的会话身份来自**调用**（`reduceFrames(frames, sessionId)` /
  // `createTranscriptProjector(sessionId)`），帧自己不带号。Peer Tab 渲染的是另一台
  // 机器上的那条对话，本机根本没有这条会话，所以本机会话号一律盖 0 —— 那个号只
  // 用来读本机工作区文件 / 问本机流状态，拿远端的身份去填就是答错人。对话自己的
  // 身份留在 PeerEventFrame.conversationId 上，由 store 用来路由到这枚 Tab。
  const durable = incoming.filter((f) => !f.preview);
  const toFrame = (f: PeerEventFrame): TranscriptFrame => ({
    event: f.event,
    seq: f.seq,
  });
  const frames =
    durable.length > 0
      ? [...state.frames, ...durable.map(toFrame)]
      : state.frames;
  let tail = state.tail;
  for (const frame of incoming) {
    if (!frame.preview) tail = [];
    else if (addsToTail(frame, frames, tail)) tail = [...tail, toFrame(frame)];
  }

  const projector =
    state.projector ?? createTranscriptProjector(peerLocalSessionID);
  const settled = projector.project(frames);
  const tailProjection = state.tailProjection ?? createTailProjection();
  const reduced =
    tail.length > 0 ? tailProjection(settled, frames, tail) : settled;

  let cursor = state.cursor;
  let waitingForInput = state.waitingForInput;
  for (const frame of incoming) {
    cursor = Math.max(cursor, frame.seq ?? 0);
    waitingForInput = nextWaiting(waitingForInput, frame.event?.kind);
  }

  return {
    messages: visibleMessages(reduced),
    cursor,
    waitingForInput,
    frames,
    tail,
    projector,
    tailProjection,
  };
}

function addsToTail(
  preview: PeerEventFrame,
  frames: readonly TranscriptFrame[],
  tail: readonly TranscriptFrame[],
): boolean {
  const kind = preview.event?.kind;
  const idField = PREVIEWED_KINDS.get(kind);
  if (idField === undefined) return false;
  if (idField === "") return true;
  // 预览与持久帧在对端是两路，预览可能晚到，那时原卡已经在了。
  const id = preview.event[idField];
  const drawn = (frame: TranscriptFrame) => {
    const event = frame.event as PeerEventFrame["event"] | undefined;
    return event?.kind === kind && event[idField] === id;
  };
  return !frames.some(drawn) && !tail.some(drawn);
}

type TailProjection = (
  settled: TranscriptMessage[],
  frames: readonly TranscriptFrame[],
  tail: readonly TranscriptFrame[],
) => TranscriptMessage[];

/**
 * 持久帧加预览尾巴投影成的消息，其中尾巴没碰到的那些交还 settled 里的同一个引用。
 *
 * 尾巴作废后重来的那一次，这只投影器会整段重算、换掉全部消息对象；不换回来，每到一批
 * 持久帧下游的行缓存就全表 miss 一次。所以那一次先投一遍不带尾巴的记下来，之后引用没变
 * 的就是尾巴没碰到的。
 */
function createTailProjection(): TailProjection {
  const projector = createTranscriptProjector(peerLocalSessionID);
  let base: readonly TranscriptFrame[] | null = null;
  let plain: TranscriptMessage[] = [];
  return (settled, frames, tail) => {
    if (base !== frames) {
      base = frames;
      plain = projector.project(frames);
    }
    return projector
      .project([...frames, ...tail])
      .map((message, i) => (message === plain[i] ? settled[i] : message));
  };
}

/**
 * 「对端在等我」这枚灯。ask / 授权请求点亮，答复、结束与新的用户消息熄灭；其余
 * kind 一概不动 —— 遥测帧夹在中间不该把灯打灭。
 */
function nextWaiting(current: boolean, kind: string | undefined): boolean {
  switch (kind) {
    case EventAskUserQuestion:
    case EventToolPermissionRequest:
      return true;
    case EventAskUserQuestionAnswered:
    case EventToolPermissionResolved:
    case EventUserMessage:
    case EventDone:
    case EventError:
      return false;
    default:
      return current;
  }
}

/**
 * 「对端这条会话此刻在不在跑」这枚状态灯，由实时帧推进。
 *
 * 初值来自 attach 交回的 lifecycleState；轮次的开始与结束由对端单独宣告（store 直接落）。
 * done / error 帧不算结束：它们是每段回复一条，插话分段之后一轮里有好几条。取值与 wire
 * 的 SessionLifecycle* 同词表。
 *
 * 为什么 user_message 就是「跑起来了」：一轮的用户消息由执行端在**轮次开始时**
 * 落库并当场作为持久帧发布（见 wire 的 EventUserMessage），它到达即意味着那条
 * 会话上有一轮正在跑。
 */
export function nextLifecycleState(
  current: string,
  kind: string | undefined,
): string {
  return kind === EventUserMessage ? "running" : current;
}

/**
 * 归约器会为纯消息级的帧（usage）开一条没有任何块的助手消息 —— 那会渲染成一个
 * 空气泡，不显示。
 *
 * 只筛不改：留下来的每一条都是投影器交还的**同一个引用**，下游以消息对象为键的
 * WeakMap 行缓存才不会每帧全表 miss。
 */
function visibleMessages(messages: TranscriptMessage[]): PeerChatMessage[] {
  return messages.filter((msg) => msg.blocks.length > 0 || !!msg.errorText);
}
