// frontend/src/stores/session-index-filter-store.ts
//
// 会话列表的搜索词与状态筛选（仅内存，不持久化）。
// 从 SessionIndexPage 本地 state 提升到此，使命令面板等跨树入口可以直接设置筛选，
// 同时经 mountSessionIndexFilter 保持「离开 /chat 重置」的既有行为。
import { create } from "zustand";
import type { SessionFilterValue } from "@agentre-hub/agentre-ui";

/** 筛选 chips：单选。null = 全部（决策 8）。 */
export type StatusFilter = Exclude<SessionFilterValue, "all"> | null;

type Updater<T> = T | ((prev: T) => T);

type State = {
  query: string;
  statusFilter: StatusFilter;
};

type Actions = {
  setQuery: (next: Updater<string>) => void;
  setStatusFilter: (next: Updater<StatusFilter>) => void;
  reset: () => void;
  /** 测试隔离用，生产代码不该调。 */
  __reset: () => void;
};

let activeMounts = 0;
let revision = 0;

export const useSessionIndexFilterStore = create<State & Actions>((set) => ({
  query: "",
  statusFilter: null,
  setQuery: (next) => {
    revision += 1;
    set((state) => {
      const value = typeof next === "function" ? next(state.query) : next;
      return value === state.query ? state : { query: value };
    });
  },
  setStatusFilter: (next) => {
    revision += 1;
    set((state) => {
      const value =
        typeof next === "function" ? next(state.statusFilter) : next;
      return value === state.statusFilter ? state : { statusFilter: value };
    });
  },
  reset: () => {
    revision += 1;
    set((state) =>
      state.query === "" && state.statusFilter === null
        ? state
        : { query: "", statusFilter: null },
    );
  },
  __reset: () => {
    activeMounts = 0;
    revision = 0;
    set({ query: "", statusFilter: null });
  },
}));

/**
 * 绑定索引页挂载周期：离开 /chat 时重置搜索词与状态筛选；
 * StrictMode 下的同步 mount→cleanup→mount 不会误清空切页前刚写入的筛选。
 */
export function mountSessionIndexFilter(): () => void {
  activeMounts += 1;
  return () => {
    activeMounts = Math.max(0, activeMounts - 1);
    const revAtUnmount = revision;
    queueMicrotask(() => {
      if (activeMounts === 0 && revision === revAtUnmount) {
        useSessionIndexFilterStore.getState().reset();
      }
    });
  };
}
