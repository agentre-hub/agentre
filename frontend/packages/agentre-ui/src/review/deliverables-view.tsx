// 「文件」页的交付物部件：交付说明卡 + 完成清单卡 + 各附件卡（Markdown/文本、图片、其他文件）+ 交付物树节点。
import {
  Check,
  FileCode2,
  FileText,
  Image as ImageIcon,
  ListChecks,
  MessageSquare,
  NotebookText,
} from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { useTouch } from "../ui/touch";
import { AttachmentList, fileIconFor } from "./attachments";
import {
  CHECKLIST_KEY,
  DeliverableChecklistCard,
} from "./deliverable-checklist";
import { DeliverableDocCard } from "./deliverable-doc";
import { DeliverableCardHeader, DeliverableFileCard } from "./deliverable-file";
import { DeliverableImageCard } from "./deliverable-image";
import { MentionText } from "./mentions";
import {
  deliverableViewedKey,
  isAttachmentLineCommentable,
  threadMatchesDeliverable,
} from "./outdated";
import { useNotifyFailure } from "./failure";
import { NOTE_KEY, type ThreadUi } from "./thread";
import type {
  Attachment,
  ChecklistEvidence,
  DeliverableAttachment,
  DeliverablesResult,
  DiffRange,
  DiffViewMode,
  LiveSessionsMap,
  ReviewDetail,
  ReviewPorts,
  ReviewThread,
} from "./types";

export { CHECKLIST_KEY, NOTE_KEY };

const STATUS_LETTER: Record<
  DeliverableAttachment["status"],
  { letter: string; cls: string } | null
> = {
  added: { letter: "A", cls: "text-status-running-text" },
  modified: { letter: "M", cls: "text-status-waiting-text" },
  deleted: { letter: "D", cls: "text-destructive-text" },
  unchanged: null,
};

export function deliverableIcon(item: DeliverableAttachment) {
  if (item.kind === "image") {
    return <ImageIcon className="size-3.5 shrink-0" aria-hidden="true" />;
  }
  if (item.kind === "markdown" && isAttachmentLineCommentable(item)) {
    return <FileText className="size-3.5 shrink-0" aria-hidden="true" />;
  }
  if (item.kind === "text" && isAttachmentLineCommentable(item)) {
    return <FileCode2 className="size-3.5 shrink-0" aria-hidden="true" />;
  }
  const Icon = fileIconFor(item.name, item.mime);
  return <Icon className="size-3.5 shrink-0" aria-hidden="true" />;
}

export function DeliverableNoteCard({
  note,
  attachments,
  seen,
  onToggleViewed,
}: {
  note: string;
  attachments: Attachment[];
  seen: boolean;
  onToggleViewed: () => void;
}) {
  const { t } = useUiTranslation();
  return (
    <section
      data-review-deliverable={NOTE_KEY}
      data-deliverable-kind="note"
      className="mb-2 bg-sheet"
    >
      <DeliverableCardHeader
        title={t("review.deliverable.noteTitle")}
        icon={<NotebookText className="size-3.5" aria-hidden="true" />}
        unresolved={0}
        seen={seen}
        onToggleViewed={onToggleViewed}
      />
      {seen ? null : (
        <div className="bg-sheet px-4 py-4 sm:px-5">
          <div className="max-w-[42rem] pl-6 [&_.markdown-body]:text-sm [&_.markdown-body]:leading-relaxed">
            {note ? <MentionText text={note} /> : null}
            {attachments.length > 0 ? (
              <AttachmentList
                attachments={attachments}
                className={note ? "mt-3" : undefined}
              />
            ) : null}
          </div>
        </div>
      )}
    </section>
  );
}

export function DeliverableTreeRows({
  hasNote,
  hasChecklist,
  checklistUnresolved = 0,
  items,
  activeKey,
  viewed,
  commentCount,
  onSelect,
}: {
  hasNote: boolean;
  hasChecklist?: boolean;
  checklistUnresolved?: number;
  items: DeliverableAttachment[];
  activeKey: string | null;
  viewed: Set<string>;
  commentCount: (id: string) => number;
  onSelect: (key: string) => void;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const hitCls = cn(
    "flex min-w-0 flex-1 cursor-pointer items-center gap-1.5 py-1.5 text-left focus-visible:focus-outline",
    isTouch && "min-h-11",
  );
  const rowCls =
    "group/row flex items-center gap-1.5 rounded-md pr-1.5 pl-2 text-xs text-muted-foreground transition-colors hover:bg-accent/60 hover:on-accent";
  return (
    <>
      {hasNote ? (
        <div
          role="treeitem"
          aria-selected={activeKey === NOTE_KEY}
          data-testid="review-deliverable-row"
          data-deliverable-id={NOTE_KEY}
          className={cn(
            rowCls,
            activeKey === NOTE_KEY && "bg-accent text-accent-foreground",
          )}
        >
          <button
            type="button"
            onClick={() => onSelect(NOTE_KEY)}
            className={hitCls}
          >
            <span aria-hidden="true" className="w-3.5 shrink-0" />
            <NotebookText className="size-3.5 shrink-0" aria-hidden="true" />
            <span
              className={cn(
                "min-w-0 shrink truncate",
                viewed.has(NOTE_KEY) && activeKey !== NOTE_KEY && "opacity-60",
              )}
            >
              {t("review.deliverable.noteTitle")}
            </span>
            {viewed.has(NOTE_KEY) ? (
              <span className="ml-auto inline-flex shrink-0 items-center gap-1.5">
                <Check
                  className="size-3.5 text-status-running-text"
                  aria-label={t("review.diff.viewed")}
                />
              </span>
            ) : null}
          </button>
        </div>
      ) : null}
      {hasChecklist ? (
        <div
          role="treeitem"
          aria-selected={activeKey === CHECKLIST_KEY}
          data-testid="review-deliverable-row"
          data-deliverable-id={CHECKLIST_KEY}
          className={cn(
            rowCls,
            activeKey === CHECKLIST_KEY && "bg-accent text-accent-foreground",
          )}
        >
          <button
            type="button"
            onClick={() => onSelect(CHECKLIST_KEY)}
            className={hitCls}
          >
            <span aria-hidden="true" className="w-3.5 shrink-0" />
            <ListChecks className="size-3.5 shrink-0" aria-hidden="true" />
            <span
              className={cn(
                "min-w-0 shrink truncate",
                viewed.has(CHECKLIST_KEY) &&
                  activeKey !== CHECKLIST_KEY &&
                  "opacity-60",
              )}
            >
              {t("review.checklist.title")}
            </span>
            {checklistUnresolved > 0 || viewed.has(CHECKLIST_KEY) ? (
              <span className="ml-auto inline-flex shrink-0 items-center gap-1.5">
                {checklistUnresolved > 0 ? (
                  <span className="inline-flex items-center gap-0.5 font-mono text-2xs text-primary-text">
                    <MessageSquare className="size-3" aria-hidden="true" />
                    {checklistUnresolved}
                  </span>
                ) : null}
                {viewed.has(CHECKLIST_KEY) ? (
                  <Check
                    className="size-3.5 text-status-running-text"
                    aria-label={t("review.diff.viewed")}
                  />
                ) : null}
              </span>
            ) : null}
          </button>
        </div>
      ) : null}
      {items.map((it) => {
        const badge = STATUS_LETTER[it.status];
        const n = commentCount(it.name);
        const seen = viewed.has(deliverableViewedKey(it));
        const active = activeKey === it.name;
        return (
          <div
            key={it.name}
            role="treeitem"
            aria-selected={active}
            data-testid="review-deliverable-row"
            data-deliverable-id={it.id}
            data-name={it.name}
            title={it.name}
            className={cn(rowCls, active && "bg-accent text-accent-foreground")}
          >
            <button
              type="button"
              onClick={() => onSelect(it.name)}
              className={hitCls}
            >
              <span
                aria-hidden="true"
                className={cn(
                  "w-3.5 shrink-0 text-center font-mono text-2xs font-bold",
                  badge?.cls,
                )}
              >
                {badge?.letter ?? ""}
              </span>
              {deliverableIcon(it)}
              <span
                className={cn(
                  "min-w-0 shrink truncate font-mono",
                  it.status === "deleted" && "line-through",
                  seen && !active && "opacity-60",
                )}
              >
                {it.name}
              </span>
              {n > 0 || seen ? (
                <span className="ml-auto inline-flex shrink-0 items-center gap-1.5">
                  {n > 0 ? (
                    <span className="inline-flex items-center gap-0.5 font-mono text-2xs text-primary-text">
                      <MessageSquare className="size-3" aria-hidden="true" />
                      {n}
                    </span>
                  ) : null}
                  {seen ? (
                    <Check
                      className="size-3.5 text-status-running-text"
                      aria-label={t("review.diff.viewed")}
                    />
                  ) : null}
                </span>
              ) : null}
            </button>
          </div>
        );
      })}
    </>
  );
}

export function DeliverableCards({
  review,
  deliverables,
  range,
  mode,
  theme,
  threads,
  ui,
  live,
  viewed,
  readOnly,
  highlightChecklistId,
  onToggleViewed,
  onRetry,
  onSwitchToIncremental,
  onJumpEvidence,
  ports,
}: {
  review: ReviewDetail;
  deliverables: DeliverablesResult;
  range: DiffRange;
  mode: DiffViewMode;
  theme: "light" | "dark";
  threads: ReviewThread[];
  ui: ThreadUi;
  live?: LiveSessionsMap;
  viewed: Set<string>;
  readOnly: boolean;
  highlightChecklistId?: string | null;
  onToggleViewed: (key: string) => void;
  onRetry: () => void;
  onSwitchToIncremental?: () => void;
  onJumpEvidence?: (ev: ChecklistEvidence) => void;
  ports: ReviewPorts;
}) {
  const hasNote =
    deliverables.note.trim() !== "" || deliverables.noteAttachments.length > 0;
  const shownRound = range.kind === "round" ? range.n : review.round;
  const notifyFailure = useNotifyFailure(ports);
  const threadsOf = (item: DeliverableAttachment) =>
    threads.filter((th) => threadMatchesDeliverable(th, item));

  const handleApproveAll = () => {
    if (ports.approveAllChecklist) {
      notifyFailure(ports.approveAllChecklist(review.id), "mark");
      return;
    }
    if (!ports.setChecklistMark) return;
    for (const it of deliverables.checklist) {
      if (
        it.changed !== "removed" &&
        it.state === "done" &&
        !it.draftMark &&
        !it.mark
      ) {
        notifyFailure(
          ports.setChecklistMark(review.id, it.id, "approved"),
          "mark",
        );
      }
    }
  };

  return (
    <>
      {hasNote ? (
        <DeliverableNoteCard
          note={deliverables.note}
          attachments={deliverables.noteAttachments}
          seen={viewed.has(NOTE_KEY)}
          onToggleViewed={() => onToggleViewed(NOTE_KEY)}
        />
      ) : null}
      {deliverables.checklist.length > 0 ? (
        <DeliverableChecklistCard
          items={deliverables.checklist}
          threads={threads}
          ui={ui}
          live={live}
          seen={viewed.has(CHECKLIST_KEY)}
          readOnly={readOnly}
          highlightItemId={highlightChecklistId}
          onToggleViewed={() => onToggleViewed(CHECKLIST_KEY)}
          onSetMark={(itemId, mark) =>
            notifyFailure(
              ports.setChecklistMark?.(review.id, itemId, mark),
              "mark",
            )
          }
          onApproveAll={handleApproveAll}
          onAddThread={(item, body, atts) =>
            ports.addThread(review.id, {
              anchor: {
                kind: "checklistItem",
                itemId: item.id,
                title: item.title,
              },
              body,
              ...(atts ? { attachments: atts } : {}),
            })
          }
          onUpdateDraft={(tid, body, atts) =>
            ports.updateDraft(review.id, tid, body, atts)
          }
          onDeleteDraft={(tid) =>
            notifyFailure(ports.deleteDraft(review.id, tid), "deleteDraft")
          }
          onReply={(tid, input) => ports.reply(review.id, tid, input)}
          onResolve={(tid, r) => ports.resolveThread(review.id, tid, r)}
          onJumpEvidence={onJumpEvidence}
        />
      ) : null}
      {deliverables.items.map((item) => {
        const list = threadsOf(item);
        const viewedKey = deliverableViewedKey(item);
        if (isAttachmentLineCommentable(item)) {
          return (
            <DeliverableDocCard
              key={item.name}
              item={item}
              round={shownRound}
              range={range}
              mode={mode}
              theme={theme}
              threads={list}
              ui={ui}
              live={live}
              seen={viewed.has(viewedKey)}
              readOnly={readOnly}
              onToggleViewed={() => onToggleViewed(viewedKey)}
              onRetry={onRetry}
              onAddThread={(anchor, body, atts, snippet) =>
                ports.addThread(review.id, {
                  anchor: {
                    kind: "attachmentLine",
                    attachmentId: item.id,
                    name: item.name,
                    ...anchor,
                  },
                  body,
                  ...(snippet !== undefined ? { snippet } : {}),
                  ...(atts ? { attachments: atts } : {}),
                })
              }
              onUpdateDraft={(tid, body, atts) =>
                ports.updateDraft(review.id, tid, body, atts)
              }
              onDeleteDraft={(tid) =>
                notifyFailure(ports.deleteDraft(review.id, tid), "deleteDraft")
              }
              onReply={(tid, input) => ports.reply(review.id, tid, input)}
              onResolve={(tid, r) => ports.resolveThread(review.id, tid, r)}
            />
          );
        }
        if (item.kind === "image") {
          return (
            <DeliverableImageCard
              key={item.name}
              item={item}
              round={shownRound}
              range={range}
              threads={list}
              ui={ui}
              live={live}
              seen={viewed.has(viewedKey)}
              readOnly={readOnly}
              onToggleViewed={() => onToggleViewed(viewedKey)}
              onRetry={onRetry}
              onSwitchToIncremental={onSwitchToIncremental}
              onAddPinThread={(pin, body, atts) =>
                ports.addThread(review.id, {
                  anchor: {
                    kind: "imagePin",
                    attachmentId: item.id,
                    name: item.name,
                    ...pin,
                  },
                  body,
                  ...(atts ? { attachments: atts } : {}),
                })
              }
              onUpdateDraft={(tid, body, atts) =>
                ports.updateDraft(review.id, tid, body, atts)
              }
              onDeleteDraft={(tid) =>
                notifyFailure(ports.deleteDraft(review.id, tid), "deleteDraft")
              }
              onReply={(tid, input) => ports.reply(review.id, tid, input)}
              onResolve={(tid, r) => ports.resolveThread(review.id, tid, r)}
            />
          );
        }
        return (
          <DeliverableFileCard
            key={item.name}
            item={item}
            round={shownRound}
            range={range}
            threads={list}
            ui={ui}
            live={live}
            seen={viewed.has(viewedKey)}
            readOnly={readOnly}
            onToggleViewed={() => onToggleViewed(viewedKey)}
            onRetry={onRetry}
            onAddThread={(body, atts) =>
              ports.addThread(review.id, {
                anchor: {
                  kind: "attachmentFile",
                  attachmentId: item.id,
                  name: item.name,
                },
                body,
                ...(atts ? { attachments: atts } : {}),
              })
            }
            onUpdateDraft={(tid, body, atts) =>
              ports.updateDraft(review.id, tid, body, atts)
            }
            onDeleteDraft={(tid) =>
              notifyFailure(ports.deleteDraft(review.id, tid), "deleteDraft")
            }
            onReply={(tid, input) => ports.reply(review.id, tid, input)}
            onResolve={(tid, r) => ports.resolveThread(review.id, tid, r)}
          />
        );
      })}
    </>
  );
}
