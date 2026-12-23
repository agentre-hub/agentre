// ⌘P 查找模式状态控制器：筛选标签（项目/Agent 最多各一）、已删项目/Agent 自动移除、
// @ 筛选列表与末尾「只看」候选、Tab 选中与会话查询聚合。

import * as React from "react";
import { buildScopeRows } from "@agentre-hub/agentre-ui";
import { useTranslation } from "react-i18next";

import type { AgentSlim } from "@/hooks/use-chat-agents";
import type { ProjectFlat } from "@/hooks/use-project-list";
import type { PaletteMode } from "@/stores/command-palette-store";

import {
  filterAtAgents,
  filterAtProjects,
  suggestOnlyFilters,
} from "./find-match";
import type { FindFilterTag } from "./find-types";
import { useFindSessions } from "./use-find-sessions";

export type UseFindModeInput = {
  open: boolean;
  mode: PaletteMode;
  query: string;
  setQuery: (next: string) => void;
  projects: readonly ProjectFlat[];
  projectsLoading: boolean;
  agents: readonly AgentSlim[];
  agentsLoading: boolean;
  selectedValueRef: React.RefObject<string>;
  inputRef: React.RefObject<HTMLInputElement | null>;
};

const EMPTY_TAGS: FindFilterTag[] = [];

export function useFindMode({
  open,
  mode,
  query,
  setQuery,
  projects,
  projectsLoading,
  agents,
  agentsLoading,
  selectedValueRef,
  inputRef,
}: UseFindModeInput) {
  const { t } = useTranslation();
  const [tagsState, setTagsState] = React.useState<{
    open: boolean;
    mode: PaletteMode;
    tags: FindFilterTag[];
  }>({ open: false, mode: "find", tags: EMPTY_TAGS });

  const tags =
    tagsState.open === open && tagsState.mode === mode
      ? tagsState.tags
      : EMPTY_TAGS;

  // 关闭面板或切出查找模式时清空筛选标签，避免重新打开或切回 ⌘P 时残留旧标签。
  React.useEffect(() => {
    if (!open || mode !== "find") {
      setTagsState((prev) =>
        prev.open === false && prev.tags.length === 0
          ? prev
          : { open: false, mode: "find", tags: EMPTY_TAGS },
      );
    }
  }, [open, mode]);

  const setTags = React.useCallback(
    (
      updater: FindFilterTag[] | ((prev: FindFilterTag[]) => FindFilterTag[]),
    ) => {
      setTagsState((prev) => {
        const current =
          prev.open === open && prev.mode === mode ? prev.tags : [];
        const next = typeof updater === "function" ? updater(current) : updater;
        return { open, mode, tags: next };
      });
    },
    [mode, open],
  );

  // 标签指向的项目或 Agent 已不存在时自动移除（无项目 projectId=0 始终保留）。
  React.useEffect(() => {
    if (!open || mode !== "find" || tags.length === 0) return;
    const next = tags.filter((tag) => {
      if (tag.kind === "project") {
        if (tag.projectId === 0) return true;
        return projectsLoading || projects.some((p) => p.id === tag.projectId);
      }
      return agentsLoading || agents.some((a) => a.id === tag.agentId);
    });
    if (next.length !== tags.length) {
      setTags(next);
    }
  }, [
    agents,
    agentsLoading,
    mode,
    open,
    projects,
    projectsLoading,
    setTags,
    tags,
  ]);

  const scopeRows = React.useMemo(
    () =>
      buildScopeRows(
        projects.map((p) => ({
          id: p.id,
          name: p.name,
          depth: p.depth ?? 0,
          color: p.color,
          icon: p.icon,
        })),
      ),
    [projects],
  );

  const hasProjectTag = tags.some((tag) => tag.kind === "project");
  const hasAgentTag = tags.some((tag) => tag.kind === "agent");
  const isAtMode =
    mode === "find" && query.startsWith("@") && !(hasProjectTag && hasAgentTag);
  const atNeedle = isAtMode ? query.slice(1) : "";

  const atProjects = React.useMemo(
    () =>
      isAtMode && !hasProjectTag
        ? filterAtProjects(
            scopeRows,
            atNeedle,
            t("commandPalette.project.none"),
          )
        : [],
    [atNeedle, hasProjectTag, isAtMode, scopeRows, t],
  );

  const atAgents = React.useMemo(
    () => (isAtMode && !hasAgentTag ? filterAtAgents(agents, atNeedle) : []),
    [agents, atNeedle, hasAgentTag, isAtMode],
  );

  const onlyOptions = React.useMemo(
    () =>
      mode === "find" && !isAtMode
        ? suggestOnlyFilters(query, scopeRows, agents, tags)
        : [],
    [agents, isAtMode, mode, query, scopeRows, tags],
  );

  const sessions = useFindSessions({
    enabled: open && mode === "find" && !isAtMode,
    query,
    tags,
    projects,
    scopeRows,
    agents,
    agentsLoading,
  });

  const pickFilter = React.useCallback(
    (tag: FindFilterTag) => {
      setTags((prev) =>
        prev.some((existing) => existing.kind === tag.kind)
          ? prev
          : [...prev, tag],
      );
      setQuery("");
      inputRef.current?.focus();
    },
    [inputRef, setQuery, setTags],
  );

  const removeTag = React.useCallback(
    (target: FindFilterTag) => {
      setTags((prev) => prev.filter((tag) => tag.kind !== target.kind));
      inputRef.current?.focus();
    },
    [inputRef, setTags],
  );

  const removeLastTag = React.useCallback(() => {
    setTags((prev) => prev.slice(0, -1));
  }, [setTags]);

  const handleTab = React.useCallback(() => {
    if (isAtMode) {
      const all = [...atProjects, ...atAgents];
      const current = all.find((opt) => opt.key === selectedValueRef.current);
      const picked =
        current ??
        (atNeedle.trim() !== ""
          ? (all.find((opt) => !opt.ancestorOnly) ?? all[0])
          : all[0]);
      if (picked) pickFilter(picked.tag);
      return;
    }
    if (onlyOptions.length === 0) return;
    const current = onlyOptions.find(
      (opt) => opt.key === selectedValueRef.current,
    );
    pickFilter((current ?? onlyOptions[0]).tag);
  }, [
    atAgents,
    atNeedle,
    atProjects,
    isAtMode,
    onlyOptions,
    pickFilter,
    selectedValueRef,
  ]);

  const retry = React.useCallback(() => {
    sessions.retry();
    inputRef.current?.focus();
  }, [inputRef, sessions]);

  const tagsKey = tags
    .map((tag) =>
      tag.kind === "project" ? `p:${tag.projectId}` : `a:${tag.agentId}`,
    )
    .join(",");

  return {
    tags,
    tagsKey,
    isAtMode,
    atNeedle,
    atProjects,
    atAgents,
    onlyOptions,
    sessions,
    pickFilter,
    removeTag,
    removeLastTag,
    handleTab,
    retry,
  };
}
