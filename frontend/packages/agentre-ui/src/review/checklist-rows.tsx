// 完成清单的标记口径、行首图标与概览交付卡里的紧凑列表。
import {
  AlertCircle,
  Check,
  CheckCircle2,
  MinusCircle,
  Pencil,
} from "lucide-react";

import { useUiTranslation } from "../i18n";

import type { ChecklistItem, ChecklistMark } from "./types";

export function effectiveChecklistMark(
  item: ChecklistItem,
): ChecklistMark | undefined {
  return item.draftMark ?? item.mark;
}

export function checklistCounts(items: readonly ChecklistItem[]) {
  let approved = 0;
  let changes = 0;
  let unreviewed = 0;
  for (const it of items) {
    const m = effectiveChecklistMark(it);
    if (m === "approved") approved++;
    else if (m === "changes") changes++;
    else unreviewed++;
  }
  return { approved, changes, unreviewed };
}

/** 行首图标：标了显示结论（绿勾 / 橙笔），没标显示 agent 状态（完成 / 部分 / 未做）。 */
export function ChecklistLeadIcon({ item }: { item: ChecklistItem }) {
  const { t } = useUiTranslation();
  const mark = effectiveChecklistMark(item);
  if (mark === "approved") {
    return (
      <Check
        aria-label={t("review.checklist.approved")}
        className="size-4 shrink-0 text-status-running-text"
      />
    );
  }
  if (mark === "changes") {
    return (
      <Pencil
        aria-label={t("review.checklist.changes")}
        className="size-3.5 shrink-0 text-status-waiting-text"
      />
    );
  }
  if (item.state === "done") {
    return (
      <CheckCircle2
        aria-label={t("review.checklist.stateDone")}
        className="size-4 shrink-0 text-muted-foreground"
      />
    );
  }
  if (item.state === "partial") {
    return (
      <AlertCircle
        aria-label={t("review.checklist.statePartial")}
        className="size-4 shrink-0 text-status-waiting-text"
      />
    );
  }
  return (
    <MinusCircle
      aria-label={t("review.checklist.stateSkipped")}
      className="size-4 shrink-0 text-muted-foreground"
    />
  );
}

/** 概览交付卡里的紧凑完成清单：像 PR 描述里的任务列表，一条一行；点一条进「文件」核对。 */
export function CompactChecklistList({
  items,
  onOpen,
}: {
  items: readonly ChecklistItem[];
  onOpen?: (id?: string) => void;
}) {
  const { t } = useUiTranslation();
  if (items.length === 0) return null;
  const done = items.filter((x) => x.state === "done").length;
  return (
    <section data-testid="conversation-checklist">
      <h3 className="mb-1 text-sm font-semibold">
        {t("review.checklist.title")}{" "}
        <span className="font-normal text-muted-foreground">
          {t("review.conv.doneOf", { done, total: items.length })}
        </span>
      </h3>
      <ul className="flex flex-col">
        {items.map((x) => (
          <li key={x.id}>
            <button
              type="button"
              data-testid="conversation-checklist-row"
              data-checklist-id={x.id}
              onClick={() => onOpen?.(x.id)}
              className="-mx-2 flex w-[calc(100%+1rem)] cursor-pointer items-start gap-2 rounded-md px-2 py-1 text-left text-sm leading-relaxed transition-colors hover:bg-field-fill focus-visible:focus-outline"
            >
              <span className="mt-[3px] shrink-0">
                <ChecklistLeadIcon item={x} />
              </span>
              <span className="min-w-0">
                {x.title}
                {x.state !== "done" && x.reason ? (
                  <span className="block text-xs leading-relaxed text-status-waiting-text">
                    {x.reason}
                  </span>
                ) : null}
              </span>
            </button>
          </li>
        ))}
      </ul>
    </section>
  );
}
