/**
 * 工具窗布局的数据与规则：槽位、模式、分隔条、已存布局的读回。不含状态容器，
 * 状态容器见 layout-store.ts。
 */

/** 四个槽位：右上、右下、底部左、底部右。 */
export const SLOT_IDS = [
  "rightTop",
  "rightBottom",
  "bottomLeft",
  "bottomRight",
] as const;

export type SlotId = (typeof SLOT_IDS)[number];

/** 区域开关作用的两个区域。 */
export type ToolWindowRegion = "right" | "bottom";

/** 每个区域的槽位，按图标条里分组的先后排列。 */
export const REGION_SLOTS: Readonly<
  Record<ToolWindowRegion, readonly SlotId[]>
> = {
  right: ["rightTop", "rightBottom"],
  bottom: ["bottomLeft", "bottomRight"],
};

export type SlotWindows = Record<SlotId, string | null>;

export const EMPTY_SHOWN: Readonly<SlotWindows> = {
  rightTop: null,
  rightBottom: null,
  bottomLeft: null,
  bottomRight: null,
};

/** 三种视图模式：停靠·固定、停靠·失焦自动收起、浮动。 */
export const TOOL_WINDOW_MODES = ["pinned", "autoHide", "float"] as const;

export type ToolWindowMode = (typeof TOOL_WINDOW_MODES)[number];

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

/** 一个工具窗怎么呈现，只看用户选的模式、与窗口宽度无关。 */
export function resolvePresentation(mode: ToolWindowMode): {
  floating: boolean;
  autoHide: boolean;
} {
  return { floating: mode === "float", autoHide: mode === "autoHide" };
}

/**
 * 布局全局一份，只有右侧两个槽位例外：没有项目的对话（没有仓库、目录通常是空的）另有
 * 自己的一份，默认收起，用户在那里打开过什么就记着什么。
 */
export type ToolWindowScope = "project" | "free";

type RightSlotId = "rightTop" | "rightBottom";

/** 随 scope 换的那部分：右侧两个槽位的显示，与右侧区域开关的记录。 */
export type RightSide = {
  shown: Record<RightSlotId, string | null>;
  regionMemory: Record<RightSlotId, string | null>;
};

export type PersistedToolWindowLayout = {
  /** 窗口住在哪个槽位。此刻不认识的窗口（例如应用已删除）也留着，回来后恢复原位。 */
  slotOf: Record<string, SlotId>;
  /** 每个槽位此刻显示的工具窗；一个槽位同一时刻最多显示一个。 */
  shown: SlotWindows;
  /** 窗口的视图模式；没有记录的是停靠·固定。 */
  mode: Record<string, ToolWindowMode>;
  /** 浮动窗被拖过 / 改过大小后的位置与大小；没有的用默认位置。 */
  floatRect: Record<string, FloatRect | undefined>;
  /** 三条按比例的分隔条。 */
  ratios: Record<RatioDividerId, number>;
  /** 右侧列的宽度（px）；放不下时实际画多宽见 fitRightWidth。 */
  rightWidth: number;
  /**
   * 专注进入前的显示状态；null = 不在专注。随布局一起保存：在专注里重启，再按一次仍
   * 恢复进入专注之前的显示。打开任一工具窗即退出专注（丢掉它）。
   */
  focusSnapshot: SlotWindows | null;
  /**
   * 区域开关隐藏一个区域前，该区域各槽位显示着的工具窗；再次显示这个区域时恢复它们。
   * 随布局一起保存，恢复默认布局时清空。
   */
  regionMemory: SlotWindows;
  /** 没有项目的对话的右侧。其余字段在存盘时一律是有项目的对话那一份。 */
  freeRight: RightSide;
};

export type ToolWindowLayoutDefaults = {
  /** 宿主自带的窗口与默认槽位；顺序就是图标条同一组里的排列顺序。 */
  windows: readonly { id: string; slot: SlotId }[];
  /** 全新安装与「恢复默认布局」显示什么；缺省的槽位不显示。 */
  shown: Partial<SlotWindows>;
};

/** 宿主没给位置的窗口第一次出现时放在这里。 */
const FALLBACK_SLOT: SlotId = "rightTop";

/** 窗口住在哪个槽位；宿主给了位置的以宿主为准。 */
export function slotOfWindow(
  s: Pick<PersistedToolWindowLayout, "slotOf"> & {
    placements?: Readonly<Record<string, SlotId>>;
  },
  id: string,
): SlotId {
  return s.placements?.[id] ?? s.slotOf[id] ?? FALLBACK_SLOT;
}

/** 槽位里记着这个窗口，可宿主此刻把它放在别的槽位：记录留着，画面上没有它。 */
export function isPlacedElsewhere(
  placements: Readonly<Record<string, SlotId>>,
  id: string,
  slot: SlotId,
): boolean {
  return Object.hasOwn(placements, id) && placements[id] !== slot;
}

/** 窗口的视图模式。 */
export function modeOfWindow(
  s: Pick<PersistedToolWindowLayout, "mode">,
  id: string,
): ToolWindowMode {
  return s.mode[id] ?? "pinned";
}

export function pickRight<T>(slots: Record<SlotId, T>): Record<RightSlotId, T> {
  return { rightTop: slots.rightTop, rightBottom: slots.rightBottom };
}

export function emptyRight(): RightSide {
  return {
    shown: pickRight(EMPTY_SHOWN),
    regionMemory: pickRight(EMPTY_SHOWN),
  };
}

export function clamp(v: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, v));
}

/** 「恢复默认布局」会重置的那部分。 */
export function defaultLayoutParts(
  defaults: ToolWindowLayoutDefaults,
): Omit<PersistedToolWindowLayout, "focusSnapshot" | "freeRight"> {
  return {
    slotOf: Object.fromEntries(defaults.windows.map((w) => [w.id, w.slot])),
    shown: { ...EMPTY_SHOWN, ...defaults.shown },
    mode: Object.fromEntries(defaults.windows.map((w) => [w.id, "pinned"])),
    floatRect: {},
    ratios: { ...DEFAULT_DIVIDER_RATIOS },
    rightWidth: DEFAULT_RIGHT_WIDTH,
    regionMemory: { ...EMPTY_SHOWN },
  };
}

const SLOT_ID_SET: ReadonlySet<string> = new Set(SLOT_IDS);
const MODE_SET: ReadonlySet<string> = new Set(TOOL_WINDOW_MODES);

function isSlotId(v: unknown): v is SlotId {
  return typeof v === "string" && SLOT_ID_SET.has(v);
}

function isMode(v: unknown): v is ToolWindowMode {
  return typeof v === "string" && MODE_SET.has(v);
}

function isFiniteNumber(v: unknown): v is number {
  return typeof v === "number" && Number.isFinite(v);
}

export function asRecord(v: unknown): Record<string, unknown> {
  return v !== null && typeof v === "object" && !Array.isArray(v)
    ? (v as Record<string, unknown>)
    : {};
}

/**
 * 读回的布局逐项过一遍：每个工具窗的槽位、每个槽位的显示值各自独立回落到默认，
 * 一项坏了不连累其它项。槽位显示的工具窗必须真的住在这个槽位——对不上时这个槽位
 * 不显示，而不是凭空把它挪过来。
 *
 * 宿主默认清单之外的窗口以「有合法的槽位记录」为准：有就连同它的显示、模式、浮动
 * 位置一起留着，没有就当成坏数据。
 */
export function sanitizeLayout(
  raw: unknown,
  defaults: ToolWindowLayoutDefaults,
): PersistedToolWindowLayout {
  const saved = asRecord(raw);
  const base = defaultLayoutParts(defaults);

  const slotOf = { ...base.slotOf };
  for (const [id, slot] of Object.entries(asRecord(saved.slotOf))) {
    if (isSlotId(slot)) slotOf[id] = slot;
  }
  const isRecorded = (id: string) => Object.hasOwn(slotOf, id);

  const sanitizeShown = (
    value: unknown,
    fallback: Readonly<SlotWindows>,
  ): SlotWindows => {
    const savedShown = asRecord(value);
    const shown = { ...EMPTY_SHOWN };
    for (const slot of SLOT_IDS) {
      const v = savedShown[slot];
      const id =
        v === null || (typeof v === "string" && isRecorded(v))
          ? v
          : fallback[slot];
      shown[slot] = id !== null && slotOf[id] === slot ? id : null;
    }
    return shown;
  };

  const mode = { ...base.mode };
  for (const [id, v] of Object.entries(asRecord(saved.mode))) {
    if (isRecorded(id) && isMode(v)) mode[id] = v;
  }

  const floatRect: Record<string, FloatRect> = {};
  for (const [id, v] of Object.entries(asRecord(saved.floatRect))) {
    const rect = parseFloatRect(v);
    if (isRecorded(id) && rect !== null) floatRect[id] = rect;
  }

  const savedRatios = asRecord(saved.ratios);
  const ratios = { ...base.ratios };
  for (const d of RATIO_DIVIDER_IDS) {
    const v = savedRatios[d];
    const { min, max } = DIVIDER_LIMITS[d];
    if (isFiniteNumber(v) && v >= min && v <= max) ratios[d] = v;
  }

  const savedFreeRight = asRecord(saved.freeRight);
  const snapshot = saved.focusSnapshot;
  return {
    slotOf,
    shown: sanitizeShown(saved.shown, base.shown),
    mode,
    floatRect,
    ratios,
    rightWidth:
      isFiniteNumber(saved.rightWidth) &&
      saved.rightWidth >= RIGHT_WIDTH_LIMITS.min &&
      saved.rightWidth <= RIGHT_WIDTH_LIMITS.max
        ? saved.rightWidth
        : base.rightWidth,
    // 整份不是对象 → 不在专注；逐槽位非法 → 那个槽位不显示。
    focusSnapshot:
      snapshot !== null &&
      typeof snapshot === "object" &&
      !Array.isArray(snapshot)
        ? sanitizeShown(snapshot, EMPTY_SHOWN)
        : null,
    regionMemory: sanitizeShown(saved.regionMemory, EMPTY_SHOWN),
    freeRight: {
      shown: pickRight(sanitizeShown(savedFreeRight.shown, EMPTY_SHOWN)),
      regionMemory: pickRight(
        sanitizeShown(savedFreeRight.regionMemory, EMPTY_SHOWN),
      ),
    },
  };
}

/** 读回的浮动位置：四项都是有限数、不在左上角之外、不小于最小尺寸才算数。 */
function parseFloatRect(v: unknown): FloatRect | null {
  const { x, y, width, height } = asRecord(v);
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
