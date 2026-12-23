// frontend/src/stores/session-locate-store.ts
//
// 会话列表「在列表中定位」的瞬时请求信号（不持久化）。
// 显式触发（⇧⌘E / 命令面板）传 clearFilters=true，允许展开收起的列表并清除挡路的搜索词/筛选；
// 被动触发（⌘P 选中 / ⇧⌘A 下一个待处理）传 clearFilters=false，不强开收起的列表、不改筛选。
// 每次请求带自增 id，对同一会话重复定位也能重新触发滚动与高亮。
import { create } from "zustand";

export type LocateSessionOptions = {
  clearFilters: boolean;
};

export type LocateSessionRequest = {
  id: number;
  sessionId: number;
  clearFilters: boolean;
};

type State = {
  request: LocateSessionRequest | null;
};

type Actions = {
  requestLocate: (sessionId: number, options: LocateSessionOptions) => void;
  consume: (requestId: number) => void;
  /** 测试隔离用，生产代码不该调。 */
  __reset: () => void;
};

let nextRequestId = 0;

export const useSessionLocateStore = create<State & Actions>((set) => ({
  request: null,
  requestLocate: (sessionId, options) => {
    if (!Number.isFinite(sessionId) || sessionId <= 0) return;
    set({
      request: {
        id: ++nextRequestId,
        sessionId,
        clearFilters: options.clearFilters,
      },
    });
  },
  consume: (requestId) =>
    set((state) =>
      state.request?.id === requestId ? { request: null } : state,
    ),
  __reset: () => {
    nextRequestId = 0;
    set({ request: null });
  },
}));

export function requestLocateSession(
  sessionId: number,
  options: LocateSessionOptions,
): void {
  useSessionLocateStore.getState().requestLocate(sessionId, options);
}
