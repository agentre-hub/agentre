// 「文件」页里的完成清单卡（吸顶卡头 + 计数 + 「全部认可」 + 共用 ChecklistSection）。
import { ListChecks } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { useTouch } from "../ui/touch";

import {
  ChecklistSection,
  checklistCounts,
  effectiveChecklistMark,
} from "./checklist-rows";
import { DeliverableCardHeader } from "./deliverable-file";
import type { ThreadUi } from "./thread";
import type {
  Attachment,
  ChecklistEvidence,
  ChecklistItem,
  ChecklistMark,
  LiveSessionsMap,
  ReplyThreadInput,
  ReviewThread,
} from "./types";

export const CHECKLIST_KEY = "__checklist__";

export function DeliverableChecklistCard({
  seen,
  highlightItemId,
  onToggleViewed,
  ...section
}: {
  items: ChecklistItem[];
  threads: ReviewThread[];
  ui: ThreadUi;
  live?: LiveSessionsMap;
  seen: boolean;
  readOnly: boolean;
  highlightItemId?: string | null;
  onToggleViewed: () => void;
  onSetMark: (itemId: string, mark: ChecklistMark | null) => void;
  onApproveAll: () => void;
  onAddThread: (
    item: ChecklistItem,
    body: string,
    attachments?: Attachment[],
  ) => Promise<unknown> | void;
  onUpdateDraft: (
    threadId: string,
    body: string,
    attachments?: Attachment[],
  ) => Promise<unknown> | void;
  onDeleteDraft: (threadId: string) => void;
  onReply: (
    threadId: string,
    input: ReplyThreadInput,
  ) => void | Promise<unknown>;
  onResolve: (threadId: string, resolved: boolean) => void | Promise<unknown>;
  onJumpEvidence?: (ev: ChecklistEvidence) => void;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const { items, threads, readOnly, onApproveAll } = section;
  if (items.length === 0) return null;
  const counts = checklistCounts(items);
  const approvable = items.some(
    (it) =>
      it.changed !== "removed" &&
      it.state === "done" &&
      !effectiveChecklistMark(it),
  );
  return (
    <section
      data-review-deliverable={CHECKLIST_KEY}
      data-deliverable-kind="checklist"
      className="mb-2 bg-sheet"
    >
      <DeliverableCardHeader
        title={t("review.checklist.title")}
        icon={<ListChecks className="size-3.5" aria-hidden="true" />}
        meta={
          <span
            data-testid="checklist-counts"
            className={cn(
              "shrink-0 text-xs text-muted-foreground",
              // 手机上放不下时计数自己省略，不把右边的键挤出屏幕。
              isTouch && "min-w-0 flex-[2] truncate",
            )}
          >
            {t("review.checklist.counts", counts)}
          </span>
        }
        unresolved={
          threads.filter(
            (th) => th.anchor.kind === "checklistItem" && !th.resolved,
          ).length
        }
        seen={seen}
        onToggleViewed={onToggleViewed}
        extra={
          !readOnly && approvable ? (
            <button
              type="button"
              data-testid="checklist-approve-all"
              onClick={onApproveAll}
              className={cn(
                "h-6 shrink-0 cursor-pointer rounded-md px-2 text-xs text-primary-text transition-colors hover:bg-primary-soft focus-visible:focus-outline",
                isTouch && "min-h-11",
              )}
            >
              {t("review.checklist.approveAll")}
            </button>
          ) : null
        }
      />
      {seen ? null : (
        <div className="px-4 py-3">
          <ChecklistSection
            {...section}
            headless
            highlightItemId={highlightItemId}
          />
        </div>
      )}
    </section>
  );
}
