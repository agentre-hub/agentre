import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";

import {
  KeepAliveProvider,
  KeepAliveShownContext,
  renderToolWindowContent,
  useKeepAliveHold,
  useKeepAliveTracking,
} from "./keep-alive/keep-alive";
import { keepAliveHome } from "./keep-alive/keep-alive-store";
import { ToolWindowLayoutContext, useLayoutState } from "./layout-context";
import {
  MIN_EDITOR_WIDTH,
  RIGHT_WIDTH_LIMITS,
  SLOT_IDS,
  isPlacedElsewhere,
  modeOfWindow,
  resolvePresentation,
  type SlotId,
} from "./layout-model";
import {
  useToolWindowLayoutStore,
  type ToolWindowLayoutStore,
} from "./layout-store";
import { SLOT_LABEL_KEYS } from "./slot-labels";
import { ToolWindowDivider } from "./tool-window-divider";
import {
  ToolWindowFrame,
  type ToolWindowPresentation,
} from "./tool-window-frame";
import { ToolWindowStrip } from "./tool-window-strip";
import type { ToolWindowDefinition, ToolWindowShortcuts } from "./types";

export type ToolWindowLayoutProps = {
  /** 布局存在宿主建的这个 store 里（createToolWindowLayoutStore）。 */
  store: ToolWindowLayoutStore;
  /** 已注册的工具窗；没注册的工具窗不出图标，它所在的槽位按空槽处理。 */
  windows: ToolWindowDefinition[];
  /**
   * 新建会话提示页（尚未发出首条消息）不显示图标条与工具窗（spec「新建会话
   * 提示页」）。隐藏时编辑区仍渲染在同一个位置，里面的输入框不会因此重新挂载。
   */
  hidden?: boolean;
  /**
   * 这块骨架此刻摆在用户眼前。宿主用 CSS 藏起它、不卸载时传 false：看不见的图标条点
   * 不到，不算「页面上有图标条」。
   */
  active?: boolean;
  shortcuts?: ToolWindowShortcuts;
  /** 图标条上半部分末尾的按钮（添加应用）。 */
  stripEnd?: React.ReactNode;
  /** 编辑区：对话内容页（以及暂时还在它右边的文件预览列）。 */
  children: React.ReactNode;
};

type Placed = {
  window: ToolWindowDefinition;
  slot: SlotId;
  presentation: ToolWindowPresentation;
  autoHide: boolean;
  covered: boolean;
};

/**
 * 对话页的工具窗骨架（spec「工具窗布局」）：编辑区在左，下方是底部左 / 底部右
 * 两个槽位；右侧是右上 / 右下两个槽位，最右边是常驻图标条。每个槽位同一时刻
 * 最多显示一个工具窗；同侧两个槽位都有工具窗时分屏（右侧上下分、底部左右分），
 * 四条分隔条都可拖。停靠的工具窗在任何窗口宽度下都停靠；浮动窗与最大化的工具窗盖在工具窗区域上方，不占槽位。
 *
 * 编辑区永远是这棵树里的同一个位置——槽位、覆盖层与图标条只作为它的兄弟出现或
 * 消失。
 *
 * 外面没有常驻层时自带一层；宿主要让内容活过这块骨架的卸载，就在更高处放 KeepAliveProvider。
 */
export function ToolWindowLayout(props: ToolWindowLayoutProps) {
  return (
    <KeepAliveProvider>
      <Skeleton {...props} />
    </KeepAliveProvider>
  );
}

function Skeleton({
  store,
  windows,
  hidden = false,
  active = true,
  shortcuts,
  stripEnd,
  children,
}: ToolWindowLayoutProps) {
  const { t } = useUiTranslation();
  const rootRef = React.useRef<HTMLDivElement>(null);
  const workRef = React.useRef<HTMLDivElement>(null);
  const editorColumnRef = React.useRef<HTMLDivElement>(null);
  const editorRef = React.useRef<HTMLDivElement>(null);
  const [dragTarget, setDragTarget] = React.useState<SlotId | null>(null);
  const placed = usePlacedWindows(store, windows);

  useAutoHide(store, windows, rootRef, editorRef, !hidden);
  useKeepAliveTracking(placed, dragTarget);
  useKeepAliveHold(
    windows.flatMap(({ keepAlive }) =>
      keepAlive && keepAlive.idleMs === undefined ? [keepAlive.key] : [],
    ),
  );

  const windowsRef = React.useRef(windows);
  // 画出来之前就换好：切到另一条对话时图标不在旧位置闪一下。
  React.useLayoutEffect(() => {
    windowsRef.current = windows;
    if (!active || hidden) return;
    store
      .getState()
      .setPlacements(
        Object.fromEntries(
          windows.flatMap((w) =>
            w.placement ? [[w.id, w.placement.slot]] : [],
          ),
        ),
      );
  }, [store, windows, active, hidden]);

  const context = React.useMemo(
    () => ({
      store,
      shortcuts,
      focusEditor: () => {
        // 输入框是编辑区里可编辑的文本框；编辑消息时转录里还会多出一个，主输入框
        // 在最下面，取最后一个。
        const boxes = editorRef.current?.querySelectorAll<HTMLElement>(
          '[contenteditable="true"][role="textbox"]',
        );
        boxes?.[boxes.length - 1]?.focus();
      },
      focusStripButton: (id: string) => {
        const buttons = rootRef.current?.querySelectorAll<HTMLElement>(
          "[data-tool-window-button]",
        );
        const button =
          Array.from(buttons ?? []).find(
            (b) => b.dataset.toolWindowButton === id,
          ) ??
          rootRef.current?.querySelector<HTMLElement>(
            "[data-tool-window-strip-end] button",
          );
        button?.focus();
      },
      moveWindow: (id: string, slot: SlotId) => {
        windowsRef.current.find((w) => w.id === id)?.placement?.onMove(slot);
        store.getState().moveTo(id, slot);
      },
      restoreDefaults: () => {
        store.getState().restoreDefaults();
        for (const w of windowsRef.current) w.placement?.onMove(null);
      },
    }),
    [store, shortcuts],
  );

  const at = (slot: SlotId, presentation: ToolWindowPresentation) =>
    placed.find((p) => p.slot === slot && p.presentation === presentation) ??
    null;
  const floats = placed.filter((p) => p.presentation === "float");
  const maximized = placed.find((p) => p.presentation === "maximized") ?? null;

  // 一行里：编辑区列（下方是底部槽位）、右侧槽位、最右的图标条。浮动窗、最大化
  // 与拖动高亮画在覆盖层里——它盖住图标条以外的整块工具窗区域，
  // 自己不接指针。
  return (
    <ToolWindowLayoutContext.Provider value={context}>
      <KeepAliveShownContext.Provider value={active}>
        <div
          ref={rootRef}
          data-keep-alive-scope=""
          className="relative flex min-h-0 min-w-0 flex-1"
        >
          <div
            ref={editorColumnRef}
            className="flex min-h-0 min-w-0 flex-1 flex-col"
          >
            <div ref={editorRef} className="flex min-h-0 min-w-0 flex-1">
              {children}
            </div>
            {hidden ? null : (
              <SplitArea
                kind="bottom"
                label={t("toolWindows.bottomArea")}
                first={at("bottomLeft", "docked")}
                second={at("bottomRight", "docked")}
                outerRef={editorColumnRef}
              />
            )}
          </div>
          {hidden ? null : (
            <SplitArea
              kind="right"
              label={t("toolWindows.rightArea")}
              first={at("rightTop", "docked")}
              second={at("rightBottom", "docked")}
              outerRef={workRef}
            />
          )}
          {hidden ? null : (
            <div
              ref={workRef}
              data-testid="tool-window-overlay-layer"
              className="pointer-events-none absolute inset-y-0 left-0 right-[38px] z-30"
            >
              {floats.map((p) => (
                <ToolWindowFrame
                  key={p.window.id}
                  window={p.window}
                  presentation="float"
                  covered={p.covered}
                />
              ))}
              {maximized === null ? null : (
                <div className="absolute inset-0 flex pb-2">
                  <ToolWindowFrame
                    key={maximized.window.id}
                    window={maximized.window}
                    presentation="maximized"
                    autoHide={maximized.autoHide}
                    className="shadow-overlay"
                  />
                </div>
              )}
              {dragTarget === null ? null : <SlotHighlight slot={dragTarget} />}
            </div>
          )}
          {hidden ? null : (
            <ToolWindowStrip
              windows={windows}
              active={active}
              end={stripEnd}
              onDragTargetChange={setDragTarget}
            />
          )}
        </div>
      </KeepAliveShownContext.Provider>
    </ToolWindowLayoutContext.Provider>
  );
}

/**
 * 每个槽位此刻显示的、已注册的工具窗放在哪儿画。显示的是没注册的工具窗时按空槽
 * 处理。
 */
function usePlacedWindows(
  store: ToolWindowLayoutStore,
  windows: ToolWindowDefinition[],
): Placed[] {
  const shown = useToolWindowLayoutStore(store, (s) => s.shown);
  const mode = useToolWindowLayoutStore(store, (s) => s.mode);
  const maximized = useToolWindowLayoutStore(store, (s) => s.maximized);
  const placements = useToolWindowLayoutStore(store, (s) => s.placements);
  return React.useMemo(() => {
    const out: Placed[] = [];
    for (const slot of SLOT_IDS) {
      const id = shown[slot];
      const def = id === null ? undefined : windows.find((w) => w.id === id);
      if (def === undefined || isPlacedElsewhere(placements, def.id, slot)) {
        continue;
      }
      const { floating, autoHide } = resolvePresentation(
        modeOfWindow({ mode }, def.id),
      );
      const presentation: ToolWindowPresentation =
        maximized === def.id ? "maximized" : floating ? "float" : "docked";
      out.push({
        window: def.keepAlive
          ? { ...def, content: renderToolWindowContent(def) }
          : def,
        slot,
        presentation,
        autoHide,
        covered: false,
      });
    }
    // 清单里没有的窗口记着最大化也不画，盖不住别的。
    return out.some((p) => p.presentation === "maximized")
      ? out.map((p) => ({ ...p, covered: p.presentation !== "maximized" }))
      : out;
  }, [windows, shown, mode, maximized, placements]);
}

/** 图标条的宽度（tool-window-strip 的 w-[38px]，覆盖层的 right-[38px]）。 */
const STRIP_WIDTH_PX = 38;

/**
 * 右侧列宽的 CSS，与 fitRightWidth 同一个规则（交给 CSS 算，窗口缩放时不用重渲染）。
 * 百分比按所在容器算：停靠列与图标条同在一行（row），要多扣图标条那 38px；拖动高亮
 * 画在不含图标条的工具窗区域里（workArea）。
 */
export function rightWidthCss(
  width: number,
  container: "row" | "workArea",
): string {
  const reserved =
    MIN_EDITOR_WIDTH + (container === "row" ? STRIP_WIDTH_PX : 0);
  return `max(${RIGHT_WIDTH_LIMITS.min}px, min(${width}px, 100% - ${reserved}px))`;
}

/**
 * 同侧两个槽位：右侧（上下分）或底部（左右分），与编辑区之间、两个槽位之间各有
 * 一条可拖的分隔条。
 */
function SplitArea({
  kind,
  label,
  first,
  second,
  outerRef,
}: {
  kind: "right" | "bottom";
  label: string;
  first: Placed | null;
  second: Placed | null;
  /** 外层分隔条（编辑区 | 右侧、编辑区 / 底部）换算用的容器。 */
  outerRef: React.RefObject<HTMLDivElement | null>;
}) {
  const basis = useLayoutState((s) =>
    kind === "right"
      ? rightWidthCss(s.rightWidth, "row")
      : `${s.ratios.bottom * 100}%`,
  );
  const split = useLayoutState(
    (s) => s.ratios[kind === "right" ? "rightSplit" : "bottomSplit"],
  );
  const innerRef = React.useRef<HTMLElement>(null);
  if (first === null && second === null) return null;
  const right = kind === "right";
  const both = first !== null && second !== null;
  return (
    <aside
      ref={innerRef}
      aria-label={label}
      style={{ flexBasis: basis }}
      className={cn(
        "relative flex min-h-0 min-w-0 shrink-0 grow-0 bg-chrome pb-2",
        right ? "flex-col" : "min-h-24 pr-2",
      )}
    >
      {/* 与编辑区之间的分隔条压在边缘上，不额外占位。 */}
      <ToolWindowDivider
        id={kind}
        containerRef={outerRef}
        className={
          right ? "absolute! inset-y-0 -left-1" : "absolute! inset-x-0 -top-1"
        }
      />
      {first !== null ? (
        <div
          style={both ? { flexBasis: `${split * 100}%` } : undefined}
          className={cn(
            "flex min-h-0 min-w-0",
            both ? "shrink-0 grow-0" : "flex-1",
          )}
        >
          <ToolWindowFrame
            key={first.window.id}
            window={first.window}
            autoHide={first.autoHide}
            covered={first.covered}
          />
        </div>
      ) : null}
      {both ? (
        <ToolWindowDivider
          id={right ? "rightSplit" : "bottomSplit"}
          containerRef={innerRef}
        />
      ) : null}
      {second !== null ? (
        <div className="flex min-h-0 min-w-0 flex-1">
          <ToolWindowFrame
            key={second.window.id}
            window={second.window}
            autoHide={second.autoHide}
            covered={second.covered}
          />
        </div>
      ) : null}
    </aside>
  );
}

/** 拖动图标换槽时，目标槽位整块高亮并标出槽位名（spec「拖动换槽」）。 */
function SlotHighlight({ slot }: { slot: SlotId }) {
  const { t } = useUiTranslation();
  const ratios = useLayoutState((s) => s.ratios);
  const right = useLayoutState((s) => rightWidthCss(s.rightWidth, "workArea"));
  const editorShare = (share: number) => `calc((100% - ${right}) * ${share})`;
  const geometry: Record<SlotId, React.CSSProperties> = {
    rightTop: {
      top: 0,
      right: 0,
      width: right,
      height: `${ratios.rightSplit * 100}%`,
    },
    rightBottom: {
      bottom: 0,
      right: 0,
      width: right,
      height: `${(1 - ratios.rightSplit) * 100}%`,
    },
    bottomLeft: {
      bottom: 0,
      left: 0,
      width: editorShare(ratios.bottomSplit),
      height: `${ratios.bottom * 100}%`,
    },
    bottomRight: {
      bottom: 0,
      left: editorShare(ratios.bottomSplit),
      width: editorShare(1 - ratios.bottomSplit),
      height: `${ratios.bottom * 100}%`,
    },
  };
  return (
    <div
      data-testid="tool-window-slot-highlight"
      data-keep-alive-cover=""
      style={geometry[slot]}
      className="pointer-events-none absolute z-50 flex items-center justify-center rounded-[10px] bg-primary/10 p-2 ring-2 ring-primary/60 ring-inset"
    >
      <span className="rounded-md bg-popover px-2 py-1 text-xs font-semibold text-primary-text shadow-overlay">
        {t("toolWindows.dropTo", { slot: t(SLOT_LABEL_KEYS[slot]) })}
      </span>
    </div>
  );
}

/**
 * 「失焦自动收起」（spec「视图模式」）：焦点或指针落到编辑区或另一个工具窗时，
 * 收起其余处于自动收起的工具窗。落在图标条、分隔条或弹出菜单（不在这棵树里）
 * 上不算离开。每个标签页各有一份布局，只认落在自己这棵树里的事件。
 */
function useAutoHide(
  store: ToolWindowLayoutStore,
  windows: ToolWindowDefinition[],
  rootRef: React.RefObject<HTMLElement | null>,
  editorRef: React.RefObject<HTMLElement | null>,
  enabled: boolean,
) {
  React.useEffect(() => {
    if (!enabled) return;
    const windowIds = new Set(windows.map((w) => w.id));
    const onEnter = (event: Event) => {
      if (!(event.target instanceof Node)) return;
      const target = keepAliveHome(event.target);
      if (target === null) return;
      if (!rootRef.current?.contains(target)) return;
      const el = target instanceof Element ? target : target.parentElement;
      const frame = el?.closest<HTMLElement>("[data-tool-window]") ?? null;
      const inEditor = editorRef.current?.contains(target) ?? false;
      if (frame === null && !inEditor) return;
      const into = frame?.dataset.toolWindow ?? null;
      const s = store.getState();
      for (const slot of SLOT_IDS) {
        const id = s.shown[slot];
        if (id === null || id === into) continue;
        // 清单里没有的窗口不在屏幕上，它的显示记录留着等它回来。
        if (!windowIds.has(id)) continue;
        if (resolvePresentation(modeOfWindow(s, id)).autoHide) s.hide(id);
      }
    };
    document.addEventListener("focusin", onEnter);
    document.addEventListener("pointerdown", onEnter, true);
    return () => {
      document.removeEventListener("focusin", onEnter);
      document.removeEventListener("pointerdown", onEnter, true);
    };
  }, [enabled, store, windows, rootRef, editorRef]);
}
