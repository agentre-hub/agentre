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
//   - chat-panel.tsx: 读 queuedBySession.get(sid) 渲染 QueuedMessagesBar。
//   - chat-panel/use-chat-actions.ts: 入队调 append；删除 / 撤回到输入框调 consume（按 id
//     过滤），撤回在途期间用 setWithdrawing 挂撤回中标记。
//   - chat-streams-store.finishStream: 调 settleTurn 暂存该 session 没送达的那些。
//   - chat-streams-store.consumeSteer: 调 consume（按 ids 过滤）消费掉被后端取走的条目。

import {
  clearSteerQueue,
  consumeSteers,
  emptySteerQueue,
  enqueueSettledSteer,
  markSteerWithdrawing,
  settleSteerTurn,
  type QueuedItem,
  type SteerQueueState,
  type SurfaceRepliesPort,
  type SurfaceReply,
} from "@agentre-hub/agentre-ui";
import { create } from "zustand";

// QueuedMessage 就是共享包里那一条：桌面端这一路在入队应答里就拿到了句柄
// （EnqueueResponse.queuedId/cancellable），所以永远是「已落定」的那一档。
export type QueuedMessage = QueuedItem;

// DroppedQueue 记录「回合收尾时还没被 AI 消费、原本会静默丢弃」的排队条目。
// sessionId 记录来源会话（横幅只贴在那条会话的输入框上）。
export type DroppedQueue = {
  sessionId: number;
  items: QueuedMessage[];
  at: number;
} | null;

type State = {
  queuedBySession: Map<number, SteerQueueState>;
  // 最近一次被「标记为丢弃」的排队条目（同一时刻最多一条）。null = 无。
  dropped: DroppedQueue;
};

type Actions = {
  append: (sessionId: number, msg: QueuedMessage) => void;
  // consume 移除指定 ids（不传则取出全部并清空），已经挪进 dropped 的也一并摘掉。
  // 返回从队列里移除的条目（供 doCancelQueued 使用）。
  consume: (sessionId: number, ids?: string[]) => QueuedMessage[];
  // clear 清空指定 session 的所有排队条目。
  clear: (sessionId: number) => void;
  // settleTurn 在回合收尾时把指定 session 没送达的排队条目挪进 dropped；哪几条算没
  // 送达由共享包的 settleSteerTurn 判（ok = 这一轮正常结束）。没有这样的条目时不动
  // dropped。
  settleTurn: (sessionId: number, ok: boolean) => void;
  // dismissDropped 丢弃 dropped 记录（用户选择「丢弃」）。
  dismissDropped: () => void;
  // setWithdrawing 给一条排队消息挂上 / 摘掉「撤回到输入框在途」标记。
  setWithdrawing: (sessionId: number, id: string, withdrawing: boolean) => void;
  // takeDroppedDraft 取走 dropped 条目的文字（按排队顺序、空行分隔）并清掉横幅，
  // 用户选择「恢复为草稿」时由输入框接住。不放回排队队列：这一轮已经结束，没人会来取。
  // 没有 dropped 时返回空串。
  takeDroppedDraft: () => string;
  // 测试隔离用，生产代码不该调。
  __reset: () => void;
};

/**
 * 从「未送达」里摘掉已经有了着落的条目（摘空了就收起横幅）。后端那一份可能稍后才被
 * AI 取走：这时还留在横幅上，恢复重发就成了两份。
 */
function withoutDropped(
  dropped: DroppedQueue,
  sessionId: number,
  ids: ReadonlySet<string>,
): DroppedQueue {
  if (!dropped || dropped.sessionId !== sessionId) return dropped;
  const items = dropped.items.filter((item) => !ids.has(item.id));
  if (items.length === dropped.items.length) return dropped;
  return items.length > 0 ? { ...dropped, items } : null;
}

/** 这条会话此刻的队列；没有就是空的那一份。 */
function queueOf(state: State, sessionId: number): SteerQueueState {
  return state.queuedBySession.get(sessionId) ?? emptySteerQueue;
}

/**
 * 写回一条会话的队列；空队列直接摘掉这一格（`has(sid)` 的语义因此不变）。
 *
 * 没有实际变化时交回**原来那张 Map**：订阅这张表的组件按引用判重渲染，每次都造
 * 一张新的会让「清一个根本没有队列的会话」也把整个 ChatPanel 重渲染一遍。
 */
function withQueue(
  state: State,
  sessionId: number,
  next: SteerQueueState,
): Map<number, SteerQueueState> {
  const current = state.queuedBySession.get(sessionId);
  if (next === current) return state.queuedBySession;
  if (next.items.length === 0 && current === undefined) {
    return state.queuedBySession;
  }
  const map = new Map(state.queuedBySession);
  if (next.items.length === 0) map.delete(sessionId);
  else map.set(sessionId, next);
  return map;
}

/**
 * 还没挂上队列就已被 AI 取走的句柄。入队应答要等后端把整个动作做完才回来（审阅的一次
 * 提交可能投递给好几个会话），消费事件会先到；晚到的 append 若照样挂上，这条就再也没人
 * 来摘，轮末还会被当成未送达。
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

export const useQueuedMessagesStore = create<State & Actions>((set, get) => ({
  queuedBySession: new Map(),
  dropped: null,

  append: (sessionId, msg) => {
    if (consumedBeforeAppend.delete(msg.id)) return;
    set((state) => ({
      queuedBySession: withQueue(
        state,
        sessionId,
        enqueueSettledSteer(queueOf(state, sessionId), msg),
      ),
    }));
  },

  consume: (sessionId, ids) => {
    const current = queueOf(get(), sessionId);
    if (ids === undefined) {
      // 全部取出并清空
      set((state) => ({
        queuedBySession: withQueue(
          state,
          sessionId,
          clearSteerQueue(queueOf(state, sessionId)),
        ),
      }));
      return current.items;
    }
    const idSet = new Set(ids);
    const removed = current.items.filter((m) => idSet.has(m.id));
    const known = new Set(
      [...current.items, ...(get().dropped?.items ?? [])].map((m) => m.id),
    );
    rememberConsumed(ids.filter((id) => !known.has(id)));
    set((state) => ({
      queuedBySession: withQueue(
        state,
        sessionId,
        consumeSteers(
          queueOf(state, sessionId),
          ids.map((id) => ({ queuedId: id })),
        ),
      ),
      dropped: withoutDropped(state.dropped, sessionId, idSet),
    }));
    return removed;
  },

  clear: (sessionId) =>
    set((state) => ({
      queuedBySession: withQueue(
        state,
        sessionId,
        clearSteerQueue(queueOf(state, sessionId)),
      ),
    })),

  settleTurn: (sessionId, ok) =>
    set((state) => {
      const { queue, undelivered } = settleSteerTurn(
        queueOf(state, sessionId),
        ok,
      );
      if (undelivered.length === 0) return state;
      return {
        queuedBySession: withQueue(state, sessionId, queue),
        dropped: { sessionId, items: undelivered, at: Date.now() },
      };
    }),

  dismissDropped: () => set({ dropped: null }),

  setWithdrawing: (sessionId, id, withdrawing) =>
    set((state) => {
      const current = queueOf(state, sessionId);
      const next = markSteerWithdrawing(current, id, withdrawing);
      if (next === current) return state;
      return { queuedBySession: withQueue(state, sessionId, next) };
    }),

  takeDroppedDraft: () => {
    const { dropped } = get();
    if (!dropped) return "";
    set({ dropped: null });
    return dropped.items.map((item) => item.text).join("\n\n");
  },

  __reset: () => {
    consumedBeforeAppend.clear();
    set({ queuedBySession: new Map(), dropped: null });
  },
}));

type QueuedReplies = {
  queue: SteerQueueState | undefined;
  dropped: DroppedQueue;
  replies: readonly SurfaceReply[];
};

const NO_REPLIES: readonly SurfaceReply[] = [];
const queuedReplies = new Map<number, QueuedReplies>();

/**
 * 还没进入对话的那几条里，回答界面插件的部分。没送达的也算：文字还在横幅上等用户处理，
 * 这时再发一次就成了两份。
 */
export const queuedSurfaceReplies: NonNullable<SurfaceRepliesPort["queued"]> = {
  getSnapshot(sessionId) {
    const state = useQueuedMessagesStore.getState();
    const queue = state.queuedBySession.get(sessionId);
    const dropped =
      state.dropped?.sessionId === sessionId ? state.dropped : null;
    if (!queue && !dropped) {
      queuedReplies.delete(sessionId);
      return NO_REPLIES;
    }
    const known = queuedReplies.get(sessionId);
    if (known && known.queue === queue && known.dropped === dropped) {
      return known.replies;
    }
    const replies = [
      ...(queue?.items ?? []),
      ...(dropped?.items ?? []),
    ].flatMap((item) => item.surfaceReply ?? []);
    queuedReplies.set(sessionId, { queue, dropped, replies });
    return replies;
  },
  subscribe: (listener) => useQueuedMessagesStore.subscribe(listener),
};
