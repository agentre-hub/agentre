// 「新建审阅」里的「关联任务」选择器：单选（再次点击已选项可取消关联），按所选项目过滤。
import { Check, ChevronDown, SquareKanban } from "lucide-react";
import * as React from "react";

import { TASK_PILL_CLASS } from "../board/task-form-pills";
import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";
import { SearchInput } from "../ui/search-input";

import type { ReviewTaskOption } from "./types";

const ROW =
  "flex w-full cursor-pointer items-start gap-2 rounded-md px-2 py-1.5 text-left text-xs outline-none transition-colors hover:bg-rail-accent focus-visible:focus-outline-inset";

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
  const [open, setOpen] = React.useState(false);
  const [keyword, setKeyword] = React.useState("");
  const selected = tasks.find((x) => x.id === value);
  const term = keyword.trim().toLowerCase();
  const items = tasks.filter(
    (x) =>
      x.projectId === projectId &&
      (!term ||
        x.title.toLowerCase().includes(term) ||
        (x.number != null && `#${x.number}`.includes(term))),
  );

  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        if (!next) setKeyword("");
      }}
    >
      <PopoverTrigger asChild>
        <button
          type="button"
          data-testid="new-review-task"
          data-task-id={selected?.id ?? ""}
          className={cn(TASK_PILL_CLASS, "max-w-[16rem]")}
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
      <PopoverContent align="start" className="flex w-72 flex-col gap-1 p-2">
        <SearchInput
          variant="bare"
          size="xs"
          value={keyword}
          onChange={setKeyword}
          placeholder={t("review.task.search")}
          aria-label={t("review.task.search")}
        />
        <div
          role="listbox"
          aria-label={t("review.task.pick")}
          className="flex max-h-60 flex-col overflow-auto"
        >
          {items.map((c) => (
            <button
              key={c.id}
              type="button"
              role="option"
              aria-selected={c.id === value}
              data-testid={`new-review-task-option-${c.id}`}
              className={ROW}
              onClick={() => {
                onChange(c.id === value ? null : c.id);
                setOpen(false);
                setKeyword("");
              }}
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
              <span className="shrink-0 text-2xs text-muted-foreground">
                {t(`board.stages.${c.stage}`)}
              </span>
            </button>
          ))}
        </div>
        {items.length === 0 ? (
          <p className="px-2 py-1 text-2xs text-muted-foreground">
            {t("review.task.noMatch")}
          </p>
        ) : null}
      </PopoverContent>
    </Popover>
  );
}
