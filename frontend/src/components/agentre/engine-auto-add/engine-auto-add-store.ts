import { create } from "zustand";

import type { AutoAddResult } from "@agentre-hub/agentre-ui";

/**
 * 启动时自动添加的结果，交给引擎配置页顶部的提示条。只活在内存里：重启后不再提。
 */
export const useEngineAutoAddStore = create<{
  result: AutoAddResult | null;
  dismiss: () => void;
}>((set) => ({
  result: null,
  dismiss: () => set({ result: null }),
}));
