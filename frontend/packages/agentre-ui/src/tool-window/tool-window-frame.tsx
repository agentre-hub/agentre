import * as React from "react";
import { createPortal } from "react-dom";
import { Minus, MoreHorizontal } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import { DropdownMenu, DropdownMenuTrigger } from "../ui/dropdown-menu";

import { watchEmbeddedFocus } from "./embedded-focus";
import { FrameSlotsContext, type FrameSlots } from "./keep-alive/frame-slots";
import { keepAliveHome } from "./keep-alive/keep-alive-store";
import { useLayoutState, useToolWindowLayoutContext } from "./layout-context";
import type { FloatRect } from "./layout-model";
import { selectIsToolWindowShown } from "./layout-store";
import { ToolWindowMenuContent } from "./tool-window-menu";
import type { ToolWindowDefinition } from "./types";

/**
 * 工具窗此刻在哪儿画：停靠在槽位里、浮在编辑区上方（浮动模式）、或最大化占满
 * 工具窗区域。
 */
export type ToolWindowPresentation = "docked" | "float" | "maximized";

type Props = {
  window: ToolWindowDefinition;
  presentation?: ToolWindowPresentation;
  /** 焦点移到编辑区或其它工具窗时会自动收起（只用于标注，收起由布局负责）。 */
  autoHide?: boolean;
  /** 整个被最大化的另一个窗口盖住。 */
  covered?: boolean;
  className?: string;
  style?: React.CSSProperties;
};

/** 浮动窗没被拖过时的默认位置与大小：靠右上角。 */
const DEFAULT_FLOAT_STYLE: React.CSSProperties = {
  top: 12,
  right: 12,
  width: 340,
  height: 460,
};

/** 拖动时至少留这么多在工具窗区域里，免得拖丢。 */
const KEEP_VISIBLE = { x: 80, y: 32 };

/** 节点是否在这个外壳里；常驻层里的内容按它的占位算。 */
function holds(frame: HTMLElement | null, node: EventTarget | null): boolean {
  return frame?.contains(keepAliveHome(node as Node | null)) ?? false;
}

/**
 * 把 children 放进所在工具窗的标题栏（spec「终端与网页预览的标题栏同时承载各自的
 * 标签」）。不在工具窗外壳里时原地渲染。
 */
export function ToolWindowTitleBarSlot({
  children,
}: {
  children: React.ReactNode;
}) {
  const slots = React.useContext(FrameSlotsContext);
  if (slots === null) return <>{children}</>;
  return slots.titleBar ? createPortal(children, slots.titleBar) : null;
}

/** 所在工具窗外壳的按键处理；不在外壳里时为 null。 */
export function useToolWindowFrameKeys():
  | ((event: KeyboardEvent) => void)
  | null {
  return React.useContext(FrameSlotsContext)?.handleKey ?? null;
}

/**
 * 一个工具窗的外壳（spec「工具窗标题栏」）：带名称的区域，标题栏显示名称（带数量
 * 的工具窗跟着数字），⋯ 与「隐藏」平时不占眼，悬停或焦点落进来时出现；焦点在
 * 工具窗里时整圈描边。内容超出可视高度时在外壳内滚动。
 *
 * 被图标条点开时它自己把焦点拿进来（store 的 focusRequest），启动时恢复显示的
 * 工具窗不抢输入框的焦点。焦点在里面时：⇧Esc 隐藏、Esc 把焦点还给输入框、⇧⌘'
 * 最大化 / 还原。浮动时拖标题栏移动、拖右下角改大小，位置与大小记进布局。
 */
function ToolWindowFrameImpl({
  window: w,
  presentation = "docked",
  autoHide = false,
  covered = false,
  className,
  style,
}: Props) {
  const { t } = useUiTranslation();
  const { store, shortcuts, focusEditor, focusStripButton } =
    useToolWindowLayoutContext();
  const hide = useLayoutState((s) => s.hide);
  const toggleMaximize = useLayoutState((s) => s.toggleMaximize);
  const setFloatRect = useLayoutState((s) => s.setFloatRect);
  const floatRect = useLayoutState((s) =>
    presentation === "float" ? s.floatRect[w.id] : undefined,
  );
  const focusRequested = useLayoutState((s) => s.focusRequest === w.id);
  const clearFocusRequest = useLayoutState((s) => s.clearFocusRequest);
  const ref = React.useRef<HTMLElement>(null);

  React.useEffect(() => {
    if (!focusRequested) return;
    ref.current?.focus();
    clearFocusRequest();
  }, [focusRequested, clearFocusRequest]);

  const handleKey = React.useCallback(
    (event: KeyboardEvent) => {
      // 菜单等弹层经 React 树冒泡上来的按键不算「焦点在工具窗里」；弹层自己处理过
      // （例如 Esc 关菜单）的也不再处理。
      if (event.defaultPrevented) return;
      if (!holds(ref.current, event.target)) return;
      const action = shortcuts?.matchFocused(event) ?? null;
      if (action === null) return;
      event.preventDefault();
      if (action === "hide") {
        hide(w.id);
        focusEditor();
      } else if (action === "returnFocus") {
        // 「失焦自动收起」的工具窗随焦点离开由布局收起；浮动窗不收起。
        focusEditor();
      } else {
        toggleMaximize(w.id);
      }
    },
    [shortcuts, hide, focusEditor, toggleMaximize, w.id],
  );
  const onKeyDown = (e: React.KeyboardEvent<HTMLElement>) =>
    handleKey(e.nativeEvent);

  // 描边画在内容之上，由「焦点是否在工具窗内」这个事实决定渲不渲染（鼠标、键盘聚焦都算）。
  // 用原生 focusin / focusout：终端面板属于常驻宿主那棵 React 树，它的焦点事件不经
  // React 冒到外壳，但在 DOM 上就在窗口里。用 layout effect 挂，赶在上面那个「挂载即
  // 拿焦点」的 effect 之前。focusin 听在 document 上：拿着焦点的元素被移除时浏览器
  // 不发 focusout，焦点落回 body；下一次焦点落到任何地方都据此重新判定。
  // 焦点进入嵌入页面（网页预览的 iframe）时父文档也不发 focusin，只有窗口 blur，
  // document.activeElement 变成那个 iframe（常常要到 blur 之后才变）：blur 时与随后
  // 一拍各按 activeElement 判定一次，每个工具窗据同一个 activeElement 判定，最多一个亮。
  // 应用整体失焦时 activeElement 不是 iframe，不改动 focusout 已经给出的结果。焦点从
  // 嵌入页面回到父文档时同样不发 focusout / focusin（点在不可聚焦处时连目标都没有），
  // 只有窗口 focus：此时与随后一拍按 activeElement 判定。两个嵌入页面之间直接切换由
  // watchEmbeddedFocus 看着。
  const [focused, setFocused] = React.useState(false);
  React.useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const onFocusIn = (e: FocusEvent) => setFocused(holds(el, e.target));
    const onFocusOut = (e: FocusEvent) => {
      if (!holds(el, e.relatedTarget)) setFocused(false);
    };
    const syncEmbeddedFocus = () => {
      const active = document.activeElement;
      if (active instanceof HTMLIFrameElement) setFocused(holds(el, active));
    };
    const syncActiveFocus = () => setFocused(holds(el, document.activeElement));
    // 换位置时外壳是新的，焦点可能还留在常驻层的内容里。
    syncActiveFocus();
    let pendingSync: ReturnType<typeof setTimeout> | undefined;
    const syncNowAndNextTick = (sync: () => void) => {
      sync();
      clearTimeout(pendingSync);
      pendingSync = setTimeout(sync, 0);
    };
    const onWindowBlur = () => syncNowAndNextTick(syncEmbeddedFocus);
    const onWindowFocus = () => syncNowAndNextTick(syncActiveFocus);
    document.addEventListener("focusin", onFocusIn);
    // 听在 document 上：常驻层里的内容失焦时，事件不经过外壳。
    document.addEventListener("focusout", onFocusOut);
    window.addEventListener("blur", onWindowBlur);
    window.addEventListener("focus", onWindowFocus);
    const stopWatching = watchEmbeddedFocus(syncEmbeddedFocus);
    return () => {
      stopWatching();
      document.removeEventListener("focusin", onFocusIn);
      document.removeEventListener("focusout", onFocusOut);
      window.removeEventListener("blur", onWindowBlur);
      window.removeEventListener("focus", onWindowFocus);
      clearTimeout(pendingSync);
    };
  }, []);

  const [contentHovered, setContentHovered] = React.useState(false);
  const [titleBar, setTitleBar] = React.useState<HTMLElement | null>(null);
  const slots = React.useMemo<FrameSlots>(
    () => ({
      titleBar,
      handleKey,
      setContentHovered,
      releaseFocus: focusEditor,
      covered,
    }),
    [titleBar, handleKey, focusEditor, covered],
  );

  const trackPointer = (
    e: React.PointerEvent,
    next: (dx: number, dy: number, start: FloatRect) => FloatRect,
  ) => {
    const el = ref.current;
    if (e.button !== 0 || !el) return;
    e.preventDefault();
    if (!holds(el, document.activeElement)) el.focus({ preventScroll: true });
    const start: FloatRect = {
      x: el.offsetLeft,
      y: el.offsetTop,
      width: el.offsetWidth,
      height: el.offsetHeight,
    };
    const parent = el.parentElement;
    const onMove = (ev: PointerEvent) => {
      const rect = next(ev.clientX - e.clientX, ev.clientY - e.clientY, start);
      setFloatRect(w.id, keepInside(rect, parent));
    };
    const onUp = () => {
      document.removeEventListener("pointermove", onMove);
      document.removeEventListener("pointerup", onUp);
      document.removeEventListener("pointercancel", onUp);
      document.body.style.userSelect = "";
    };
    document.addEventListener("pointermove", onMove);
    document.addEventListener("pointerup", onUp);
    document.addEventListener("pointercancel", onUp);
    document.body.style.userSelect = "none";
  };

  const floating = presentation === "float";
  const onHeaderPointerDown = floating
    ? (e: React.PointerEvent) => {
        // 标题栏上的按钮照常点；拖的是标题栏本身。
        if ((e.target as Element).closest("button")) return;
        trackPointer(e, (dx, dy, s) => ({ ...s, x: s.x + dx, y: s.y + dy }));
      }
    : undefined;

  const floatStyle: React.CSSProperties | undefined = floating
    ? floatRect
      ? {
          left: floatRect.x,
          top: floatRect.y,
          width: floatRect.width,
          height: floatRect.height,
        }
      : DEFAULT_FLOAT_STYLE
    : undefined;

  return (
    <section
      ref={ref}
      aria-label={w.label}
      tabIndex={-1}
      data-tool-window={w.id}
      data-floating={floating}
      data-auto-hide={autoHide}
      data-maximized={presentation === "maximized"}
      data-focused={focused || undefined}
      data-content-hovered={contentHovered || undefined}
      data-keep-alive-cover={presentation === "docked" ? undefined : ""}
      onKeyDown={onKeyDown}
      style={{ ...floatStyle, ...style }}
      className={cn(
        // 圆角与对话卡相同；停靠的再与它同一卡片阴影（--sheet-shadow），浮动 / 最大化
        // 保持浮层阴影。
        "group/tool-window flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden rounded-xl bg-sheet outline-none",
        presentation === "docked" && "shadow-[var(--sheet-shadow)]",
        presentation !== "float" && "relative",
        // 盖在工具窗区域上方的那几种：所在的覆盖层不接指针，它们自己接。
        presentation !== "docked" && "pointer-events-auto",
        floating &&
          "absolute max-h-[calc(100%-16px)] max-w-[calc(100%-16px)] shadow-overlay",
        className,
      )}
    >
      <div
        data-tool-window-title-bar=""
        onPointerDown={onHeaderPointerDown}
        className={cn(
          "flex h-8 shrink-0 items-center gap-1 pr-1 pl-3",
          floating && "cursor-move select-none",
        )}
      >
        <h3 className="flex min-w-0 items-baseline gap-1.5 text-xs font-semibold text-foreground">
          <span className="truncate">{w.label}</span>
          {w.count != null ? (
            <span className="shrink-0 font-mono text-3xs font-normal text-muted-foreground">
              {w.count}
            </span>
          ) : null}
        </h3>
        {w.titleExtra}
        {/* 工具窗自己的标题栏内容（终端 / 网页预览的标签）经 ToolWindowTitleBarSlot 挂到这里。 */}
        <div
          ref={setTitleBar}
          className="flex h-full min-w-0 flex-1 items-center"
        />
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={t("toolWindows.options", { name: w.label })}
              title={t("toolWindows.options", { name: w.label })}
              className={HEADER_ACTION_CLASS}
            >
              <MoreHorizontal aria-hidden="true" />
            </Button>
          </DropdownMenuTrigger>
          <ToolWindowMenuContent
            id={w.id}
            items={w.menuItems}
            align="end"
            onCloseAutoFocus={(e) => {
              // 菜单把自己所在的窗口关掉了：⋯ 按钮已不在，焦点回到图标条。换模式、移槽位
              // 只是挪到别处渲染，焦点由新的外壳接走。
              const s = store.getState();
              const listed = s.windowIds.includes(w.id);
              if (listed && selectIsToolWindowShown(w.id)(s)) return;
              e.preventDefault();
              focusStripButton(w.id);
            }}
          />
        </DropdownMenu>
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          aria-label={t("toolWindows.hide")}
          title={t("toolWindows.hide")}
          onClick={() => {
            hide(w.id);
            focusStripButton(w.id);
          }}
          className={HEADER_ACTION_CLASS}
        >
          <Minus aria-hidden="true" />
        </Button>
      </div>
      <div className="flex min-h-0 flex-1 flex-col overflow-auto">
        <FrameSlotsContext.Provider value={slots}>
          {w.content}
        </FrameSlotsContext.Provider>
      </div>
      {floating ? (
        <span
          aria-hidden="true"
          onPointerDown={(e) =>
            trackPointer(e, (dx, dy, s) => ({
              ...s,
              width: s.width + dx,
              height: s.height + dy,
            }))
          }
          data-keep-alive-cover=""
          className="absolute right-0 bottom-0 size-3 cursor-nwse-resize touch-none"
        />
      ) : null}
      {focused ? (
        <span
          aria-hidden="true"
          data-tool-window-focus-ring=""
          className="pointer-events-none absolute inset-0 rounded-[inherit] shadow-[inset_0_0_0_2px_var(--ring)]"
        />
      ) : null}
    </section>
  );
}

/** ⋯ 与「隐藏」：悬停或焦点落进工具窗时出现；菜单开着时保持可见。 */
const HEADER_ACTION_CLASS =
  "opacity-0 group-focus-within/tool-window:opacity-100 group-hover/tool-window:opacity-100 group-data-[content-hovered]/tool-window:opacity-100 group-data-[focused]/tool-window:opacity-100 focus-visible:opacity-100 data-[state=open]:opacity-100";

/** 浮动窗拖动后至少有一角留在工具窗区域里。 */
function keepInside(rect: FloatRect, parent: HTMLElement | null): FloatRect {
  const width = parent?.clientWidth ?? 0;
  const height = parent?.clientHeight ?? 0;
  if (width <= 0 || height <= 0) return rect;
  return {
    ...rect,
    x: Math.min(rect.x, width - KEEP_VISIBLE.x),
    y: Math.min(rect.y, height - KEEP_VISIBLE.y),
  };
}

export const ToolWindowFrame = React.memo(ToolWindowFrameImpl);
