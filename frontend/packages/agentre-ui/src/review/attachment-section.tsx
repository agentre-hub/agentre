// 共享附件区（对话侧边栏用）：
// 图片以缩略图格子呈现，点开在页内展开成大图 + 标点讨论；文档与其他文件以文件签呈现，点开在页内展开预览/源码或评论。
import {
  CloudOff,
  FileCode2,
  FileText,
  HardDrive,
  Image as ImageIcon,
  MessageSquare,
  X,
} from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import { useTouch } from "../ui/touch";

import { fileIconFor, formatFileSize } from "./attachments";
import { DeliverableDocCard } from "./deliverable-doc";
import { DeliverableFileCard } from "./deliverable-file";
import { DeliverableImageCard } from "./deliverable-image";
import { isAttachmentAnchor, threadMatchesDeliverable } from "./outdated";
import { useNotifyFailure } from "./failure";
import { type ThreadUi } from "./thread";
import { TOUCH_ICON_BUTTON } from "./touch-classes";
import type {
  DeliverableAttachment,
  DiffRange,
  DiffViewMode,
  LiveSessionsMap,
  ReviewDetail,
  ReviewPorts,
  ReviewThread,
} from "./types";

/** 单个附件的页内展开内容（供侧边栏展开态共用）。 */
export function AttachmentInlineDetail({
  review,
  item,
  range,
  mode = "unified",
  theme,
  threads,
  ui,
  live,
  readOnly,
  ports,
  onRetry,
  onSwitchToIncremental,
}: {
  review: ReviewDetail;
  item: DeliverableAttachment;
  range: DiffRange;
  mode?: DiffViewMode;
  theme: "light" | "dark";
  threads: ReviewThread[];
  ui: ThreadUi;
  live?: LiveSessionsMap;
  readOnly: boolean;
  ports: ReviewPorts;
  onRetry: () => void;
  onSwitchToIncremental?: () => void;
}) {
  const itemThreads = threads.filter((c) => threadMatchesDeliverable(c, item));
  const notifyFailure = useNotifyFailure(ports);

  if (item.kind === "image") {
    return (
      <DeliverableImageCard
        item={item}
        round={review.round}
        range={range}
        threads={itemThreads}
        ui={ui}
        live={live}
        readOnly={readOnly}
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
        onResolve={(tid, res) => ports.resolveThread(review.id, tid, res)}
      />
    );
  }

  if (item.kind === "markdown" || item.kind === "text") {
    return (
      <DeliverableDocCard
        item={item}
        round={review.round}
        range={range}
        mode={mode}
        theme={theme}
        threads={itemThreads}
        ui={ui}
        live={live}
        readOnly={readOnly}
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
        onResolve={(tid, res) => ports.resolveThread(review.id, tid, res)}
      />
    );
  }

  return (
    <DeliverableFileCard
      item={item}
      round={review.round}
      range={range}
      threads={itemThreads}
      ui={ui}
      live={live}
      readOnly={readOnly}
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
      onResolve={(tid, res) => ports.resolveThread(review.id, tid, res)}
    />
  );
}

export function AttachmentSection({
  review,
  items,
  range,
  theme,
  threads,
  ui,
  live,
  readOnly,
  compact = false,
  expandedId,
  onExpandedChange,
  ports,
  onRetry,
  onSwitchToIncremental,
}: {
  review: ReviewDetail;
  items: DeliverableAttachment[];
  range: DiffRange;
  theme: "light" | "dark";
  threads: ReviewThread[];
  ui: ThreadUi;
  live?: LiveSessionsMap;
  readOnly: boolean;
  compact?: boolean;
  expandedId: string | null;
  onExpandedChange: (id: string | null) => void;
  ports: ReviewPorts;
  onRetry: () => void;
  onSwitchToIncremental?: () => void;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();

  // 较早轮次被移除但仍有讨论的附件不在 items 里，合成为已删除占位项，保证侧边栏也可见可展开。
  const removedPlaceholders: DeliverableAttachment[] = [];
  const seenRemoved = new Set<string>();
  for (const th of threads) {
    if (!isAttachmentAnchor(th.anchor)) continue;
    if (th.anchor.attachmentId === "__note__") continue;
    if (items.some((it) => threadMatchesDeliverable(th, it))) continue;
    if (seenRemoved.has(th.anchor.name)) continue;
    seenRemoved.add(th.anchor.name);
    removedPlaceholders.push({
      id: th.anchor.attachmentId,
      name: th.anchor.name,
      kind:
        th.anchor.kind === "imagePin"
          ? "image"
          : th.anchor.kind === "attachmentLine"
            ? "text"
            : "file",
      mime: "",
      size: 0,
      status: "deleted",
    });
  }

  const allItems = [...items, ...removedPlaceholders];
  if (allItems.length === 0) return null;

  const images = items.filter((it) => it.kind === "image");
  const docs = [
    ...items.filter((it) => it.kind !== "image"),
    ...removedPlaceholders,
  ];
  const expandedItem =
    allItems.find((it) => it.name === expandedId) ??
    allItems.find((it) => it.id === expandedId) ??
    null;

  const threadCountOf = (item: DeliverableAttachment) =>
    threads.filter((c) => !c.resolved && threadMatchesDeliverable(c, item))
      .length;

  const toggle = (name: string) =>
    onExpandedChange(expandedItem?.name === name ? null : name);

  return (
    <section data-testid="review-attachments-section" className="min-w-0">
      <h2
        className={cn(
          "mb-2 text-xs font-semibold text-foreground",
          compact ? "px-1" : "px-2.5",
        )}
      >
        {t("review.section.attachments")}
      </h2>

      {images.length > 0 ? (
        <div
          className={cn(
            "grid gap-2.5",
            compact ? "grid-cols-2 px-1" : "grid-cols-2 px-2.5 sm:grid-cols-3",
          )}
        >
          {images.map((img) => {
            const active = expandedItem?.name === img.name;
            const count = threadCountOf(img);
            return (
              <button
                key={img.name}
                type="button"
                data-testid="attachment-image-thumb"
                data-attachment-id={img.id}
                data-name={img.name}
                aria-expanded={active}
                onClick={() => toggle(img.name)}
                className={cn(
                  "group flex min-w-0 cursor-pointer flex-col overflow-hidden rounded-lg bg-field-fill text-left transition-colors hover:bg-field-fill-hover focus-visible:focus-outline",
                  active && "bg-primary-soft",
                  isTouch && "min-h-11",
                )}
              >
                <div className="relative flex h-24 w-full items-center justify-center overflow-hidden bg-muted/40">
                  {img.unavailable ? (
                    img.unavailable.reason === "offline" ? (
                      <CloudOff
                        className="size-5 text-muted-foreground"
                        aria-hidden="true"
                      />
                    ) : (
                      <HardDrive
                        className="size-5 text-muted-foreground"
                        aria-hidden="true"
                      />
                    )
                  ) : img.url ? (
                    <img
                      src={img.url}
                      alt={img.name}
                      className="h-full w-full object-cover transition-transform duration-150 group-hover:scale-[1.02] motion-reduce:transition-none"
                    />
                  ) : (
                    <ImageIcon
                      className="size-5 text-muted-foreground"
                      aria-hidden="true"
                    />
                  )}
                  {count > 0 ? (
                    <span className="absolute top-1.5 right-1.5 inline-flex items-center gap-0.5 rounded-full bg-popover/90 px-1.5 py-0.5 font-mono text-2xs font-medium text-foreground shadow-xs">
                      <MessageSquare className="size-2.5" aria-hidden="true" />
                      {count}
                    </span>
                  ) : null}
                </div>
                <div className="flex min-w-0 items-center gap-1.5 px-2 py-1.5">
                  <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">
                    {img.name}
                  </span>
                  <span className="shrink-0 font-mono text-2xs text-muted-foreground">
                    {formatFileSize(img.size)}
                  </span>
                </div>
              </button>
            );
          })}
        </div>
      ) : null}

      {docs.length > 0 ? (
        <div
          className={cn(
            "flex flex-wrap gap-2",
            images.length > 0 && "mt-2.5",
            compact ? "px-1" : "px-2.5",
          )}
        >
          {docs.map((doc) => {
            const active = expandedItem?.name === doc.name;
            const count = threadCountOf(doc);
            const Icon =
              doc.kind === "markdown"
                ? FileText
                : doc.kind === "text"
                  ? FileCode2
                  : doc.kind === "image"
                    ? ImageIcon
                    : fileIconFor(doc.name, doc.mime);
            return (
              <button
                key={doc.name}
                type="button"
                data-testid="attachment-doc-chip"
                data-attachment-id={doc.id}
                data-name={doc.name}
                aria-expanded={active}
                onClick={() => toggle(doc.name)}
                className={cn(
                  "inline-flex max-w-full min-w-0 cursor-pointer items-center gap-2 rounded-lg bg-field-fill px-2.5 py-1.5 text-left text-xs transition-colors hover:bg-field-fill-hover focus-visible:focus-outline",
                  active && "bg-primary-soft text-primary-text",
                  isTouch && "min-h-11",
                )}
              >
                <Icon
                  className="size-3.5 shrink-0 text-muted-foreground"
                  aria-hidden="true"
                />
                <span
                  className={cn(
                    "min-w-0 truncate font-medium text-foreground",
                    doc.status === "deleted" && "line-through opacity-70",
                  )}
                >
                  {doc.name}
                </span>
                {doc.status === "deleted" ? (
                  <span className="shrink-0 rounded bg-status-waiting-bg px-1 py-px text-3xs font-medium text-status-waiting-text">
                    {t("review.deliverable.removedBadge")}
                  </span>
                ) : (
                  <span className="shrink-0 font-mono text-2xs text-muted-foreground">
                    {formatFileSize(doc.size)}
                  </span>
                )}
                {count > 0 ? (
                  <span className="inline-flex shrink-0 items-center gap-0.5 font-mono text-2xs text-primary-text">
                    <MessageSquare className="size-3" aria-hidden="true" />
                    {count}
                  </span>
                ) : null}
              </button>
            );
          })}
        </div>
      ) : null}

      {expandedItem ? (
        <div
          data-testid="attachment-inline-expanded"
          data-attachment-id={expandedItem.id}
          className={cn("mt-2.5 min-w-0", compact ? "px-1" : "px-2.5")}
        >
          <div className="mb-1 flex items-center justify-end">
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={t("review.thread.collapse")}
              onClick={() => onExpandedChange(null)}
              className={cn(
                "cursor-pointer text-muted-foreground hover:text-foreground",
                isTouch && TOUCH_ICON_BUTTON,
              )}
            >
              <X className="size-3.5" aria-hidden="true" />
            </Button>
          </div>
          <AttachmentInlineDetail
            review={review}
            item={expandedItem}
            range={range}
            theme={theme}
            threads={threads}
            ui={ui}
            live={live}
            readOnly={readOnly}
            ports={ports}
            onRetry={onRetry}
            onSwitchToIncremental={onSwitchToIncremental}
          />
        </div>
      ) : null}
    </section>
  );
}
