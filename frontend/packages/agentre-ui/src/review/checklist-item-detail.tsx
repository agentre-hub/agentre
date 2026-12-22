// 完成清单单项展开详情（「文件」页清单卡 / 对话侧边共用）。
import {
  FileCode2,
  GitCommitHorizontal,
  History,
  MessageSquare,
  Paperclip,
} from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import { useTouch } from "../ui/touch";

import { ChecklistLeadIcon } from "./checklist-rows";
import { CommentEditor, ThreadCard, type ThreadUi } from "./thread";
import { TOUCH_TALL_BUTTON } from "./touch-classes";
import type {
  Attachment,
  ChecklistEvidence,
  ChecklistItem,
  LiveSessionsMap,
  ReplyThreadInput,
  ReviewThread,
} from "./types";

export function ChecklistItemDetail({
  item,
  threads,
  ui,
  live,
  readOnly,
  editing,
  onStartEdit,
  onUpdateEditing,
  onCancelEdit,
  onSubmitEdit,
  onReply,
  onResolve,
  onDeleteDraft,
  onJumpEvidence,
  onJumpChatReply,
  showFullTitle = false,
}: {
  item: ChecklistItem;
  threads: ReviewThread[];
  ui: ThreadUi;
  live?: LiveSessionsMap;
  readOnly: boolean;
  editing: {
    id?: string;
    text: string;
    attachments: Attachment[];
    restored?: boolean;
  } | null;
  onStartEdit: (init: {
    id?: string;
    text: string;
    attachments: Attachment[];
  }) => void;
  onUpdateEditing: (patch: {
    text?: string;
    attachments?: Attachment[];
  }) => void;
  onCancelEdit: () => void;
  onSubmitEdit: () => Promise<unknown> | void;
  onReply: (
    threadId: string,
    input: ReplyThreadInput,
  ) => void | Promise<unknown>;
  onResolve: (threadId: string, resolved: boolean) => void | Promise<unknown>;
  onDeleteDraft: (threadId: string) => void;
  onJumpEvidence?: (ev: ChecklistEvidence) => void;
  onJumpChatReply?: (ref: NonNullable<ReviewThread["chatReplyRef"]>) => void;
  showFullTitle?: boolean;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const [showPrev, setShowPrev] = React.useState(false);

  return (
    <div data-testid="checklist-item-body" className="flex flex-col gap-2.5">
      {showFullTitle ? (
        <div className="flex items-start gap-2">
          <span className="mt-0.5">
            <ChecklistLeadIcon item={item} />
          </span>
          <h2 className="text-sm font-semibold text-foreground">
            {item.title}
          </h2>
        </div>
      ) : null}

      {(item.state === "partial" || item.state === "skipped") && item.reason ? (
        <p
          data-testid="checklist-item-reason"
          data-selectable-text="true"
          className="max-w-[42rem] text-sm leading-relaxed text-status-waiting-text"
        >
          {item.reason}
        </p>
      ) : null}

      {item.note ? (
        <p
          data-selectable-text="true"
          className="max-w-[42rem] text-sm leading-relaxed text-foreground"
        >
          {item.note}
        </p>
      ) : null}

      {item.previous ? (
        <div>
          <button
            type="button"
            data-testid="checklist-prev-toggle"
            onClick={() => setShowPrev((v) => !v)}
            className={cn(
              "inline-flex cursor-pointer items-center gap-1 rounded-md px-1.5 py-0.5 text-2xs text-muted-foreground transition-colors hover:bg-field-fill hover:text-foreground focus-visible:focus-outline",
              isTouch && "min-h-11",
            )}
          >
            <History className="size-3" aria-hidden="true" />
            {showPrev
              ? t("review.checklist.hidePrevious")
              : t("review.checklist.viewPrevious")}
          </button>
          {showPrev ? (
            <div
              data-testid="checklist-previous"
              className="mt-1.5 rounded-lg bg-field-fill px-3 py-2 text-2xs text-muted-foreground"
            >
              <div className="mb-1 font-medium text-foreground/80">
                {t("review.checklist.previousLabel")}
              </div>
              {item.previous.title ? (
                <div className="line-through opacity-80">
                  {item.previous.title}
                </div>
              ) : null}
              {item.previous.note ? (
                <div className="mt-0.5 whitespace-pre-wrap">
                  {item.previous.note}
                </div>
              ) : null}
              {item.previous.reason ? (
                <div className="mt-0.5 text-status-waiting-text">
                  {item.previous.reason}
                </div>
              ) : null}
            </div>
          ) : null}
        </div>
      ) : null}

      {item.evidence && item.evidence.length > 0 ? (
        <div className="flex flex-wrap items-center gap-1.5">
          {item.evidence.map((ev, idx) => {
            const label =
              ev.kind === "attachment"
                ? ev.label
                : ev.kind === "file"
                  ? (ev.label ?? ev.path)
                  : (ev.label ?? ev.sha);
            const Icon =
              ev.kind === "attachment"
                ? Paperclip
                : ev.kind === "file"
                  ? FileCode2
                  : GitCommitHorizontal;
            return (
              <button
                key={`${ev.kind}-${idx}`}
                type="button"
                data-testid="checklist-evidence"
                data-evidence-kind={ev.kind}
                onClick={() => onJumpEvidence?.(ev)}
                className={cn(
                  "inline-flex max-w-full cursor-pointer items-center gap-1 rounded-md bg-field-fill px-2 py-0.5 font-mono text-2xs text-foreground transition-colors hover:bg-field-fill-hover focus-visible:focus-outline",
                  isTouch && "min-h-11",
                )}
              >
                <Icon
                  className="size-3 shrink-0 text-muted-foreground"
                  aria-hidden="true"
                />
                <span className="truncate">{label}</span>
              </button>
            );
          })}
        </div>
      ) : null}

      {threads
        .filter((th) => th.id !== editing?.id)
        .map((th) => (
          <ThreadCard
            key={th.id}
            compactPadding
            hideAnchorHeader
            thread={th}
            ui={ui}
            live={live}
            readOnly={readOnly}
            onReply={(input) => onReply(th.id, input)}
            onResolve={(r) => onResolve(th.id, r)}
            onJumpChatReply={onJumpChatReply}
            onEditDraft={() =>
              onStartEdit({
                id: th.id,
                text: th.messages[0]?.body ?? "",
                attachments: th.messages[0]?.attachments ?? [],
              })
            }
            onDeleteDraft={() => onDeleteDraft(th.id)}
          />
        ))}

      {editing ? (
        <CommentEditor
          compactPadding
          anchor={{ kind: "checklistItem", itemId: item.id, title: item.title }}
          text={editing.text}
          autoFocus={!editing.restored}
          attachments={editing.attachments}
          existing={Boolean(editing.id)}
          onChange={(text) => onUpdateEditing({ text })}
          onAttachmentsChange={(next) =>
            onUpdateEditing({
              attachments:
                typeof next === "function" ? next(editing.attachments) : next,
            })
          }
          onCancel={onCancelEdit}
          onSubmit={onSubmitEdit}
        />
      ) : !readOnly && item.changed !== "removed" ? (
        <div>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            data-testid="checklist-comment-btn"
            onClick={() => onStartEdit({ text: "", attachments: [] })}
            className={cn(
              "h-6 cursor-pointer gap-1 px-2 text-2xs text-muted-foreground hover:text-foreground",
              isTouch && TOUCH_TALL_BUTTON,
            )}
          >
            <MessageSquare className="size-3" aria-hidden="true" />
            {t("review.checklist.comment")}
          </Button>
        </div>
      ) : null}
    </div>
  );
}
