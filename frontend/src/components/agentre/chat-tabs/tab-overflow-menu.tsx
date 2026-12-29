// frontend/src/components/agentre/chat-tabs/tab-overflow-menu.tsx
import { ChevronDown, Loader2, Pin, X } from "lucide-react";
import { useTranslation } from "react-i18next";

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
  SessionForkMark,
  cn,
  statusConfig,
} from "@agentre-hub/agentre-ui";

import { reasonToDisplayStatus } from "@/lib/attention-display";
import { useChatTabsStore } from "@/stores/chat-tabs-store";

import { attentionBadgeOf } from "./attention-badge";
import { useTabsView } from "./use-tabs-view";

export function TabOverflowMenu({
  hiddenTabIds,
}: {
  /** 当前滚出 tab 条可视区的 tab id；不传即视为都可见。 */
  hiddenTabIds?: ReadonlySet<string>;
} = {}) {
  const { t } = useTranslation();
  // 与 Tab 条保持同一顺序，使 ⌘1–⌘9 标号与真实快捷键（ChatTabsShortcuts）严格一致。
  const sortedTabs = useTabsView();

  const activeTabId = useChatTabsStore((s) => s.activeTabId);
  const setActive = useChatTabsStore((s) => s.setActive);
  const closeTab = useChatTabsStore((s) => s.closeTab);

  // 滚出可视区、又需要你的 tab 计数（留在可视区的，角标和标题就在眼前）。正看着的活动 tab 不算；
  // 子代理在跑只是通报，也不算（口径见 attentionBadgeOf）。
  const unseen = sortedTabs.filter(
    (v) =>
      v.id !== activeTabId &&
      attentionBadgeOf(v.reason) !== null &&
      hiddenTabIds?.has(v.id),
  );
  const unseenHasError = unseen.some((v) => v.reason === "error");

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          aria-label={t("chatTabs.overflow.openMenu")}
          className="relative inline-flex size-7 items-center justify-center rounded-md hover:bg-accent"
        >
          <ChevronDown className="size-3.5" aria-hidden="true" />
          {unseen.length > 0 ? (
            // 实心：要和 tab 方块上的角标同一档醒目；有出错就用出错色。
            <span
              data-testid="tab-overflow-attention-count"
              className={cn(
                "absolute -right-0.5 -top-0.5 inline-flex min-w-3.5 items-center justify-center rounded-full px-1 text-[9px] font-semibold shadow-[0_0_0_2px_var(--chrome)]",
                unseenHasError
                  ? "bg-status-error text-destructive-foreground"
                  : "bg-status-waiting-badge text-status-waiting-foreground",
              )}
            >
              {unseen.length}
            </span>
          ) : null}
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" sideOffset={4} className="w-96 p-0">
        <div className="px-3 py-2 font-mono text-2xs font-semibold uppercase tracking-wider text-muted-foreground">
          {t("chatTabs.overflow.openTabs", { count: sortedTabs.length })}
        </div>
        <div className="flex flex-col py-1">
          {sortedTabs.map((tab, idx) => {
            // 颜色与其余状态记号同源（未读与侧栏一样画等待色）；闲置那一格留透明占位，
            // 保住行内对齐。运行中用微转圈替代静态点。
            const shown = reasonToDisplayStatus(tab.reason, tab.status);
            const dotCls =
              shown === "idle" ? null : statusConfig[shown].dotClassName;
            const pillCls = statusConfig[shown].pillClassName;
            const emphasize =
              tab.id !== activeTabId && attentionBadgeOf(tab.reason) !== null;
            return (
              <div
                key={tab.id}
                className="group/row relative flex items-center"
              >
                <DropdownMenuItem
                  data-active={tab.id === activeTabId}
                  current={tab.id === activeTabId}
                  onSelect={() => setActive(tab.id)}
                  className="h-7 w-full gap-2 rounded-none pr-8 pl-3 text-xs"
                >
                  {shown === "running" ? (
                    <Loader2
                      data-testid="overflow-row-running-spinner"
                      aria-hidden="true"
                      className="size-3 shrink-0 animate-spin text-status-running"
                    />
                  ) : (
                    <span
                      data-testid="overflow-row-status-dot"
                      aria-hidden="true"
                      className={cn(
                        "size-1.5 shrink-0 rounded-full",
                        dotCls ?? "bg-transparent",
                      )}
                    />
                  )}
                  <span
                    className="inline-flex size-4 shrink-0 items-center justify-center rounded-sm"
                    style={{ backgroundColor: tab.avatar.color }}
                  >
                    <span className="text-[9px] font-semibold text-agent-foreground">
                      {tab.avatar.letter}
                    </span>
                  </span>
                  {tab.isPinned ? (
                    <Pin
                      data-testid="overflow-row-pin-icon"
                      aria-hidden="true"
                      className="size-2.5 shrink-0 rotate-[30deg] text-primary"
                    />
                  ) : null}
                  {tab.forked ? <SessionForkMark /> : null}
                  <span
                    className={cn(
                      "min-w-0 flex-1 truncate whitespace-nowrap",
                      emphasize && "font-medium text-foreground",
                    )}
                  >
                    {tab.title}
                  </span>
                  {tab.pillText ? (
                    <span
                      className={cn(
                        "inline-flex shrink-0 items-center rounded-sm px-1.5 text-[9px] font-semibold",
                        pillCls,
                      )}
                    >
                      {tab.pillText}
                    </span>
                  ) : null}
                  {tab.projectColor ? (
                    <span
                      data-testid="overflow-row-project-chip"
                      aria-hidden="true"
                      className="h-3 w-1 shrink-0 rounded-sm"
                      style={{ backgroundColor: tab.projectColor }}
                    />
                  ) : null}
                  {idx < 9 ? (
                    <kbd className="shrink-0 rounded-sm bg-button-fill px-1 font-mono text-2xs text-muted-foreground">
                      ⌘{idx + 1}
                    </kbd>
                  ) : null}
                </DropdownMenuItem>
                <button
                  type="button"
                  aria-label={t("chatTabs.actions.closeTab")}
                  className="absolute right-2 inline-flex size-4 items-center justify-center rounded-sm text-muted-foreground opacity-0 hover:bg-button-fill hover:text-foreground group-hover/row:opacity-100 focus-visible:opacity-100"
                  onClick={(e) => {
                    e.stopPropagation();
                    closeTab(tab.id);
                  }}
                >
                  <X className="size-2.5" aria-hidden="true" />
                </button>
              </div>
            );
          })}
        </div>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
