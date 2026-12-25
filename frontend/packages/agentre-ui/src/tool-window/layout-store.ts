import * as React from "react";

import {
  DIVIDER_LIMITS,
  EMPTY_SHOWN,
  MIN_FLOAT_SIZE,
  REGION_SLOTS,
  RIGHT_WIDTH_LIMITS,
  SLOT_IDS,
  asRecord,
  clamp,
  defaultLayoutParts,
  emptyRight,
  isPlacedElsewhere,
  modeOfWindow,
  pickRight,
  sanitizeLayout,
  slotOfWindow,
  type FloatRect,
  type PersistedToolWindowLayout,
  type RatioDividerId,
  type RightSide,
  type SlotId,
  type ToolWindowLayoutDefaults,
  type ToolWindowMode,
  type ToolWindowRegion,
  type ToolWindowScope,
} from "./layout-model";

export type ToolWindowLayoutState = Omit<
  PersistedToolWindowLayout,
  "freeRight"
> & {
  /** 眼前的对话属于哪一边；`shown` / `regionMemory` / `focusSnapshot` 就是那一边的。 */
  scope: ToolWindowScope;
  /** 另一边的右侧，切过去时换回来。 */
  parkedRight: RightSide;
  setScope: (scope: ToolWindowScope) => void;
  /**
   * 此刻认识的窗口，按图标条同一组里的排列顺序：宿主自带的在前，其后是挂着的图标条
   * 登记的其它窗口。瞬时、不持久化。
   */
  windowIds: readonly string[];
  /**
   * 宿主给出位置的那些窗口此刻在哪个槽位（见 ToolWindowDefinition.placement）。不持久化。
   * 换了位置的窗口在原槽位的显示记录留着：换回来时恢复原样，也不挤掉新槽位里开着的窗口。
   */
  placements: Readonly<Record<string, SlotId>>;
  /**
   * 刚被图标条点开、等着拿焦点的工具窗。瞬时信号、不持久化：工具窗挂上后自己
   * 把焦点拿走并调用 clearFocusRequest。
   */
  focusRequest: string | null;
  /**
   * 此刻挂着的图标条数（对话页挂一条；新建会话提示页与其它页面没有）。瞬时、不持久化。
   * 工具窗快捷键「行为与点击图标相同」：没有图标可点的页面上，它们不改写保存的布局。
   */
  stripMounts: number;
  /** 图标条挂上时调用，登记它列出的窗口；返回卸下时调用的函数。 */
  mountStrip: (windowIds: readonly string[]) => () => void;
  setPlacements: (placements: Readonly<Record<string, SlotId>>) => void;
  /** 被最大化的工具窗；瞬时、不持久化。 */
  maximized: string | null;
  /** 图标条点击：未显示 → 显示（替换同槽位的那个）并请求焦点；已显示 → 隐藏。 */
  toggle: (id: string) => void;
  /** 显示（替换同槽位当前的工具窗），不抢焦点。 */
  show: (id: string) => void;
  /** 隐藏；它本来就没显示时什么都不做。 */
  hide: (id: string) => void;
  clearFocusRequest: () => void;
  setMode: (id: string, mode: ToolWindowMode) => void;
  /** 移到另一个槽位并显示（替换那里当前的工具窗）、请求焦点；移回原槽位不变。 */
  moveTo: (id: string, slot: SlotId) => void;
  setFloatRect: (id: string, rect: FloatRect) => void;
  /** 设分隔比例；超出这条分隔条的上下限时收在边界上。 */
  setRatio: (divider: RatioDividerId, ratio: number) => void;
  /** 设右侧列宽（px）；超出上下限时收在边界上。 */
  setRightWidth: (width: number) => void;
  /** 专注：隐藏全部工具窗；再来一次恢复之前的显示。 */
  toggleFocusMode: () => void;
  /** 最大化 / 还原一个正在显示的工具窗。 */
  toggleMaximize: (id: string) => void;
  /** 让一个正在显示的工具窗拿焦点（换了呈现位置、被重新挂载之后）。 */
  requestFocus: (id: string) => void;
  /**
   * 恢复默认布局：槽位、显示、模式、比例、浮动位置，并清空区域开关的记录；宿主自己的
   * 字段不在其中。
   */
  restoreDefaults: () => void;
  /**
   * 区域开关：区域读为显示 → 记住各槽位的窗口后全部隐藏；否则 → 恢复记住的、没有就取
   * 图标条顺序里的第一个，效果与在图标条上打开它们相同。区域里没有工具窗时什么都不做。
   */
  toggleRegion: (region: ToolWindowRegion) => void;
};

type Update<S> = Partial<S> | ((state: S) => Partial<S>);

export type ToolWindowLayoutStore<
  S extends ToolWindowLayoutState = ToolWindowLayoutState,
> = {
  getState: () => S;
  /** 出厂状态（没读过已存的布局）。 */
  getInitialState: () => S;
  setState: (update: Update<S>) => void;
  subscribe: (listener: () => void) => () => void;
  /** 重新从 storage 读回布局；读不出合法 JSON 时保持现有布局。 */
  rehydrate: () => void;
};

type NoFields = Record<never, never>;

export type ToolWindowLayoutStoreOptions<
  Fields extends object = NoFields,
  Actions extends object = NoFields,
> = {
  /** 布局存在哪；null = 不持久化。 */
  storage: Pick<Storage, "getItem" | "setItem"> | null;
  layoutKey: string;
  defaults: ToolWindowLayoutDefaults;
  /** 宿主随布局存在同一个键里的状态；共享包只负责存取，不解释它。 */
  host?: {
    /** 从已存的内容里读回宿主的字段；没有或不合法的给默认值。 */
    restore: (saved: Record<string, unknown>) => Fields;
    actions: (setState: (update: Update<Fields>) => void) => Actions;
  };
};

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
  id: string,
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

/**
 * 对话页工具窗的布局，全局一份：换会话、换标签页、重启都保持；没有项目的对话右侧另算
 * （见 ToolWindowScope）。窗口 id 是开放的字符串。
 */
export function createToolWindowLayoutStore<
  Fields extends object = NoFields,
  Actions extends object = NoFields,
>({
  storage,
  layoutKey,
  defaults,
  host,
}: ToolWindowLayoutStoreOptions<Fields, Actions>): ToolWindowLayoutStore<
  ToolWindowLayoutState & Fields & Actions
> {
  type State = ToolWindowLayoutState & Fields & Actions;

  const defaultIds = defaults.windows.map((w) => w.id);
  const strips = new Set<readonly string[]>();
  const listeners = new Set<() => void>();
  let state: State;

  const commit = (partial: Partial<State>) => {
    if (partial === state) return;
    state = { ...state, ...partial };
    save();
    for (const listener of listeners) listener();
  };
  const setState = (update: Update<State>) =>
    commit(typeof update === "function" ? update(state) : update);
  /** 只碰其中一部分字段的更新：布局自己的动作，或宿主自己的动作。 */
  const setPart = <Part>(update: Update<Part>) =>
    commit(
      (typeof update === "function"
        ? update(state as unknown as Part)
        : update) as Partial<State>,
    );
  const set = setPart<ToolWindowLayoutState>;

  const save = () => {
    const s = state;
    const saved: PersistedToolWindowLayout = {
      slotOf: s.slotOf,
      ...putRight(s, s.scope === "project" ? takeRight(s) : s.parkedRight),
      freeRight: s.scope === "project" ? s.parkedRight : takeRight(s),
      mode: s.mode,
      floatRect: s.floatRect,
      ratios: s.ratios,
      rightWidth: s.rightWidth,
    };
    const hostFields = Object.fromEntries(
      hostKeys.map((key) => [key, s[key as keyof State]]),
    );
    try {
      storage?.setItem(
        layoutKey,
        JSON.stringify({ state: { ...saved, ...hostFields }, version: 0 }),
      );
    } catch {
      // 存不进去（配额 / 隐私模式）时布局仍在内存里生效。
    }
  };

  const rehydrate = () => {
    let stored: unknown;
    try {
      stored = JSON.parse(storage?.getItem(layoutKey) ?? "null");
    } catch {
      return;
    }
    const saved = asRecord(stored).state;
    const { freeRight, ...layout } = sanitizeLayout(saved, defaults);
    state = {
      ...state,
      ...layout,
      ...(host?.restore(asRecord(saved)) as Fields),
      scope: "project",
      parkedRight: freeRight,
    };
    for (const listener of listeners) listener();
  };

  const syncWindowIds = () => [
    ...new Set([...defaultIds, ...[...strips].flat()]),
  ];

  /** 宿主默认清单之外的窗口把落脚的槽位记下来，读回时才认得它的其它记录。 */
  const place = (id: string) => {
    const slot = slotOfWindow(state, id);
    if (state.slotOf[id] !== slot) {
      set((s) => ({ slotOf: { ...s.slotOf, [id]: slot } }));
    }
  };

  const layout: ToolWindowLayoutState = {
    ...defaultLayoutParts(defaults),
    windowIds: defaultIds,
    placements: {},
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
    mountStrip: (ids) => {
      const strip = [...ids];
      strips.add(strip);
      set((s) => ({
        stripMounts: s.stripMounts + 1,
        windowIds: syncWindowIds(),
      }));
      return () => {
        if (!strips.delete(strip)) return;
        set((s) => ({
          stripMounts: Math.max(0, s.stripMounts - 1),
          windowIds: syncWindowIds(),
        }));
      };
    },
    setPlacements: (placements) =>
      set((s) => (sameSlots(s.placements, placements) ? s : { placements })),
    toggle: (id) => {
      place(id);
      set((s) => {
        const slot = slotOfWindow(s, id);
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
      });
    },
    show: (id) => {
      place(id);
      set((s) => {
        const slot = slotOfWindow(s, id);
        return s.shown[slot] === id
          ? s
          : { shown: { ...s.shown, [slot]: id }, focusSnapshot: null };
      });
    },
    hide: (id) =>
      set((s) =>
        isShown(s, id)
          ? {
              shown: { ...s.shown, [slotOfWindow(s, id)]: null },
              maximized: s.maximized === id ? null : s.maximized,
            }
          : s,
      ),
    clearFocusRequest: () => set({ focusRequest: null }),
    setMode: (id, mode) => {
      place(id);
      set((s) =>
        modeOfWindow(s, id) === mode ? s : { mode: { ...s.mode, [id]: mode } },
      );
    },
    moveTo: (id, slot) => {
      place(id);
      set((s) => {
        const from = slotOfWindow(s, id);
        if (from === slot) return s;
        const shown = { ...s.shown, [slot]: id };
        if (s.shown[from] === id) shown[from] = null;
        return {
          slotOf: { ...s.slotOf, [id]: slot },
          placements: Object.hasOwn(s.placements, id)
            ? { ...s.placements, [id]: slot }
            : s.placements,
          shown,
          parkedRight: moveInParked(s, id, from, slot),
          focusRequest: id,
          focusSnapshot: null,
        };
      });
    },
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
        if (!isAnyShown(s, SLOT_IDS)) return s;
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
        return isShown(s, id) ? { maximized: id, focusRequest: id } : s;
      }),
    requestFocus: (id) =>
      set((s) => (isShown(s, id) ? { focusRequest: id } : s)),
    restoreDefaults: () =>
      set((s) => {
        const parts = { ...defaultLayoutParts(defaults), focusSnapshot: null };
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
    toggleRegion: (region) =>
      set((s) => {
        const slots = REGION_SLOTS[region];
        return isAnyShown(s, slots)
          ? hideRegion(s, slots)
          : showRegion(s, slots);
      }),
  };

  const initialFields = host?.restore({}) as Fields;
  const hostKeys = Object.keys(initialFields ?? {});
  state = {
    ...layout,
    ...initialFields,
    ...(host?.actions(setPart<Fields>) as Actions),
  };
  const initialState = state;
  rehydrate();

  return {
    getState: () => state,
    getInitialState: () => initialState,
    setState,
    subscribe: (listener) => {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    rehydrate,
  };
}

/** 按选择器订阅布局；选择器要对同一份状态返回同一个引用。 */
export function useToolWindowLayoutStore<S extends ToolWindowLayoutState, T>(
  store: Pick<ToolWindowLayoutStore<S>, "getState" | "subscribe">,
  selector: (state: S) => T,
): T {
  const getSnapshot = () => selector(store.getState());
  return React.useSyncExternalStore(store.subscribe, getSnapshot, getSnapshot);
}

function isShown(s: ToolWindowLayoutState, id: string): boolean {
  return s.shown[slotOfWindow(s, id)] === id;
}

function sameSlots(
  a: Readonly<Record<string, SlotId>>,
  b: Readonly<Record<string, SlotId>>,
): boolean {
  const ids = Object.keys(a);
  return (
    ids.length === Object.keys(b).length && ids.every((id) => a[id] === b[id])
  );
}

/** 这个工具窗此刻是否显示。 */
export function selectIsToolWindowShown(id: string) {
  return (s: ToolWindowLayoutState) => isShown(s, id);
}

/** 这些槽位里此刻有工具窗显示着；不认识的窗口只是留着记录，屏幕上没有它。 */
function isAnyShown(
  s: ToolWindowLayoutState,
  slots: readonly SlotId[],
): boolean {
  return slots.some((slot) => {
    const id = s.shown[slot];
    return (
      id !== null &&
      s.windowIds.includes(id) &&
      !isPlacedElsewhere(s.placements, id, slot)
    );
  });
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
    if (id !== null && isPlacedElsewhere(s.placements, id, slot)) continue;
    regionMemory[slot] = id;
    if (id === null) continue;
    shown[slot] = null;
    if (focusRequest === id) focusRequest = null;
    if (maximized === id) maximized = null;
  }
  return { shown, regionMemory, focusRequest, maximized };
}

/**
 * 显示一个读为未显示的区域：恢复记住的、且仍住在那个槽位的；没有就取图标条顺序里的
 * 第一个。记住的窗口此刻不认识时只恢复记录，不算打开了东西。与在图标条上打开它们相同：
 * 显示、退出专注、请求焦点。
 */
function showRegion(
  s: ToolWindowLayoutState,
  slots: readonly SlotId[],
): Partial<ToolWindowLayoutState> {
  const shown = { ...s.shown };
  let slotOf = s.slotOf;
  let first: string | undefined;
  for (const slot of slots) {
    const id = s.regionMemory[slot];
    if (id === null || slotOfWindow(s, id) !== slot) continue;
    shown[slot] = id;
    if (s.windowIds.includes(id)) first ??= id;
  }
  if (first === undefined) {
    for (const slot of slots) {
      first = s.windowIds.find((id) => slotOfWindow(s, id) === slot);
      if (first === undefined) continue;
      shown[slot] = first;
      slotOf = { ...slotOf, [first]: slot };
      break;
    }
  }
  if (first === undefined) return s;
  return { slotOf, shown, focusRequest: first, focusSnapshot: null };
}

export type ToolWindowRegionState = { shown: boolean; available: boolean };

// 读数各用一个固定对象：读数不变时返回同一个引用，不会引起重新渲染。显示着就一定分配了
// 工具窗，所以只有三种。
const REGION_SHOWN: ToolWindowRegionState = { shown: true, available: true };
const REGION_HIDDEN: ToolWindowRegionState = { shown: false, available: true };
const REGION_UNAVAILABLE: ToolWindowRegionState = {
  shown: false,
  available: false,
};

/**
 * 区域开关的读数：shown = 区域里有工具窗此刻显示着（专注中算未显示）；available = 区域
 * 的槽位里分配了工具窗。
 */
export function selectRegionState(region: ToolWindowRegion) {
  const slots = REGION_SLOTS[region];
  return (s: ToolWindowLayoutState): ToolWindowRegionState => {
    if (!s.windowIds.some((id) => slots.includes(slotOfWindow(s, id)))) {
      return REGION_UNAVAILABLE;
    }
    return isAnyShown(s, slots) ? REGION_SHOWN : REGION_HIDDEN;
  };
}
