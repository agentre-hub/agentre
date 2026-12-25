// frontend/src/stores/queued-messages-store.ts
//
// queued-messages-store 是「当前 turn 进行中排队消息」的独立 store。
// 与 chat-streams-store 解耦，职责单一：持有 append / consume / clear 操作。
//
// 状态迁移本身不在这里：入队 / 消费 / 撤回都归共享包的 steer-queue 纯归约
// （`@agentre-hub/agentre-ui`），浏览器控制台用的是同一份。这个 store 只负责
// 「按 sessionId 存」与「被丢弃的那一份放哪儿」这两件宿主自己的事。
//
// 消费方：
//   - chat-panel.tsx / peer-panel.tsx: 读这条会话的两份渲染 QueuedMessagesBar。
//   - steer-queue-actions.ts: 入队、撤回、改送达方式、处置未送达的，两种面板共用。
//   - chat-streams-store: 一轮结束调 settleTurn，steer_consumed 调 consume。
//   - peer-session-store: 对端会话上的同两件事。

import {
  adoptSteerHandle,
  applySteerReceipt,
  clearSteerQueue,
  consumeSteers,
  dropSteers,
  emptySteerQueue,
  enqueueSettledSteer,
  enqueueSteer,
  landSteerReplies,
  markSteerChanging,
  markSteerTaken,
  markSteerWithdrawing,
  settleSteerTurn,
  steerDraft,
  steerSurfaceReplies,
  type QueuedItem,
  type SteerDraft,
  type SteerQueueState,
  type SurfaceRepliesPort,
  type SurfaceReply,
  type SteerReceipt,
} from "@agentre-hub/agentre-ui";
import { create } from "zustand";

export type QueuedMessage = QueuedItem;

/** 队列按会话存：本机会话用它的 id，Peer Tab 用 peerKeyOf。 */
export type QueueKey = number | string;

type State = {
  queuedBySession: Map<QueueKey, SteerQueueState>;
  /** 一轮没正常结束时还没送达、等用户处置的那些；摘空的会话不留空格子。 */
  droppedBySession: Map<QueueKey, QueuedMessage[]>;
};

type Actions = {
  // enqueue 排进刚提交、还没拿到引擎回执的一条；adopt 在回执到时把它换成引擎认的编号。
  enqueue: (
    key: QueueKey,
    item: Pick<QueuedItem, "id" | "text" | "mode" | "images" | "surfaceReply">,
  ) => void;
  adopt: (
    key: QueueKey,
    localId: string,
    handle: { queuedId: string } & SteerReceipt,
  ) => void;
  // append 排进一条已经有回执的（审阅的提交在别处投递，回来时已经排上了）。
  append: (key: QueueKey, msg: QueuedMessage) => void;
  // remove 摘掉没发出去的一条。
  remove: (key: QueueKey, id: string) => void;
  // withdraw 移除撤回成功的几条。
  withdraw: (key: QueueKey, ids: string[]) => void;
  // consume 移除被 AI 取走的 ids（不传则取出全部并清空），已经挪进未送达的也一并摘掉。
  // 返回从队列里移除的条目。
  consume: (key: QueueKey, ids?: string[]) => QueuedMessage[];
  // clear 清空指定会话的两份。
  clear: (key: QueueKey) => void;
  // settleTurn 在回合收尾时按共享包的 settleSteerTurn 定去向（ok = 这一轮正常结束），
  // 没送达的接在这条会话已有的未送达后面。
  settleTurn: (key: QueueKey, ok: boolean) => void;
  // undeliver 把一条直接挪进未送达。
  undeliver: (key: QueueKey, id: string) => void;
  // takeDropped 取走未送达里的这几条，交回它们的文字和图片。
  takeDropped: (key: QueueKey, ids: string[]) => SteerDraft;
  setWithdrawing: (key: QueueKey, id: string, withdrawing: boolean) => void;
  setChanging: (
    key: QueueKey,
    id: string,
    changing: "mode" | "now" | null,
  ) => void;
  applyReceipt: (key: QueueKey, id: string, receipt: SteerReceipt) => void;
  markTaken: (key: QueueKey, id: string) => void;
  // 测试隔离用，生产代码不该调。
  __reset: () => void;
};

/** 换掉一条会话的未送达；没变就交回原来那张 Map，理由同 withQueue。 */
function withDropped(
  state: State,
  key: QueueKey,
  update: (items: QueuedMessage[]) => QueuedMessage[],
): State["droppedBySession"] {
  const current = state.droppedBySession.get(key) ?? [];
  const next = update(current);
  if (
    next.length === current.length &&
    next.every((item, i) => item === current[i])
  ) {
    return state.droppedBySession;
  }
  const map = new Map(state.droppedBySession);
  if (next.length === 0) map.delete(key);
  else map.set(key, next);
  return map;
}

/** 这条会话此刻的队列；没有就是空的那一份。 */
function queueOf(state: State, key: QueueKey): SteerQueueState {
  return state.queuedBySession.get(key) ?? emptySteerQueue;
}

/**
 * 写回一条会话的队列；空队列直接摘掉这一格（`has(sid)` 的语义因此不变）。
 *
 * 没有实际变化时交回**原来那张 Map**：订阅这张表的组件按引用判重渲染，每次都造
 * 一张新的会让「清一个根本没有队列的会话」也把整个 ChatPanel 重渲染一遍。
 */
function withQueue(
  state: State,
  key: QueueKey,
  next: SteerQueueState,
): Map<QueueKey, SteerQueueState> {
  const current = state.queuedBySession.get(key);
  if (next === current) return state.queuedBySession;
  const empty = next.items.length === 0 && next.landing.length === 0;
  if (empty && current === undefined) {
    return state.queuedBySession;
  }
  const map = new Map(state.queuedBySession);
  if (empty) map.delete(key);
  else map.set(key, next);
  return map;
}

/**
 * 还没挂上队列就已被 AI 取走的句柄。入队应答要等后端把整个动作做完才回来（审阅的一次
 * 提交可能投递给好几个会话），消费事件会先到；晚到的 append 若照样挂上，这条就再也没人
 * 来摘，轮末还会被当成未送达。adopt 同理：这一轮可能已经收尾，共享归约里的那份记录没了。
 */
const consumedBeforeAppend = new Set<string>();
const MAX_CONSUMED_BEFORE_APPEND = 200;

function rememberConsumed(ids: Iterable<string>): void {
  for (const id of ids) consumedBeforeAppend.add(id);
  for (const id of consumedBeforeAppend) {
    if (consumedBeforeAppend.size <= MAX_CONSUMED_BEFORE_APPEND) break;
    consumedBeforeAppend.delete(id);
  }
}

export const useQueuedMessagesStore = create<State & Actions>((set, get) => {
  const update = (
    key: QueueKey,
    fn: (queue: SteerQueueState) => SteerQueueState,
  ) =>
    set((state) => {
      const current = queueOf(state, key);
      const next = fn(current);
      if (next === current) return state;
      return { queuedBySession: withQueue(state, key, next) };
    });

  /** 已经离开、却还没挂上来的那几条：记下编号，晚到的 append 不再挂上。 */
  const noteUnknown = (key: QueueKey, ids: string[]) => {
    const known = new Set(
      [
        ...queueOf(get(), key).items,
        ...(get().droppedBySession.get(key) ?? []),
      ].map((m) => m.id),
    );
    rememberConsumed(ids.filter((id) => !known.has(id)));
  };

  return {
    queuedBySession: new Map(),
    droppedBySession: new Map(),

    enqueue: (key, item) => update(key, (queue) => enqueueSteer(queue, item)),

    adopt: (key, localId, handle) => {
      if (consumedBeforeAppend.delete(handle.queuedId)) {
        get().remove(key, localId);
        return;
      }
      const { queuedId, ...receipt } = handle;
      set((state) => ({
        queuedBySession: withQueue(
          state,
          key,
          adoptSteerHandle(queueOf(state, key), localId, handle),
        ),
        droppedBySession: withDropped(state, key, (items) =>
          items.map((item) =>
            item.id === localId && item.pending
              ? { ...item, ...receipt, id: queuedId, pending: false }
              : item,
          ),
        ),
      }));
    },

    append: (key, msg) => {
      if (consumedBeforeAppend.delete(msg.id)) return;
      update(key, (queue) => enqueueSettledSteer(queue, msg));
    },

    remove: (key, id) =>
      set((state) => ({
        queuedBySession: withQueue(
          state,
          key,
          dropSteers(queueOf(state, key), [id]),
        ),
        droppedBySession: withDropped(state, key, (items) =>
          items.filter((item) => item.id !== id),
        ),
      })),

    withdraw: (key, ids) => {
      noteUnknown(key, ids);
      const idSet = new Set(ids);
      set((state) => ({
        queuedBySession: withQueue(
          state,
          key,
          dropSteers(queueOf(state, key), ids),
        ),
        droppedBySession: withDropped(state, key, (items) =>
          items.filter((item) => !idSet.has(item.id)),
        ),
      }));
    },

    consume: (key, ids) => {
      const current = queueOf(get(), key);
      if (ids === undefined) {
        // 全部取出并清空
        update(key, clearSteerQueue);
        return current.items;
      }
      const idSet = new Set(ids);
      const removed = current.items.filter((m) => idSet.has(m.id));
      noteUnknown(key, ids);
      set((state) => ({
        queuedBySession: withQueue(
          state,
          key,
          landSteerReplies(
            consumeSteers(
              queueOf(state, key),
              ids.map((id) => ({ queuedId: id })),
            ),
            (state.droppedBySession.get(key) ?? []).filter((item) =>
              idSet.has(item.id),
            ),
          ),
        ),
        // 已经挪进未送达的也可能稍后才被 AI 取走：还留在横幅上，恢复重发就成了两份。
        droppedBySession: withDropped(state, key, (items) =>
          items.filter((item) => !idSet.has(item.id)),
        ),
      }));
      return removed;
    },

    clear: (key) =>
      set((state) => ({
        queuedBySession: withQueue(
          state,
          key,
          clearSteerQueue(queueOf(state, key)),
        ),
        droppedBySession: withDropped(state, key, () => []),
      })),

    settleTurn: (key, ok) =>
      set((state) => {
        const { queue, undelivered } = settleSteerTurn(queueOf(state, key), ok);
        return {
          queuedBySession: withQueue(state, key, queue),
          droppedBySession: withDropped(state, key, (items) => [
            ...items,
            ...undelivered,
          ]),
        };
      }),

    undeliver: (key, id) =>
      set((state) => {
        const queue = queueOf(state, key);
        return {
          queuedBySession: withQueue(state, key, dropSteers(queue, [id])),
          droppedBySession: withDropped(state, key, (items) => [
            ...items,
            ...queue.items.filter((item) => item.id === id),
          ]),
        };
      }),

    takeDropped: (key, ids) => {
      const idSet = new Set(ids);
      const taken = (get().droppedBySession.get(key) ?? []).filter((item) =>
        idSet.has(item.id),
      );
      set((state) => ({
        droppedBySession: withDropped(state, key, (items) =>
          items.filter((item) => !idSet.has(item.id)),
        ),
      }));
      return steerDraft(taken);
    },

    setWithdrawing: (key, id, withdrawing) =>
      update(key, (queue) => markSteerWithdrawing(queue, id, withdrawing)),

    setChanging: (key, id, changing) =>
      update(key, (queue) => markSteerChanging(queue, id, changing)),

    applyReceipt: (key, id, receipt) =>
      update(key, (queue) => applySteerReceipt(queue, id, receipt)),

    markTaken: (key, id) => update(key, (queue) => markSteerTaken(queue, id)),

    __reset: () => {
      consumedBeforeAppend.clear();
      set({ queuedBySession: new Map(), droppedBySession: new Map() });
    },
  };
});

type QueuedReplies = {
  queue: SteerQueueState | undefined;
  dropped: QueuedMessage[] | undefined;
  replies: readonly SurfaceReply[];
};

const NO_REPLIES: readonly SurfaceReply[] = [];
const queuedReplies = new Map<QueueKey, QueuedReplies>();

/** 见共享包的 `steerSurfaceReplies`；队列没变就交回同一份，供订阅者按引用比较。 */
export function queuedRepliesOf(key: QueueKey): readonly SurfaceReply[] {
  const { queuedBySession, droppedBySession } =
    useQueuedMessagesStore.getState();
  const queue = queuedBySession.get(key);
  const dropped = droppedBySession.get(key);
  if (!queue && !dropped) {
    queuedReplies.delete(key);
    return NO_REPLIES;
  }
  const known = queuedReplies.get(key);
  if (known && known.queue === queue && known.dropped === dropped) {
    return known.replies;
  }
  const replies = steerSurfaceReplies(queue ?? emptySteerQueue, dropped ?? []);
  queuedReplies.set(key, { queue, dropped, replies });
  return replies;
}

/** 本机会话的那一份。 */
export const queuedSurfaceReplies: NonNullable<SurfaceRepliesPort["queued"]> = {
  getSnapshot: queuedRepliesOf,
  subscribe: (listener) => useQueuedMessagesStore.subscribe(listener),
};
