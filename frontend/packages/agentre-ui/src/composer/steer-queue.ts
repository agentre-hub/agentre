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

import type { SurfaceReply } from "../surfaces/history";

/** 队列里的一条。`id` 是撤回时递给对端的句柄。 */
export type QueuedItem = {
  id: string;
  text: string;
  /** 这条链路上撤不撤得掉（对端自报）。没落定的一律为假。 */
  cancellable: boolean;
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
   * 通用的「这个后端不支持撤回」。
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
};

export const emptySteerQueue: SteerQueueState = { items: [], consumed: [] };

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
  item: { id: string; text: string },
): SteerQueueState {
  return {
    ...state,
    items: [
      ...state.items,
      { id: item.id, text: item.text, cancellable: false, pending: true },
    ],
  };
}

/** 排进一条**入队时就拿到了句柄**的插话（桌面端走的是这条）。 */
export function enqueueSettledSteer(
  state: SteerQueueState,
  item: Pick<QueuedItem, "id" | "text" | "cancellable" | "surfaceReply">,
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
 *   - 否则落定，可撤销与否照对端说的填。
 */
export function adoptSteerHandle(
  state: SteerQueueState,
  localId: string,
  handle: { queuedId: string; cancellable: boolean },
): SteerQueueState {
  const index = state.items.findIndex((q) => q.id === localId && q.pending);
  if (index < 0) return state;
  if (state.consumed.includes(handle.queuedId)) {
    return {
      ...state,
      items: state.items.filter((_, i) => i !== index),
    };
  }
  const items = [...state.items];
  items[index] = {
    ...items[index],
    id: handle.queuedId,
    cancellable: handle.cancellable,
    pending: false,
  };
  return { ...state, items };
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
  for (const ref of consumed) {
    const id = ref.queuedId ?? "";
    if (id) {
      const index = items.findIndex((q) => !q.pending && q.id === id);
      if (index >= 0) {
        items = items.filter((_, i) => i !== index);
        continue;
      }
      seen = remember(seen, id);
    }
    const text = ref.text ?? "";
    if (!text) continue;
    const index = items.findIndex((q) => q.pending && q.text === text);
    if (index >= 0) items = items.filter((_, i) => i !== index);
  }
  return { items, consumed: seen };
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
  const index = state.items.findIndex((q) => q.id === id);
  if (index < 0) return state;
  const items = [...state.items];
  items[index] = { ...items[index], cancellable: false, note };
  return { ...state, items };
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
  const index = state.items.findIndex((q) => q.id === id);
  if (index < 0) return state;
  const items = [...state.items];
  const { withdrawing: _was, ...rest } = items[index];
  items[index] = withdrawing ? { ...rest, withdrawing: true } : rest;
  return { ...state, items };
}

/**
 * 一轮结束：哪几条还排着，哪几条算没送达。`ok` 是这一轮有没有正常结束（出错、被停止
 * 都不算）。
 *
 * 「撤得掉」就是「还扣在宿主那边」：一轮正常结束时宿主会按批接着送（压缩命令单独占
 * 一轮，排在它后面的等它压完），所以它们仍排着，摆成没送达会让用户领回去再发一遍。
 * 撤不掉的已经交给 CLI，这一轮没消费就没有人会再送。
 *
 * 出错或被停止之后宿主不会替用户续跑，全部算没送达。
 */
export function settleSteerTurn(
  state: SteerQueueState,
  ok: boolean,
): { queue: SteerQueueState; undelivered: QueuedItem[] } {
  if (!ok) return { queue: emptySteerQueue, undelivered: state.items };
  const undelivered = state.items.filter((q) => !q.cancellable);
  if (undelivered.length === 0) return { queue: state, undelivered };
  return {
    queue: { ...state, items: state.items.filter((q) => q.cancellable) },
    undelivered,
  };
}

/** 换了会话（或清空）：整份归零，已消费的记录也一并作废。 */
export function clearSteerQueue(_state: SteerQueueState): SteerQueueState {
  return emptySteerQueue;
}
