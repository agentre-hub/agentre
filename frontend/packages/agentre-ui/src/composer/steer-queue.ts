/**
 * 「这一轮进行中排着的那几条插话」的状态迁移。
 *
 * 两个宿主共用这一份：桌面端从 chat_svc 的入队应答拿句柄，浏览器控制台从
 * `runtime.steer` 的应答拿。两边要遵守的是同一套规矩——什么时候消费、什么时候
 * 抵消、什么时候干脆不复活——各写一遍必然分叉。
 *
 * 它只认**一条会话此刻的队列**：按 sessionId 存还是按 (设备, 会话) 存、被清空的
 * 那几条去哪儿，都是宿主的事。
 */

import { SLASH_COMPACT } from "../chat-input/slash/registry";
import type { SurfaceReply } from "../surfaces/history";
import type { ChatImageAttachment } from "./chat-composer";

/** 送达方式：插入当前轮 / 完成后发送 / 立即。与后端 `agentruntime.DeliveryMode` 同值。 */
export type SteerDeliveryMode = "insert" | "after_turn" | "now";

/**
 * 一条还没送达的消息此刻的状态：等当前步骤结束 / 等这一轮结束 / 已交给引擎、还没有
 * 回执说 AI 读到了。与后端 `agentruntime.SteerState` 同值。
 */
export type SteerItemState = "waiting_step" | "after_turn" | "sent";

/** 队列里的一条。`id` 是撤回时递给对端的句柄。 */
export type QueuedItem = {
  id: string;
  text: string;
  /** 这条链路上撤不撤得掉（对端自报）。没落定的一律为假。 */
  cancellable: boolean;
  /**
   * 送达方式：回执到达之前是请求的那一种，之后是实际采用的。省略 = 宿主还不分送达方式，
   * 排队条不画方式图标，轮末也沿用按 `cancellable` 判的老规矩。
   */
  mode?: SteerDeliveryMode;
  /** 回执到达之前省略。 */
  state?: SteerItemState;
  /** 此刻能不能改成「立即」（回执自报）。 */
  canSendNow?: boolean;
  /** 「立即」不会中止正在跑的命令。省略按会中止算。 */
  nowKeepsCommands?: boolean;
  /** 能不能在「插入当前轮」与「完成后发送」之间切换。撤不回的那些恒不能，不必另说。 */
  canSwitchMode?: boolean;
  /** 本来能插入，只因为带着图片、当前轮收不了，才改成完成后发送。 */
  imagesBlockInsert?: boolean;
  /** 引擎说已经没有这一条了，见 `markSteerTaken`。 */
  taken?: boolean;
  images?: ChatImageAttachment[];
  /**
   * 改送达方式的请求在途（`"mode"` 切换，`"now"` 立即）。这段时间里这一条的操作都不可
   * 点——连点两次「立即」会发出两份。
   */
  changing?: "mode" | "now";
  /**
   * 应答还在路上，还没拿到**执行端**认的那个句柄。这种条目撤不掉，消费时也只能按
   * 文本抵消。
   *
   * 可选：省略等同于「已落定」，桌面端那条路(入队应答即带句柄)因此不必写它。
   */
  pending?: boolean;
  /**
   * 挂在这条上的一句说明（悬停可见），眼下只有一个来源：撤回被对端拒了，而它给出
   * 的那句已本地化的原话。有它时锁图标讲的是**这一条**为什么撤不动，而不是那句
   * 通用的「已送出，撤不回」。
   */
  note?: string;
  /**
   * 用户点了「撤回到输入框」，正在等对端确认移除。这段时间里这一条的撤回、删除都不可
   * 点——连点会对同一个句柄发两次撤回，第二次必然被拒。确认或被拒之后清掉。
   */
  withdrawing?: boolean;
  /** 这条消息回答的是哪一段由界面插件显示的内容。 */
  surfaceReply?: SurfaceReply;
};

/** 引擎收下一条消息（或改了它的送达方式）之后的说法；省略的几项保持原样。 */
export type SteerReceipt = Pick<QueuedItem, "cancellable"> &
  Partial<
    Pick<
      QueuedItem,
      | "mode"
      | "state"
      | "canSendNow"
      | "nowKeepsCommands"
      | "canSwitchMode"
      | "imagesBlockInsert"
    >
  >;

/** 一条被后端取走的插话，来自 `steer_consumed`。 */
export type ConsumedSteerRef = {
  queuedId?: string;
  text?: string;
};

export type SteerQueueState = {
  items: QueuedItem[];
  /**
   * 本轮已经被消费掉、却没对上任何一条 chip 的权威句柄。
   *
   * 它只为一件事存在：消费事件可能**先于**发送应答到达（对端取得快）。没有这一笔，
   * 随后那次认领会把一条已经进了转录的消息重新挂回队列，而此后再没有任何东西能
   * 清掉它。别的端排的消息也会落进这里，无害——认领只按自己那条本地句柄查。
   */
  consumed: string[];
  /**
   * 本轮已经被取走的那几条回答了哪些界面插件的内容。被取走与那条用户消息出现在对话里
   * 是先后两件事，中间隔着执行端写库；这段时间里那段内容不能重新变得可以回答。
   */
  landing: SurfaceReply[];
};

export const emptySteerQueue: SteerQueueState = {
  items: [],
  consumed: [],
  landing: [],
};

/**
 * 还没进入对话的那几条里，回答界面插件的部分。没送达的也算：文字还在横幅上等用户处理，
 * 这时再发一次就成了两份。应答还没回来的不算：那一刻由发出它的页面自己显示发送中，没送到
 * 也由它恢复。
 */
export function steerSurfaceReplies(
  queue: SteerQueueState,
  dropped: readonly QueuedItem[],
): SurfaceReply[] {
  return [
    ...queue.landing,
    ...[...queue.items.filter((item) => !item.pending), ...dropped].flatMap(
      (item) => item.surfaceReply ?? [],
    ),
  ];
}

/** 这几条被取走了：它们的答复留到这一轮结束。宿主把已摆成没送达的又收回时也要调。 */
export function landSteerReplies(
  state: SteerQueueState,
  taken: readonly QueuedItem[],
): SteerQueueState {
  const replies = taken.flatMap((item) => item.surfaceReply ?? []);
  if (replies.length === 0) return state;
  return { ...state, landing: [...state.landing, ...replies] };
}

/** 记住的已消费句柄条数上限。够覆盖「应答比事件慢」那一瞬，不无界增长。 */
const CONSUMED_MEMORY = 64;

function remember(consumed: string[], id: string): string[] {
  if (consumed.includes(id)) return consumed;
  const next = [...consumed, id];
  return next.length > CONSUMED_MEMORY ? next.slice(-CONSUMED_MEMORY) : next;
}

/**
 * 排进一条**刚提交、还没拿到执行端句柄**的插话。
 *
 * 提交那一刻就挂上去：输入框在提交时已经被清空，这一段字此刻只存在于队列里。
 */
export function enqueueSteer(
  state: SteerQueueState,
  item: Pick<QueuedItem, "id" | "text" | "mode" | "images" | "surfaceReply">,
): SteerQueueState {
  return {
    ...state,
    items: [...state.items, { ...item, cancellable: false, pending: true }],
  };
}

/** 排进一条**入队时就拿到了句柄**的插话（桌面端走的是这条）。 */
export function enqueueSettledSteer(
  state: SteerQueueState,
  item: QueuedItem,
): SteerQueueState {
  return {
    ...state,
    items: [...state.items, { ...item, pending: false }],
  };
}

/**
 * 应答回来了：把本地句柄换成执行端认的那个。
 *
 * 两条去向：
 *   - 这个句柄本轮已经被消费过 → 那条 chip **不复活**（事件跑到了应答前面）；
 *   - 否则落定，可撤销与否、实际采用的送达方式照对端说的填。
 */
export function adoptSteerHandle(
  state: SteerQueueState,
  localId: string,
  handle: { queuedId: string } & SteerReceipt,
): SteerQueueState {
  const { queuedId, ...receipt } = handle;
  const index = state.items.findIndex((q) => q.id === localId && q.pending);
  if (index < 0) return state;
  if (state.consumed.includes(queuedId)) {
    return {
      ...state,
      items: state.items.filter((_, i) => i !== index),
    };
  }
  const items = [...state.items];
  items[index] = {
    ...items[index],
    ...receipt,
    id: queuedId,
    pending: false,
  };
  return { ...state, items };
}

/** 改一条；它已经不在队列里（等应答的这会儿被取走了）时原样返回。 */
function updateItem(
  state: SteerQueueState,
  id: string,
  update: (item: QueuedItem) => QueuedItem,
): SteerQueueState {
  const index = state.items.findIndex((q) => q.id === id);
  if (index < 0) return state;
  const items = [...state.items];
  items[index] = update(items[index]);
  return { ...state, items };
}

/** 改送达方式成了：按回执更新这一条，在途标记清掉。 */
export function applySteerReceipt(
  state: SteerQueueState,
  id: string,
  receipt: SteerReceipt,
): SteerQueueState {
  return updateItem(state, id, ({ changing: _was, ...rest }) => ({
    ...rest,
    ...receipt,
  }));
}

/**
 * 改送达方式的请求发出（`changing`）或失败（`null`，这一条原样留着还能再点）。
 * 因为已经被读走而失败的走 `markSteerTaken`。
 */
export function markSteerChanging(
  state: SteerQueueState,
  id: string,
  changing: "mode" | "now" | null,
): SteerQueueState {
  return updateItem(state, id, ({ changing: _was, ...rest }) =>
    changing ? { ...rest, changing } : rest,
  );
}

/**
 * 撤回或改送达方式被拒，因为引擎那边已经没有这一条：多半是刚被读走，留在原位等消费事件
 * 来收（理由同 `markSteerNotCancellable`），其间撤不回也不能再发。也可能是在别的设备上撤回
 * 了，那就不会再有消费事件，由 `settleSteerTurn` 收掉。
 */
export function markSteerTaken(
  state: SteerQueueState,
  id: string,
  note?: string,
): SteerQueueState {
  return updateItem(
    state,
    id,
    ({ changing: _changing, withdrawing: _withdrawing, ...rest }) => ({
      ...rest,
      cancellable: false,
      canSendNow: false,
      state: "sent",
      taken: true,
      note,
    }),
  );
}

/**
 * 后端取走了这几条：按句柄消费，句柄对不上就按文本抵消**没落定**的最早那一条。
 *
 * 文本抵消只对没落定的条目开放。落定的条目一律只认句柄——同一条会话上别的端也能
 * 插话，它的消费事件同样扇给这一屏，按文本猜会把自己那条清掉：屏幕上那句话没了，
 * 可它还排在对端的队列里。
 */
export function consumeSteers(
  state: SteerQueueState,
  consumed: ConsumedSteerRef[],
): SteerQueueState {
  let items = state.items;
  let seen = state.consumed;
  const taken: QueuedItem[] = [];
  const take = (index: number) => {
    taken.push(items[index]);
    items = items.filter((_, i) => i !== index);
  };
  for (const ref of consumed) {
    const id = ref.queuedId ?? "";
    if (id) {
      const index = items.findIndex((q) => !q.pending && q.id === id);
      if (index >= 0) {
        take(index);
        continue;
      }
      seen = remember(seen, id);
    }
    const text = ref.text ?? "";
    if (!text) continue;
    const index = items.findIndex((q) => q.pending && q.text === text);
    if (index >= 0) take(index);
  }
  return landSteerReplies({ ...state, items, consumed: seen }, taken);
}

/** 撤回成功、或这条根本没发出去：按句柄移除。 */
export function dropSteers(
  state: SteerQueueState,
  ids: string[],
): SteerQueueState {
  if (ids.length === 0) return state;
  const drop = new Set(ids);
  return { ...state, items: state.items.filter((q) => !drop.has(q.id)) };
}

/**
 * 撤回被对端拒了：这一条**留在原位**，转成撤不掉，并记下对端那句话。
 *
 * 不乐观清掉、也不弹全局提示：撤不掉最常见的原因就是它刚好被取走了，而那时紧接着
 * 的消费事件自然会把它清掉。清早了的话，一条仍排在对端队列里的消息在这一屏上凭空
 * 消失。
 */
export function markSteerNotCancellable(
  state: SteerQueueState,
  id: string,
  note?: string,
): SteerQueueState {
  return updateItem(state, id, (item) => ({
    ...item,
    cancellable: false,
    note,
    ...(item.state ? { state: "sent" as const } : {}),
  }));
}

/**
 * 「撤回到输入框」在途：给这一条挂上（或摘掉）撤回中标记。
 *
 * 这一条已经不在队列里（等应答的这会儿被取走了）时原样返回——消费事件已经替它收了尾。
 */
export function markSteerWithdrawing(
  state: SteerQueueState,
  id: string,
  withdrawing: boolean,
): SteerQueueState {
  return updateItem(state, id, ({ withdrawing: _was, ...rest }) =>
    withdrawing ? { ...rest, withdrawing: true } : rest,
  );
}

/** 放回输入框的一份：文字按顺序、空一行分隔，图片按顺序接上。 */
export type SteerDraft = { text: string; images: ChatImageAttachment[] };

export function steerDraft(items: readonly QueuedItem[]): SteerDraft {
  return {
    text: items
      .map((q) => q.text)
      .filter(Boolean)
      .join("\n\n"),
    images: items.flatMap((q) => q.images ?? []),
  };
}

/**
 * 「撤回到输入框」得到对端确认：移除这一条，交回它的文字和图片。它已经不在队列里（等
 * 应答的这会儿被取走了）时 `draft` 为 null，不能再放回去。
 */
export function withdrawSteer(
  state: SteerQueueState,
  id: string,
): { queue: SteerQueueState; draft: SteerDraft | null } {
  const item = state.items.find((q) => q.id === id);
  if (!item) return { queue: state, draft: null };
  return { queue: dropSteers(state, [id]), draft: steerDraft([item]) };
}

/**
 * 一轮正常结束后，这一条是不是仍排着：等着下一轮的、没赶上这一轮的，宿主都会接着送，
 * 送达时自有消费事件把它清掉。摆成没送达会让用户领回去再发一遍。
 *
 * 还没等到回执的一条由那句应答定去向。宿主不分送达方式（没有 `mode` / `state`）时只能
 * 从「撤得掉」推断它还扣在宿主那边。
 */
function survivesTurn(q: QueuedItem): boolean {
  if (q.state) return true;
  return q.pending ? q.mode !== undefined : q.cancellable;
}

/**
 * 一轮结束：哪几条还排着，哪几条算没送达。`ok` 是这一轮有没有正常结束（出错、被停止
 * 都不算）；出错或被停止之后宿主不会替用户续跑，剩下的全部算没送达。
 *
 * 已送出、撤不回的也一样：引擎无法交代的那几条，宿主在轮末之前就已写进转录并注明、从队列
 * 里消费掉，剩下的是确知没读到的。引擎说已经没有了的（`taken`）不论怎么结束都离开队列、也
 * 不算没送达，因此 `undelivered` 为空时 `queue` 仍可能变了。
 */
export function settleSteerTurn(
  state: SteerQueueState,
  ok: boolean,
): { queue: SteerQueueState; undelivered: QueuedItem[] } {
  const open = state.items.filter((q) => !q.taken);
  if (!ok) return { queue: emptySteerQueue, undelivered: open };
  const items = open.filter(survivesTurn);
  return {
    queue:
      items.length === state.items.length && state.landing.length === 0
        ? state
        : { ...state, items, landing: [] },
    undelivered: open.filter((q) => !survivesTurn(q)),
  };
}

/** 一条会话运行中能用哪些送达方式。后端 `DeliveryProfile` 里这里用得到的几项。 */
export type SteerDeliveryProfile = {
  modes: readonly SteerDeliveryMode[];
  nowKeepsCommands: boolean;
  imagesMidTurn: boolean;
};

/** 没点名送达方式的一条用哪一种；运行中发不了消息时为 undefined。 */
const defaultSteerMode = (profile: SteerDeliveryProfile) =>
  (["insert", "after_turn"] as const).find((m) => profile.modes.includes(m));

/** 没点名送达方式的一条会怎么送：回执到达之前先这么显示。 */
export function expectedSteerMode(
  profile: SteerDeliveryProfile | null,
  message: { text: string; images?: readonly unknown[] },
): "insert" | "after_turn" {
  // 压缩命令自己占一轮，插不进去。
  if (message.text.trim() === `/${SLASH_COMPACT}`) return "after_turn";
  if (!profile) return "insert";
  return defaultSteerMode(profile) === "after_turn" ||
    (!!message.images?.length && !profile.imagesMidTurn)
    ? "after_turn"
    : "insert";
}

/** 执行端对一条排队消息的应答；没说的几格省略或是零值。 */
export type SteerResponse = {
  cancellable: boolean;
  mode?: string;
  state?: string;
  canSendNow?: boolean;
};

/**
 * 把应答整成回执，交给 `adoptSteerHandle` / `applySteerReceipt`。`requested` 是点名的方式，
 * 没点名就省略；`profile` 为 null = 不知道会话的能力，那几项特征不填。
 */
export function toSteerReceipt(
  response: SteerResponse,
  profile: SteerDeliveryProfile | null,
  item: { requested?: SteerDeliveryMode; hasImages: boolean },
): SteerReceipt {
  const mode = (response.mode || undefined) as SteerDeliveryMode | undefined;
  if (!mode) return { cancellable: response.cancellable };
  return {
    cancellable: response.cancellable,
    mode,
    state: (response.state || undefined) as SteerItemState | undefined,
    canSendNow: response.canSendNow ?? false,
    ...(profile
      ? steerDeliveryTraits(profile, {
          requested: item.requested ?? defaultSteerMode(profile) ?? mode,
          used: mode,
          hasImages: item.hasImages,
        })
      : {}),
  };
}

/**
 * 把会话的能力与一次应答对成这一条在排队条上的几项特征。`requested` 是点名的方式（没点名
 * 就是会话的默认方式），`used` 是回执说的实际方式。
 *
 * 要插入却没插成的（`/compact`、排在它后面的、引擎正在压缩）此刻改回插入也只会再被排到
 * 轮末，所以不给切换。
 */
export function steerDeliveryTraits(
  profile: SteerDeliveryProfile,
  item: {
    requested: SteerDeliveryMode;
    used: SteerDeliveryMode;
    hasImages: boolean;
  },
): Required<
  Pick<QueuedItem, "canSwitchMode" | "nowKeepsCommands" | "imagesBlockInsert">
> {
  const canInsert = profile.modes.includes("insert");
  const imagesBlockInsert =
    canInsert && item.hasImages && !profile.imagesMidTurn;
  const refused = item.requested === "insert" && item.used !== "insert";
  return {
    canSwitchMode:
      canInsert &&
      profile.modes.includes("after_turn") &&
      !imagesBlockInsert &&
      !refused,
    nowKeepsCommands: profile.nowKeepsCommands,
    imagesBlockInsert,
  };
}

/** 换了会话（或清空）：整份归零，已消费的记录也一并作废。 */
export function clearSteerQueue(_state: SteerQueueState): SteerQueueState {
  return emptySteerQueue;
}
