// ⌘K 命令面板的结果列表：按固定顺序渲染五个分组（当前对话 / 跳转 / 对话列表 / 新建 / 外观），
// 过滤空分组、展示每项当前绑定的快捷键，并用 scoreSuggestion（含拼音）过滤与选出最佳匹配。

import * as React from "react";
import { Command as CommandPrimitive } from "cmdk";
import { useTranslation } from "react-i18next";
import { cn, splitMatch, useTheme } from "@agentre-hub/agentre-ui";

import { clampSessionTitle } from "@/lib/session-title";
import { useActiveChatActionsStore } from "@/stores/active-chat-actions-store";
import {
  selectHasClosedTabs,
  useChatTabsStore,
  type ChatTab,
} from "@/stores/chat-tabs-store";
import { useSessionIndexFilterStore } from "@/stores/session-index-filter-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSidebarAxisStore } from "@/stores/sidebar-axis-store";

import { formatChord } from "../../shortcuts/format";
import { getDef } from "../../shortcuts/registry";
import { useOptionalShortcutsContext } from "../../shortcuts/shortcuts-provider";
import { buildAppearanceGroup } from "./appearance-commands";
import { buildChatListGroup } from "./chat-list-commands";
import { buildCurrentChatGroup } from "./current-chat-commands";
import { buildJumpGroup } from "./jump-commands";
import { buildNewGroup } from "./new-commands";
import { rankCommandGroups } from "./rank-commands";
import type { CommandEntry, CommandGroup, CommandRunContext } from "./types";

const GROUP_CLASSNAME =
  "px-1 pb-1 [&_[cmdk-group-heading]]:truncate [&_[cmdk-group-heading]]:px-3 [&_[cmdk-group-heading]]:pb-1 [&_[cmdk-group-heading]]:pt-2 [&_[cmdk-group-heading]]:text-2xs [&_[cmdk-group-heading]]:font-semibold [&_[cmdk-group-heading]]:tracking-wide [&_[cmdk-group-heading]]:text-muted-foreground";

const ITEM_CLASSNAME =
  "group/cmditem flex items-center gap-3 rounded-md px-3 py-2 outline-none transition-colors data-[selected=true]:bg-accent data-[selected=true]:text-accent-foreground";

function resolveActiveTabTitle(
  activeTab: ChatTab | undefined,
  metaTitle: string | undefined,
  t: ReturnType<typeof useTranslation>["t"],
): string {
  if (!activeTab) return "";
  if (activeTab.meta.kind === "session") {
    return clampSessionTitle(
      metaTitle?.trim() ||
        activeTab.title?.trim() ||
        t("chatTabs.fallbackSession"),
    );
  }
  if (activeTab.meta.kind === "peer") {
    return clampSessionTitle(
      activeTab.title?.trim() || t("chatTabs.peer.title"),
    );
  }
  if (activeTab.meta.kind === "terminal") {
    return clampSessionTitle(
      activeTab.title?.trim() || t("chatTabs.terminal.title"),
    );
  }
  return clampSessionTitle(
    activeTab.title?.trim() || t("chatTabs.fallbackSession"),
  );
}

export type CommandsListProps = {
  query: string;
  runCtx: CommandRunContext;
  onSelectableChange: (
    selectableKeys: string[],
    preferredKey: string | undefined,
  ) => void;
};

export function CommandsList({
  query,
  runCtx,
  onSelectableChange,
}: CommandsListProps) {
  const { t } = useTranslation();
  const shortcuts = useOptionalShortcutsContext();
  const { effectiveTheme, setThemePreference } = useTheme();

  const activeTab = useChatTabsStore((s) =>
    s.activeTabId ? s.tabs.find((tab) => tab.id === s.activeTabId) : undefined,
  );
  const activeSessionId =
    activeTab?.meta.kind === "session" ? activeTab.meta.sessionId : 0;
  const metaTitle = useSessionMetaStore((s) =>
    activeSessionId > 0 ? s.metas.get(activeSessionId)?.title : undefined,
  );
  const chatActions = useActiveChatActionsStore((s) =>
    activeSessionId > 0 ? s.entries.get(activeSessionId) : undefined,
  );
  const hasClosedTabs = useChatTabsStore(selectHasClosedTabs);
  const statusFilter = useSessionIndexFilterStore((s) => s.statusFilter);
  const axis = useSidebarAxisStore((s) => s.axis);

  const activeTitle = resolveActiveTabTitle(activeTab, metaTitle, t);
  const trimmedQuery = query.trim();

  const groups = React.useMemo<CommandGroup[]>(() => {
    const out: CommandGroup[] = [];
    const currentChat = buildCurrentChatGroup({
      t,
      activeTab,
      activeTitle,
      chatActions,
    });
    if (currentChat) out.push(currentChat);
    out.push(buildJumpGroup({ t, hasClosedTabs }));
    out.push(buildChatListGroup({ t, statusFilter, axis }));
    out.push(buildNewGroup({ t }));
    out.push(
      buildAppearanceGroup({
        t,
        effectiveTheme,
        setThemePreference,
      }),
    );
    return out;
  }, [
    t,
    activeTab,
    activeTitle,
    chatActions,
    hasClosedTabs,
    statusFilter,
    axis,
    effectiveTheme,
    setThemePreference,
  ]);

  const ranked = React.useMemo(
    () => rankCommandGroups(groups, trimmedQuery),
    [groups, trimmedQuery],
  );

  const signature = `${ranked.selectableKeys.join("\u0000")}\u0001${ranked.preferredKey ?? ""}`;
  React.useLayoutEffect(() => {
    onSelectableChange(ranked.selectableKeys, ranked.preferredKey);
    // signature 已稳定编码了 selectableKeys 与 preferredKey 的语义内容。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [onSelectableChange, signature]);

  const formatShortcut = React.useCallback(
    (shortcutId?: string): string | null => {
      if (!shortcutId) return null;
      if (!shortcuts) {
        const fallback = getDef(shortcutId)?.defaultBinding;
        return fallback ? formatChord(fallback, "darwin") : null;
      }
      const chord = shortcuts.bindings.get(shortcutId);
      return chord ? formatChord(chord, shortcuts.platform) : null;
    },
    [shortcuts],
  );

  if (ranked.groups.length === 0) {
    return (
      <div className="px-4 py-10 text-center text-xs text-muted-foreground">
        {t("commandPalette.empty.noCommands")}
      </div>
    );
  }

  return (
    <>
      {ranked.groups.map((group) => (
        <CommandPrimitive.Group
          key={group.id}
          heading={group.heading}
          className={GROUP_CLASSNAME}
        >
          {group.items.map((item) => (
            <CommandRow
              key={item.key}
              item={item}
              query={trimmedQuery}
              shortcutLabel={formatShortcut(item.shortcutId)}
              onSelect={() => {
                if (!item.disabled) item.run(runCtx);
              }}
            />
          ))}
        </CommandPrimitive.Group>
      ))}
    </>
  );
}

function CommandRow({
  item,
  query,
  shortcutLabel,
  onSelect,
}: {
  item: CommandEntry;
  query: string;
  shortcutLabel: string | null;
  onSelect: () => void;
}) {
  const Icon = item.icon;
  const segments = React.useMemo(
    () =>
      query
        ? splitMatch(item.label, query)
        : [{ text: item.label, match: false }],
    [item.label, query],
  );
  return (
    <CommandPrimitive.Item
      value={item.key}
      disabled={item.disabled}
      onSelect={onSelect}
      className={cn(
        ITEM_CLASSNAME,
        item.disabled ? "cursor-not-allowed opacity-55" : "cursor-pointer",
      )}
    >
      <div className="flex h-5 w-full min-w-0 items-center gap-2.5 text-sm">
        <Icon
          className="size-4 shrink-0 text-muted-foreground"
          aria-hidden="true"
        />
        <span className="min-w-0 flex-1 truncate text-foreground">
          {segments.map((seg, idx) =>
            seg.match ? (
              <mark
                key={idx}
                className="bg-transparent font-semibold text-primary-text"
              >
                {seg.text}
              </mark>
            ) : (
              <React.Fragment key={idx}>{seg.text}</React.Fragment>
            ),
          )}
        </span>
        {shortcutLabel ? (
          <kbd
            className="inline-flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded-sm bg-field-fill px-1.5 font-mono text-2xs font-medium text-muted-foreground"
            aria-hidden="true"
          >
            {shortcutLabel}
          </kbd>
        ) : null}
      </div>
    </CommandPrimitive.Item>
  );
}
