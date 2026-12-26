/**
 * 一条会话上「排队中」与「未发送」的消息，界面这一侧的状态。
 *
 * 以执行端发来的完整快照为准（字段同后端 `turnhandover.Snapshot`）。这里只补上快照说不了的：
 * 刚按下发送、执行端还没列出的；请求在途的标记；执行端重启后只有这个页面还留着原文的。
 *
 * 纯函数，没有变化时交回原来的对象。发请求的那几个动作在 `./message-queue-actions`。
 */

import type { SurfaceReply } from "../surfaces/history";
import type { TranscriptTurnOrigin } from "../transcript/dto";
import { shortFingerprint } from "../transcript/transcript-rows";
import type { ChatImageAttachment } from "./chat-composer";
import type {
  QueuedItem,
  QueuedItemSource,
  SteerDeliveryMode,
  SteerItemState,
} from "./steer-queue";

/** 一条消息从哪里来。全空 = 执行端那台设备自己的界面。 */
export type MessageQueueSource = {
  /** 发来它的另一台设备的指纹。 */
  device?: string;
  name?: string;
  origin?: TranscriptTurnOrigin;
};

/** 快照里的一条。文字可能只有开头一段，图片只有张数；完整内容领取时才交回。 */
export type MessageQueueEntry = {
  id: string;
  text: string;
  imageCount: number;
  source: MessageQueueSource;
  mode: string;
  state: string;
  cancellable: boolean;
  canSendNow: boolean;
  canSwitchMode: boolean;
  nowKeepsCommands: boolean;
  imagesBlockInsert: boolean;
  surfaceReplies?: readonly SurfaceReply[];
};

export type MessageQueueSnapshot = {
  /** 执行端这一次运行的编号，重启后换新。 */
  hostRunId: string;
  /** 同一个 `hostRunId` 内只增不减。 */
  revision: number;
  queued: readonly MessageQueueEntry[];
  undelivered: readonly MessageQueueEntry[];
};

/** 这个页面要发进正在跑的一轮的一条。 */
export type OutgoingMessage = {
  id: string;
  text: string;
  images: ChatImageAttachment[];
  /** 执行端列出它之前显示的送达方式。 */
  mode?: SteerDeliveryMode;
  surfaceReply?: SurfaceReply;
  /** 发送那一刻对话里最后一条消息的 seq；送达的那一行一定在它之后。 */
  afterSeq: number;
};

/**
 * 留着原文的一条走到哪了。
 *
 * - `sending`：请求在途；`accepted`：应答到了、快照还没列出它；`lost`：应答丢了，不知道收没收下。
 * - `listed`：快照列着它，显示以快照为准。
 * - `missing`：执行端已经不知道它，等对话说明送达了没有（`settleMissing`）。
 * - `undelivered`：没有送到，只有这个页面还留着。
 */
type LocalPhase =
  | "sending"
  | "accepted"
  | "lost"
  | "listed"
  | "missing"
  | "undelivered";

type LocalMessage = OutgoingMessage & {
  phase: LocalPhase;
  /** `accepted` 才有：执行端收下它之后的队列版本，更早的快照说明不了它的去向。 */
  acceptedAt?: number;
  /** 发送途中这一轮被停下（或出错）了。 */
  interrupted?: boolean;
  /** 确知没有送到，不再拿对话核对。 */
  certain?: boolean;
  /** 从执行端领来、还没交出去的别人的消息才有。 */
  source?: MessageQueueSource;
};

/** 一次领取。`ids` 省略 = 这一类的全部；`discard` = 只移除，不交回内容。 */
export type MessageClaimRequest = {
  /** 执行端按它认重复的请求：同一个再来一次交回同一份。 */
  claimId: string;
  scope: "queued" | "undelivered";
  ids?: string[];
  discard?: boolean;
};

/**
 * 应答丢了的领取：内容可能已经归这个页面，条目留着显示。重连后用原来的领取号自动再要一次
 * （`claimsToSettle`），用户再点一次也一样。
 */
export type UnansweredClaim = {
  request: MessageClaimRequest;
  entries: readonly MessageQueueEntry[];
  /** 之后用户又要删掉它们：内容要回来了也不放进输入框。 */
  unwanted?: boolean;
  /** 丢了应答之后又接上了执行端。 */
  due?: boolean;
};

export type QueueOperation = "withdraw" | "remove" | "mode" | "now";

/** 刚送达的插件回话：那条用户消息要晚一会儿才进对话，这段时间仍算已回答。 */
type LandingReply = {
  id: string;
  replies: readonly SurfaceReply[];
  /** 快照列过它：不再列出时算进了对话。没列过的到这一轮结束为止。 */
  listed: boolean;
};

/** 由这个文件里的函数读写，宿主只负责存放。 */
export type MessageQueueState = {
  snapshot: MessageQueueSnapshot | null;
  /** 执行端以前几次运行的编号，它们迟到的快照不再理会。 */
  retiredRuns: readonly string[];
  /** 执行端重启前最后排着的几条：几条相邻的可能合成一行送达，核对时要用。 */
  queuedBeforeRestart: readonly MessageQueueEntry[];
  local: readonly LocalMessage[];
  ownIds: readonly string[];
  /** 已经送达或领走的编号；还列着它们的快照是旧的。 */
  settledIds: readonly string[];
  /** 在途的操作，按消息编号；整条队列的操作按 `scope`。 */
  busy: Readonly<Record<string, QueueOperation>>;
  /** 执行端说明为什么撤不回，按消息编号；下一份快照到了就作废。 */
  refusals: Readonly<Record<string, string>>;
  unanswered: readonly UnansweredClaim[];
  landing: readonly LandingReply[];
  replies: readonly SurfaceReply[];
};

const REMEMBERED_IDS = 200;
const REMEMBERED_RUNS = 8;

const NO_REPLIES: readonly SurfaceReply[] = [];

/** `ownIds` 是刷新之前这个页面发出的编号，见 `ownMessageIds`。 */
export function createMessageQueue(
  ownIds: readonly string[] = [],
): MessageQueueState {
  return {
    snapshot: null,
    retiredRuns: [],
    queuedBeforeRestart: [],
    local: [],
    ownIds: remember([], ownIds, REMEMBERED_IDS),
    settledIds: [],
    busy: {},
    refusals: {},
    unanswered: [],
    landing: [],
    replies: NO_REPLIES,
  };
}

function remember(
  known: readonly string[],
  ids: readonly string[],
  limit: number,
): readonly string[] {
  return [...new Set([...known, ...ids])].slice(-limit);
}

/** 这个页面发出过的编号。宿主按会话存下来，刷新后仍认得哪些是自己发的。 */
export const ownMessageIds = (state: MessageQueueState): readonly string[] =>
  state.ownIds;

function mapLocal(
  state: MessageQueueState,
  update: (message: LocalMessage) => LocalMessage | null,
): MessageQueueState {
  const local = state.local.flatMap((message) => update(message) ?? []);
  const same =
    local.length === state.local.length &&
    local.every((message, i) => message === state.local[i]);
  return same ? state : { ...state, local };
}

export const localMessage = (
  state: MessageQueueState,
  id: string,
): LocalMessage | undefined => state.local.find((m) => m.id === id);

/** 提交那一刻挂上去：输入框已经清空，这段字此刻只在这里。 */
export function addSending(
  state: MessageQueueState,
  message: OutgoingMessage,
): MessageQueueState {
  return {
    ...state,
    local: [...state.local, { ...message, phase: "sending" }],
    ownIds: remember(state.ownIds, [message.id], REMEMBERED_IDS),
  };
}

/**
 * 发送请求有了结果。快照可能先到：执行端已经列出（或已经送达）的，这里什么都不做。
 *
 * - `accepted`：收下了。`queueRevision` 是应答里那时的队列版本；快照先到、已经不低于它而没有列出这一条，
 *   就是已经送达或在别处处理了。
 * - `refused`：没收下，由调用方另作处理。
 * - `undelivered`：没收下，留在「未发送」里等用户处理。
 * - `lost`：应答丢了，由下一份快照定。
 */
export function settleSending(
  state: MessageQueueState,
  id: string,
  outcome: "accepted" | "refused" | "undelivered" | "lost",
  queueRevision?: number,
): MessageQueueState {
  return withReplies(
    mapLocal(state, (message) => {
      if (message.id !== id || message.phase !== "sending") return message;
      switch (outcome) {
        case "refused":
          return null;
        case "undelivered":
          return { ...message, phase: outcome, certain: true };
        case "accepted":
          return queueRevision &&
            state.snapshot &&
            state.snapshot.revision >= queueRevision
            ? null
            : { ...message, phase: outcome, acceptedAt: queueRevision };
        default:
          return { ...message, phase: outcome };
      }
    }),
  );
}

/**
 * 用户点了停止（要在请求发出之前调），或这一轮出错、被停止收场：还在发送的那几条若没被收下，
 * 不能自己开启新的一轮。
 */
export function noteInterrupted(state: MessageQueueState): MessageQueueState {
  return mapLocal(state, (message) =>
    message.phase === "sending" && !message.interrupted
      ? { ...message, interrupted: true }
      : message,
  );
}

/** 这几条已经进了对话（`steer_consumed`、开轮帧的 `queued`）。可以先于应答与快照到。 */
export function noteDelivered(
  state: MessageQueueState,
  ids: readonly string[],
): MessageQueueState {
  const fresh = ids.filter((id) => !state.settledIds.includes(id));
  if (fresh.length === 0) return state;
  const landing = fresh.flatMap((id) => landingOf(state, id) ?? []);
  return settle(
    landing.length > 0
      ? { ...state, landing: [...state.landing, ...landing] }
      : state,
    fresh,
  );
}

function landingOf(
  state: MessageQueueState,
  id: string,
): LandingReply | undefined {
  const { queued = [], undelivered = [] } = state.snapshot ?? {};
  const entry = [...queued, ...undelivered].find((e) => e.id === id);
  const local = localMessage(state, id)?.surfaceReply;
  const replies = entry?.surfaceReplies ?? (local ? [local] : []);
  return replies.length > 0 ? { id, replies, listed: !!entry } : undefined;
}

/** 一轮结束了（不论怎么收场）：快照从没列过的那些回话不再算数。 */
export function noteTurnEnded(state: MessageQueueState): MessageQueueState {
  const landing = state.landing.filter((l) => l.listed);
  return landing.length === state.landing.length
    ? state
    : withReplies({ ...state, landing });
}

function settle(
  state: MessageQueueState,
  ids: readonly string[],
): MessageQueueState {
  const settledIds = remember(state.settledIds, ids, REMEMBERED_IDS);
  return withReplies({
    ...mapLocal(state, (m) => (ids.includes(m.id) ? null : m)),
    settledIds,
    unanswered: state.unanswered.filter((c) =>
      c.entries.some((e) => !settledIds.includes(e.id)),
    ),
  });
}

const listedIds = (snapshot: MessageQueueSnapshot | null) =>
  new Set(
    [...(snapshot?.queued ?? []), ...(snapshot?.undelivered ?? [])].map(
      (e) => e.id,
    ),
  );

/** 换成执行端此刻的队列。迟到、重复的快照不理会；执行端重启过则整份换掉。 */
export function applyQueueSnapshot(
  state: MessageQueueState,
  snapshot: MessageQueueSnapshot,
): MessageQueueState {
  const last = state.snapshot;
  if (state.retiredRuns.includes(snapshot.hostRunId)) return state;
  const restarted = !!last && last.hostRunId !== snapshot.hostRunId;
  if (last && !restarted) {
    // 重连后补发的可能还是原来那一版：没有等结果的才算重复。
    const known = listedIds(last);
    const awaited =
      state.unanswered.some((c) => !c.due) ||
      state.local.some(
        (m) => m.phase === "lost" || (m.phase === "listed" && !known.has(m.id)),
      );
    if (snapshot.revision < last.revision) return state;
    if (snapshot.revision === last.revision && !awaited) return state;
  }

  const listed = listedIds(snapshot);
  // 撤回没有应答、后来却列成未发送的，那次撤回没有生效。
  const undelivered = new Set(snapshot.undelivered.map((e) => e.id));
  const unanswered = restarted
    ? []
    : state.unanswered
        .filter(
          ({ request, entries }) =>
            request.scope !== "queued" ||
            !entries.some((e) => undelivered.has(e.id)),
        )
        .map((claim) => (claim.due ? claim : { ...claim, due: true }));
  const claiming = new Set(
    unanswered.flatMap((claim) => claim.entries.map((e) => e.id)),
  );
  const next = mapLocal(state, (message) => {
    // 已经领到手的，旧快照还会列着它。
    if (state.settledIds.includes(message.id)) return message;
    if (listed.has(message.id)) {
      return message.phase === "listed"
        ? message
        : { ...message, phase: "listed" };
    }
    switch (message.phase) {
      case "lost":
        return { ...message, phase: "missing" };
      case "accepted":
      case "listed":
        if (restarted) return { ...message, phase: "missing" };
        if (
          message.phase === "accepted" &&
          snapshot.revision < (message.acceptedAt ?? 0)
        ) {
          return message;
        }
        // 送达了，或在别处被领走了。
        return claiming.has(message.id) ? message : null;
      default:
        return message;
    }
  });
  return withReplies({
    ...next,
    snapshot,
    unanswered,
    refusals: {},
    landing: restarted
      ? []
      : state.landing.flatMap((l) => {
          if (listed.has(l.id)) return { ...l, listed: true };
          return l.listed ? [] : l;
        }),
    ...(restarted
      ? {
          retiredRuns: remember(
            state.retiredRuns,
            [last.hostRunId],
            REMEMBERED_RUNS,
          ),
          queuedBeforeRestart: last.queued,
        }
      : {}),
  });
}

/** 对话里的一条用户消息。 */
export type DeliveredRow = { seq: number; text: string };

/**
 * 执行端已经不知道的那几条，按正文与对话核对：找得到的是送达了，找不到的列为未发送。`rows` 是
 * 对话里的用户消息，要等重连后的内容补齐了再给。
 *
 * 可以反复调：之后才补到的一行仍会把它从「未发送」里摘掉。
 */
export function settleMissing(
  state: MessageQueueState,
  rows: readonly DeliveredRow[],
): MessageQueueState {
  const open = new Map(
    state.local
      .filter(
        (m) =>
          m.phase === "missing" || (m.phase === "undelivered" && !m.certain),
      )
      .map((m) => [m.id, m]),
  );
  if (open.size === 0) return state;
  // 按排队的先后；后来才发的接在后面。
  const others = state.queuedBeforeRestart.filter((e) => !open.has(e.id));
  const order = new Map(state.queuedBeforeRestart.map((e, i) => [e.id, i]));
  const place = (m: { id: string }) => order.get(m.id) ?? order.size;
  let candidates: { id: string; text: string }[] = [
    ...others,
    ...open.values(),
  ].sort((a, b) => place(a) - place(b));

  const sorted = [...rows].sort((a, b) => a.seq - b.seq);
  const delivered = new Set<string>();
  for (const row of sorted) {
    const ids = deliveredTogether(candidates, row, open);
    if (ids.length === 0) continue;
    for (const id of ids) delivered.add(id);
    candidates = candidates.filter((c) => !ids.includes(c.id));
  }
  const lastSeq = sorted.at(-1)?.seq ?? 0;
  return withReplies(
    mapLocal(state, (message) => {
      if (!open.has(message.id)) return message;
      if (delivered.has(message.id)) return null;
      if (message.phase === "undelivered" && lastSeq <= message.afterSeq) {
        return message;
      }
      return {
        ...message,
        phase: "undelivered",
        // 核对过的行不再用第二次：同样的话发过两遍时，一行只说明其中一条送达了。
        afterSeq: Math.max(message.afterSeq, lastSeq),
      };
    }),
  );
}

/**
 * 对话里的这一行是哪几条：单独一条，或相邻几条以空行合成的一段（规则同后端
 * `turnhandover.Table.Match`）。至少含一条 `open` 里的，且它们都发送于这一行之前。
 */
function deliveredTogether(
  candidates: readonly { id: string; text: string }[],
  row: DeliveredRow,
  open: ReadonlyMap<string, { afterSeq: number }>,
): string[] {
  const eligible = candidates.filter(
    ({ id }) => (open.get(id)?.afterSeq ?? 0) < row.seq,
  );
  for (let from = 0; from < eligible.length; from++) {
    const texts: string[] = [];
    for (let to = from; to < eligible.length; to++) {
      if (eligible[to].text) texts.push(eligible[to].text);
      if (texts.join("\n\n") !== row.text) continue;
      const ids = eligible.slice(from, to + 1).map((c) => c.id);
      if (ids.some((id) => open.has(id))) return ids;
    }
  }
  return [];
}

/** 标上（`null` = 摘掉）一项在途的操作。 */
export function markOperation(
  state: MessageQueueState,
  key: string,
  operation: QueueOperation | null,
): MessageQueueState {
  const { [key]: _was, ...busy } = state.busy;
  return { ...state, busy: operation ? { ...busy, [key]: operation } : busy };
}

export function noteRefusal(
  state: MessageQueueState,
  ids: readonly string[],
  note: string,
): MessageQueueState {
  return {
    ...state,
    refusals: {
      ...state.refusals,
      ...Object.fromEntries(ids.map((id) => [id, note])),
    },
  };
}

/** 领取没有应答：记下来，接上执行端之后重试。已经有了下落的不记。 */
export function keepUnansweredClaim(
  state: MessageQueueState,
  { request, entries, unwanted }: UnansweredClaim,
): MessageQueueState {
  const others = state.unanswered.filter(
    (c) => c.request.claimId !== request.claimId,
  );
  const open = entries.some((e) => !state.settledIds.includes(e.id));
  return {
    ...state,
    unanswered: open ? [...others, { request, entries, unwanted }] : others,
  };
}

/** 又接上了执行端：没有应答的领取可以再要一次了。收到快照也算，不必另调。 */
export function noteReconnected(state: MessageQueueState): MessageQueueState {
  return state.unanswered.every((c) => c.due)
    ? state
    : {
        ...state,
        unanswered: state.unanswered.map((c) => ({ ...c, due: true })),
      };
}

/**
 * 该自动再要一次的领取。只要执行端已经不再列出的那几条：还列着的，那次领取没有生效，用户也
 * 已经被告知没成，照常留在队列里由他再决定，不替他补做。
 */
export function claimsToSettle(state: MessageQueueState): UnansweredClaim[] {
  if (state.unanswered.length === 0) return [];
  const listed = listedIds(state.snapshot);
  return state.unanswered.flatMap(({ request, entries, unwanted, due }) => {
    const left = entries.filter(
      (e) => !listed.has(e.id) && !state.settledIds.includes(e.id),
    );
    if (!due || left.length === 0) return [];
    const ids = left.map((e) => e.id);
    return [{ request: { ...request, ids }, entries: left, unwanted }];
  });
}

/** 领取有了结果：`messages` 归这个页面了，先留在「未发送」里，由 `takeLocal` 交出去。 */
export function receiveClaim(
  state: MessageQueueState,
  request: MessageClaimRequest,
  messages: readonly Pick<LocalMessage, "id" | "text" | "images" | "source">[],
): MessageQueueState {
  // 自动重试与用户再点的那一次可能都拿到同一份，只收先到的。
  const fresh = messages.filter((m) => !state.settledIds.includes(m.id));
  const next = settle(
    {
      ...state,
      unanswered: state.unanswered.filter(
        (c) => c.request.claimId !== request.claimId,
      ),
    },
    fresh.map((m) => m.id),
  );
  return withReplies({
    ...next,
    local: [
      ...next.local,
      ...fresh.map((m) => ({
        ...m,
        afterSeq: 0,
        phase: "undelivered" as const,
        certain: true,
      })),
    ],
  });
}

/** 取走只留在这个页面上的未发送消息，按 `ids` 的先后。 */
export function takeLocal(
  state: MessageQueueState,
  ids: readonly string[],
): { state: MessageQueueState; taken: LocalMessage[] } {
  const taken = ids.flatMap((id) => {
    const message = localMessage(state, id);
    return message?.phase === "undelivered" ? message : [];
  });
  return {
    state: withReplies(mapLocal(state, (m) => (taken.includes(m) ? null : m))),
    taken,
  };
}

/** 「这个界面」是谁：据此判断一条消息要不要标来源。 */
export type MessageQueueViewer = {
  /** 这个界面所在设备的指纹；还不知道时不标设备来源。 */
  localFingerprint?: string;
  /** 执行端那台设备。没写设备的消息来自它；省略 = 就是这台。 */
  host?: { fingerprint: string; name?: string };
  /** 消息自己没带设备名时，按宿主的设备清单查。 */
  resolveDeviceName?: (fingerprint: string) => string | undefined;
};

function sourceView(
  source: MessageQueueSource | undefined,
  viewer: MessageQueueViewer,
  own: boolean,
): QueuedItemSource | undefined {
  if (source?.origin?.kind) return { origin: source.origin };
  if (own) return undefined;
  const { fingerprint, name } = source?.device
    ? { fingerprint: source.device, name: source.name }
    : (viewer.host ?? {});
  if (
    !fingerprint ||
    !viewer.localFingerprint ||
    fingerprint === viewer.localFingerprint
  ) {
    return undefined;
  }
  return {
    device:
      name ||
      viewer.resolveDeviceName?.(fingerprint) ||
      shortFingerprint(fingerprint),
  };
}

/** 应答丢了的领取里，执行端已经不再列出的那几条。 */
function unansweredEntries(
  state: MessageQueueState,
  scope: MessageClaimRequest["scope"],
): MessageQueueEntry[] {
  const listed = listedIds(state.snapshot);
  return state.unanswered
    .filter((claim) => claim.request.scope === scope)
    .flatMap((claim) => claim.entries.filter((e) => !listed.has(e.id)));
}

/** 执行端那边的几条：快照列着的，接上应答丢了的领取留下的。 */
export function hostEntries(
  state: MessageQueueState,
  scope: MessageClaimRequest["scope"],
): MessageQueueEntry[] {
  return [
    ...(state.snapshot?.[scope] ?? []),
    ...unansweredEntries(state, scope),
  ].filter((e) => !state.settledIds.includes(e.id));
}

/** 排队条要画的两份：排队中的，与未发送的。宿主按 `state` 与 `viewer` 记忆化。 */
export function queueView(
  state: MessageQueueState,
  viewer: MessageQueueViewer = {},
): { queued: QueuedItem[]; undelivered: QueuedItem[] } {
  const fromHost = (e: MessageQueueEntry): QueuedItem => {
    const own = state.ownIds.includes(e.id);
    const operation = state.busy[e.id];
    const note = state.refusals[e.id];
    return {
      id: e.id,
      text: e.text,
      imageCount: e.imageCount,
      cancellable: e.cancellable && note === undefined,
      mode: (e.mode || undefined) as SteerDeliveryMode | undefined,
      state:
        note === undefined
          ? ((e.state || undefined) as SteerItemState | undefined)
          : "sent",
      canSendNow: e.canSendNow,
      canSwitchMode: e.canSwitchMode,
      nowKeepsCommands: e.nowKeepsCommands,
      imagesBlockInsert: e.imagesBlockInsert,
      note,
      own,
      source: sourceView(e.source, viewer, own),
      withdrawing: operation === "withdraw" || undefined,
      changing:
        operation === "mode" || operation === "now" ? operation : undefined,
    };
  };
  const fromLocal = (m: LocalMessage, pending: boolean): QueuedItem => {
    const own = state.ownIds.includes(m.id);
    return {
      id: m.id,
      text: m.text,
      images: m.images,
      mode: m.mode,
      cancellable: false,
      pending,
      own,
      source: sourceView(m.source, viewer, own),
    };
  };
  return {
    queued: [
      ...hostEntries(state, "queued").map(fromHost),
      ...state.local
        .filter((m) => m.phase !== "listed" && m.phase !== "undelivered")
        .map((m) => fromLocal(m, true)),
    ],
    undelivered: [
      ...hostEntries(state, "undelivered").map(fromHost),
      ...state.local
        .filter((m) => m.phase === "undelivered")
        .map((m) => fromLocal(m, false)),
    ],
  };
}

/**
 * 已经被收下、还没进入对话的界面插件回话，含未发送的与刚送达的：文字还等着用户处理，这时再发一次就成了
 * 两份。还在发送的不算，那一刻由发出它的页面自己显示。内容没变时始终是同一个数组。
 */
export const queuedReplies = (
  state: MessageQueueState,
): readonly SurfaceReply[] => state.replies;

function withReplies(state: MessageQueueState): MessageQueueState {
  const replies = [
    ...state.landing.flatMap((l) => l.replies),
    ...hostEntries(state, "queued").flatMap((e) => e.surfaceReplies ?? []),
    ...hostEntries(state, "undelivered").flatMap((e) => e.surfaceReplies ?? []),
    ...state.local.flatMap((m) =>
      m.phase === "listed" || m.phase === "sending" || m.phase === "lost"
        ? []
        : (m.surfaceReply ?? []),
    ),
  ];
  if (replies.length === 0) {
    return state.replies === NO_REPLIES
      ? state
      : { ...state, replies: NO_REPLIES };
  }
  if (JSON.stringify(replies) === JSON.stringify(state.replies)) return state;
  return { ...state, replies };
}
