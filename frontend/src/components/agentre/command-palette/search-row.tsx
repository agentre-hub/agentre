// 命令面板顶部的搜索行：模式标识芯片 + 输入框 + 清空/关闭按钮，处理 `>` / `@` / Tab / Backspace。

import * as React from "react";
import { Command as CommandPrimitive } from "cmdk";
import { Search, Sparkles, Terminal, X } from "lucide-react";
import { useTranslation } from "react-i18next";

import type { AgentSlim } from "@/hooks/use-chat-agents";
import { type ProjectFlat } from "@/hooks/use-project-list";
import { type PaletteMode } from "@/stores/command-palette-store";
import { clearLastContext } from "@/stores/new-chat-context-persistence";
import { useNewChatContextStore } from "@/stores/new-chat-context-store";

import { cycleProjectShortcut } from "./context-bar";
import { FindFilterChip } from "./find-rows";
import type { FindFilterTag } from "./find-types";

export type SearchRowProps = {
  query: string;
  mode: PaletteMode;
  projects: ProjectFlat[];
  agents?: readonly AgentSlim[];
  findTags?: readonly FindFilterTag[];
  inputRef: React.Ref<HTMLInputElement>;
  onQueryChange: (v: string) => void;
  onEnterCommands: (nextQuery: string) => void;
  onExitNewChat: () => void;
  onOpenProjectPicker: () => void;
  onRemoveFindTag?: (tag: FindFilterTag) => void;
  onBackspaceFindTag?: () => void;
  onFindTab?: () => void;
  onClose: () => void;
};

export function SearchRow({
  query,
  mode,
  projects,
  agents = [],
  findTags = [],
  inputRef,
  onQueryChange,
  onEnterCommands,
  onExitNewChat,
  onOpenProjectPicker,
  onRemoveFindTag,
  onBackspaceFindTag,
  onFindTab,
  onClose,
}: SearchRowProps) {
  const { t } = useTranslation();
  const handleChange = React.useCallback(
    (v: string) => {
      // find 模式空输入框且无筛选标签时输入 `>`（或粘贴 `>...`）→ 吞掉 `>` 切进命令面板。
      if (
        mode === "find" &&
        query === "" &&
        findTags.length === 0 &&
        v.startsWith(">")
      ) {
        onEnterCommands(v.slice(1).trimStart());
        return;
      }
      // new-chat 模式空输入框输入 `@`（在值层拦截，兼顾直输与 IME / 非美式布局）→
      // 打开项目选择器并保持输入框为空；已有文字时 `@` 按普通字符保留。
      if (mode === "new-chat" && query === "" && v === "@") {
        onOpenProjectPicker();
        return;
      }
      onQueryChange(v);
    },
    [
      findTags.length,
      mode,
      query,
      onEnterCommands,
      onOpenProjectPicker,
      onQueryChange,
    ],
  );

  // find 模式：
  //   - 空输入按 Backspace → 删掉最后一个筛选标签；
  //   - Tab → 选中当前 @ 候选或末尾「只看」第一项；无可选项时 no-op，绝不移走焦点。
  // new-chat 模式 + 输入为空时按 Backspace 的优先级：
  //   1) 有 projectContext → 先清 context（留在新建对话模式）+ 清 localStorage
  //   2) 无 projectContext → 退出新建对话模式回到 find
  // Tab 在 new-chat 模式下原地轮换项目。
  const handleKeyDown = React.useCallback(
    (e: React.KeyboardEvent<HTMLInputElement>) => {
      if (mode === "find") {
        if (e.nativeEvent.isComposing || e.keyCode === 229) return;
        if (
          e.key === "Backspace" &&
          query.length === 0 &&
          findTags.length > 0
        ) {
          e.preventDefault();
          onBackspaceFindTag?.();
          return;
        }
        if (e.key === "Tab") {
          e.preventDefault();
          e.stopPropagation();
          onFindTab?.();
        }
        return;
      }
      if (mode !== "new-chat") return;
      if (e.key === "Backspace" && query.length === 0) {
        e.preventDefault();
        const ctxStore = useNewChatContextStore.getState();
        if (ctxStore.projectContext) {
          ctxStore.setContext(null);
          clearLastContext();
        } else {
          onExitNewChat();
        }
        return;
      }
      if (e.key === "Tab") {
        e.preventDefault();
        e.stopPropagation();
        cycleProjectShortcut(projects, e.shiftKey ? -1 : 1);
      }
    },
    [
      findTags.length,
      mode,
      onBackspaceFindTag,
      onExitNewChat,
      onFindTab,
      projects,
      query,
    ],
  );

  const placeholder =
    mode === "new-chat"
      ? t("commandPalette.search.agentPlaceholder")
      : mode === "commands"
        ? t("commandPalette.search.commandPlaceholder")
        : findTags.length > 0
          ? t("commandPalette.search.titlePlaceholder")
          : t("commandPalette.search.sessionPlaceholder");

  return (
    <div className="flex h-14 shrink-0 items-center gap-2 px-5">
      <Search
        className="mr-1 size-[18px] shrink-0 text-muted-foreground"
        aria-hidden="true"
      />
      {mode === "find" && onRemoveFindTag
        ? findTags.map((tag) => (
            <FindFilterChip
              key={
                tag.kind === "project"
                  ? `project-${tag.projectId}`
                  : `agent-${tag.agentId}`
              }
              tag={tag}
              projects={projects}
              agents={agents}
              onRemove={onRemoveFindTag}
            />
          ))
        : null}
      {mode === "new-chat" ? (
        <span
          className="inline-flex h-[22px] shrink-0 items-center gap-1 rounded-sm bg-primary/10 px-2 font-mono text-2xs font-semibold text-primary-text"
          aria-label={t("commandPalette.search.newChat")}
          title={t("commandPalette.search.newChat")}
        >
          <Sparkles className="size-3" aria-hidden="true" />
          {t("commandPalette.search.newChat")}
        </span>
      ) : null}
      {mode === "commands" ? (
        <span
          className="inline-flex h-[22px] shrink-0 items-center gap-1 rounded-sm bg-primary/10 px-2 font-mono text-2xs font-semibold text-primary-text"
          aria-label={t("commandPalette.search.commandMode")}
          title={t("commandPalette.search.commandModeTitle")}
        >
          <Terminal className="size-3" aria-hidden="true" />
          {t("commandPalette.search.command")}
        </span>
      ) : null}
      <CommandPrimitive.Input
        ref={inputRef}
        autoFocus
        placeholder={placeholder}
        value={query}
        onValueChange={handleChange}
        onKeyDown={handleKeyDown}
        className="flex-1 bg-transparent text-base outline-none placeholder:text-muted-foreground"
      />
      {query ? (
        <button
          type="button"
          aria-label={t("commandPalette.search.clear")}
          title={t("commandPalette.search.clear")}
          onClick={() => onQueryChange("")}
          className="inline-flex size-[22px] shrink-0 items-center justify-center rounded-sm bg-secondary text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
        >
          <X className="size-3" aria-hidden="true" />
        </button>
      ) : null}
      <button
        type="button"
        onClick={onClose}
        className="inline-flex h-5 shrink-0 items-center justify-center rounded-sm bg-secondary px-1.5 font-mono text-2xs font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
        aria-label={t("commandPalette.close")}
      >
        Esc
      </button>
    </div>
  );
}
