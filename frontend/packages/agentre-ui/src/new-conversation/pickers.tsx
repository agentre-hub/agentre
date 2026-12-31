import * as React from "react";
import { Bot, Check, ChevronDown, Folder, Plus } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { ProjectGlyph } from "../session-index/project-glyph";
import { AgentAvatar } from "../ui/agent-avatar";
import { BottomSheet } from "../ui/bottom-sheet";
import { Button } from "../ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";
import { SearchInput } from "../ui/search-input";
import { Skeleton } from "../ui/skeleton";
import { TouchProvider, useTouch } from "../ui/touch";

import { newConversationChipClass, stripChipClass } from "./chip";
import type { NewConversationAgent, NewConversationProject } from "./selection";

type PickerState = "ready" | "loading" | "failed";

type PickerOption = {
  id: string;
  label: string;
  lead: React.ReactNode;
  unavailable?: boolean;
  reason?: string;
  configure?: () => void;
  indent?: number;
};

/** 一份选择列表：搜索框、选项与各种读取状态。按钮与它装在哪种浮层里由调用方定。 */
type PickerListConfig = {
  state: PickerState;
  value: string;
  options: readonly PickerOption[];
  listAriaLabel: string;
  searchLabel: string;
  loadFailed: string;
  configureLabel?: string;
  onPick: (id: string) => void;
  onRetry?: () => void;
  footerAction?: { label: string; onClick: () => void };
};

function firstSelectableIndex(options: readonly PickerOption[]): number {
  const index = options.findIndex((option) => !option.unavailable);
  return index >= 0 ? index : 0;
}

function PickerList({
  state,
  value,
  options,
  listAriaLabel,
  searchLabel,
  loadFailed,
  configureLabel,
  onPick,
  onRetry,
  footerAction,
  isTouch,
  sheet,
  onClose,
}: PickerListConfig & {
  isTouch: boolean;
  /** 装在底部面板里：不自动聚焦搜索框（键盘会盖住列表），高度随面板。 */
  sheet: boolean;
  onClose: () => void;
}) {
  const { t } = useUiTranslation();
  const [query, setQuery] = React.useState("");
  // 浮层每次打开都重新挂载：起始高亮落在当前选中的那一项。
  const [activeIndex, setActiveIndex] = React.useState(() => {
    const selectedIndex = options.findIndex(
      (option) => option.id === value && !option.unavailable,
    );
    return selectedIndex >= 0 ? selectedIndex : firstSelectableIndex(options);
  });
  const listId = React.useId();
  const autoFocusSearch = !sheet;
  const listClass = cn(
    "flex flex-col overflow-y-auto",
    sheet ? "min-h-0 flex-1" : "max-h-72",
  );

  const filtered = React.useMemo(() => {
    const keyword = query.trim().toLowerCase();
    if (!keyword) return options;
    return options.filter((option) =>
      option.label.toLowerCase().includes(keyword),
    );
  }, [options, query]);

  const active =
    filtered.length === 0
      ? -1
      : Math.min(Math.max(activeIndex, 0), filtered.length - 1);

  const optionId = (index: number) => `${listId}-option-${index}`;

  const handleQueryChange = (next: string) => {
    setQuery(next);
    const keyword = next.trim().toLowerCase();
    const nextList = keyword
      ? options.filter((option) => option.label.toLowerCase().includes(keyword))
      : options;
    setActiveIndex(firstSelectableIndex(nextList));
  };

  const pick = (option: PickerOption | undefined) => {
    if (!option || option.unavailable) return;
    onPick(option.id);
    onClose();
  };

  // 键盘移动时让当前项保持在可视区；测试环境没有这个方法。
  React.useEffect(() => {
    if (active < 0) return;
    document
      .getElementById(`${listId}-option-${active}`)
      ?.scrollIntoView?.({ block: "nearest" });
  }, [active, listId]);

  const handleKeyDown = (event: React.KeyboardEvent<HTMLDivElement>) => {
    // 浮层挂在输入框表单的 React 子树里：按键不往表单冒泡，免得触发它的快捷键。
    event.stopPropagation();
    // 输入法选词的回车不是「选中这一项」；WebKit 在选词结束后才发它，只能认 229。
    if (event.nativeEvent.isComposing || event.keyCode === 229) return;
    const target = event.target;
    if (
      target instanceof HTMLElement &&
      target.closest("[data-picker-action]") &&
      event.key !== "Escape"
    ) {
      return;
    }
    if (event.key === "Escape") {
      event.preventDefault();
      onClose();
      return;
    }
    if (state !== "ready" || filtered.length === 0) return;
    if (event.key === "ArrowDown") {
      event.preventDefault();
      setActiveIndex((active < 0 ? 0 : active + 1) % filtered.length);
      return;
    }
    if (event.key === "ArrowUp") {
      event.preventDefault();
      setActiveIndex(
        (active <= 0 ? filtered.length - 1 : active - 1) % filtered.length,
      );
      return;
    }
    if (event.key === "Home") {
      event.preventDefault();
      setActiveIndex(0);
      return;
    }
    if (event.key === "End") {
      event.preventDefault();
      setActiveIndex(filtered.length - 1);
      return;
    }
    if (event.key === "Enter") {
      event.preventDefault();
      pick(filtered[active]);
    }
  };

  return (
    <TouchProvider touch={isTouch}>
      <div
        className={cn("flex min-h-0 flex-col", sheet && "flex-1 px-2 pb-2")}
        onKeyDown={handleKeyDown}
      >
        <SearchInput
          value={query}
          onChange={handleQueryChange}
          aria-label={searchLabel}
          placeholder={searchLabel}
          className="mb-1 w-full shrink-0"
          autoFocus={autoFocusSearch}
          role="combobox"
          aria-expanded="true"
          aria-controls={listId}
          aria-autocomplete="list"
          aria-activedescendant={
            state === "ready" && active >= 0 ? optionId(active) : undefined
          }
        />
        {state === "loading" ? (
          <div
            role="listbox"
            aria-label={listAriaLabel}
            aria-busy="true"
            className={listClass}
          >
            {[0, 1, 2].map((row) => (
              <div
                key={row}
                aria-hidden="true"
                className={cn(
                  "flex items-center gap-2.5 px-2",
                  isTouch ? "min-h-11" : "min-h-9",
                )}
              >
                <Skeleton className="size-5 rounded-md" />
                <Skeleton className="h-3 w-28" />
              </div>
            ))}
          </div>
        ) : state === "failed" ? (
          <div
            data-testid="new-conversation-picker-failed"
            className="flex items-center justify-between gap-2 px-2 py-2 text-xs text-muted-foreground"
          >
            <span>{loadFailed}</span>
            {onRetry ? (
              <Button
                type="button"
                variant="outline"
                size="xs"
                touch={isTouch}
                onClick={onRetry}
              >
                {t("common.retry")}
              </Button>
            ) : null}
          </div>
        ) : (
          <>
            <div
              id={listId}
              role="listbox"
              aria-label={listAriaLabel}
              className={listClass}
            >
              {filtered.map((option, index) => {
                const selected = option.id === value;
                const isActive = index === active;
                const reasonId = `${optionId(index)}-reason`;
                return (
                  <div
                    key={option.id}
                    id={optionId(index)}
                    role="option"
                    aria-selected={selected}
                    aria-disabled={option.unavailable || undefined}
                    aria-describedby={
                      option.unavailable && option.reason ? reasonId : undefined
                    }
                    data-active={isActive ? "true" : undefined}
                    onClick={() => pick(option)}
                    style={
                      option.indent !== undefined
                        ? { paddingLeft: option.indent }
                        : undefined
                    }
                    className={cn(
                      "flex w-full min-w-0 cursor-pointer items-center gap-2.5 rounded-md px-2 text-left text-sm outline-none transition-colors hover:bg-accent focus-visible:focus-outline-inset",
                      isTouch ? "min-h-11" : "min-h-9",
                      isActive && !option.unavailable && "bg-accent",
                      option.unavailable &&
                        "cursor-not-allowed opacity-60 hover:bg-transparent",
                    )}
                  >
                    {option.lead}
                    <span
                      className={cn(
                        "min-w-0 flex-1 truncate",
                        option.unavailable && "text-muted-foreground",
                      )}
                    >
                      {option.label}
                    </span>
                    {option.unavailable && option.reason ? (
                      <span
                        id={reasonId}
                        className="shrink-0 text-xs text-muted-foreground"
                      >
                        {option.reason}
                      </span>
                    ) : null}
                    {option.unavailable && option.configure ? (
                      <Button
                        type="button"
                        variant="outline"
                        size="xs"
                        touch={isTouch}
                        data-picker-action
                        onClick={(event) => {
                          event.stopPropagation();
                          option.configure?.();
                          onClose();
                        }}
                      >
                        {configureLabel}
                      </Button>
                    ) : null}
                    {selected ? (
                      <Check
                        className="size-4 shrink-0 text-primary-text"
                        aria-hidden="true"
                      />
                    ) : null}
                  </div>
                );
              })}
              {filtered.length === 0 ? (
                <p className="px-2 py-3 text-sm text-muted-foreground">
                  {t("newConversation.picker.noMatch")}
                </p>
              ) : null}
            </div>
            {footerAction ? (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                touch={isTouch}
                data-picker-action
                className="mt-1 w-full justify-start"
                onClick={() => {
                  onClose();
                  footerAction.onClick();
                }}
              >
                <Plus className="size-3.5" aria-hidden="true" />
                {footerAction.label}
              </Button>
            ) : null}
          </>
        )}
      </div>
    </TouchProvider>
  );
}

function PickerChip({
  list,
  chipAriaLabel,
  chipContent,
  disabled,
  isTouch,
  presentation,
}: {
  list: PickerListConfig;
  chipAriaLabel: string;
  chipContent: React.ReactNode;
  disabled?: boolean;
  isTouch: boolean;
  presentation?: "sheet";
}) {
  const [open, setOpen] = React.useState(false);
  const sheet = presentation === "sheet";
  const trigger = (
    <button
      type="button"
      disabled={disabled}
      aria-haspopup="listbox"
      aria-expanded={open}
      aria-label={chipAriaLabel}
      className={sheet ? stripChipClass() : newConversationChipClass(isTouch)}
    >
      {chipContent}
      {sheet ? null : (
        <ChevronDown
          className="size-3.5 shrink-0 text-muted-foreground"
          aria-hidden="true"
        />
      )}
    </button>
  );
  const content = (
    <PickerList
      {...list}
      isTouch={isTouch}
      sheet={sheet}
      onClose={() => setOpen(false)}
    />
  );

  if (sheet) {
    return (
      <BottomSheet
        open={open}
        onOpenChange={setOpen}
        trigger={trigger}
        title={list.listAriaLabel}
      >
        {content}
      </BottomSheet>
    );
  }
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>{trigger}</PopoverTrigger>
      <PopoverContent align="start" className="w-64 p-1.5">
        {content}
      </PopoverContent>
    </Popover>
  );
}

export type AgentPickerListProps = {
  agents: readonly NewConversationAgent[];
  value: string;
  onPick(id: string): void;
  memberIds?: readonly string[];
  state?: PickerState;
  onRetry?(): void;
  onConfigure?(id: string): void;
};

function useAgentList(props: AgentPickerListProps): PickerListConfig {
  const { t } = useUiTranslation();
  const sorted = React.useMemo(() => {
    const memberIndex = new Map(
      (props.memberIds ?? []).map((id, index) => [id, index]),
    );
    return [...props.agents].sort((a, b) => {
      if (a.available !== b.available) return a.available ? -1 : 1;
      const am = memberIndex.get(a.id);
      const bm = memberIndex.get(b.id);
      if (am !== undefined && bm !== undefined) return am - bm;
      if (am !== undefined) return -1;
      if (bm !== undefined) return 1;
      return 0;
    });
  }, [props.agents, props.memberIds]);

  const options: PickerOption[] = sorted.map((agent) => ({
    id: agent.id,
    label: agent.name,
    lead: (
      <AgentAvatar
        name={agent.name}
        color={agent.color}
        iconKey={agent.iconKey}
        size="sm"
        className="size-5 shrink-0"
      />
    ),
    unavailable: !agent.available,
    reason: agent.reason,
    configure: props.onConfigure
      ? () => props.onConfigure?.(agent.id)
      : undefined,
  }));

  return {
    state: props.state ?? "ready",
    value: props.value,
    options,
    listAriaLabel: t("newConversation.agent.pickerAria"),
    searchLabel: t("newConversation.agent.search"),
    loadFailed: t("newConversation.agent.loadFailed"),
    configureLabel: t("newConversation.agent.configure"),
    onPick: props.onPick,
    onRetry: props.onRetry,
  };
}

/** Agent 列表本身，给已经有浮层的地方用（手机页头的面板）。 */
export function AgentPickerList(
  props: AgentPickerListProps & { onClose: () => void },
) {
  return (
    <PickerList
      {...useAgentList(props)}
      isTouch
      sheet
      onClose={props.onClose}
    />
  );
}

type PickerChipProps = {
  disabled?: boolean;
  touch?: boolean;
  /** 省略 = 按钮旁的浮层；`"sheet"` = 从屏幕底部弹出，按钮是手机按钮行里的一颗。 */
  presentation?: "sheet";
};

export function AgentPickerChip(props: AgentPickerListProps & PickerChipProps) {
  const { t } = useUiTranslation();
  const isTouch = useTouch(props.touch);
  const list = useAgentList(props);
  const selected = props.agents.find((agent) => agent.id === props.value);
  const displayName = selected?.name ?? t("newConversation.agent.chipFallback");

  const triggerAvatar = selected ? (
    <AgentAvatar
      name={selected.name}
      color={selected.color}
      iconKey={selected.iconKey}
      size="xs"
      className="size-5 shrink-0"
    />
  ) : (
    <Bot
      className="size-3.5 shrink-0 text-muted-foreground"
      aria-hidden="true"
    />
  );

  return (
    <PickerChip
      list={list}
      chipAriaLabel={t("newConversation.agent.chipAria", {
        name: displayName,
      })}
      chipContent={
        <>
          {triggerAvatar}
          <span className="truncate">{displayName}</span>
        </>
      }
      disabled={props.disabled}
      isTouch={isTouch}
      presentation={props.presentation}
    />
  );
}

export type ProjectPickerListProps = {
  projects: readonly NewConversationProject[];
  value: string;
  onPick(id: string): void;
  onCreate?(): void;
  state?: PickerState;
  onRetry?(): void;
};

function useProjectList(props: ProjectPickerListProps): PickerListConfig {
  const { t } = useUiTranslation();
  const noneLabel = t("newConversation.project.none");

  const options: PickerOption[] = [
    {
      id: "",
      label: noneLabel,
      lead: (
        <Folder
          className="size-4 shrink-0 text-muted-foreground"
          aria-hidden="true"
        />
      ),
      indent: 8,
    },
    ...props.projects.map((project) => ({
      id: project.id,
      label: project.name,
      lead: (
        <ProjectGlyph
          project={{
            name: project.name,
            color: project.color,
            icon: project.icon,
          }}
          className="size-4 shrink-0"
        />
      ),
      indent: 8 + Math.max(0, project.depth ?? 0) * 16,
    })),
  ];

  return {
    state: props.state ?? "ready",
    value: props.value,
    options,
    listAriaLabel: t("newConversation.project.pickerAria"),
    searchLabel: t("newConversation.project.search"),
    loadFailed: t("newConversation.project.loadFailed"),
    onPick: props.onPick,
    onRetry: props.onRetry,
    footerAction: props.onCreate
      ? { label: t("newConversation.project.create"), onClick: props.onCreate }
      : undefined,
  };
}

/** 项目列表本身，用处同 AgentPickerList。 */
export function ProjectPickerList(
  props: ProjectPickerListProps & { onClose: () => void },
) {
  return (
    <PickerList
      {...useProjectList(props)}
      isTouch
      sheet
      onClose={props.onClose}
    />
  );
}

/** 按钮上写的项目名：没选写「无项目」，名单里还找不到时写「项目」。 */
export function useProjectName(
  projects: readonly NewConversationProject[],
  value: string,
): string {
  const { t } = useUiTranslation();
  if (value === "") return t("newConversation.project.none");
  return (
    projects.find((project) => project.id === value)?.name ??
    t("newConversation.project.chipFallback")
  );
}

export function ProjectPickerChip(
  props: ProjectPickerListProps & PickerChipProps,
) {
  const { t } = useUiTranslation();
  const isTouch = useTouch(props.touch);
  const list = useProjectList(props);
  const selectedProject = props.projects.find(
    (project) => project.id === props.value,
  );
  const displayName = useProjectName(props.projects, props.value);

  return (
    <PickerChip
      list={list}
      chipAriaLabel={t("newConversation.project.chipAria", {
        name: displayName,
      })}
      chipContent={
        <>
          {props.value !== "" && selectedProject ? (
            <ProjectGlyph
              project={{
                name: selectedProject.name,
                color: selectedProject.color,
                icon: selectedProject.icon,
              }}
              className="size-4 shrink-0"
            />
          ) : (
            <Folder
              className="size-4 shrink-0 text-muted-foreground"
              aria-hidden="true"
            />
          )}
          <span className="truncate">{displayName}</span>
        </>
      }
      disabled={props.disabled}
      isTouch={isTouch}
      presentation={props.presentation}
    />
  );
}
