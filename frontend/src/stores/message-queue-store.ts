// 每条会话排队中与未发送的消息。状态怎么变归共享包的纯函数（agentre-ui 的 message-queue），
// 这里只按会话存放；队列以执行端发来的快照为准，本机会话由 ChatStreamsHost 与 useChatSession 写入，
// 对端会话由 peer-session-store 写入。

import {
  createMessageQueue,
  queuedReplies,
  queueView,
  type MessageQueueState,
  type MessageQueueStore,
  type SteerDraft,
  type SurfaceRepliesPort,
} from "@agentre-hub/agentre-ui";
import { create } from "zustand";

/** 本机会话用它的 id，对端会话用 `peerKeyOf`。 */
export type QueueKey = number | string;

type State = {
  queues: ReadonlyMap<QueueKey, MessageQueueState>;
  /**
   * 撤回、恢复交回来，还没放进输入框的内容。请求在途时标签页可能已经换走或关掉，先放在这里，
   * 由下一个显示这条会话的面板取走。
   */
  drafts: ReadonlyMap<QueueKey, SteerDraft>;
};

type Actions = {
  update: (
    key: QueueKey,
    fn: (state: MessageQueueState) => MessageQueueState,
  ) => void;
  /** 会话删掉了：两份都不要了。 */
  forget: (key: QueueKey) => void;
  returnDraft: (key: QueueKey, draft: SteerDraft) => void;
  takeDraft: (key: QueueKey) => SteerDraft | null;
  // 测试隔离用，生产代码不该调。
  __reset: () => void;
};

const EMPTY = createMessageQueue();

export const useMessageQueueStore = create<State & Actions>((set, get) => ({
  queues: new Map(),
  drafts: new Map(),

  update: (key, fn) =>
    set((state) => {
      const current = state.queues.get(key) ?? EMPTY;
      const next = fn(current);
      if (next === current) return state;
      return { queues: new Map(state.queues).set(key, next) };
    }),

  forget: (key) =>
    set((state) => ({
      queues: without(state.queues, key),
      drafts: without(state.drafts, key),
    })),

  returnDraft: (key, { text, images }) =>
    set((state) => {
      const waiting = state.drafts.get(key);
      return {
        drafts: new Map(state.drafts).set(key, {
          text: [waiting?.text, text].filter(Boolean).join("\n\n"),
          images: [...(waiting?.images ?? []), ...images],
        }),
      };
    }),

  takeDraft: (key) => {
    const draft = get().drafts.get(key);
    if (!draft) return null;
    set((state) => ({ drafts: without(state.drafts, key) }));
    return draft;
  },

  __reset: () => set({ queues: new Map(), drafts: new Map() }),
}));

function without<V>(
  map: ReadonlyMap<QueueKey, V>,
  key: QueueKey,
): ReadonlyMap<QueueKey, V> {
  if (!map.has(key)) return map;
  const next = new Map(map);
  next.delete(key);
  return next;
}

const queueOf = (key: QueueKey): MessageQueueState =>
  useMessageQueueStore.getState().queues.get(key) ?? EMPTY;

/** 一条会话的那一格，交给共享包的 `messageQueueActions`。 */
export const messageQueueStore = (key: QueueKey): MessageQueueStore => ({
  get: () => queueOf(key),
  update: (fn) => useMessageQueueStore.getState().update(key, fn),
});

/** 订阅一条会话的队列；别的会话变了不重渲染。 */
export const useMessageQueue = (key: QueueKey): MessageQueueState =>
  useMessageQueueStore((s) => s.queues.get(key) ?? EMPTY);

/** 此刻还排着的编号，不含未发送的。 */
export const queuedIdsOf = (key: QueueKey): string[] =>
  queueView(queueOf(key)).queued.map((item) => item.id);

/** 执行端已经不知道、要拿对话核对的消息，见共享包的 `settleMissing`。 */
export const hasMissingMessages = (state: MessageQueueState): boolean =>
  state.local.some((message) => message.phase === "missing");

/** 界面插件据此判断「是否已经回答过」。 */
export const queuedSurfaceReplies: NonNullable<SurfaceRepliesPort["queued"]> = {
  getSnapshot: (key) => queuedReplies(queueOf(key)),
  subscribe: (listener) => useMessageQueueStore.subscribe(listener),
};
