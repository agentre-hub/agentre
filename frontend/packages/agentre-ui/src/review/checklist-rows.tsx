// 完成清单的标记口径、行首图标、概览紧凑列表以及「文件」页 / 对话侧边共用的 ChecklistSection。
import {
  AlertCircle,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  MessageSquare,
  MinusCircle,
  Pencil,
} from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "../ui/tooltip";
import { TOUCH_HIT_AREA, useTouch } from "../ui/touch";

import { ChecklistItemDetail } from "./checklist-item-detail";
import { useDraftedEditing } from "./input-drafts";
import type { ThreadUi } from "./thread";
import { ReviewNarrowContext } from "./use-submit-variant";
import type {
  Attachment,
  ChecklistEvidence,
  ChecklistItem,
  ChecklistMark,
  LiveSessionsMap,
  ReplyThreadInput,
  ReviewThread,
} from "./types";

export { ChecklistItemDetail };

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
    if (it.changed === "removed") continue;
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
  const isTouch = useTouch();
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
              className={cn(
                "-mx-2 flex w-[calc(100%+1rem)] cursor-pointer items-start gap-2 rounded-md px-2 py-1 text-left text-sm leading-relaxed transition-colors hover:bg-field-fill focus-visible:focus-outline",
                isTouch && "min-h-11 py-2.5",
              )}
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

/** 共享完成清单部件（「文件」页清单卡 / 对话侧边共用）：支持展开、标记、保持认可折叠、已移除项展示。 */
export function ChecklistSection({
  items,
  threads,
  ui,
  live,
  readOnly,
  compact = false,
  headless = false,
  highlightItemId,
  onSetMark,
  onApproveAll,
  onAddThread,
  onUpdateDraft,
  onDeleteDraft,
  onReply,
  onResolve,
  onJumpEvidence,
  onJumpChatReply,
}: {
  items: ChecklistItem[];
  threads: ReviewThread[];
  ui: ThreadUi;
  live?: LiveSessionsMap;
  readOnly: boolean;
  compact?: boolean;
  /** 标题与「全部认可」由外面的卡头给。 */
  headless?: boolean;
  highlightItemId?: string | null;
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
  onJumpChatReply?: (ref: NonNullable<ReviewThread["chatReplyRef"]>) => void;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const narrow = Boolean(React.useContext(ReviewNarrowContext));
  const [editing, setEditing] = useDraftedEditing<{
    itemId: string;
    id?: string;
    text: string;
    attachments: Attachment[];
    restored?: boolean;
  }>("checklist", { threads, readOnly });
  // 恢复出来的编辑框所在的那一项要展开着，否则看不到它。
  const [expanded, setExpanded] = React.useState<Set<string>>(
    () => new Set(editing ? [editing.itemId] : []),
  );
  const [keptOpen, setKeptOpen] = React.useState(() =>
    items.some((it) => it.id === editing?.itemId && it.keptApproved),
  );

  React.useEffect(() => {
    if (!highlightItemId) return;
    setExpanded((s) => {
      if (s.has(highlightItemId)) return s;
      const n = new Set(s);
      n.add(highlightItemId);
      return n;
    });
    if (
      items.some(
        (it) =>
          it.id === highlightItemId &&
          it.keptApproved &&
          effectiveChecklistMark(it) === "approved",
      )
    ) {
      setKeptOpen(true);
    }
  }, [highlightItemId, items]);

  if (items.length === 0) return null;

  const keptItems = items.filter(
    (it) =>
      it.changed !== "removed" &&
      it.keptApproved &&
      effectiveChecklistMark(it) === "approved",
  );
  const activeItems = items.filter(
    (it) =>
      !(
        it.changed !== "removed" &&
        it.keptApproved &&
        effectiveChecklistMark(it) === "approved"
      ),
  );
  const counts = checklistCounts(items);
  const approvableDoneCount = items.filter(
    (it) =>
      it.changed !== "removed" &&
      it.state === "done" &&
      !effectiveChecklistMark(it),
  ).length;

  const toggleExpand = (id: string) => {
    setExpanded((s) => {
      const n = new Set(s);
      if (!n.delete(id)) n.add(id);
      return n;
    });
  };

  const handleMark = (item: ChecklistItem, mark: ChecklistMark) => {
    const cur = effectiveChecklistMark(item);
    const next = cur === mark ? null : mark;
    onSetMark(item.id, next);
    if (next === "changes") {
      setExpanded((s) => {
        const n = new Set(s);
        n.add(item.id);
        return n;
      });
      const hasThreads = threads.some(
        (th) =>
          th.anchor.kind === "checklistItem" && th.anchor.itemId === item.id,
      );
      if (!hasThreads) {
        setEditing({ itemId: item.id, text: "", attachments: [] });
      }
    }
  };

  const renderRow = (item: ChecklistItem) => {
    const isRemoved = item.changed === "removed";
    const mark = effectiveChecklistMark(item);
    const isOpen = expanded.has(item.id);
    const isHighlighted = highlightItemId === item.id;
    const itemThreads = threads.filter(
      (th) =>
        th.anchor.kind === "checklistItem" && th.anchor.itemId === item.id,
    );
    const unresolvedCount = itemThreads.filter((th) => !th.resolved).length;
    const hasChatReply = itemThreads.some((th) => Boolean(th.chatReplyRef));
    const isReasonLine =
      (item.state === "partial" || item.state === "skipped") &&
      Boolean(item.reason);
    const secondaryText = isReasonLine ? item.reason : item.note;
    const isEditingThis = editing?.itemId === item.id;

    return (
      <div
        key={item.id}
        data-testid="checklist-item"
        data-checklist-id={item.id}
        data-state={item.state}
        data-mark={mark ?? "none"}
        data-changed={item.changed}
        data-highlighted={isHighlighted ? "true" : undefined}
        className={cn(
          "group/item rounded-lg transition-colors",
          isHighlighted && "bg-primary-soft",
        )}
      >
        <div
          className={cn(
            "flex items-start gap-2.5 rounded-lg transition-colors hover:bg-field-fill",
            compact ? "px-2 py-2" : "px-2.5 py-2.5",
            // 上下留白挪进展开键自己，整行高度都点得中。
            isTouch && "py-0",
          )}
        >
          <button
            type="button"
            data-testid="checklist-item-toggle"
            aria-expanded={isOpen}
            onClick={() => toggleExpand(item.id)}
            className={cn(
              "flex min-w-0 flex-1 cursor-pointer items-start gap-2.5 text-left focus-visible:focus-outline",
              isTouch && "min-h-11 py-3",
            )}
          >
            <span className="mt-0.5 shrink-0">
              <ChecklistLeadIcon item={item} />
            </span>
            <span className="min-w-0 flex-1">
              <span className="flex items-start gap-1.5">
                <span
                  className={cn(
                    "min-w-0 text-sm font-medium text-foreground",
                    compact
                      ? "line-clamp-2"
                      : narrow
                        ? "break-words whitespace-normal"
                        : "truncate",
                    mark === "approved" && "text-foreground/80",
                    isRemoved && "line-through opacity-60",
                  )}
                >
                  {item.title}
                </span>
                {item.changed === "updated" || item.changed === "added" ? (
                  compact ? (
                    <span
                      data-testid="checklist-updated-dot"
                      title={
                        item.changed === "added"
                          ? t("review.checklist.addedTip")
                          : t("review.checklist.updatedTip")
                      }
                      aria-label={
                        item.changed === "added"
                          ? t("review.checklist.addedTip")
                          : t("review.checklist.updatedTip")
                      }
                      className="mt-2 size-1.5 shrink-0 rounded-full bg-primary"
                    />
                  ) : (
                    <span
                      data-testid="checklist-updated-dot"
                      className="ml-0.5 shrink-0 text-xs leading-5 text-primary-text"
                    >
                      {item.changed === "added"
                        ? t("review.checklist.changedAdded")
                        : t("review.checklist.changedUpdated")}
                    </span>
                  )
                ) : isRemoved ? (
                  <span
                    data-testid="checklist-removed-badge"
                    className="ml-0.5 shrink-0 text-xs leading-5 text-destructive-text"
                  >
                    {t("review.checklist.changedRemoved")}
                  </span>
                ) : null}
                {unresolvedCount > 0 || hasChatReply ? (
                  <span className="mt-0.5 inline-flex shrink-0 items-center gap-0.5 font-mono text-2xs text-muted-foreground">
                    <MessageSquare className="size-3" aria-hidden="true" />
                    {unresolvedCount || itemThreads.length}
                  </span>
                ) : null}
              </span>
              {!isOpen && secondaryText ? (
                <span
                  data-testid={
                    isReasonLine
                      ? "checklist-item-reason"
                      : "checklist-item-note"
                  }
                  className={cn(
                    "mt-0.5 block truncate text-xs",
                    isReasonLine
                      ? "text-status-waiting-text"
                      : "text-muted-foreground",
                  )}
                >
                  {secondaryText}
                </span>
              ) : null}
            </span>
          </button>

          {!readOnly && !isRemoved ? (
            <TooltipProvider delayDuration={300}>
              <div
                className={cn(
                  "flex shrink-0 items-center gap-1",
                  isTouch && "min-h-11 gap-2",
                )}
              >
                <Tooltip>
                  <TooltipTrigger asChild>
                    <button
                      type="button"
                      data-testid="checklist-mark-approve"
                      aria-label={t("review.checklist.approve")}
                      aria-pressed={mark === "approved"}
                      onClick={(e) => {
                        e.stopPropagation();
                        handleMark(item, "approved");
                      }}
                      className={cn(
                        isTouch && TOUCH_HIT_AREA,
                        "flex h-7 shrink-0 cursor-pointer items-center justify-center gap-1 rounded-md text-xs transition-colors focus-visible:focus-outline",
                        compact ? "w-7" : "px-2.5",
                        mark === "approved"
                          ? "bg-status-running-bg text-status-running-text"
                          : cn(
                              "text-muted-foreground hover:text-status-running-text",
                              compact
                                ? "hover:bg-button-fill"
                                : "bg-button-fill hover:bg-button-fill-hover",
                            ),
                      )}
                    >
                      <Check className="size-3.5" aria-hidden="true" />
                      {compact ? null : t("review.checklist.approve")}
                    </button>
                  </TooltipTrigger>
                  <TooltipContent side="top">
                    {t("review.checklist.approve")}
                  </TooltipContent>
                </Tooltip>
                <Tooltip>
                  <TooltipTrigger asChild>
                    <button
                      type="button"
                      data-testid="checklist-mark-changes"
                      aria-label={t("review.checklist.changes")}
                      aria-pressed={mark === "changes"}
                      onClick={(e) => {
                        e.stopPropagation();
                        handleMark(item, "changes");
                      }}
                      className={cn(
                        isTouch && TOUCH_HIT_AREA,
                        "flex h-7 shrink-0 cursor-pointer items-center justify-center gap-1 rounded-md text-xs transition-colors focus-visible:focus-outline",
                        compact ? "w-7" : "px-2.5",
                        mark === "changes"
                          ? "bg-status-waiting-bg text-status-waiting-text"
                          : cn(
                              "text-muted-foreground hover:text-status-waiting-text",
                              compact
                                ? "hover:bg-button-fill"
                                : "bg-button-fill hover:bg-button-fill-hover",
                            ),
                      )}
                    >
                      <Pencil className="size-3.5" aria-hidden="true" />
                      {compact ? null : t("review.checklist.changes")}
                    </button>
                  </TooltipTrigger>
                  <TooltipContent side="top">
                    {t("review.checklist.changes")}
                  </TooltipContent>
                </Tooltip>
              </div>
            </TooltipProvider>
          ) : null}
        </div>

        {isOpen ? (
          <div className={cn("pb-2.5", compact ? "pr-2 pl-8" : "pr-3 pl-9")}>
            <ChecklistItemDetail
              item={item}
              threads={itemThreads}
              ui={ui}
              live={live}
              readOnly={readOnly}
              editing={
                isEditingThis && editing
                  ? {
                      id: editing.id,
                      text: editing.text,
                      attachments: editing.attachments,
                      restored: editing.restored,
                    }
                  : null
              }
              onStartEdit={(init) => setEditing({ itemId: item.id, ...init })}
              onUpdateEditing={(patch) =>
                setEditing((e) => (e ? { ...e, ...patch } : e))
              }
              onCancelEdit={() => setEditing(null)}
              onSubmitEdit={() => {
                if (!editing) return;
                if (!editing.text.trim() && editing.attachments.length === 0) {
                  return;
                }
                const e = editing;
                const atts =
                  e.attachments.length > 0 ? e.attachments : undefined;
                const req = e.id
                  ? onUpdateDraft(e.id, e.text.trim(), atts)
                  : onAddThread(item, e.text.trim(), atts);
                return Promise.resolve(req).then(() => {
                  setEditing(null);
                });
              }}
              onReply={onReply}
              onResolve={onResolve}
              onDeleteDraft={onDeleteDraft}
              onJumpEvidence={onJumpEvidence}
              onJumpChatReply={onJumpChatReply}
            />
          </div>
        ) : null}
      </div>
    );
  };

  return (
    <section data-testid="review-checklist" className="min-w-0">
      {headless ? null : (
        <div
          className={cn(
            "mb-1.5 flex items-center gap-2",
            compact ? "px-1" : "px-2.5",
          )}
        >
          <h2 className="text-xs font-semibold text-foreground">
            {t("review.checklist.title")}
          </h2>
          <span
            data-testid="checklist-counts"
            className="text-2xs text-muted-foreground"
          >
            {t("review.checklist.counts", counts)}
          </span>
          <span className="flex-1" />
          {!readOnly && approvableDoneCount > 0 ? (
            <button
              type="button"
              data-testid="checklist-approve-all"
              onClick={onApproveAll}
              className={cn(
                "cursor-pointer rounded-md px-2 py-0.5 text-2xs font-medium text-primary-text transition-colors hover:bg-primary-soft focus-visible:focus-outline",
                isTouch && "min-h-11",
              )}
            >
              {t("review.checklist.approveAll")}
            </button>
          ) : null}
        </div>
      )}

      <div className="flex flex-col gap-0.5">{activeItems.map(renderRow)}</div>

      {keptItems.length > 0 ? (
        <div className="mt-1">
          <button
            type="button"
            data-testid="checklist-kept-toggle"
            aria-expanded={keptOpen}
            onClick={() => setKeptOpen((v) => !v)}
            className={cn(
              "flex w-full cursor-pointer items-center gap-1.5 rounded-lg py-1.5 text-left text-2xs text-muted-foreground transition-colors hover:bg-field-fill hover:text-foreground focus-visible:focus-outline",
              compact ? "px-2" : "px-2.5",
              isTouch && "min-h-11",
            )}
          >
            {keptOpen ? (
              <ChevronDown className="size-3.5 shrink-0" aria-hidden="true" />
            ) : (
              <ChevronRight className="size-3.5 shrink-0" aria-hidden="true" />
            )}
            <span>
              {t("review.checklist.keptGroup", { count: keptItems.length })}
            </span>
          </button>
          {keptOpen ? (
            <div
              data-testid="checklist-kept-list"
              className="mt-0.5 flex flex-col gap-0.5"
            >
              {keptItems.map(renderRow)}
            </div>
          ) : null}
        </div>
      ) : null}
    </section>
  );
}
