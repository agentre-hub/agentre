// 交付物通用卡片壳（吸顶文件头、已看勾选、折叠、…菜单、不可用状态）+ 其他文件（PDF/zip…）的整文件卡与整文件评论。
import {
  AlertCircle,
  CloudOff,
  Download,
  HardDrive,
  MessageSquare,
  MoreHorizontal,
  RotateCcw,
} from "lucide-react";
import * as React from "react";
import { toast } from "sonner";

import { useUiTranslation } from "../i18n";
import { copyTextWithToast } from "../lib/clipboard-toast";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import { Checkbox } from "../ui/checkbox";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";
import { Spinner } from "../ui/spinner";
import { useTouch } from "../ui/touch";

import {
  AttachmentPortsContext,
  fileIconFor,
  formatFileSize,
} from "./attachments";
import { CollapseToggle } from "./bits";
import { useDraftedEditing } from "./input-drafts";
import { resolveDeliverableThread } from "./outdated";
import { CommentEditor, ThreadCard, type ThreadUi } from "./thread";
import { TOUCH_ICON_BUTTON } from "./touch-classes";
import type {
  Attachment,
  DeliverableAttachment,
  DiffRange,
  LiveSessionsMap,
  ReplyThreadInput,
  ReviewThread,
} from "./types";

const STATUS_BADGE: Record<
  DeliverableAttachment["status"],
  { letter: string; cls: string } | null
> = {
  added: { letter: "A", cls: "text-status-running-text" },
  modified: { letter: "M", cls: "text-status-waiting-text" },
  deleted: { letter: "D", cls: "text-destructive-text" },
  unchanged: null,
};

export function DeliverableCardHeader({
  title,
  icon,
  status,
  meta,
  unresolved,
  seen = false,
  onToggleViewed,
  extra,
  onDownload,
  copyText,
}: {
  title: string;
  icon: React.ReactNode;
  status?: DeliverableAttachment["status"];
  meta?: React.ReactNode;
  unresolved: number;
  seen?: boolean;
  onToggleViewed?: () => void;
  extra?: React.ReactNode;
  onDownload?: () => void;
  copyText?: string;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const badge = status ? STATUS_BADGE[status] : null;
  return (
    <div
      data-testid="deliverable-card-header"
      className={cn(
        "sticky top-0 z-20 flex h-9 min-w-0 items-center gap-1.5 bg-sheet-header px-2.5",
        // 里面每一颗都是真的 44px，间距与两侧留白让出来给名字。
        isTouch && cn("h-11 gap-1 pr-0", onToggleViewed && "pl-0"),
      )}
    >
      {onToggleViewed ? (
        <CollapseToggle collapsed={seen} onToggle={onToggleViewed} />
      ) : null}
      {badge ? (
        <span
          aria-hidden="true"
          className={cn(
            "w-3 shrink-0 text-center font-mono text-2xs font-bold",
            badge.cls,
          )}
        >
          {badge.letter}
        </span>
      ) : null}
      <span className="shrink-0 text-muted-foreground">{icon}</span>
      <span
        data-selectable-text="true"
        className={cn(
          "min-w-0 flex-1 truncate text-xs font-semibold",
          status === "deleted" && "line-through opacity-70",
        )}
        title={title}
      >
        {title}
      </span>
      {meta}
      {unresolved > 0 ? (
        <span
          title={t("review.diff.threads", { count: unresolved })}
          className="inline-flex shrink-0 items-center gap-0.5 font-mono text-2xs text-primary-text"
        >
          <MessageSquare className="size-3" aria-hidden="true" />
          {unresolved}
        </span>
      ) : null}
      {extra}
      {onToggleViewed ? (
        <label
          data-testid="viewed-toggle"
          className={cn(
            "inline-flex shrink-0 cursor-pointer items-center gap-1.5 rounded px-1.5 py-1 text-2xs text-muted-foreground transition-colors hover:bg-accent hover:text-foreground",
            isTouch && "min-h-11 min-w-11 justify-center",
          )}
        >
          <Checkbox
            checked={seen}
            onCheckedChange={onToggleViewed}
            className="size-3.5 cursor-pointer"
          />
          <span className="max-[640px]:hidden">{t("review.diff.viewed")}</span>
        </label>
      ) : null}
      {copyText || onDownload ? (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              data-testid="deliverable-card-menu"
              aria-label={t("review.diff.fileMenu")}
              className={cn(
                "cursor-pointer text-muted-foreground hover:text-foreground",
                isTouch && TOUCH_ICON_BUTTON,
              )}
            >
              <MoreHorizontal aria-hidden="true" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            {copyText ? (
              <DropdownMenuItem
                onSelect={() =>
                  void copyTextWithToast(copyText, {
                    successTitle: t("common.copied"),
                  })
                }
              >
                {t("review.deliverable.copyName")}
              </DropdownMenuItem>
            ) : null}
            {onDownload ? (
              <DropdownMenuItem onSelect={onDownload}>
                {t("review.deliverable.download")}
              </DropdownMenuItem>
            ) : null}
          </DropdownMenuContent>
        </DropdownMenu>
      ) : null}
    </div>
  );
}

/** 附件取不到内容的状态：未上传完（设备名）/ 配额满 / 上传中 / 失败，均提供重试（上传中除外）。 */
export function DeliverableUnavailable({
  name,
  unavailable,
  onRetry,
}: {
  name?: string;
  unavailable: NonNullable<DeliverableAttachment["unavailable"]>;
  onRetry: () => void;
}) {
  const { t } = useUiTranslation();
  const reason = unavailable.reason;
  const message =
    reason === "uploading"
      ? t("review.deliverable.uploading", {
          progress: Math.round(unavailable.progress ?? 0),
        })
      : reason === "offline"
        ? unavailable.hostName
          ? t("review.deliverable.offlineMsg", { host: unavailable.hostName })
          : t("review.deliverable.offlineMsgNoHost")
        : reason === "quotaFull"
          ? t("review.deliverable.quotaFullMsg")
          : t("review.deliverable.uploadFailed", { name: name ?? "" });

  return (
    <div
      data-testid="deliverable-unavailable"
      data-reason={reason}
      className="flex flex-col items-center justify-center gap-2 bg-muted/20 px-4 py-8 text-center"
    >
      {reason === "uploading" ? (
        <Spinner className="size-5 text-muted-foreground" />
      ) : reason === "offline" ? (
        <CloudOff
          className="size-5 text-decorative-foreground"
          aria-hidden="true"
        />
      ) : reason === "quotaFull" ? (
        <HardDrive
          className="size-5 text-decorative-foreground"
          aria-hidden="true"
        />
      ) : (
        <AlertCircle
          className="size-5 text-destructive-text"
          aria-hidden="true"
        />
      )}
      <p className="text-xs text-muted-foreground">{message}</p>
      {reason !== "uploading" ? (
        <Button
          type="button"
          variant="outline"
          size="xs"
          data-testid="deliverable-retry"
          onClick={onRetry}
          className="mt-1 cursor-pointer gap-1"
        >
          <RotateCcw className="size-3" aria-hidden="true" />
          {t("review.deliverable.retry")}
        </Button>
      ) : null}
    </div>
  );
}

/** 非文本、非图片的其他文件（PDF、zip、超大/二进制文本…）：一行文件卡 + 整文件讨论 + 评论入口。 */
export function DeliverableFileCard({
  item,
  round = 1,
  range,
  threads,
  ui,
  live,
  seen = false,
  readOnly,
  bare,
  onToggleViewed,
  onRetry,
  onAddThread,
  onUpdateDraft,
  onDeleteDraft,
  onReply,
  onResolve,
}: {
  item: DeliverableAttachment;
  round?: number;
  range?: DiffRange;
  threads: ReviewThread[];
  ui: ThreadUi;
  live?: LiveSessionsMap;
  seen?: boolean;
  readOnly: boolean;
  bare?: boolean;
  onToggleViewed?: () => void;
  onRetry: () => void;
  onAddThread: (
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
}) {
  const { t } = useUiTranslation();
  const attPorts = React.useContext(AttachmentPortsContext);
  const [editing, setEditing] = useDraftedEditing<{
    id?: string;
    text: string;
    attachments: Attachment[];
    restored?: boolean;
  }>(`file:${item.id}`, { threads, readOnly });
  const fileIconEl = (className: string) =>
    React.createElement(fileIconFor(item.name, item.mime), {
      className,
      "aria-hidden": true,
    });
  const unresolved = threads.filter((c) => !c.resolved).length;
  const anchor = {
    kind: "attachmentFile" as const,
    attachmentId: item.id,
    name: item.name,
  };

  const triggerDownload = (urlOverride?: string) => {
    const att: Attachment = {
      id: item.id,
      sha256: item.sha256,
      name: item.name,
      size: item.size,
      mime: item.mime,
      url: urlOverride ?? item.url,
    };
    if (attPorts.downloadAttachment) {
      void attPorts.downloadAttachment(att);
      return;
    }
    const href = att.url;
    if (href) {
      const a = document.createElement("a");
      a.href = href;
      a.download = item.name;
      a.click();
    }
    toast.success(t("review.deliverable.downloaded", { name: item.name }));
  };

  const showPrevDownload =
    range?.kind === "incremental" &&
    item.status === "modified" &&
    Boolean(item.prevUrl);

  return (
    <section
      data-review-deliverable={item.id}
      data-name={item.name}
      data-deliverable-kind="file"
      className="mb-2 bg-sheet"
    >
      {bare ? null : (
        <DeliverableCardHeader
          title={item.name}
          icon={fileIconEl("size-3.5")}
          status={item.status}
          meta={
            <span className="shrink-0 font-mono text-2xs text-muted-foreground">
              {formatFileSize(item.size)}
            </span>
          }
          unresolved={unresolved}
          seen={seen}
          onToggleViewed={onToggleViewed}
          copyText={item.name}
          onDownload={
            !item.unavailable && item.status !== "deleted"
              ? () => triggerDownload()
              : undefined
          }
        />
      )}
      {seen ? null : item.status === "deleted" ? (
        <div className="bg-sheet">
          <div className="px-4 py-4 text-xs text-muted-foreground">
            {t("review.deliverable.deletedHint")}
          </div>
          {threads.length > 0 ? (
            <div className="py-1.5">
              {threads.map((th) => {
                const resolved = resolveDeliverableThread(th, {
                  item,
                  shownRound: round,
                });
                return (
                  <ThreadCard
                    key={th.id}
                    thread={th}
                    ui={ui}
                    live={live}
                    readOnly={readOnly}
                    removed={resolved.removed}
                    onReply={(input) => onReply(th.id, input)}
                    onResolve={(r) => onResolve(th.id, r)}
                    onDeleteDraft={
                      th.draft ? () => onDeleteDraft(th.id) : undefined
                    }
                  />
                );
              })}
            </div>
          ) : null}
        </div>
      ) : (
        <div className="bg-sheet">
          {item.unavailable ? (
            <DeliverableUnavailable
              name={item.name}
              unavailable={item.unavailable}
              onRetry={onRetry}
            />
          ) : (
            <div className="flex flex-wrap items-center gap-3 px-4 py-3">
              <div className="flex size-9 shrink-0 items-center justify-center rounded-lg bg-muted text-muted-foreground">
                {fileIconEl("size-4")}
              </div>
              <div className="min-w-0 flex-1">
                <p
                  data-selectable-text="true"
                  className="truncate text-sm font-medium text-foreground"
                >
                  {item.name}
                </p>
                <p className="font-mono text-2xs text-muted-foreground">
                  {formatFileSize(item.size)} · {item.mime}
                </p>
              </div>
              <div className="flex shrink-0 items-center gap-1.5">
                {showPrevDownload ? (
                  <Button
                    type="button"
                    variant="outline"
                    size="xs"
                    data-testid="deliverable-file-download-prev"
                    onClick={() => triggerDownload(item.prevUrl)}
                    className="cursor-pointer gap-1"
                  >
                    <Download className="size-3" aria-hidden="true" />
                    {t("review.deliverable.compareLeft", {
                      n: Math.max(1, round - 1),
                    })}
                  </Button>
                ) : null}
                {!readOnly && !editing ? (
                  <Button
                    type="button"
                    variant="outline"
                    size="xs"
                    data-testid="deliverable-file-comment-btn"
                    onClick={() => setEditing({ text: "", attachments: [] })}
                    className="cursor-pointer gap-1"
                  >
                    <MessageSquare className="size-3" aria-hidden="true" />
                    {t("review.deliverable.commentFile")}
                  </Button>
                ) : null}
                <Button
                  type="button"
                  variant="outline"
                  size="xs"
                  data-testid="deliverable-file-download"
                  onClick={() => triggerDownload()}
                  className="cursor-pointer gap-1"
                >
                  <Download className="size-3" aria-hidden="true" />
                  {t("review.deliverable.download")}
                </Button>
              </div>
            </div>
          )}
          {threads.length > 0 || editing ? (
            <div className="py-1.5">
              {threads
                .filter((th) => th.id !== editing?.id)
                .map((th) => {
                  const resolved = resolveDeliverableThread(th, {
                    item,
                    shownRound: round,
                  });
                  return (
                    <ThreadCard
                      key={th.id}
                      thread={th}
                      ui={ui}
                      live={live}
                      readOnly={readOnly}
                      removed={resolved.removed}
                      onReply={(input) => onReply(th.id, input)}
                      onResolve={(r) => onResolve(th.id, r)}
                      onEditDraft={() =>
                        setEditing({
                          id: th.id,
                          text: th.messages[0]?.body ?? "",
                          attachments: th.messages[0]?.attachments ?? [],
                        })
                      }
                      onDeleteDraft={() => onDeleteDraft(th.id)}
                    />
                  );
                })}
              {editing ? (
                <CommentEditor
                  anchor={anchor}
                  text={editing.text}
                  autoFocus={!editing.restored}
                  attachments={editing.attachments}
                  existing={Boolean(editing.id)}
                  onChange={(text) =>
                    setEditing((e) => (e ? { ...e, text } : e))
                  }
                  onAttachmentsChange={(next) =>
                    setEditing((e) =>
                      e
                        ? {
                            ...e,
                            attachments:
                              typeof next === "function"
                                ? next(e.attachments)
                                : next,
                          }
                        : e,
                    )
                  }
                  onCancel={() => setEditing(null)}
                  onSubmit={() => {
                    const e = editing;
                    if (!e.text.trim() && e.attachments.length === 0) return;
                    const atts =
                      e.attachments.length > 0 ? e.attachments : undefined;
                    const req = e.id
                      ? onUpdateDraft(e.id, e.text.trim(), atts)
                      : onAddThread(e.text.trim(), atts);
                    return Promise.resolve(req).then(() => {
                      setEditing(null);
                    });
                  }}
                />
              ) : null}
            </div>
          ) : null}
        </div>
      )}
    </section>
  );
}
