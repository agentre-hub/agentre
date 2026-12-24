import * as React from "react";
import { Bot, Check, ChevronDown, Folder, Plus } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { ProjectGlyph } from "../session-index/project-glyph";
import { AgentAvatar } from "../ui/agent-avatar";
import { Button } from "../ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";
import { SearchInput } from "../ui/search-input";
import { Skeleton } from "../ui/skeleton";
import { TouchProvider, useTouch } from "../ui/touch";

import { newConversationChipClass } from "./chip";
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

type PickerBaseProps = {
  state: PickerState;
  value: string;
  options: readonly PickerOption[];
  chipAriaLabel: string;
  chipContent: React.ReactNode;
  popoverAriaLabel: string;
  searchAriaLabel: string;
  searchPlaceholder: string;
  loadFailed: string;
  configureLabel?: string;
  onPick: (id: string) => void;
  onRetry?: () => void;
  disabled?: boolean;
  isTouch: boolean;
  footerAction?: { label: string; onClick: () => void };
};

function firstSelectableIndex(options: readonly PickerOption[]): number {
  const index = options.findIndex((option) => !option.unavailable);
  return index >= 0 ? index : 0;
}

function PickerBase({
  state,
  value,
  options,
  chipAriaLabel,
  chipContent,
  popoverAriaLabel,
  searchAriaLabel,
  searchPlaceholder,
  loadFailed,
  configureLabel,
  onPick,
  onRetry,
  disabled,
  isTouch,
  footerAction,
}: PickerBaseProps) {
  const { t } = useUiTranslation();
  const [open, setOpen] = React.useState(false);
  const [query, setQuery] = React.useState("");
  const [activeIndex, setActiveIndex] = React.useState(0);
  const triggerRef = React.useRef<HTMLButtonElement>(null);
  const listId = React.useId();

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

  const handleOpenChange = (next: boolean) => {
    if (next) {
      const selectedIndex = options.findIndex(
        (option) => option.id === value && !option.unavailable,
      );
      setQuery("");
      setActiveIndex(
        selectedIndex >= 0 ? selectedIndex : firstSelectableIndex(options),
      );
    } else {
      setQuery("");
    }
    setOpen(next);
  };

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
    setOpen(false);
  };

  // 键盘移动时让当前项保持在可视区；测试环境没有这个方法。
  React.useEffect(() => {
    if (!open || active < 0) return;
    document
      .getElementById(`${listId}-option-${active}`)
      ?.scrollIntoView?.({ block: "nearest" });
  }, [active, listId, open]);

  const handleKeyDown = (event: React.KeyboardEvent<HTMLDivElement>) => {
    // 浮层挂在输入框表单的 React 子树里：按键不往表单冒泡，免得触发它的快捷键。
    event.stopPropagation();
    // 输入法选词的回车不是「选中这一项」。
    if (event.nativeEvent.isComposing) return;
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
      setOpen(false);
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
    <Popover open={open} onOpenChange={handleOpenChange}>
      <PopoverTrigger asChild>
        <button
          ref={triggerRef}
          type="button"
          disabled={disabled}
          aria-haspopup="listbox"
          aria-expanded={open}
          aria-label={chipAriaLabel}
          className={newConversationChipClass(isTouch)}
        >
          {chipContent}
          <ChevronDown
            className="size-3.5 shrink-0 text-muted-foreground"
            aria-hidden="true"
          />
        </button>
      </PopoverTrigger>
      <PopoverContent
        align="start"
        className="w-64 p-1.5"
        onKeyDown={handleKeyDown}
        onCloseAutoFocus={(event) => {
          event.preventDefault();
          triggerRef.current?.focus();
        }}
      >
        <TouchProvider touch={isTouch}>
          <SearchInput
            value={query}
            onChange={handleQueryChange}
            aria-label={searchAriaLabel}
            placeholder={searchPlaceholder}
            className="mb-1 w-full"
            autoFocus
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
              aria-label={popoverAriaLabel}
              aria-busy="true"
              className="flex max-h-72 flex-col overflow-y-auto"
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
                aria-label={popoverAriaLabel}
                className="flex max-h-72 flex-col overflow-y-auto"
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
                        option.unavailable && option.reason
                          ? reasonId
                          : undefined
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
                            setOpen(false);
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
                    setOpen(false);
                    footerAction.onClick();
                  }}
                >
                  <Plus className="size-3.5" aria-hidden="true" />
                  {footerAction.label}
                </Button>
              ) : null}
            </>
          )}
        </TouchProvider>
      </PopoverContent>
    </Popover>
  );
}

export function AgentPickerChip(props: {
  agents: readonly NewConversationAgent[];
  value: string;
  onPick(id: string): void;
  memberIds?: readonly string[];
  state?: PickerState;
  onRetry?(): void;
  onConfigure?(id: string): void;
  disabled?: boolean;
  touch?: boolean;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch(props.touch);
  const state = props.state ?? "ready";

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

  const selected = props.agents.find((agent) => agent.id === props.value);
  const displayName = selected?.name ?? t("newConversation.agent.chipFallback");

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
    <PickerBase
      state={state}
      value={props.value}
      options={options}
      chipAriaLabel={t("newConversation.agent.chipAria", {
        name: displayName,
      })}
      chipContent={
        <>
          {triggerAvatar}
          <span className="truncate">{displayName}</span>
        </>
      }
      popoverAriaLabel={t("newConversation.agent.pickerAria")}
      searchAriaLabel={t("newConversation.agent.search")}
      searchPlaceholder={t("newConversation.agent.search")}
      loadFailed={t("newConversation.agent.loadFailed")}
      configureLabel={t("newConversation.agent.configure")}
      onPick={props.onPick}
      onRetry={props.onRetry}
      disabled={props.disabled}
      isTouch={isTouch}
    />
  );
}

export function ProjectPickerChip(props: {
  projects: readonly NewConversationProject[];
  value: string;
  onPick(id: string): void;
  onCreate?(): void;
  state?: PickerState;
  onRetry?(): void;
  disabled?: boolean;
  touch?: boolean;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch(props.touch);
  const state = props.state ?? "ready";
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

  const selectedProject = props.projects.find(
    (project) => project.id === props.value,
  );
  const displayName =
    props.value === ""
      ? noneLabel
      : (selectedProject?.name ?? t("newConversation.project.chipFallback"));

  return (
    <PickerBase
      state={state}
      value={props.value}
      options={options}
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
      popoverAriaLabel={t("newConversation.project.pickerAria")}
      searchAriaLabel={t("newConversation.project.search")}
      searchPlaceholder={t("newConversation.project.search")}
      loadFailed={t("newConversation.project.loadFailed")}
      onPick={props.onPick}
      onRetry={props.onRetry}
      disabled={props.disabled}
      isTouch={isTouch}
      footerAction={
        props.onCreate
          ? {
              label: t("newConversation.project.create"),
              onClick: props.onCreate,
            }
          : undefined
      }
    />
  );
}
