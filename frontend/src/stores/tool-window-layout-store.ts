import {
  createToolWindowLayoutStore,
  useToolWindowLayoutStore,
  type SlotId,
  type ToolWindowLayoutState,
  type ToolWindowMode,
} from "@agentre-hub/agentre-ui";

import { getBrowserStorage } from "@/lib/platform";

export {
  DEFAULT_DIVIDER_RATIOS,
  DEFAULT_RIGHT_WIDTH,
  DIVIDER_LIMITS,
  MIN_FLOAT_SIZE,
  RIGHT_WIDTH_LIMITS,
  fitRightWidth,
  resolvePresentation,
  selectIsToolWindowShown,
  selectRegionState,
} from "@agentre-hub/agentre-ui";
export type { SlotId, ToolWindowRegion } from "@agentre-hub/agentre-ui";

/** 桌面端对话页自带的工具窗。顺序就是图标条同一组里的排列顺序。 */
export const TOOL_WINDOW_IDS = [
  "outline",
  "changes",
  "review",
  "webPreview",
  "directory",
  "relations",
  "sessionInfo",
  "terminal",
] as const;

export type ToolWindowId = (typeof TOOL_WINDOW_IDS)[number];

/** 默认槽位：网页预览放右上是因为它要高度；底部右默认为空。 */
export const DEFAULT_TOOL_WINDOW_SLOTS: Readonly<Record<ToolWindowId, SlotId>> =
  {
    outline: "rightTop",
    changes: "rightTop",
    review: "rightTop",
    webPreview: "rightTop",
    directory: "rightBottom",
    relations: "rightBottom",
    sessionInfo: "rightBottom",
    terminal: "bottomLeft",
  };

export const DEFAULT_TOOL_WINDOW_MODES: Readonly<
  Record<ToolWindowId, ToolWindowMode>
> = {
  outline: "pinned",
  changes: "pinned",
  review: "pinned",
  webPreview: "pinned",
  directory: "pinned",
  relations: "pinned",
  sessionInfo: "pinned",
  terminal: "pinned",
};

export const TOOL_WINDOW_LAYOUT_KEY = "tool-window-layout";

type SessionListFields = {
  /** 对话页左侧的会话列表是否收起（它只能收起 / 展开）。 */
  sessionListCollapsed: boolean;
};

type SessionListActions = { toggleSessionList: () => void };

const store = createToolWindowLayoutStore<
  SessionListFields,
  SessionListActions
>({
  storage: getBrowserStorage(),
  layoutKey: TOOL_WINDOW_LAYOUT_KEY,
  defaults: {
    windows: TOOL_WINDOW_IDS.map((id) => ({
      id,
      slot: DEFAULT_TOOL_WINDOW_SLOTS[id],
    })),
    // 右侧上下分屏；底部不开（终端一显示就会起 shell）。
    shown: { rightTop: "changes", rightBottom: "directory" },
  },
  host: {
    restore: (saved) => ({
      sessionListCollapsed: saved.sessionListCollapsed === true,
    }),
    actions: (setState) => ({
      toggleSessionList: () =>
        setState((s) => ({ sessionListCollapsed: !s.sessionListCollapsed })),
    }),
  },
});

type State = ToolWindowLayoutState & SessionListFields & SessionListActions;

/** 桌面端的工具窗布局与会话列表收起，存在同一个键里。组件外用 `.getState()`。 */
export const useToolWindowLayout = Object.assign(
  <T>(selector: (state: State) => T): T =>
    useToolWindowLayoutStore(store, selector),
  store,
);
