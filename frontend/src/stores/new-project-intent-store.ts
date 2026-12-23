import { create } from "zustand";
import { subscribeWithSelector } from "zustand/middleware";

/**
 * 「打开新建项目弹窗」这条树外一次性意图：命令面板发出，会话索引页的
 * `useIndexDialogs` 消费（含晚挂载的懒加载场景）。
 *
 * 与 `new-agent-intent-store` 同口径：`revision` 只在 request 时递增，
 * `consume` 清掉 pending 不惊动订阅方，保证每次意图至多消费一次。
 */
type NewProjectIntentState = {
  pending: boolean;
  /** 每次 request +1；consume 不动它。 */
  revision: number;
  request: () => void;
  /** 消费这条意图；返回 false 表示当前没有待消费的意图。 */
  consume: () => boolean;
};

export const useNewProjectIntentStore = create<NewProjectIntentState>()(
  subscribeWithSelector((set, get) => ({
    pending: false,
    revision: 0,
    request: () =>
      set((state) => ({ pending: true, revision: state.revision + 1 })),
    consume: () => {
      if (!get().pending) return false;
      set({ pending: false });
      return true;
    },
  })),
);
