// ⌘P 查找模式的结果列表：@ 筛选列表、默认分组（需要处理 / 最近）、
// 组合搜索结果、页面跳转、末尾「只看」组、等待态与失败重试行。

import * as React from "react";
import { Command as CommandPrimitive } from "cmdk";
import { RotateCw } from "lucide-react";
import { useTranslation } from "react-i18next";

import { cn } from "@agentre-hub/agentre-ui";
import { requestLocateSession } from "@/stores/session-locate-store";

import { FindFilterRow, FindSessionRow } from "./find-rows";
import type {
  FindFilterOption,
  FindFilterTag,
  FindSessionItem,
} from "./find-types";
import {
  navigationSource,
  type NavigationItem,
} from "./sources/navigation-source";
import type { OnSelectCtx } from "./types";

const GROUP_CLASSNAME =
  "px-1 pb-1 [&_[cmdk-group-heading]]:px-3 [&_[cmdk-group-heading]]:pb-1 [&_[cmdk-group-heading]]:pt-2 [&_[cmdk-group-heading]]:text-2xs [&_[cmdk-group-heading]]:font-semibold [&_[cmdk-group-heading]]:tracking-wide [&_[cmdk-group-heading]]:text-muted-foreground";

const ITEM_CLASSNAME =
  "group/cmditem flex cursor-pointer items-center gap-3 rounded-md px-3 py-2 outline-none transition-colors data-[selected=true]:bg-accent data-[selected=true]:text-accent-foreground";

export const FIND_RETRY_KEY = "find-search-retry";

export type FindListProps = {
  query: string;
  tags: readonly FindFilterTag[];
  isAtMode: boolean;
  atNeedle: string;
  atProjects: readonly FindFilterOption[];
  atAgents: readonly FindFilterOption[];
  onlyOptions: readonly FindFilterOption[];
  needsAttention: readonly FindSessionItem[];
  recent: readonly FindSessionItem[];
  sessions: readonly FindSessionItem[];
  initialLoading: boolean;
  remotePending: boolean;
  remoteError: boolean;
  onRetry: () => void;
  onPickFilter: (tag: FindFilterTag) => void;
  ctx: OnSelectCtx;
  onSelectableChange: (
    selectableKeys: string[],
    preferredKey: string | undefined,
  ) => void;
};

export function FindList({
  query,
  tags,
  isAtMode,
  atNeedle,
  atProjects,
  atAgents,
  onlyOptions,
  needsAttention,
  recent,
  sessions,
  initialLoading,
  remotePending,
  remoteError,
  onRetry,
  onPickFilter,
  ctx,
  onSelectableChange,
}: FindListProps) {
  const { t } = useTranslation();
  const trimmedQuery = query.trim();
  const hasTags = tags.length > 0;

  const { items: navItems } = navigationSource.useItems(trimmedQuery);
  const matchedPages = React.useMemo<NavigationItem[]>(() => {
    if (isAtMode || hasTags || !trimmedQuery) return [];
    return navItems
      .map((item) => ({
        item,
        score: navigationSource.getScore(trimmedQuery, item),
      }))
      .filter((entry) => entry.score > 0)
      .sort((a, b) => b.score - a.score)
      .map((entry) => entry.item);
  }, [hasTags, isAtMode, navItems, trimmedQuery]);

  const { selectableKeys, preferredKey } = React.useMemo(() => {
    if (isAtMode) {
      const all = [...atProjects, ...atAgents];
      const keys = all.map((o) => o.key);
      // 输入过滤词后默认落在第一条自己命中的条目上，而非仅用于撑路径的祖先项目。
      const preferred =
        atNeedle.trim() !== ""
          ? (all.find((o) => !o.ancestorOnly)?.key ?? keys[0])
          : keys[0];
      return { selectableKeys: keys, preferredKey: preferred };
    }

    const keys: string[] = [];
    if (!hasTags && !trimmedQuery) {
      for (const s of needsAttention) keys.push(s.key);
      for (const s of recent) keys.push(s.key);
      if (remoteError) keys.push(FIND_RETRY_KEY);
    } else {
      for (const s of sessions) keys.push(s.key);
      for (const p of matchedPages) keys.push(p.key);
      for (const o of onlyOptions) keys.push(o.key);
      if (remoteError) keys.push(FIND_RETRY_KEY);
    }
    return { selectableKeys: keys, preferredKey: keys[0] };
  }, [
    atAgents,
    atNeedle,
    atProjects,
    hasTags,
    isAtMode,
    matchedPages,
    needsAttention,
    onlyOptions,
    recent,
    remoteError,
    sessions,
    trimmedQuery,
  ]);

  const signature = `${selectableKeys.join("\u0000")}\u0001${preferredKey ?? ""}`;
  React.useLayoutEffect(() => {
    onSelectableChange(selectableKeys, preferredKey);
    // signature 已稳定编码了 selectableKeys 与 preferredKey 的语义内容。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [onSelectableChange, signature]);

  const handleSelectSession = React.useCallback(
    (item: FindSessionItem) => {
      ctx.openSession(item.sessionId);
      ctx.close();
      requestLocateSession(item.sessionId, { clearFilters: false });
      try {
        ctx.navigate("/chat");
      } catch (err) {
        // navigate 失败不阻断面板关闭 / 状态写入；保留 console 提示。
        console.warn("[command-palette] navigate('/chat') failed", err);
      }
    },
    [ctx],
  );

  if (isAtMode) {
    if (atProjects.length === 0 && atAgents.length === 0) {
      return (
        <div className="px-4 py-10 text-center text-xs text-muted-foreground">
          {t("commandPalette.empty.noResults")}
        </div>
      );
    }

    return (
      <>
        {atProjects.length > 0 ? (
          <CommandPrimitive.Group
            heading={t("commandPalette.find.projects")}
            className={GROUP_CLASSNAME}
          >
            {atProjects.map((option) => (
              <CommandPrimitive.Item
                key={option.key}
                value={option.key}
                onSelect={() => onPickFilter(option.tag)}
                className={cn(
                  ITEM_CLASSNAME,
                  option.ancestorOnly && "opacity-60",
                )}
              >
                <FindFilterRow
                  option={option}
                  needle={atNeedle}
                  showTabHint={false}
                />
              </CommandPrimitive.Item>
            ))}
          </CommandPrimitive.Group>
        ) : null}
        {atAgents.length > 0 ? (
          <CommandPrimitive.Group
            heading={t("commandPalette.find.agents")}
            className={GROUP_CLASSNAME}
          >
            {atAgents.map((option) => (
              <CommandPrimitive.Item
                key={option.key}
                value={option.key}
                onSelect={() => onPickFilter(option.tag)}
                className={ITEM_CLASSNAME}
              >
                <FindFilterRow
                  option={option}
                  needle={atNeedle}
                  showTabHint={false}
                />
              </CommandPrimitive.Item>
            ))}
          </CommandPrimitive.Group>
        ) : null}
      </>
    );
  }

  // 默认态（无输入、无标签）：需要处理 + 最近。某组为空时不渲染组头。
  if (!hasTags && !trimmedQuery) {
    if (initialLoading && needsAttention.length === 0 && recent.length === 0) {
      return (
        <div className="px-5 py-8 text-center text-xs text-muted-foreground">
          {t("common.loading")}
        </div>
      );
    }
    if (needsAttention.length === 0 && recent.length === 0 && !remoteError) {
      return (
        <div className="px-4 py-10 text-center text-xs text-muted-foreground">
          {t("commandPalette.empty.sessionHint")}
        </div>
      );
    }

    return (
      <>
        {needsAttention.length > 0 ? (
          <CommandPrimitive.Group
            heading={t("commandPalette.find.needsAttention")}
            className={GROUP_CLASSNAME}
          >
            {needsAttention.map((item) => (
              <CommandPrimitive.Item
                key={item.key}
                value={item.key}
                onSelect={() => handleSelectSession(item)}
                className={ITEM_CLASSNAME}
              >
                <FindSessionRow item={item} query="" />
              </CommandPrimitive.Item>
            ))}
          </CommandPrimitive.Group>
        ) : null}
        {recent.length > 0 ? (
          <CommandPrimitive.Group
            heading={t("commandPalette.find.recent")}
            className={GROUP_CLASSNAME}
          >
            {recent.map((item) => (
              <CommandPrimitive.Item
                key={item.key}
                value={item.key}
                onSelect={() => handleSelectSession(item)}
                className={ITEM_CLASSNAME}
              >
                <FindSessionRow item={item} query="" />
              </CommandPrimitive.Item>
            ))}
          </CommandPrimitive.Group>
        ) : null}
        {remoteError ? <RetryRow onRetry={onRetry} /> : null}
      </>
    );
  }

  const hasAnyRows =
    sessions.length > 0 || matchedPages.length > 0 || onlyOptions.length > 0;
  const showSessionHeading = Boolean(trimmedQuery) && !hasTags;

  return (
    <>
      {sessions.length > 0 ? (
        <CommandPrimitive.Group
          heading={
            showSessionHeading
              ? t("commandPalette.chatSessions.heading")
              : undefined
          }
          className={GROUP_CLASSNAME}
        >
          {sessions.map((item) => (
            <CommandPrimitive.Item
              key={item.key}
              value={item.key}
              onSelect={() => handleSelectSession(item)}
              className={ITEM_CLASSNAME}
            >
              <FindSessionRow item={item} query={trimmedQuery} />
            </CommandPrimitive.Item>
          ))}
        </CommandPrimitive.Group>
      ) : null}

      {matchedPages.length > 0 ? (
        <CommandPrimitive.Group
          heading={t("commandPalette.nav.heading")}
          className={GROUP_CLASSNAME}
        >
          {matchedPages.map((item) => (
            <CommandPrimitive.Item
              key={item.key}
              value={item.key}
              onSelect={() => navigationSource.onSelect(item, ctx)}
              className={ITEM_CLASSNAME}
            >
              {navigationSource.renderItem(item, { active: false })}
            </CommandPrimitive.Item>
          ))}
        </CommandPrimitive.Group>
      ) : null}

      {onlyOptions.length > 0 ? (
        <CommandPrimitive.Group
          heading={t("commandPalette.find.only")}
          className={GROUP_CLASSNAME}
        >
          {onlyOptions.map((option) => (
            <CommandPrimitive.Item
              key={option.key}
              value={option.key}
              onSelect={() => onPickFilter(option.tag)}
              className={ITEM_CLASSNAME}
            >
              <FindFilterRow
                option={option}
                needle={trimmedQuery}
                showTabHint
              />
            </CommandPrimitive.Item>
          ))}
        </CommandPrimitive.Group>
      ) : null}

      {!hasAnyRows && remotePending ? (
        <div className="px-5 py-8 text-center text-xs text-muted-foreground">
          {t("common.loading")}
        </div>
      ) : null}

      {!hasAnyRows && !remotePending && !remoteError ? (
        <div className="px-4 py-10 text-center text-xs text-muted-foreground">
          {t("commandPalette.empty.noResults")}
        </div>
      ) : null}

      {remoteError ? <RetryRow onRetry={onRetry} /> : null}
    </>
  );
}

function RetryRow({ onRetry }: { onRetry: () => void }) {
  const { t } = useTranslation();
  return (
    <CommandPrimitive.Group className="px-1 pb-1">
      <CommandPrimitive.Item
        value={FIND_RETRY_KEY}
        onSelect={onRetry}
        className="flex cursor-pointer items-center justify-between gap-3 rounded-md px-3 py-2 text-xs text-muted-foreground outline-none transition-colors data-[selected=true]:bg-accent data-[selected=true]:text-accent-foreground"
      >
        <span>{t("commandPalette.find.searchFailed")}</span>
        <button
          type="button"
          tabIndex={-1}
          onClick={(event) => {
            event.stopPropagation();
            onRetry();
          }}
          className="inline-flex cursor-pointer items-center gap-1 rounded-sm bg-button-fill px-2 py-0.5 text-2xs font-medium text-foreground transition-colors hover:bg-button-fill-hover focus-visible:focus-outline"
        >
          <RotateCw className="size-3" aria-hidden="true" />
          {t("commandPalette.find.retry")}
        </button>
      </CommandPrimitive.Item>
    </CommandPrimitive.Group>
  );
}
