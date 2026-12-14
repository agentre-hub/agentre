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

import { fileIconFor, formatFileSize } from "./attachments";
import { DeliverableDocCard } from "./deliverable-doc";
import { DeliverableFileCard } from "./deliverable-file";
import { DeliverableImageCard } from "./deliverable-image";
import { notifyPortError, type ThreadUi } from "./thread";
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
  const itemThreads = threads.filter(
    (c) =>
      c.anchor.kind !== "codeLine" &&
      c.anchor.kind !== "checklistItem" &&
      c.anchor.attachmentId === item.id,
  );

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
          notifyPortError(ports.deleteDraft(review.id, tid))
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
        onAddThread={(anchor, body, atts) =>
          ports.addThread(review.id, {
            anchor: {
              kind: "attachmentLine",
              attachmentId: item.id,
              name: item.name,
              ...anchor,
            },
            body,
            ...(atts ? { attachments: atts } : {}),
          })
        }
        onUpdateDraft={(tid, body, atts) =>
          ports.updateDraft(review.id, tid, body, atts)
        }
        onDeleteDraft={(tid) =>
          notifyPortError(ports.deleteDraft(review.id, tid))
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
        notifyPortError(ports.deleteDraft(review.id, tid))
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
  if (items.length === 0) return null;

  const images = items.filter((it) => it.kind === "image");
  const docs = items.filter((it) => it.kind !== "image");
  const expandedItem = items.find((it) => it.id === expandedId) ?? null;

  const threadCountOf = (attId: string) =>
    threads.filter(
      (c) =>
        c.anchor.kind !== "codeLine" &&
        c.anchor.kind !== "checklistItem" &&
        c.anchor.attachmentId === attId &&
        !c.resolved,
    ).length;

  const toggle = (id: string) =>
    onExpandedChange(expandedId === id ? null : id);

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
            const active = expandedId === img.id;
            const count = threadCountOf(img.id);
            return (
              <button
                key={img.id}
                type="button"
                data-testid="attachment-image-thumb"
                data-attachment-id={img.id}
                aria-expanded={active}
                onClick={() => toggle(img.id)}
                className={cn(
                  "group flex min-w-0 cursor-pointer flex-col overflow-hidden rounded-lg bg-field-fill text-left transition-colors hover:bg-field-fill-hover focus-visible:focus-outline",
                  active && "bg-primary-soft",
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
            const active = expandedId === doc.id;
            const count = threadCountOf(doc.id);
            const Icon =
              doc.kind === "markdown"
                ? FileText
                : doc.kind === "text"
                  ? FileCode2
                  : fileIconFor(doc.name, doc.mime);
            return (
              <button
                key={doc.id}
                type="button"
                data-testid="attachment-doc-chip"
                data-attachment-id={doc.id}
                aria-expanded={active}
                onClick={() => toggle(doc.id)}
                className={cn(
                  "inline-flex max-w-full min-w-0 cursor-pointer items-center gap-2 rounded-lg bg-field-fill px-2.5 py-1.5 text-left text-xs transition-colors hover:bg-field-fill-hover focus-visible:focus-outline",
                  active && "bg-primary-soft text-primary-text",
                )}
              >
                <Icon
                  className="size-3.5 shrink-0 text-muted-foreground"
                  aria-hidden="true"
                />
                <span className="min-w-0 truncate font-medium text-foreground">
                  {doc.name}
                </span>
                <span className="shrink-0 font-mono text-2xs text-muted-foreground">
                  {formatFileSize(doc.size)}
                </span>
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
              className="cursor-pointer text-muted-foreground hover:text-foreground"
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
