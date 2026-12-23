// 命令面板本体:搜索框 + 分组结果 + 键盘导航,以及把选中项派发出去。
//
// 它渲染的那些零件都在这个目录下:search-row / source-group /
// project-chip-picker / context-bar / footer。原先它们与本体挤在同一个文件里
// (879 行,本体只占 236 行)。

import * as React from "react";
import { Command as CommandPrimitive } from "cmdk";
import { useTranslation } from "react-i18next";
import { useLocation, useNavigate } from "react-router-dom";

import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "@agentre-hub/agentre-ui";
import { useProjectList } from "@/hooks/use-project-list";
import { useChatAgents, type AgentSlim } from "@/hooks/use-chat-agents";
import { cn } from "@agentre-hub/agentre-ui";
import {
  useCommandPaletteStore,
  type PaletteMode,
} from "@/stores/command-palette-store";
import { readLastContext } from "@/stores/new-chat-context-persistence";
import { useNewChatContextStore } from "@/stores/new-chat-context-store";
import { useChatTabsStore } from "@/stores/chat-tabs-store";

import { NotChattableDialog } from "../not-chattable";
import { CommandsList } from "./commands/commands-list";
import type { CommandRunContext } from "./commands/types";
import { newAgentSource } from "./sources/new-agent-source";
import { newChatSource } from "./sources/new-chat-source";
import { newProjectChatSource } from "./sources/new-project-chat-source";
import type { CommandSource, OnSelectCtx } from "./types";

import { ContextBar } from "./context-bar";
import { FindList } from "./find-list";
import { Footer } from "./footer";
import { SearchRow } from "./search-row";
import { SourceGroup } from "./source-group";
import { useFindMode } from "./use-find-mode";

// new-chat 模式的命令源数组：按 source.modes + source.activeFor 过滤。
// find 模式走专用的 FindList / useFindMode，commands 模式走专用的 CommandsList。
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const SOURCES: CommandSource<any>[] = [
  newChatSource,
  newProjectChatSource,
  newAgentSource,
];

export function CommandPalette(): React.ReactElement {
  const { t } = useTranslation();
  const open = useCommandPaletteStore((s) => s.open);
  const mode = useCommandPaletteStore((s) => s.mode);
  const initialQuery = useCommandPaletteStore((s) => s.initialQuery);
  const setOpen = useCommandPaletteStore((s) => s.setOpen);
  const setMode = useCommandPaletteStore((s) => s.setMode);
  const close = useCommandPaletteStore((s) => s.close);
  const navigate = useNavigate();
  const location = useLocation();
  const openSession = useChatTabsStore((s) => s.openSession);
  const openSessionInNewTab = useChatTabsStore((s) => s.openSessionInNewTab);
  const openNewSessionRaw = useChatTabsStore((s) => s.openNewSession);
  // 将 query 与 (open, mode) 绑定：切模式或关面板的当帧立即生效，避免旧查询词
  // 顺着新模式的 source 多渲染一帧（例如触发不必要的远程搜索）。
  const [queryState, setQueryState] = React.useState<{
    open: boolean;
    mode: PaletteMode;
    value: string;
  }>({ open: false, mode: "find", value: "" });
  const seedForCurrentOpen = open
    ? mode === "new-chat" && initialQuery.startsWith(">")
      ? initialQuery.slice(1).trimStart()
      : initialQuery
    : "";
  const query =
    queryState.open === open && queryState.mode === mode
      ? queryState.value
      : seedForCurrentOpen;
  const setQuery = React.useCallback(
    (value: string) => {
      setQueryState({ open, mode, value });
    },
    [open, mode],
  );
  const [selectedValue, setSelectedValue] = React.useState("");
  const selectedValueRef = React.useRef(selectedValue);
  const selectionTouchedRef = React.useRef({ scope: "", touched: false });
  const listPreferredKeyRef = React.useRef<string | undefined>(undefined);
  const suppressCloseAutoFocusRef = React.useRef(false);
  const candidatesRef = React.useRef({
    scope: "",
    byPriority: new Map<number, string[]>(),
  });
  // 不可对话分支选中后由面板宿主打开引导弹窗（onSelect 里先 close 面板再设置）。
  const [guidanceAgent, setGuidanceAgent] = React.useState<AgentSlim | null>(
    null,
  );
  const { projects, loading: projectsLoading } = useProjectList();
  const { agents, loading: agentsLoading } = useChatAgents();
  // 项目选择器（点 chip 打开）的开合放在这里：面板关掉时一并收起；选完焦点交还
  // 输入框。输入框里的 Tab / Shift+Tab 不开它，原地轮换项目（SearchRow）。
  const [projectPickerOpen, setProjectPickerOpen] = React.useState(false);
  const inputRef = React.useRef<HTMLInputElement | null>(null);
  const find = useFindMode({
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
  });
  // 「新建对话」落在哪个项目里由这一条上下文决定 —— 不再由路由决定：
  // 「项目」已经从一个页面退化成会话索引的一个分组轴，没有「项目路由」可判。
  const projectContext = useNewChatContextStore((s) => s.projectContext);

  // open 翻 true 或已打开状态下切换 mode 时：
  //   1) 消费 store 的 initialQuery（去掉旧调用方传进来的 ">" 前缀）并立刻清零，
  //      确保切换模式清空输入，也避免下次打开复读旧 seed
  //   2) 关闭项目选择器
  //   3) 如果 new-chat-context store 是空、且 localStorage 里有上次手动选过的
  //      context，回放它作为默认值
  React.useEffect(() => {
    if (open) {
      suppressCloseAutoFocusRef.current = false;
      const seed = useCommandPaletteStore.getState().initialQuery;
      const nextQuery =
        mode === "new-chat" && seed.startsWith(">")
          ? seed.slice(1).trimStart()
          : seed;
      setQueryState({ open: true, mode, value: nextQuery });
      setProjectPickerOpen(false);
      if (seed !== "") {
        useCommandPaletteStore.setState({ initialQuery: "" });
      }
      const ctxStore = useNewChatContextStore.getState();
      if (!ctxStore.projectContext) {
        const last = readLastContext();
        if (last) {
          ctxStore.setContext({
            projectID: last.projectID,
            projectName: last.projectName,
          });
        }
      }
    } else {
      setQueryState({ open: false, mode, value: "" });
      setProjectPickerOpen(false);
    }
  }, [open, mode]);

  const handleEnterCommands = React.useCallback(
    (nextQuery: string) => {
      setQueryState({ open: true, mode: "commands", value: nextQuery });
      setMode("commands", nextQuery);
    },
    [setMode],
  );

  const handleSwitchToNewChat = React.useCallback(() => {
    setQueryState({ open: true, mode: "new-chat", value: "" });
    setMode("new-chat", "");
  }, [setMode]);

  const handleExitNewChat = React.useCallback(() => {
    setQueryState({ open: true, mode: "find", value: "" });
    setMode("find");
  }, [setMode]);

  const closeWithOptions = React.useCallback(
    (opts?: { suppressAutoFocus?: boolean }) => {
      if (opts?.suppressAutoFocus) {
        suppressCloseAutoFocusRef.current = true;
      }
      close();
    },
    [close],
  );

  const commandRunCtx = React.useMemo<CommandRunContext>(
    () => ({
      pathname: location.pathname,
      navigate,
      close: closeWithOptions,
      switchToNewChat: handleSwitchToNewChat,
    }),
    [location.pathname, navigate, closeWithOptions, handleSwitchToNewChat],
  );

  const ctx = React.useMemo<OnSelectCtx>(
    () => ({
      navigate,
      close,
      // 命令面板只走自由会话(无 project / workMode)。带项目上下文的新会话由
      // project-page 注册的 newSelectionHandler 直接调用 useChatTabsStore。
      openSession: (sid, opts) =>
        opts?.newTab ? openSessionInNewTab(sid) : openSession(sid),
      openNewSession: (agentId) => openNewSessionRaw(0, agentId, ""),
      openNotChattableDialog: (agent) => setGuidanceAgent(agent),
    }),
    [
      navigate,
      close,
      openSession,
      openSessionInNewTab,
      openNewSessionRaw,
      setGuidanceAgent,
    ],
  );

  const activeSources =
    mode !== "new-chat"
      ? []
      : SOURCES.filter(
          (s) =>
            s.modes.includes(mode) &&
            (s.activeFor == null ||
              s.activeFor({ hasProjectContext: projectContext != null })),
        );

  React.useEffect(() => {
    selectedValueRef.current = selectedValue;
  }, [selectedValue]);

  const selectionScope = `${open}:${mode}:${location.pathname}:${find.tagsKey}:${query.trim()}`;
  const handleListSelectableChange = React.useCallback(
    (selectableKeys: string[], preferredKey: string | undefined) => {
      if (mode !== "find" && mode !== "commands") return;
      listPreferredKeyRef.current = preferredKey;
      if (selectionTouchedRef.current.scope !== selectionScope) {
        selectionTouchedRef.current = {
          scope: selectionScope,
          touched: false,
        };
      }
      if (!preferredKey) {
        if (selectedValueRef.current !== "") {
          selectedValueRef.current = "";
          setSelectedValue("");
        }
        return;
      }
      const currentStillValid = selectableKeys.includes(
        selectedValueRef.current,
      );
      if (selectionTouchedRef.current.touched && currentStillValid) return;
      if (preferredKey === selectedValueRef.current) return;
      selectedValueRef.current = preferredKey;
      setSelectedValue(preferredKey);
    },
    [mode, selectionScope],
  );

  // cmdk 在 DOM 条目增删后会自动把 value 重置到第一项；在 find / commands 模式下
  // 用户尚未手动移动游标时，尊重 preferredKey（例如 @ 搜索子项目或 ⌘K 最佳匹配）。
  const handleCommandValueChange = React.useCallback(
    (nextValue: string) => {
      if (mode === "find" || mode === "commands") {
        const preferred = listPreferredKeyRef.current;
        const userTouched =
          selectionTouchedRef.current.scope === selectionScope &&
          selectionTouchedRef.current.touched;
        if (!userTouched && preferred && nextValue !== preferred) {
          selectedValueRef.current = preferred;
          setSelectedValue(preferred);
          return;
        }
      }
      selectedValueRef.current = nextValue;
      setSelectedValue(nextValue);
    },
    [mode, selectionScope],
  );

  // cmdk registers later source groups first, so new-chat mode owns selection and
  // re-applies the highest-priority source after async groups finish loading.
  const sourceSelection = React.useMemo(
    () => ({
      reportFirstSelectable: (sourcePriority: number, itemKeys: string[]) => {
        if (mode !== "new-chat") return;

        if (candidatesRef.current.scope !== selectionScope) {
          candidatesRef.current = {
            scope: selectionScope,
            byPriority: new Map<number, string[]>(),
          };
        }
        candidatesRef.current.byPriority.set(sourcePriority, itemKeys);

        if (selectionTouchedRef.current.scope !== selectionScope) {
          selectionTouchedRef.current = {
            scope: selectionScope,
            touched: false,
          };
        }

        const firstAvailable = Array.from(
          candidatesRef.current.byPriority.entries(),
        )
          .sort(([left], [right]) => left - right)
          .find(([, candidates]) => candidates.length > 0)?.[1][0];
        const selectionUnavailable =
          selectedValueRef.current !== "" &&
          !document.querySelector(
            `[cmdk-item][data-value="${CSS.escape(selectedValueRef.current)}"]:not([aria-disabled="true"])`,
          );
        if (!firstAvailable || firstAvailable === selectedValueRef.current)
          return;
        if (selectionTouchedRef.current.touched && !selectionUnavailable)
          return;

        selectedValueRef.current = firstAvailable;
        setSelectedValue(firstAvailable);
      },
      markTouched: () => {
        selectionTouchedRef.current = { scope: selectionScope, touched: true };
      },
    }),
    [mode, selectionScope],
  );

  const findSelectedIsFilter =
    mode === "find" &&
    (find.isAtMode ||
      find.onlyOptions.some((option) => option.key === selectedValue));

  return (
    <>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent
          showCloseButton={false}
          onCloseAutoFocus={(event) => {
            if (suppressCloseAutoFocusRef.current) {
              suppressCloseAutoFocusRef.current = false;
              event.preventDefault();
            }
          }}
          className={cn(
            // 设计稿宽 640，垂直在 96px 顶部
            "w-[640px] max-w-[92vw] translate-y-0 top-[96px] grid-rows-[auto_1fr_auto] gap-0 overflow-hidden rounded-xl bg-popover p-0 text-popover-foreground shadow-[0_8px_16px_rgba(10,10,10,0.15),0_24px_60px_rgba(10,10,10,0.25)]",
          )}
        >
          <DialogTitle className="sr-only">
            {t("commandPalette.title")}
          </DialogTitle>
          <DialogDescription className="sr-only">
            {t("commandPalette.description")}
          </DialogDescription>

          <CommandPrimitive
            key={mode}
            // 关掉 cmdk 内置 filter / sort —— 我们用 source.getScore 自己排
            shouldFilter={false}
            loop
            value={selectedValue}
            onValueChange={handleCommandValueChange}
            onKeyDownCapture={(event) => {
              // 项目选择器的弹层挂在这棵 React 树下面、却不在这块 DOM 里：
              // 它里面的方向键是在挑项目，不算动过命令列表。
              if (!event.currentTarget.contains(event.target as Node)) return;
              if (
                event.key === "ArrowDown" ||
                event.key === "ArrowUp" ||
                event.key === "Home" ||
                event.key === "End" ||
                ((event.key === "n" ||
                  event.key === "j" ||
                  event.key === "p" ||
                  event.key === "k") &&
                  event.ctrlKey)
              ) {
                sourceSelection.markTouched();
              }
            }}
            onPointerMoveCapture={(event) => {
              if ((event.target as Element).closest("[cmdk-item]")) {
                sourceSelection.markTouched();
              }
            }}
            onPointerDownCapture={(event) => {
              if ((event.target as Element).closest("[cmdk-item]")) {
                sourceSelection.markTouched();
              }
            }}
            label={t("commandPalette.title")}
            className="flex h-full flex-col overflow-hidden"
          >
            <SearchRow
              query={query}
              mode={mode}
              projects={projects}
              agents={agents}
              findTags={find.tags}
              inputRef={inputRef}
              onQueryChange={setQuery}
              onEnterCommands={handleEnterCommands}
              onExitNewChat={handleExitNewChat}
              onOpenProjectPicker={() => setProjectPickerOpen(true)}
              onRemoveFindTag={find.removeTag}
              onBackspaceFindTag={find.removeLastTag}
              onFindTab={find.handleTab}
              onClose={close}
            />
            {mode === "new-chat" ? (
              <ContextBar
                projects={projects}
                pickerOpen={projectPickerOpen}
                onPickerOpenChange={setProjectPickerOpen}
                returnFocusRef={inputRef}
              />
            ) : null}
            <CommandPrimitive.List className="max-h-[60vh] overflow-y-auto px-2 pb-2 pt-1">
              {mode === "find" ? (
                <FindList
                  query={query}
                  tags={find.tags}
                  isAtMode={find.isAtMode}
                  atNeedle={find.atNeedle}
                  atProjects={find.atProjects}
                  atAgents={find.atAgents}
                  onlyOptions={find.onlyOptions}
                  needsAttention={find.sessions.needsAttention}
                  recent={find.sessions.recent}
                  sessions={find.sessions.sessions}
                  initialLoading={find.sessions.initialLoading}
                  remotePending={find.sessions.remotePending}
                  remoteError={find.sessions.remoteError}
                  onRetry={find.retry}
                  onPickFilter={find.pickFilter}
                  ctx={ctx}
                  onSelectableChange={handleListSelectableChange}
                />
              ) : mode === "commands" ? (
                <CommandsList
                  query={query}
                  runCtx={commandRunCtx}
                  onSelectableChange={handleListSelectableChange}
                />
              ) : (
                <>
                  <CommandPrimitive.Empty className="px-4 py-10 text-center text-xs text-muted-foreground">
                    {t("commandPalette.empty.noResults")}
                  </CommandPrimitive.Empty>
                  {activeSources.map((source, sourcePriority) => (
                    <SourceGroup
                      key={source.id}
                      source={source}
                      sourcePriority={sourcePriority}
                      query={query}
                      ctx={ctx}
                      onFirstSelectableChange={
                        sourceSelection.reportFirstSelectable
                      }
                    />
                  ))}
                </>
              )}
            </CommandPrimitive.List>
            <Footer
              mode={mode}
              hasFindTags={find.tags.length > 0}
              findSelectedIsFilter={findSelectedIsFilter}
            />
          </CommandPrimitive>
        </DialogContent>
      </Dialog>
      {guidanceAgent ? (
        <NotChattableDialog
          agent={guidanceAgent}
          open
          onOpenChange={(open) => {
            if (!open) setGuidanceAgent(null);
          }}
        />
      ) : null}
    </>
  );
}
