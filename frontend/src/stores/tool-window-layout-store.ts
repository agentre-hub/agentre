import { create } from "zustand";
import { persist } from "zustand/middleware";

/**
 * 对话页的七个工具窗（spec 决策 2）。顺序就是图标条同一组里的排列顺序。
 * 布局 store 认识全部七个；还没有实现的工具窗只是图标条上不出现，布局照常记着它。
 */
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

/** 四个槽位：右上、右下、底部左、底部右（spec「槽位与默认」）。 */
export const SLOT_IDS = [
  "rightTop",
  "rightBottom",
  "bottomLeft",
  "bottomRight",
] as const;

export type SlotId = (typeof SLOT_IDS)[number];

/** 标题栏区域开关作用的两个区域（2026-11-27 spec 决策 7）。 */
export type ToolWindowRegion = "right" | "bottom";

/** 每个区域的槽位，按图标条里分组的先后排列。 */
const REGION_SLOTS: Readonly<Record<ToolWindowRegion, readonly SlotId[]>> = {
  right: ["rightTop", "rightBottom"],
  bottom: ["bottomLeft", "bottomRight"],
};

/** 默认槽位（spec 决策 6）：网页预览放右上是因为它要高度；底部右默认为空。 */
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

/**
 * 全新安装与「恢复默认布局」显示什么：右侧上下分屏，右上「变更」、右下「目录」；
 * 底部不开（终端一显示就会起 shell）。
 */
const DEFAULT_SHOWN: Readonly<Record<SlotId, ToolWindowId | null>> = {
  rightTop: "changes",
  rightBottom: "directory",
  bottomLeft: null,
  bottomRight: null,
};

const EMPTY_SHOWN: Readonly<Record<SlotId, ToolWindowId | null>> = {
  rightTop: null,
  rightBottom: null,
  bottomLeft: null,
  bottomRight: null,
};

/**
 * 三种视图模式（spec「视图模式」）：停靠·固定、停靠·失焦自动收起、浮动（只在主
 * 窗口内浮动，决策 11）。
 */
export const TOOL_WINDOW_MODES = ["pinned", "autoHide", "float"] as const;

export type ToolWindowMode = (typeof TOOL_WINDOW_MODES)[number];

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

/** 浮动窗相对工具窗区域左上角的位置与大小（px）。 */
export type FloatRect = { x: number; y: number; width: number; height: number };

export const MIN_FLOAT_SIZE = { width: 220, height: 140 } as const;

/**
 * 按比例的三条分隔条：编辑区 / 底部（bottom = 底部行占的高度比例）、右上 / 右下
 * （rightSplit = 右上占右侧列的比例）、底部左 | 底部右（bottomSplit = 底部左占底部行
 * 的比例）。
 */
export const RATIO_DIVIDER_IDS = [
  "bottom",
  "rightSplit",
  "bottomSplit",
] as const;

export type RatioDividerId = (typeof RATIO_DIVIDER_IDS)[number];

/** 四条可拖的分隔条：编辑区 | 右侧（right）调的是像素列宽，其余三条调比例。 */
export type DividerId = "right" | RatioDividerId;

export const DEFAULT_DIVIDER_RATIOS: Readonly<Record<RatioDividerId, number>> =
  {
    bottom: 0.32,
    rightSplit: 0.5,
    bottomSplit: 0.5,
  };

export const DIVIDER_LIMITS: Readonly<
  Record<RatioDividerId, { min: number; max: number }>
> = {
  bottom: { min: 0.12, max: 0.75 },
  rightSplit: { min: 0.15, max: 0.85 },
  bottomSplit: { min: 0.15, max: 0.85 },
};

/** 右侧列的默认宽度与上下限（px）。 */
export const DEFAULT_RIGHT_WIDTH = 300;

export const RIGHT_WIDTH_LIMITS = { min: 220, max: 1600 } as const;

/** 右侧列停靠时给对话（编辑区）留的最小宽度（px）。 */
export const MIN_EDITOR_WIDTH = 360;

/**
 * 保存的列宽在宽 areaWidth 的工具窗区域（不含图标条）里实际画多宽：放不下时先让
 * 右侧列变窄、保住对话的最小宽度，右侧列最窄到自己的下限。保存的值不变，窗口变宽
 * 后照旧恢复。还没布局（宽 0）时按保存的宽度。
 */
export function fitRightWidth(width: number, areaWidth: number): number {
  if (areaWidth <= 0) return width;
  return Math.max(
    RIGHT_WIDTH_LIMITS.min,
    Math.min(width, areaWidth - MIN_EDITOR_WIDTH),
  );
}

/**
 * 一个工具窗怎么呈现，只看用户选的模式、与窗口宽度无关：停靠·固定在任何宽度下
 * 都停靠且不收起（2026-11-28 去掉了窄窗口改浮动的规则）。
 */
export function resolvePresentation(mode: ToolWindowMode): {
  floating: boolean;
  autoHide: boolean;
} {
  return { floating: mode === "float", autoHide: mode === "autoHide" };
}

export const TOOL_WINDOW_LAYOUT_KEY = "tool-window-layout";

/**
 * 布局全局一份，只有右侧两个槽位例外：没有项目的对话（没有仓库、目录通常是空的）另有
 * 自己的一份，默认收起，用户在那里打开过什么就记着什么。
 */
export type ToolWindowScope = "project" | "free";

type RightSlotId = "rightTop" | "rightBottom";

/** 随 scope 换的那部分：右侧两个槽位的显示，与右侧区域开关的记录。 */
type RightSide = {
  shown: Record<RightSlotId, ToolWindowId | null>;
  regionMemory: Record<RightSlotId, ToolWindowId | null>;
};

type PersistedLayout = {
  /** 每个工具窗住在哪个槽位。 */
  slotOf: Record<ToolWindowId, SlotId>;
  /** 每个槽位此刻显示的工具窗；一个槽位同一时刻最多显示一个。 */
  shown: Record<SlotId, ToolWindowId | null>;
  /** 每个工具窗的视图模式。 */
  mode: Record<ToolWindowId, ToolWindowMode>;
  /** 浮动窗被拖过 / 改过大小后的位置与大小；没有的用默认位置。 */
  floatRect: Partial<Record<ToolWindowId, FloatRect>>;
  /** 三条按比例的分隔条。 */
  ratios: Record<RatioDividerId, number>;
  /** 右侧列的宽度（px）；放不下时实际画多宽见 fitRightWidth。 */
  rightWidth: number;
  /** 对话页左侧的会话列表是否收起（spec 决策 8：它只能收起 / 展开）。 */
  sessionListCollapsed: boolean;
  /**
   * 专注（⇧⌘\）进入前的显示状态；null = 不在专注。随布局一起保存：在专注里重启，
   * 再按一次仍恢复进入专注之前的显示（spec「专注」+「持久化与升级」）。打开任一工具窗
   * 即退出专注（丢掉它）。
   */
  focusSnapshot: Record<SlotId, ToolWindowId | null> | null;
  /**
   * 区域开关隐藏一个区域前，该区域各槽位显示着的工具窗（2026-11-27 spec 决策 7）；
   * 再次显示这个区域时恢复它们。随布局一起保存，恢复默认布局时清空。
   */
  regionMemory: Record<SlotId, ToolWindowId | null>;
  /**
   * 没有项目的对话的右侧。其余字段在存盘时一律是有项目的对话那一份，所以旧版本写的
   * 布局、旧版本来读都照旧。
   */
  freeRight: RightSide;
};

type ToolWindowLayoutState = Omit<PersistedLayout, "freeRight"> & {
  /** 眼前的对话属于哪一边；`shown` / `regionMemory` / `focusSnapshot` 就是那一边的。 */
  scope: ToolWindowScope;
  /** 另一边的右侧，切过去时换回来。 */
  parkedRight: RightSide;
  setScope: (scope: ToolWindowScope) => void;
  /**
   * 刚被图标条点开、等着拿焦点的工具窗。瞬时信号、不持久化：工具窗挂上后自己
   * 把焦点拿走并调用 clearFocusRequest。
   */
  focusRequest: ToolWindowId | null;
  /**
   * 此刻挂着的图标条数（对话页挂一条；新建会话提示页与其它页面没有）。瞬时、不持久化。
   * 工具窗快捷键「行为与点击图标相同」：没有图标可点的页面上，它们不改写保存的布局。
   */
  stripMounts: number;
  /** 图标条挂上时调用；返回卸下时调用的函数。 */
  mountStrip: () => () => void;
  /** 被最大化的工具窗（⇧⌘'）；瞬时、不持久化。 */
  maximized: ToolWindowId | null;
  /** 图标条点击：未显示 → 显示（替换同槽位的那个）并请求焦点；已显示 → 隐藏。 */
  toggle: (id: ToolWindowId) => void;
  /** 显示（替换同槽位当前的工具窗），不抢焦点。 */
  show: (id: ToolWindowId) => void;
  /** 隐藏；它本来就没显示时什么都不做。 */
  hide: (id: ToolWindowId) => void;
  clearFocusRequest: () => void;
  setMode: (id: ToolWindowId, mode: ToolWindowMode) => void;
  /** 移到另一个槽位并显示（替换那里当前的工具窗）、请求焦点；移回原槽位不变。 */
  moveTo: (id: ToolWindowId, slot: SlotId) => void;
  setFloatRect: (id: ToolWindowId, rect: FloatRect) => void;
  /** 设分隔比例；超出这条分隔条的上下限时收在边界上。 */
  setRatio: (divider: RatioDividerId, ratio: number) => void;
  /** 设右侧列宽（px）；超出上下限时收在边界上。 */
  setRightWidth: (width: number) => void;
  /** 专注：隐藏全部工具窗；再来一次恢复之前的显示。 */
  toggleFocusMode: () => void;
  /** 最大化 / 还原一个正在显示的工具窗。 */
  toggleMaximize: (id: ToolWindowId) => void;
  /** 让一个正在显示的工具窗拿焦点（换了呈现位置、被重新挂载之后）。 */
  requestFocus: (id: ToolWindowId) => void;
  /**
   * 恢复默认布局：槽位、显示、模式、比例、浮动位置，并清空区域开关的记录；会话列表
   * 收起状态不在其中。
   */
  restoreDefaults: () => void;
  toggleSessionList: () => void;
  /**
   * 标题栏区域开关（2026-11-27 spec 决策 7–8）：区域读为显示 → 记住各槽位的窗口后
   * 全部隐藏；否则 → 恢复记住的、没有就取图标条顺序里的第一个，效果与在图标条上
   * 打开它们相同。区域里没有工具窗时什么都不做。
   */
  toggleRegion: (region: ToolWindowRegion) => void;
};

const TOOL_WINDOW_ID_SET: ReadonlySet<string> = new Set(TOOL_WINDOW_IDS);
const SLOT_ID_SET: ReadonlySet<string> = new Set(SLOT_IDS);

function isToolWindowId(v: unknown): v is ToolWindowId {
  return typeof v === "string" && TOOL_WINDOW_ID_SET.has(v);
}

function isSlotId(v: unknown): v is SlotId {
  return typeof v === "string" && SLOT_ID_SET.has(v);
}

function asRecord(v: unknown): Record<string, unknown> {
  return v !== null && typeof v === "object" && !Array.isArray(v)
    ? (v as Record<string, unknown>)
    : {};
}

/**
 * 读回的布局逐项过一遍：每个工具窗的槽位、每个槽位的显示值各自独立回落到默认，
 * 一项坏了不连累其它项（spec「持久化与升级」）。槽位显示的工具窗必须真的住在
 * 这个槽位——对不上时这个槽位不显示，而不是凭空把它挪过来。
 */
function sanitizeLayout(raw: unknown): PersistedLayout {
  const saved = asRecord(raw);
  const savedSlotOf = asRecord(saved.slotOf);
  const slotOf = {} as Record<ToolWindowId, SlotId>;
  for (const id of TOOL_WINDOW_IDS) {
    const v = savedSlotOf[id];
    slotOf[id] = isSlotId(v) ? v : DEFAULT_TOOL_WINDOW_SLOTS[id];
  }
  const shown = sanitizeShown(saved.shown, slotOf, DEFAULT_SHOWN);
  // 专注快照：整份不是对象 → 不在专注；逐槽位非法 → 那个槽位不显示。
  const focusSnapshot =
    saved.focusSnapshot !== null &&
    typeof saved.focusSnapshot === "object" &&
    !Array.isArray(saved.focusSnapshot)
      ? sanitizeShown(saved.focusSnapshot, slotOf, EMPTY_SHOWN)
      : null;
  const regionMemory = sanitizeShown(saved.regionMemory, slotOf, EMPTY_SHOWN);
  const savedFreeRight = asRecord(saved.freeRight);
  const freeRight: RightSide = {
    shown: pickRight(sanitizeShown(savedFreeRight.shown, slotOf, EMPTY_SHOWN)),
    regionMemory: pickRight(
      sanitizeShown(savedFreeRight.regionMemory, slotOf, EMPTY_SHOWN),
    ),
  };
  const savedMode = asRecord(saved.mode);
  const mode = {} as Record<ToolWindowId, ToolWindowMode>;
  for (const id of TOOL_WINDOW_IDS) {
    const v = savedMode[id];
    mode[id] = isMode(v) ? v : DEFAULT_TOOL_WINDOW_MODES[id];
  }
  const savedRects = asRecord(saved.floatRect);
  const floatRect: Partial<Record<ToolWindowId, FloatRect>> = {};
  for (const id of TOOL_WINDOW_IDS) {
    const rect = parseFloatRect(savedRects[id]);
    if (rect !== null) floatRect[id] = rect;
  }
  const savedRatios = asRecord(saved.ratios);
  const ratios = {} as Record<RatioDividerId, number>;
  for (const d of RATIO_DIVIDER_IDS) {
    const v = savedRatios[d];
    const { min, max } = DIVIDER_LIMITS[d];
    ratios[d] =
      typeof v === "number" && v >= min && v <= max
        ? v
        : DEFAULT_DIVIDER_RATIOS[d];
  }
  const rightWidth =
    isFiniteNumber(saved.rightWidth) &&
    saved.rightWidth >= RIGHT_WIDTH_LIMITS.min &&
    saved.rightWidth <= RIGHT_WIDTH_LIMITS.max
      ? saved.rightWidth
      : DEFAULT_RIGHT_WIDTH;
  const sessionListCollapsed =
    typeof saved.sessionListCollapsed === "boolean"
      ? saved.sessionListCollapsed
      : false;
  return {
    slotOf,
    shown,
    mode,
    floatRect,
    ratios,
    rightWidth,
    sessionListCollapsed,
    focusSnapshot,
    regionMemory,
    freeRight,
  };
}

function pickRight<T>(slots: Record<SlotId, T>): Record<RightSlotId, T> {
  return { rightTop: slots.rightTop, rightBottom: slots.rightBottom };
}

function emptyRight(): RightSide {
  return {
    shown: pickRight(EMPTY_SHOWN),
    regionMemory: pickRight(EMPTY_SHOWN),
  };
}

type ScopedParts = Pick<
  ToolWindowLayoutState,
  "shown" | "regionMemory" | "focusSnapshot"
>;

/** 眼前这一边的右侧。专注中显示着的都收着，记下的是专注之前的。 */
function takeRight(s: ScopedParts): RightSide {
  return {
    shown: pickRight(s.focusSnapshot ?? s.shown),
    regionMemory: pickRight(s.regionMemory),
  };
}

/** 换上另一份右侧。专注跨对话保持，所以专注中换的是退出后要恢复的那份。 */
function putRight(s: ScopedParts, right: RightSide): ScopedParts {
  return {
    ...(s.focusSnapshot === null
      ? { shown: { ...s.shown, ...right.shown }, focusSnapshot: null }
      : {
          shown: s.shown,
          focusSnapshot: { ...s.focusSnapshot, ...right.shown },
        }),
    regionMemory: { ...s.regionMemory, ...right.regionMemory },
  };
}

/**
 * 槽位分配两边共用：在这一边挪了一个工具窗，另一边正显示着它的话也跟着挪过去并显示，
 * 否则它在那边会凭空不见。
 */
function moveInParked(
  s: ToolWindowLayoutState,
  id: ToolWindowId,
  from: SlotId,
  to: SlotId,
): RightSide {
  const visible = { ...s.shown, ...s.parkedRight.shown };
  if (visible[from] !== id) return s.parkedRight;
  return {
    ...s.parkedRight,
    shown: pickRight({ ...visible, [from]: null, [to]: id }),
  };
}

/** 每个槽位的显示值：非法时回落到 fallback；显示的工具窗必须真的住在这个槽位。 */
function sanitizeShown(
  raw: unknown,
  slotOf: Record<ToolWindowId, SlotId>,
  fallback: Readonly<Record<SlotId, ToolWindowId | null>>,
): Record<SlotId, ToolWindowId | null> {
  const saved = asRecord(raw);
  const shown = {} as Record<SlotId, ToolWindowId | null>;
  for (const slot of SLOT_IDS) {
    const v = saved[slot];
    const candidate = v === null || isToolWindowId(v) ? v : fallback[slot];
    shown[slot] =
      candidate !== null && slotOf[candidate] === slot ? candidate : null;
  }
  return shown;
}

const MODE_SET: ReadonlySet<string> = new Set(TOOL_WINDOW_MODES);

function isMode(v: unknown): v is ToolWindowMode {
  return typeof v === "string" && MODE_SET.has(v);
}

function isFiniteNumber(v: unknown): v is number {
  return typeof v === "number" && Number.isFinite(v);
}

/** 读回的浮动位置：四项都是有限数、不在左上角之外、不小于最小尺寸才算数。 */
function parseFloatRect(v: unknown): FloatRect | null {
  const r = asRecord(v);
  const { x, y, width, height } = r;
  if (
    !isFiniteNumber(x) ||
    !isFiniteNumber(y) ||
    !isFiniteNumber(width) ||
    !isFiniteNumber(height)
  ) {
    return null;
  }
  if (x < 0 || y < 0) return null;
  if (width < MIN_FLOAT_SIZE.width || height < MIN_FLOAT_SIZE.height) {
    return null;
  }
  return { x, y, width, height };
}

function clamp(v: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, v));
}

function defaultLayoutParts(): Omit<
  PersistedLayout,
  "sessionListCollapsed" | "focusSnapshot" | "freeRight"
> {
  return {
    slotOf: { ...DEFAULT_TOOL_WINDOW_SLOTS },
    shown: { ...DEFAULT_SHOWN },
    mode: { ...DEFAULT_TOOL_WINDOW_MODES },
    floatRect: {},
    ratios: { ...DEFAULT_DIVIDER_RATIOS },
    rightWidth: DEFAULT_RIGHT_WIDTH,
    regionMemory: { ...EMPTY_SHOWN },
  };
}

/**
 * 对话页工具窗的布局，全局一份（spec 决策 7）：换会话、换标签页、重启都保持；没有项目
 * 的对话右侧另算（见 ToolWindowScope）。
 */
export const useToolWindowLayout = create<ToolWindowLayoutState>()(
  persist(
    (set) => ({
      ...defaultLayoutParts(),
      sessionListCollapsed: false,
      focusRequest: null,
      focusSnapshot: null,
      maximized: null,
      stripMounts: 0,
      scope: "project",
      parkedRight: emptyRight(),
      setScope: (scope) =>
        set((s) => {
          if (s.scope === scope) return s;
          const next = putRight(s, s.parkedRight);
          const visible = Object.values(next.shown);
          return {
            ...next,
            scope,
            parkedRight: takeRight(s),
            maximized: visible.includes(s.maximized) ? s.maximized : null,
            focusRequest: visible.includes(s.focusRequest)
              ? s.focusRequest
              : null,
          };
        }),
      mountStrip: () => {
        set((s) => ({ stripMounts: s.stripMounts + 1 }));
        let mounted = true;
        return () => {
          if (!mounted) return;
          mounted = false;
          set((s) => ({ stripMounts: Math.max(0, s.stripMounts - 1) }));
        };
      },
      toggle: (id) =>
        set((s) => {
          const slot = s.slotOf[id];
          if (s.shown[slot] === id) {
            return {
              shown: { ...s.shown, [slot]: null },
              focusRequest: s.focusRequest === id ? null : s.focusRequest,
              maximized: s.maximized === id ? null : s.maximized,
            };
          }
          return {
            shown: { ...s.shown, [slot]: id },
            focusRequest: id,
            focusSnapshot: null,
          };
        }),
      show: (id) =>
        set((s) => {
          const slot = s.slotOf[id];
          return s.shown[slot] === id
            ? s
            : { shown: { ...s.shown, [slot]: id }, focusSnapshot: null };
        }),
      hide: (id) =>
        set((s) => {
          const slot = s.slotOf[id];
          return s.shown[slot] === id
            ? {
                shown: { ...s.shown, [slot]: null },
                maximized: s.maximized === id ? null : s.maximized,
              }
            : s;
        }),
      clearFocusRequest: () => set({ focusRequest: null }),
      setMode: (id, mode) =>
        set((s) =>
          s.mode[id] === mode ? s : { mode: { ...s.mode, [id]: mode } },
        ),
      moveTo: (id, slot) =>
        set((s) => {
          const from = s.slotOf[id];
          if (from === slot) return s;
          const shown = { ...s.shown, [slot]: id };
          if (s.shown[from] === id) shown[from] = null;
          return {
            slotOf: { ...s.slotOf, [id]: slot },
            shown,
            parkedRight: moveInParked(s, id, from, slot),
            focusRequest: id,
            focusSnapshot: null,
          };
        }),
      setFloatRect: (id, rect) =>
        set((s) => ({
          floatRect: {
            ...s.floatRect,
            [id]: {
              x: Math.max(0, rect.x),
              y: Math.max(0, rect.y),
              width: Math.max(MIN_FLOAT_SIZE.width, rect.width),
              height: Math.max(MIN_FLOAT_SIZE.height, rect.height),
            },
          },
        })),
      setRatio: (divider, ratio) =>
        set((s) => {
          const { min, max } = DIVIDER_LIMITS[divider];
          const next = clamp(ratio, min, max);
          return s.ratios[divider] === next
            ? s
            : { ratios: { ...s.ratios, [divider]: next } };
        }),
      setRightWidth: (width) =>
        set({
          rightWidth: clamp(
            width,
            RIGHT_WIDTH_LIMITS.min,
            RIGHT_WIDTH_LIMITS.max,
          ),
        }),
      toggleFocusMode: () =>
        set((s) => {
          if (s.focusSnapshot !== null) {
            return { shown: s.focusSnapshot, focusSnapshot: null };
          }
          if (SLOT_IDS.every((slot) => s.shown[slot] === null)) return s;
          return {
            shown: { ...EMPTY_SHOWN },
            focusSnapshot: s.shown,
            maximized: null,
          };
        }),
      // 最大化 / 还原会把工具窗挪到另一处渲染（重新挂载），焦点跟着它过去。
      toggleMaximize: (id) =>
        set((s) => {
          if (s.maximized === id) return { maximized: null, focusRequest: id };
          return s.shown[s.slotOf[id]] === id
            ? { maximized: id, focusRequest: id }
            : s;
        }),
      requestFocus: (id) =>
        set((s) => (s.shown[s.slotOf[id]] === id ? { focusRequest: id } : s)),
      restoreDefaults: () =>
        set((s) => {
          const parts = { ...defaultLayoutParts(), focusSnapshot: null };
          return {
            ...parts,
            maximized: null,
            ...(s.scope === "project"
              ? { parkedRight: emptyRight() }
              : {
                  ...putRight(parts, emptyRight()),
                  parkedRight: takeRight(parts),
                }),
          };
        }),
      toggleSessionList: () =>
        set((s) => ({ sessionListCollapsed: !s.sessionListCollapsed })),
      toggleRegion: (region) =>
        set((s) => {
          const slots = REGION_SLOTS[region];
          if (isRegionShown(s, slots)) return hideRegion(s, slots);
          const targets = regionShowTargets(s, slots);
          if (targets.length === 0) return s;
          // 与在图标条上打开它们相同：显示、退出专注、请求焦点。
          const shown = { ...s.shown };
          for (const id of targets) shown[s.slotOf[id]] = id;
          return { shown, focusRequest: targets[0], focusSnapshot: null };
        }),
    }),
    {
      name: TOOL_WINDOW_LAYOUT_KEY,
      partialize: (s): PersistedLayout => ({
        slotOf: s.slotOf,
        ...putRight(s, s.scope === "project" ? takeRight(s) : s.parkedRight),
        freeRight: s.scope === "project" ? s.parkedRight : takeRight(s),
        mode: s.mode,
        floatRect: s.floatRect,
        ratios: s.ratios,
        rightWidth: s.rightWidth,
        sessionListCollapsed: s.sessionListCollapsed,
      }),
      // 读回值缺失时同样逐项回落到默认，而不是沿用内存里的当前值。
      merge: (persisted, current) => {
        const { freeRight, ...layout } = sanitizeLayout(persisted);
        return {
          ...current,
          ...layout,
          scope: "project",
          parkedRight: freeRight,
        };
      },
    },
  ),
);

/** 这个工具窗此刻是否显示。 */
export function selectIsToolWindowShown(id: ToolWindowId) {
  return (s: ToolWindowLayoutState) => s.shown[s.slotOf[id]] === id;
}

/** 区域里此刻有工具窗显示着。 */
function isRegionShown(
  s: ToolWindowLayoutState,
  slots: readonly SlotId[],
): boolean {
  return slots.some((slot) => s.shown[slot] !== null);
}

/** 记住区域各槽位显示着的工具窗，再全部隐藏。 */
function hideRegion(
  s: ToolWindowLayoutState,
  slots: readonly SlotId[],
): Partial<ToolWindowLayoutState> {
  const shown = { ...s.shown };
  const regionMemory = { ...s.regionMemory };
  let { focusRequest, maximized } = s;
  for (const slot of slots) {
    const id = s.shown[slot];
    regionMemory[slot] = id;
    if (id === null) continue;
    shown[slot] = null;
    if (focusRequest === id) focusRequest = null;
    if (maximized === id) maximized = null;
  }
  return { shown, regionMemory, focusRequest, maximized };
}

/**
 * 区域读为未显示时要显示哪些窗口：记住的、且仍住在那个槽位的；没有就取图标条顺序
 * 里的第一个。
 */
function regionShowTargets(
  s: ToolWindowLayoutState,
  slots: readonly SlotId[],
): ToolWindowId[] {
  const remembered = slots
    .map((slot) => s.regionMemory[slot])
    .filter(
      (id, i): id is ToolWindowId => id !== null && s.slotOf[id] === slots[i],
    );
  if (remembered.length > 0) return remembered;
  for (const slot of slots) {
    const first = TOOL_WINDOW_IDS.find((id) => s.slotOf[id] === slot);
    if (first !== undefined) return [first];
  }
  return [];
}

export type ToolWindowRegionState = { shown: boolean; available: boolean };

// 读数各用一个固定对象：选择器可以直接交给 useStore，读数不变时返回同一个引用，
// 不会引起重新渲染。显示着就一定分配了工具窗，所以只有三种。
const REGION_SHOWN: ToolWindowRegionState = { shown: true, available: true };
const REGION_HIDDEN: ToolWindowRegionState = { shown: false, available: true };
const REGION_UNAVAILABLE: ToolWindowRegionState = {
  shown: false,
  available: false,
};

/**
 * 区域开关的读数（2026-11-27 spec 决策 8）：shown = 区域里有工具窗此刻显示着
 * （专注中算未显示）；available = 区域的槽位里分配了工具窗。
 */
export function selectRegionState(region: ToolWindowRegion) {
  const slots = REGION_SLOTS[region];
  return (s: ToolWindowLayoutState): ToolWindowRegionState => {
    if (!TOOL_WINDOW_IDS.some((id) => slots.includes(s.slotOf[id]))) {
      return REGION_UNAVAILABLE;
    }
    return isRegionShown(s, slots) ? REGION_SHOWN : REGION_HIDDEN;
  };
}
