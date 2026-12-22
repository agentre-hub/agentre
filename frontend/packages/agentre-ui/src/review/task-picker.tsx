// 「新建审阅」里的「关联任务」选择器：单选（再次点击已选项可取消关联），按所选项目过滤，
// 选项按看板阶段顺序分组展示并支持方向键 / Enter / Escape 操作。
import { Check, ChevronDown, SquareKanban } from "lucide-react";
import * as React from "react";

import { BOARD_STAGE_META, BOARD_STAGES } from "../board/stages";
import { TASK_PILL_CLASS } from "../board/task-form-pills";
import type { BoardStage } from "../board/types";
import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";
import { SearchInput } from "../ui/search-input";
import { TOUCH_HIT_AREA, useTouch } from "../ui/touch";

import type { ReviewTaskOption } from "./types";

const ROW =
  "flex w-full cursor-pointer items-start gap-2 rounded-md px-2 py-1.5 text-left text-xs outline-none transition-colors hover:bg-rail-accent focus-visible:focus-outline-inset";

type TaskGroup = {
  stage: string;
  label: string;
  items: ReviewTaskOption[];
};

function isBoardStage(stage: string): stage is BoardStage {
  return (BOARD_STAGES as readonly string[]).includes(stage);
}

export function ReviewTaskPill({
  tasks,
  projectId,
  value,
  onChange,
}: {
  tasks: ReviewTaskOption[];
  projectId: string | null;
  value: string | null;
  onChange: (id: string | null) => void;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const [open, setOpen] = React.useState(false);
  const [keyword, setKeyword] = React.useState("");
  const [activeIndex, setActiveIndex] = React.useState(0);
  const selected = tasks.find((x) => x.id === value);
  const term = keyword.trim().toLowerCase();

  const { groups, flatItems } = React.useMemo(() => {
    const matched = tasks.filter(
      (x) =>
        x.projectId === projectId &&
        (!term ||
          x.title.toLowerCase().includes(term) ||
          (x.number != null && `#${x.number}`.includes(term))),
    );
    const byStage = new Map<string, ReviewTaskOption[]>();
    for (const item of matched) {
      const list = byStage.get(item.stage);
      if (list) list.push(item);
      else byStage.set(item.stage, [item]);
    }
    const orderedStages: string[] = [...BOARD_STAGES];
    for (const stage of byStage.keys()) {
      if (!orderedStages.includes(stage)) orderedStages.push(stage);
    }
    const nextGroups: TaskGroup[] = [];
    const flat: ReviewTaskOption[] = [];
    for (const stage of orderedStages) {
      const list = byStage.get(stage);
      if (!list || list.length === 0) continue;
      const label = isBoardStage(stage)
        ? t(BOARD_STAGE_META[stage].labelKey)
        : stage;
      nextGroups.push({ stage, label, items: list });
      flat.push(...list);
    }
    return { groups: nextGroups, flatItems: flat };
  }, [tasks, projectId, term, t]);

  // 关键词或候选集变化时，把高亮游标收敛到合法范围内。
  const clampedActive =
    flatItems.length === 0 ? -1 : Math.min(activeIndex, flatItems.length - 1);

  const selectOption = (id: string) => {
    onChange(id === value ? null : id);
    setOpen(false);
    setKeyword("");
  };

  const handleKeyDown: React.KeyboardEventHandler = (e) => {
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      setOpen(false);
      setKeyword("");
      return;
    }
    if (flatItems.length === 0) return;
    if (e.key === "ArrowDown") {
      e.preventDefault();
      setActiveIndex((i) => (i + 1) % flatItems.length);
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setActiveIndex((i) => (i - 1 + flatItems.length) % flatItems.length);
    } else if (e.key === "Enter") {
      const target = flatItems[clampedActive];
      if (!target) return;
      e.preventDefault();
      selectOption(target.id);
    }
  };

  const indexById = new Map<string, number>();
  flatItems.forEach((item, idx) => indexById.set(item.id, idx));

  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        if (next) {
          const selIdx = value
            ? flatItems.findIndex((x) => x.id === value)
            : -1;
          setActiveIndex(selIdx >= 0 ? selIdx : 0);
        } else {
          setKeyword("");
        }
      }}
    >
      <PopoverTrigger asChild>
        <button
          type="button"
          data-testid="new-review-task"
          data-task-id={selected?.id ?? ""}
          className={cn(
            isTouch && TOUCH_HIT_AREA,
            TASK_PILL_CLASS,
            "max-w-[16rem]",
          )}
        >
          <SquareKanban
            className="size-3 shrink-0 text-muted-foreground"
            aria-hidden="true"
          />
          {selected ? (
            <>
              {selected.number != null ? (
                <span className="shrink-0 font-mono text-primary-text">
                  #{selected.number}
                </span>
              ) : null}
              <span className="truncate">{selected.title}</span>
            </>
          ) : (
            <span className="truncate text-muted-foreground">
              {t("review.task.pick")}
            </span>
          )}
          <ChevronDown
            className="size-3 shrink-0 text-muted-foreground"
            aria-hidden="true"
          />
        </button>
      </PopoverTrigger>
      <PopoverContent
        align="start"
        className="flex w-72 flex-col gap-1 p-2"
        onKeyDown={handleKeyDown}
      >
        <SearchInput
          variant="bare"
          size="xs"
          value={keyword}
          onChange={(v) => {
            setKeyword(v);
            setActiveIndex(0);
          }}
          placeholder={t("review.task.search")}
          aria-label={t("review.task.search")}
        />
        <div
          role="listbox"
          aria-label={t("review.task.pick")}
          className="flex max-h-60 flex-col gap-1.5 overflow-auto"
        >
          {groups.map((group) => (
            <div
              key={group.stage}
              role="group"
              data-stage={group.stage}
              aria-label={group.label}
              className="flex flex-col"
            >
              <div className="px-2 py-0.5 text-3xs font-medium text-muted-foreground">
                {group.label}
              </div>
              {group.items.map((c) => {
                const idx = indexById.get(c.id) ?? -1;
                const isActive = idx === clampedActive;
                return (
                  <button
                    key={c.id}
                    type="button"
                    role="option"
                    aria-selected={c.id === value}
                    data-active={isActive ? "true" : undefined}
                    data-testid={`new-review-task-option-${c.id}`}
                    className={cn(
                      ROW,
                      isActive && "bg-rail-accent",
                      isTouch && "min-h-11 items-center",
                    )}
                    onMouseEnter={() => {
                      if (idx >= 0) setActiveIndex(idx);
                    }}
                    onClick={() => selectOption(c.id)}
                  >
                    <span className="flex size-3.5 shrink-0 items-center justify-center">
                      {c.id === value ? (
                        <Check
                          className="size-3.5 text-primary-text"
                          aria-hidden="true"
                        />
                      ) : null}
                    </span>
                    {c.number != null ? (
                      <span className="shrink-0 font-mono text-primary-text">
                        #{c.number}
                      </span>
                    ) : null}
                    <span className="min-w-0 flex-1 truncate text-foreground">
                      {c.title}
                    </span>
                  </button>
                );
              })}
            </div>
          ))}
        </div>
        {flatItems.length === 0 ? (
          <p className="px-2 py-1 text-2xs text-muted-foreground">
            {t("review.task.noMatch")}
          </p>
        ) : null}
      </PopoverContent>
    </Popover>
  );
}
