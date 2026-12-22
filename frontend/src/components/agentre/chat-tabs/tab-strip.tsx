// frontend/src/components/agentre/chat-tabs/tab-strip.tsx
import * as React from "react";
import { Pin, PinOff, X, XCircle, ArrowRightFromLine } from "lucide-react";
import { useTranslation } from "react-i18next";

import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
  TooltipProvider,
  cn,
} from "@agentre-hub/agentre-ui";

import { useChatTabsStore } from "@/stores/chat-tabs-store";

import { Tab } from "./tab";
import { TabOverflowMenu } from "./tab-overflow-menu";
import { TabTooltip, createHoverCardGate } from "./tab-tooltip";
import { useHiddenTabIds } from "./use-hidden-tab-ids";
import { useTabStripDrag } from "./use-tab-strip-drag";
import { useTabStripScroll } from "./use-tab-strip-scroll";
import { useTabsView, type TabView } from "./use-tabs-view";

export function TabStrip({
  hiddenTabIds: hiddenTabIdsOverride,
}: {
  hiddenTabIds?: ReadonlySet<string>;
} = {}) {
  const sortedTabs = useTabsView();
  const tabs = useChatTabsStore((s) => s.tabs);
  const activeTabId = useChatTabsStore((s) => s.activeTabId);
  const setActive = useChatTabsStore((s) => s.setActive);
  const closeTab = useChatTabsStore((s) => s.closeTab);
  const closeOthers = useChatTabsStore((s) => s.closeOthers);
  const closeTabsToRight = useChatTabsStore((s) => s.closeTabsToRight);
  const promoteCurrent = useChatTabsStore((s) => s.promoteCurrent);
  const togglePin = useChatTabsStore((s) => s.togglePin);
  const moveTab = useChatTabsStore((s) => s.moveTab);

  const tabIds = React.useMemo(() => tabs.map((t) => t.id), [tabs]);

  // 溢出按钮要知道哪些 tab 被挤出可视区。happy-dom 没有 IntersectionObserver，
  // 测试经 hiddenTabIds 注入；生产不传，走观察器。
  const scrollerRef = React.useRef<HTMLDivElement>(null);
  const observedHidden = useHiddenTabIds(scrollerRef, tabIds);
  const hiddenTabIds = hiddenTabIdsOverride ?? observedHidden;
  useTabStripScroll(scrollerRef, activeTabId);

  // 拖拽期间压住悬停卡：指针一路扫过别的 Tab，卡片会一张张弹出来跟着跑。
  const [hoverCards] = React.useState(createHoverCardGate);

  const {
    keyboardGrabId,
    onPointerDown: onDragPointerDown,
    onKeyDown: onDragKeyDown,
    onBlur: onDragBlur,
  } = useTabStripDrag({
    scrollerRef,
    tabIds,
    hoverCards,
    onMoveTab: moveTab,
  });

  // 稳定回调（按 tabId 分派）：即使 TabStrip 重渲染，React.memo(TabBody) 也不会因为
  // 内联闭包重建而被打穿。
  const handleDoublePromote = React.useCallback(
    (tabId: string) => {
      setActive(tabId);
      promoteCurrent();
    },
    [setActive, promoteCurrent],
  );

  return (
    <div
      role="tablist"
      className="flex h-[38px] shrink-0 items-center overflow-hidden bg-chrome"
    >
      {/* pl-5 = 内容页圆角 12px + 反向圆角 8px：第一个 tab 的反向圆角落在内容页平直的
          上沿；pr-2 让最后一个 tab 的反向圆角在滚到底时不被裁掉。
          isolate：所有 tab 共用这一个层叠上下文（tab 在负层、活动 tab 高一层、项目色线
          再高一层、键盘焦点环在最上、拖拽中浮起的 tab 在 z-20）。各个外壳自成层的话，
          后一格的悬停底会画在前一格活动 tab 的反向圆角之上，项目色线也会被反向圆角咬出缺口。
          data-dragging-tabs：拖拽期间由 CSS 统一压住兄弟 tab 的指针与 :hover 重排、
          仅给被拖项开启 will-change-transform（避免整排 tab 同时建/拆 GPU 图层）、
          在 scroller 本身设 grabbing 光标（不改 body.style 避免触发隐藏 ChatPanel 全量样式重算），
          并给非活动拖拽源铺上实底防止文字透叠。 */}
      <div
        ref={scrollerRef}
        className={cn(
          "scrollbar-none isolate flex h-full min-h-0 min-w-0 flex-1 items-center overflow-x-auto overflow-y-hidden pl-5 pr-2",
          "[&[data-dragging-tabs=true]]:cursor-grabbing",
          "[&[data-dragging-tabs=true]_[role=tab]]:pointer-events-none",
          "[&[data-dragging-tabs=true]>[data-dragging=true]]:z-20",
          "[&[data-dragging-tabs=true]>[data-dragging=true]]:will-change-transform",
          "[&[data-dragging-tabs=true]>[data-dragging=true]>[role=tab][data-active=false]]:rounded-t-xl",
          "[&[data-dragging-tabs=true]>[data-dragging=true]>[role=tab][data-active=false]]:bg-tab-hover",
        )}
      >
        {/* 悬停卡的延迟由这一个 Provider 统一管：首次停 400ms，卡片开过之后 0.5s 内滑到
            相邻 Tab 立刻换卡，不再每格重新等。 */}
        <TooltipProvider delayDuration={400} skipDelayDuration={500}>
          {sortedTabs.map((t, idx) => {
            const isLast = idx === sortedTabs.length - 1;
            // 项目色线连成整段：只在前 / 后一格没有线的那一头收成圆头。
            const lineStart = !sortedTabs[idx - 1]?.projectColor;
            const lineEnd = !sortedTabs[idx + 1]?.projectColor;
            return (
              <TabTooltip
                key={t.id}
                title={t.title}
                projectChain={t.projectChain}
                projectColor={t.projectColor}
                status={t.status}
                reason={t.reason}
                bgAgents={t.bgAgents}
                bgCommands={t.bgCommands}
                worktreeBranch={t.worktreeBranch}
                keyboardIndex={idx < 9 ? idx + 1 : null}
                lastMessageAt={t.lastMessageAt}
                gate={hoverCards}
              >
                <SortableTab
                  data-tab-id={t.id}
                  tab={t}
                  active={t.id === activeTabId}
                  isLast={isLast}
                  lineStart={lineStart}
                  lineEnd={lineEnd}
                  keyboardGrabbed={keyboardGrabId === t.id}
                  onDragPointerDown={onDragPointerDown}
                  onDragKeyDown={onDragKeyDown}
                  onDragBlur={onDragBlur}
                  onActivate={setActive}
                  onClose={closeTab}
                  onDoublePromote={handleDoublePromote}
                  onTogglePin={togglePin}
                  onCloseOthers={closeOthers}
                  onCloseToRight={closeTabsToRight}
                />
              </TabTooltip>
            );
          })}
        </TooltipProvider>
      </div>
      {sortedTabs.length > 0 ? (
        <div className="flex h-full items-center gap-1 px-1">
          <TabOverflowMenu hiddenTabIds={hiddenTabIds} />
        </div>
      ) : null}
    </div>
  );
}

type TabBodyProps = {
  tab: TabView;
  active: boolean;
  isLast: boolean;
  /** 项目色线这一段是不是整段的头 / 尾（前 / 后一格没有线）。 */
  lineStart: boolean;
  lineEnd: boolean;
  onActivate: (id: string) => void;
  onClose: (id: string) => void;
  onDoublePromote: (id: string) => void;
  onTogglePin: (id: string) => void;
  onCloseOthers: (id: string) => void;
  onCloseToRight: (id: string) => void;
};

type SortableTabProps = TabBodyProps & {
  keyboardGrabbed: boolean;
  onDragPointerDown: (
    tabId: string,
    e: React.PointerEvent<HTMLSpanElement>,
  ) => void;
  onDragKeyDown: (
    tabId: string,
    e: React.KeyboardEvent<HTMLSpanElement>,
  ) => void;
  onDragBlur: (tabId: string, e: React.FocusEvent<HTMLSpanElement>) => void;
} & Omit<React.HTMLAttributes<HTMLSpanElement>, "children">;

function preventNativeDrag(e: React.DragEvent<HTMLSpanElement>) {
  e.preventDefault();
}

/**
 * 可排序的外壳：承载拖拽监听与键盘焦点停靠。指针拖拽期间位移直接写在这个 DOM 节点的
 * `transform` 上，零 React 重渲染；内部 Tab 本体 + 右键菜单仍包在 memo 的 TabBody 里，
 * 避免无关 Tab 在其他会话状态变化时重绘。
 */
const SortableTab = React.forwardRef<HTMLSpanElement, SortableTabProps>(
  function SortableTab(
    {
      tab,
      active,
      isLast,
      lineStart,
      lineEnd,
      keyboardGrabbed,
      onDragPointerDown,
      onDragKeyDown,
      onDragBlur,
      onActivate,
      onClose,
      onDoublePromote,
      onTogglePin,
      onCloseOthers,
      onCloseToRight,
      onPointerDown: restPointerDown,
      onKeyDown: restKeyDown,
      onBlur: restBlur,
      ...rest
    },
    forwardedRef,
  ) {
    const handlePointerDown = React.useCallback(
      (e: React.PointerEvent<HTMLSpanElement>) => {
        restPointerDown?.(e);
        onDragPointerDown(tab.id, e);
      },
      [restPointerDown, onDragPointerDown, tab.id],
    );

    const handleKeyDown = React.useCallback(
      (e: React.KeyboardEvent<HTMLSpanElement>) => {
        restKeyDown?.(e);
        onDragKeyDown(tab.id, e);
      },
      [restKeyDown, onDragKeyDown, tab.id],
    );

    const handleBlur = React.useCallback(
      (e: React.FocusEvent<HTMLSpanElement>) => {
        restBlur?.(e);
        onDragBlur(tab.id, e);
      },
      [restBlur, onDragBlur, tab.id],
    );

    return (
      <span
        ref={forwardedRef}
        role="button"
        tabIndex={0}
        aria-pressed={keyboardGrabbed ? "true" : undefined}
        draggable={false}
        // 键盘焦点停在这一层（role="button" + tabIndex=0），不是里面的 role="tab"。
        // 这一层填满会裁剪的标签条，向外的焦点环三边都被切掉，所以向内画。向内的环落在
        // 自己的盒子里，而定位的子元素画在父元素的 outline 之上——带底色的标签页会把环
        // 整块盖住。所以标签页沉到 Tab 条那个层叠上下文的负层（见 Tab 的 -z-10 / -z-[9]），
        // 顺序才是「标签页 → 色线 → 环」。
        // relative：项目色线按这一格定位。
        // pointer-events-none：标签页沉在负层后，这一层的盒子在命中测试里压在它上面，
        // 点击会全落在这一层、到不了标签页（切不了 tab、× 点不到）。这一层不接指针、
        // 标签页接（Tab 的 pointer-events-auto），事件从标签页冒泡上来，拖拽与悬停卡
        // 照样挂在这一层；右键菜单挂在标签页本身。
        // @container + flex-[0_1_240px]：每格的宽度只在这里分配——都从 240px 起、等比压缩，
        // 压到统一下限 136px 为止（活动与非活动同宽，点击切 Tab 不再突然变宽或推挤邻居；
        // 136px 严格低于 140px 胶囊收起线，窄档时理由胶囊让位给角标，给标题留足空间），
        // 再多就横向滚动（useTabStripScroll）。
        className="pointer-events-none relative @container inline-flex h-full min-w-[136px] max-w-[240px] flex-[0_1_240px] focus-visible:focus-outline-inset"
        {...rest}
        onPointerDown={handlePointerDown}
        onDragStart={preventNativeDrag}
        onKeyDown={handleKeyDown}
        onBlur={handleBlur}
      >
        <TabBody
          tab={tab}
          active={active}
          isLast={isLast}
          lineStart={lineStart}
          lineEnd={lineEnd}
          onActivate={onActivate}
          onClose={onClose}
          onDoublePromote={onDoublePromote}
          onTogglePin={onTogglePin}
          onCloseOthers={onCloseOthers}
          onCloseToRight={onCloseToRight}
        />
      </span>
    );
  },
);

const TabBody = React.memo(function TabBody({
  tab,
  active,
  isLast,
  lineStart,
  lineEnd,
  onActivate,
  onClose,
  onDoublePromote,
  onTogglePin,
  onCloseOthers,
  onCloseToRight,
}: TabBodyProps) {
  const { t } = useTranslation();

  const handleActivate = React.useCallback(
    () => onActivate(tab.id),
    [onActivate, tab.id],
  );
  const handleClose = React.useCallback(
    () => onClose(tab.id),
    [onClose, tab.id],
  );
  const handleDoublePromote = React.useCallback(
    () => onDoublePromote(tab.id),
    [onDoublePromote, tab.id],
  );
  const handleTogglePin = React.useCallback(
    () => onTogglePin(tab.id),
    [onTogglePin, tab.id],
  );
  const handleCloseOthers = React.useCallback(
    () => onCloseOthers(tab.id),
    [onCloseOthers, tab.id],
  );
  const handleCloseToRight = React.useCallback(
    () => onCloseToRight(tab.id),
    [onCloseToRight, tab.id],
  );

  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>
        <Tab
          title={tab.title}
          forked={tab.forked}
          kind={tab.kind}
          avatar={tab.avatar}
          active={active}
          isPreview={tab.isPreview}
          isPinned={tab.isPinned}
          status={tab.status}
          projectColor={tab.projectColor}
          pillText={tab.pillText}
          reason={tab.reason}
          onActivate={handleActivate}
          onClose={handleClose}
          onDoublePromote={handleDoublePromote}
        />
      </ContextMenuTrigger>
      {/* 项目色线画在外壳上、比所有 tab 高一层：贴底、从活动 tab 下面穿过，不被它的
          反向圆角咬出缺口；相邻两格首尾相接成一整段。 */}
      {tab.projectColor ? (
        <span
          data-testid="tab-project-line"
          aria-hidden="true"
          className={cn(
            "pointer-events-none absolute inset-x-0 bottom-0 -z-[8] h-[2px]",
            lineStart && "rounded-l-full",
            lineEnd && "rounded-r-full",
          )}
          style={{
            backgroundColor: tab.projectColor,
            opacity: tab.worktree ? 0.4 : 1,
          }}
        />
      ) : null}
      <ContextMenuContent>
        <ContextMenuItem onSelect={handleTogglePin}>
          {tab.isPinned ? <PinOff /> : <Pin />}
          <span>
            {tab.isPinned
              ? t("chatTabs.actions.unpin")
              : t("chatTabs.actions.pin")}
          </span>
        </ContextMenuItem>
        <ContextMenuSeparator />
        <ContextMenuItem onSelect={handleClose}>
          <X />
          <span>{t("common.close")}</span>
        </ContextMenuItem>
        <ContextMenuItem onSelect={handleCloseOthers}>
          <XCircle />
          <span>{t("chatTabs.actions.closeOthers")}</span>
        </ContextMenuItem>
        <ContextMenuItem onSelect={handleCloseToRight} disabled={isLast}>
          <ArrowRightFromLine />
          <span>{t("chatTabs.actions.closeRight")}</span>
        </ContextMenuItem>
      </ContextMenuContent>
    </ContextMenu>
  );
});
