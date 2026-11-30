import * as React from "react";
import { useTranslation } from "react-i18next";

import { cn } from "@agentre-hub/agentre-ui";
import {
  MIN_EDITOR_WIDTH,
  RIGHT_WIDTH_LIMITS,
  SLOT_IDS,
  resolvePresentation,
  useToolWindowLayout,
  type SlotId,
} from "@/stores/tool-window-layout-store";

import { ToolWindowLayoutContext } from "./layout-context";
import { ToolWindowDivider } from "./tool-window-divider";
import {
  ToolWindowFrame,
  type ToolWindowPresentation,
} from "./tool-window-frame";
import { ToolWindowStrip } from "./tool-window-strip";
import type { ToolWindowDefinition } from "./types";

type Props = {
  /** 已注册的工具窗；没注册的工具窗不出图标，它所在的槽位按空槽处理。 */
  windows: ToolWindowDefinition[];
  /**
   * 新建会话提示页（尚未发出首条消息）不显示图标条与工具窗（spec「新建会话
   * 提示页」）。隐藏时编辑区仍渲染在同一个位置，里面的输入框不会因此重新挂载。
   */
  hidden?: boolean;
  /** 编辑区：对话内容页（以及暂时还在它右边的文件预览列）。 */
  children: React.ReactNode;
};

type Placed = {
  window: ToolWindowDefinition;
  slot: SlotId;
  presentation: ToolWindowPresentation;
  autoHide: boolean;
};

/**
 * 对话页的工具窗骨架（spec「工具窗布局」）：编辑区在左，下方是底部左 / 底部右
 * 两个槽位；右侧是右上 / 右下两个槽位，最右边是常驻图标条。每个槽位同一时刻
 * 最多显示一个工具窗；同侧两个槽位都有工具窗时分屏（右侧上下分、底部左右分），
 * 四条分隔条都可拖。停靠的工具窗在任何窗口宽度下都停靠（2026-11-28 去掉了窄窗口
 * 改浮动的规则）；浮动窗与最大化的工具窗盖在工具窗区域上方，不占槽位。
 *
 * 编辑区永远是这棵树里的同一个位置——槽位、覆盖层与图标条只作为它的兄弟出现或
 * 消失。
 */
export function ToolWindowLayout({ windows, hidden = false, children }: Props) {
  const { t } = useTranslation();
  const rootRef = React.useRef<HTMLDivElement>(null);
  const workRef = React.useRef<HTMLDivElement>(null);
  const editorColumnRef = React.useRef<HTMLDivElement>(null);
  const editorRef = React.useRef<HTMLDivElement>(null);
  const [dragTarget, setDragTarget] = React.useState<SlotId | null>(null);
  const placed = usePlacedWindows(windows);

  useAutoHide(rootRef, editorRef, !hidden);

  const context = React.useMemo(
    () => ({
      focusEditor: () => {
        // 输入框是编辑区里可编辑的文本框；编辑消息时转录里还会多出一个，主输入框
        // 在最下面，取最后一个。
        const boxes = editorRef.current?.querySelectorAll<HTMLElement>(
          '[contenteditable="true"][role="textbox"]',
        );
        boxes?.[boxes.length - 1]?.focus();
      },
    }),
    [],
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
      <div ref={rootRef} className="relative flex min-h-0 min-w-0 flex-1">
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
            onDragTargetChange={setDragTarget}
          />
        )}
      </div>
    </ToolWindowLayoutContext.Provider>
  );
}

/**
 * 每个槽位此刻显示的、已注册的工具窗放在哪儿画。显示的是没注册的工具窗时按空槽
 * 处理。
 */
function usePlacedWindows(windows: ToolWindowDefinition[]): Placed[] {
  const shown = useToolWindowLayout((s) => s.shown);
  const mode = useToolWindowLayout((s) => s.mode);
  const maximized = useToolWindowLayout((s) => s.maximized);
  return React.useMemo(() => {
    const out: Placed[] = [];
    for (const slot of SLOT_IDS) {
      const id = shown[slot];
      const def = id === null ? undefined : windows.find((w) => w.id === id);
      if (def === undefined) continue;
      const { floating, autoHide } = resolvePresentation(mode[def.id]);
      const presentation: ToolWindowPresentation =
        maximized === def.id ? "maximized" : floating ? "float" : "docked";
      out.push({ window: def, slot, presentation, autoHide });
    }
    return out;
  }, [windows, shown, mode, maximized]);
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
  const basis = useToolWindowLayout((s) =>
    kind === "right"
      ? rightWidthCss(s.rightWidth, "row")
      : `${s.ratios.bottom * 100}%`,
  );
  const split = useToolWindowLayout(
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
          />
        </div>
      ) : null}
    </aside>
  );
}

const SLOT_LABEL_KEYS: Record<SlotId, string> = {
  rightTop: "toolWindows.slots.rightTop",
  rightBottom: "toolWindows.slots.rightBottom",
  bottomLeft: "toolWindows.slots.bottomLeft",
  bottomRight: "toolWindows.slots.bottomRight",
};

/** 拖动图标换槽时，目标槽位整块高亮并标出槽位名（spec「拖动换槽」）。 */
function SlotHighlight({ slot }: { slot: SlotId }) {
  const { t } = useTranslation();
  const ratios = useToolWindowLayout((s) => s.ratios);
  const right = useToolWindowLayout((s) =>
    rightWidthCss(s.rightWidth, "workArea"),
  );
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
  rootRef: React.RefObject<HTMLElement | null>,
  editorRef: React.RefObject<HTMLElement | null>,
  enabled: boolean,
) {
  React.useEffect(() => {
    if (!enabled) return;
    const onEnter = (event: Event) => {
      const target = event.target;
      if (!(target instanceof Node)) return;
      if (!rootRef.current?.contains(target)) return;
      const el = target instanceof Element ? target : target.parentElement;
      const frame = el?.closest<HTMLElement>("[data-tool-window]") ?? null;
      const inEditor = editorRef.current?.contains(target) ?? false;
      if (frame === null && !inEditor) return;
      const into = frame?.dataset.toolWindow ?? null;
      const s = useToolWindowLayout.getState();
      for (const slot of SLOT_IDS) {
        const id = s.shown[slot];
        if (id === null || id === into) continue;
        if (resolvePresentation(s.mode[id]).autoHide) s.hide(id);
      }
    };
    document.addEventListener("focusin", onEnter);
    document.addEventListener("pointerdown", onEnter, true);
    return () => {
      document.removeEventListener("focusin", onEnter);
      document.removeEventListener("pointerdown", onEnter, true);
    };
  }, [enabled, rootRef, editorRef]);
}
