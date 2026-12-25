import * as React from "react";

import {
  useToolWindowLayoutStore,
  type ToolWindowLayoutState,
  type ToolWindowLayoutStore,
} from "./layout-store";
import type { ToolWindowShortcuts } from "./types";

type ToolWindowLayoutContextValue = {
  store: ToolWindowLayoutStore;
  shortcuts?: ToolWindowShortcuts;
  /** 把焦点还给编辑区里的输入框。 */
  focusEditor: () => void;
  /** 窗口关掉后把焦点放回图标条上它的图标。 */
  focusStripButton: (id: string) => void;
};

export const ToolWindowLayoutContext =
  React.createContext<ToolWindowLayoutContextValue | null>(null);

export function useToolWindowLayoutContext(): ToolWindowLayoutContextValue {
  const value = React.useContext(ToolWindowLayoutContext);
  if (value === null) {
    throw new Error("tool window parts must render inside ToolWindowLayout");
  }
  return value;
}

/** 按选择器订阅所在骨架的布局。 */
export function useLayoutState<T>(
  selector: (state: ToolWindowLayoutState) => T,
): T {
  return useToolWindowLayoutStore(useToolWindowLayoutContext().store, selector);
}
