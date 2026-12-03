// 「在别处点新建引擎配置，去设置 › 引擎配置并直接打开新建编辑框」的请求。组织页引擎选择
// 弹层的「新建引擎配置」是发起方，引擎配置面板是接收方：请求只被读一次（consume），免得
// 之后每次打开引擎配置页都重开一个新建框。每次请求带一个新序号，面板据此认出「又来了一次」。

import { create } from "zustand";

import { openSettings } from "@/stores/settings-dialog-store";

type State = { pending: number | null };
type Actions = {
  request: () => void;
  /** 取走待处理的请求序号并清掉请求；没有请求时为 null。 */
  consume: () => number | null;
};

let seq = 0;

export const useEngineProfileCreateStore = create<State & Actions>(
  (set, get) => ({
    pending: null,
    request: () => set({ pending: ++seq }),
    consume: () => {
      const pending = get().pending;
      if (pending !== null) set({ pending: null });
      return pending;
    },
  }),
);

export function openEngineProfileCreate(): void {
  useEngineProfileCreateStore.getState().request();
  openSettings("engine-profile");
}
