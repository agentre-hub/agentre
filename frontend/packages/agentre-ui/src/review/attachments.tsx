// 共用的附件展示与输入框部件：行间评论、回复、整体意见、普通评论、交付说明共用同一套。
// 支持粘贴图片、拖入文件、回形针按钮选文件；单条最多 10 个、单个 ≤ 25 MiB；
// 图片缩略图用共享包 ImageViewer 看大图；其他文件展示名字 + 大小 + 下载；
// 支持上传中进度 / 未上传完（设备名）/ 配额满 / 上传失败重试态。
import {
  AlertCircle,
  CloudOff,
  Download,
  FileArchive,
  FileCode2,
  File as FileIcon,
  FileText,
  Paperclip,
  RotateCcw,
  X,
  type LucideIcon,
} from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { ImageViewer, type ViewerImage } from "../image-viewer/image-viewer";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import { Spinner } from "../ui/spinner";
import { Textarea } from "../ui/textarea";
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "../ui/tooltip";
import { TOUCH_HIT_AREA, useTouch } from "../ui/touch";

import { useMentionPicker } from "./mentions";
import { TOUCH_ICON_BUTTON } from "./touch-classes";
import type {
  Attachment,
  DeliverableAttachment,
  ReviewAgent,
  ReviewPorts,
} from "./types";

export const MAX_ATTACHMENT_BYTES = 25 * 1024 * 1024;
export const MAX_COMMENT_ATTACHMENTS = 10;

export type AttachmentPorts = Pick<
  ReviewPorts,
  "uploadAttachment" | "attachmentUrl" | "downloadAttachment" | "attachmentText"
>;

export const AttachmentPortsContext = React.createContext<AttachmentPorts>({});

export function formatFileSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) {
    return `${(bytes / 1024).toFixed(bytes < 10 * 1024 ? 1 : 0)} KB`;
  }
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

/** 允许内嵌显示的位图类型；SVG 等其他 image/* 一律只能下载。 */
const INLINE_IMAGE_MIMES = new Set([
  "image/png",
  "image/jpeg",
  "image/jpg",
  "image/webp",
  "image/gif",
]);

/** HTML / SVG 等可执行或可带脚本的类型：不内嵌、不按纯文本行评论，只能下载。 */
const DOWNLOAD_ONLY_RE = /\.(html?|xhtml|svgz?)$/i;
const DOWNLOAD_ONLY_MIMES = new Set([
  "text/html",
  "application/xhtml+xml",
  "image/svg+xml",
]);

function baseMime(mime: string): string {
  return mime.split(";")[0].trim().toLowerCase();
}

/**
 * 上传被拒时的展示态：宿主的 uploadAttachment 以带 `reason: "quotaFull"` 的错误拒绝时
 * 显示「托管空间已满」，其余一律「上传失败」。
 */
export function uploadFailureReason(err: unknown): "quotaFull" | "failed" {
  return typeof err === "object" &&
    err !== null &&
    (err as { reason?: unknown }).reason === "quotaFull"
    ? "quotaFull"
    : "failed";
}

/**
 * 输入框里还有没变成正式附件的条目（上传中 / 上传失败 / 配额已满）：它们只有临时 id，
 * 随评论发出去会被宿主整条拒绝，所以发送要等它们传完、重试成功或被移除。
 * 「offline」是已登记、内容还在别的设备上的正式附件，不拦。
 */
export function hasUnsentAttachment(atts: readonly Attachment[]): boolean {
  return atts.some((a) => {
    const reason = a.unavailable?.reason;
    return (
      reason === "uploading" || reason === "failed" || reason === "quotaFull"
    );
  });
}

export function isImageAttachment(
  a: Pick<Attachment, "mime" | "name">,
): boolean {
  const mime = baseMime(a.mime);
  if (INLINE_IMAGE_MIMES.has(mime)) return true;
  if (mime.startsWith("image/")) return false;
  return /\.(png|jpe?g|gif|webp)$/i.test(a.name);
}

/** 按 MIME 与扩展名将交付物附件归类为 image / markdown / text / file（桌面端与网页端共用）。 */
export function classifyDeliverableKind(
  a: Pick<Attachment, "mime" | "name">,
): DeliverableAttachment["kind"] {
  if (
    DOWNLOAD_ONLY_MIMES.has(baseMime(a.mime)) ||
    DOWNLOAD_ONLY_RE.test(a.name)
  ) {
    return "file";
  }
  if (isImageAttachment(a)) return "image";
  if (a.mime === "text/markdown" || /\.mdx?$/i.test(a.name)) {
    return "markdown";
  }
  if (
    a.mime.startsWith("text/") ||
    a.mime === "application/json" ||
    /\.(txt|log|json|ya?ml|toml|csv|xml|ts|tsx|js|go|py|sh)$/i.test(a.name)
  ) {
    return "text";
  }
  return "file";
}

export function fileIconFor(name: string, mime: string) {
  if (mime === "application/pdf" || /\.pdf$/i.test(name)) return FileText;
  if (/\.(zip|tar|gz|7z|rar)$/i.test(name)) return FileArchive;
  if (/\.(md|txt|json|yaml|yml|ts|tsx|go|py|sh|csv)$/i.test(name)) {
    return FileCode2;
  }
  return FileIcon;
}

function readAsDataUrl(file: File): Promise<string> {
  return new Promise((resolve) => {
    const reader = new FileReader();
    reader.onload = () =>
      resolve(typeof reader.result === "string" ? reader.result : "");
    reader.onerror = () => resolve("");
    reader.readAsDataURL(file);
  });
}

function makeTempId(): string {
  return `att-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
}

/** 已发出消息 / 交付说明 / 输入框草稿里的附件列表：图片缩略图（点开 ImageViewer）+ 文件签（可下载）+ 状态签。 */
export function AttachmentList({
  attachments,
  onRemove,
  onRetry,
  className,
  compact,
}: {
  attachments?: Attachment[];
  onRemove?: (id: string) => void;
  onRetry?: (att: Attachment) => void;
  className?: string;
  compact?: boolean;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const ports = React.useContext(AttachmentPortsContext);
  const [viewerIndex, setViewerIndex] = React.useState<number | null>(null);
  const triggerRef = React.useRef<HTMLButtonElement | null>(null);
  const [resolvedUrls, setResolvedUrls] = React.useState<
    Record<string, string>
  >({});

  // 按需通过 attachmentUrl 端口取回未内联 URL 的图片地址。
  React.useEffect(() => {
    if (!attachments || attachments.length === 0 || !ports.attachmentUrl)
      return;
    let cancelled = false;
    for (const att of attachments) {
      if (
        !isImageAttachment(att) ||
        att.url ||
        att.unavailable ||
        resolvedUrls[att.id]
      ) {
        continue;
      }
      void ports.attachmentUrl(att).then(
        (url) => {
          if (!cancelled && url) {
            setResolvedUrls((prev) =>
              prev[att.id] === url ? prev : { ...prev, [att.id]: url },
            );
          }
        },
        () => {
          // 加载失败时静默退化为文件签
        },
      );
    }
    return () => {
      cancelled = true;
    };
  }, [attachments, ports, resolvedUrls]);

  if (!attachments || attachments.length === 0) return null;

  const urlOf = (a: Attachment) => a.url || resolvedUrls[a.id];

  const images: (Attachment & { resolvedUrl: string })[] = attachments
    .filter((a) => !a.unavailable && isImageAttachment(a) && !!urlOf(a))
    .map((a) => ({ ...a, resolvedUrl: urlOf(a)! }));

  const viewerImages: ViewerImage[] = images.map((img) => ({
    dataUrl: img.resolvedUrl,
    mediaType: img.mime,
    name: img.name,
  }));

  return (
    <>
      <div
        data-testid="attachment-list"
        className={cn(
          "flex flex-wrap items-center gap-2",
          // 图片右上角的移除键探出去 12px，隔开才不会盖住下一张。
          isTouch && onRemove && "gap-4",
          className,
        )}
      >
        {attachments.map((att) => {
          const state = att.unavailable;
          if (state) {
            const label =
              state.reason === "uploading"
                ? t("review.deliverable.uploading", {
                    progress: Math.round(state.progress ?? 0),
                  })
                : state.reason === "offline"
                  ? state.hostName
                    ? t("review.deliverable.offlineMsg", {
                        host: state.hostName,
                      })
                    : t("review.deliverable.offlineMsgNoHost")
                  : state.reason === "quotaFull"
                    ? t("review.deliverable.quotaFullMsg")
                    : t("review.deliverable.uploadFailed", { name: att.name });
            return (
              <span
                key={att.id}
                data-testid="attachment-state"
                data-state={state.reason}
                data-name={att.name}
                className={cn(
                  "inline-flex min-h-7 max-w-full flex-wrap items-center gap-1.5 rounded-md px-2 py-1 text-2xs",
                  state.reason === "failed" || state.reason === "quotaFull"
                    ? "bg-destructive-soft text-destructive-text"
                    : "bg-field-fill text-muted-foreground",
                  isTouch && cn("min-h-11 py-0", onRemove && "pr-0"),
                )}
              >
                {state.reason === "uploading" ? (
                  <Spinner className="size-3 shrink-0" />
                ) : state.reason === "offline" ? (
                  <CloudOff className="size-3.5 shrink-0" aria-hidden="true" />
                ) : (
                  <AlertCircle
                    className="size-3.5 shrink-0"
                    aria-hidden="true"
                  />
                )}
                <span className="max-w-[160px] truncate text-foreground">
                  {att.name}
                </span>
                <span className="min-w-0 truncate">{label}</span>
                {onRetry &&
                (state.reason === "failed" ||
                  state.reason === "offline" ||
                  state.reason === "quotaFull") ? (
                  <button
                    type="button"
                    data-testid="attachment-retry"
                    onClick={() => onRetry(att)}
                    className={cn(
                      "inline-flex shrink-0 cursor-pointer items-center gap-1 rounded px-1 text-primary-text hover:underline focus-visible:focus-outline",
                      isTouch && "min-h-11 px-2",
                    )}
                  >
                    <RotateCcw className="size-3" aria-hidden="true" />
                    {t("review.deliverable.retry")}
                  </button>
                ) : null}
                {onRemove ? (
                  <ChipAction
                    testId="attachment-remove"
                    label={t("review.deliverable.removeAttach", {
                      name: att.name,
                    })}
                    icon={X}
                    onClick={() => onRemove(att.id)}
                  />
                ) : null}
              </span>
            );
          }

          const resolvedUrl = urlOf(att);
          const isImg = isImageAttachment(att) && !!resolvedUrl;
          if (isImg) {
            const idx = images.findIndex((x) => x.id === att.id);
            return (
              <div
                key={att.id}
                data-testid="attachment-thumb"
                data-name={att.name}
                className="group/att relative inline-flex shrink-0"
              >
                <button
                  type="button"
                  aria-label={`${t("review.deliverable.openViewer")}: ${att.name}`}
                  onClick={(e) => {
                    triggerRef.current = e.currentTarget;
                    setViewerIndex(idx >= 0 ? idx : 0);
                  }}
                  className={cn(
                    "flex cursor-pointer items-center justify-center overflow-hidden rounded-md bg-field-fill transition-colors hover:bg-field-fill-hover focus-visible:focus-outline",
                    compact ? "h-14 max-w-[120px]" : "h-20 max-w-[172px]",
                  )}
                >
                  <img
                    src={resolvedUrl}
                    alt={att.name}
                    className="h-full w-auto max-w-full object-contain"
                  />
                </button>
                {onRemove ? (
                  <button
                    type="button"
                    data-testid="attachment-remove"
                    aria-label={t("review.deliverable.removeAttach", {
                      name: att.name,
                    })}
                    onClick={() => onRemove(att.id)}
                    className={cn(
                      isTouch && TOUCH_HIT_AREA,
                      "absolute -top-1.5 -right-1.5 flex size-4 cursor-pointer items-center justify-center rounded-full bg-foreground text-background shadow-sm transition-transform hover:scale-105 focus-visible:focus-outline",
                      isTouch && "-top-2 -right-2 size-6",
                    )}
                  >
                    <X
                      className={cn("size-2.5", isTouch && "size-3.5")}
                      aria-hidden="true"
                    />
                  </button>
                ) : null}
              </div>
            );
          }

          const Icon = fileIconFor(att.name, att.mime);
          const canDownload = !onRemove && !!ports.downloadAttachment;
          return (
            <span
              key={att.id}
              data-testid="attachment-chip"
              data-name={att.name}
              className={cn(
                "inline-flex h-7 max-w-[240px] items-center gap-1.5 rounded-md bg-field-fill px-2 text-2xs text-foreground",
                isTouch && (canDownload || onRemove) && "h-11 pr-0",
              )}
            >
              <Icon
                className="size-3.5 shrink-0 text-muted-foreground"
                aria-hidden="true"
              />
              <span className="min-w-0 truncate">{att.name}</span>
              <span className="shrink-0 font-mono text-2xs text-muted-foreground">
                {formatFileSize(att.size)}
              </span>
              {canDownload ? (
                <ChipAction
                  testId="attachment-download"
                  label={`${t("review.deliverable.download")} ${att.name}`}
                  icon={Download}
                  onClick={() => void ports.downloadAttachment?.(att)}
                />
              ) : null}
              {onRemove ? (
                <ChipAction
                  testId="attachment-remove"
                  label={t("review.deliverable.removeAttach", {
                    name: att.name,
                  })}
                  icon={X}
                  onClick={() => onRemove(att.id)}
                />
              ) : null}
            </span>
          );
        })}
      </div>
      {viewerImages.length > 0 ? (
        <ImageViewer
          images={viewerImages}
          startIndex={viewerIndex ?? 0}
          open={viewerIndex !== null}
          onOpenChange={(open) => {
            if (!open) setViewerIndex(null);
          }}
          returnFocusTo={triggerRef}
        />
      ) : null}
    </>
  );
}

/** 附件签末尾的小图标键（下载 / 移除）。 */
function ChipAction({
  testId,
  label,
  icon: Icon,
  onClick,
}: {
  testId: string;
  label: string;
  icon: LucideIcon;
  onClick: () => void;
}) {
  const isTouch = useTouch();
  return (
    <Button
      type="button"
      variant="ghost"
      size="icon-xs"
      data-testid={testId}
      aria-label={label}
      onClick={onClick}
      className={cn(
        "ml-0.5 size-4 rounded text-muted-foreground hover:text-foreground dark:hover:bg-accent",
        isTouch && cn("ml-0", TOUCH_ICON_BUTTON),
      )}
    >
      <Icon className="size-3" aria-hidden="true" />
    </Button>
  );
}

export interface AttachmentComposerProps {
  value: string;
  onChange: (value: string) => void;
  attachments: Attachment[];
  onAttachmentsChange: (
    next: Attachment[] | ((prev: Attachment[]) => Attachment[]),
  ) => void;
  placeholder?: string;
  ariaLabel?: string;
  rows?: number;
  autoFocus?: boolean;
  textareaRef?: React.Ref<HTMLTextAreaElement>;
  textareaTestId?: string;
  textareaClassName?: string;
  onSubmit?: () => void;
  onCancel?: () => void;
  /** 从 @ 候选菜单选中某位 agent 时回调（用于同名 agent 消歧）。 */
  onPickMention?: (agent: ReviewAgent) => void;
  /** 右下角动作按钮区域（如 取消 / 回复 / 添加）。 */
  actions?: React.ReactNode;
  className?: string;
}

/** 共用输入框：文本 + 已选附件（缩略图 / 文件签 / 上传进度与重试）+ 左下角回形针；支持粘贴、拖入、选文件、@ 提及。 */
export function AttachmentComposer({
  value,
  onChange,
  attachments,
  onAttachmentsChange,
  placeholder,
  ariaLabel,
  rows = 2,
  autoFocus,
  textareaRef,
  textareaTestId,
  textareaClassName,
  onSubmit,
  onCancel,
  onPickMention,
  actions,
  className,
}: AttachmentComposerProps) {
  const { t } = useUiTranslation();
  const ports = React.useContext(AttachmentPortsContext);
  const fileInputRef = React.useRef<HTMLInputElement>(null);
  const areaRef = React.useRef<HTMLTextAreaElement>(null);
  const pendingFilesRef = React.useRef<Map<string, File>>(new Map());
  const attachmentsRef = React.useRef(attachments);
  React.useEffect(() => {
    attachmentsRef.current = attachments;
  }, [attachments]);

  React.useImperativeHandle(
    textareaRef,
    () => areaRef.current as HTMLTextAreaElement,
    [],
  );

  const mention = useMentionPicker(areaRef, value, onChange, onPickMention);
  const [dragging, setDragging] = React.useState(false);
  const [errors, setErrors] = React.useState<string[]>([]);

  const updateAttachments = React.useCallback(
    (updater: (prev: Attachment[]) => Attachment[]) => {
      onAttachmentsChange((prev) => updater(prev));
    },
    [onAttachmentsChange],
  );

  const startUpload = React.useCallback(
    (tempId: string, file: File) => {
      if (!ports.uploadAttachment) return;
      pendingFilesRef.current.set(tempId, file);
      void ports
        .uploadAttachment(file, (progress) => {
          updateAttachments((prev) =>
            prev.map((a) =>
              a.id === tempId
                ? {
                    ...a,
                    unavailable: { reason: "uploading", progress },
                  }
                : a,
            ),
          );
        })
        .then(
          (uploaded) => {
            pendingFilesRef.current.delete(tempId);
            updateAttachments((prev) =>
              prev.map((a) => (a.id === tempId ? uploaded : a)),
            );
          },
          (err: unknown) => {
            const reason = uploadFailureReason(err);
            updateAttachments((prev) =>
              prev.map((a) =>
                a.id === tempId ? { ...a, unavailable: { reason } } : a,
              ),
            );
          },
        );
    },
    [ports, updateAttachments],
  );

  const addFiles = React.useCallback(
    async (raw: File[]) => {
      if (raw.length === 0) return;
      const nextErrors: string[] = [];
      const tooLarge: string[] = [];
      const tooMany: string[] = [];
      const accepted: File[] = [];
      let remaining = Math.max(
        0,
        MAX_COMMENT_ATTACHMENTS - attachmentsRef.current.length,
      );

      for (const file of raw) {
        if (file.size > MAX_ATTACHMENT_BYTES) {
          tooLarge.push(file.name);
          continue;
        }
        if (remaining <= 0) {
          tooMany.push(file.name);
          continue;
        }
        remaining--;
        accepted.push(file);
      }

      if (tooLarge.length > 0) {
        nextErrors.push(
          t("review.deliverable.tooLarge", {
            names: tooLarge.join(t("review.nameSeparator")),
          }),
        );
      }
      if (tooMany.length > 0) {
        nextErrors.push(
          t("review.deliverable.tooMany", {
            max: MAX_COMMENT_ATTACHMENTS,
            names: tooMany.join(t("review.nameSeparator")),
          }),
        );
      }
      setErrors(nextErrors);

      if (accepted.length === 0) return;

      if (ports.uploadAttachment) {
        const placeholders: { id: string; file: File; att: Attachment }[] =
          accepted.map((file) => {
            const id = makeTempId();
            const isImg = isImageAttachment({
              mime: file.type,
              name: file.name,
            });
            return {
              id,
              file,
              att: {
                id,
                name: file.name || (isImg ? "pasted-image.png" : "file"),
                size: file.size,
                mime:
                  file.type ||
                  (isImg ? "image/png" : "application/octet-stream"),
                unavailable: { reason: "uploading", progress: 0 },
              },
            };
          });
        updateAttachments((prev) => [
          ...prev,
          ...placeholders.map((p) => p.att),
        ]);
        for (const p of placeholders) {
          startUpload(p.id, p.file);
        }
        return;
      }

      const added: Attachment[] = [];
      for (const file of accepted) {
        const isImg = isImageAttachment({ mime: file.type, name: file.name });
        const url = isImg ? await readAsDataUrl(file) : undefined;
        added.push({
          id: makeTempId(),
          name: file.name || (isImg ? "pasted-image.png" : "file"),
          size: file.size,
          mime: file.type || (isImg ? "image/png" : "application/octet-stream"),
          url,
        });
      }
      updateAttachments((prev) => [...prev, ...added]);
    },
    [ports, startUpload, t, updateAttachments],
  );

  const handleRetry = React.useCallback(
    (att: Attachment) => {
      const file = pendingFilesRef.current.get(att.id);
      if (!file || !ports.uploadAttachment) return;
      updateAttachments((prev) =>
        prev.map((a) =>
          a.id === att.id
            ? { ...a, unavailable: { reason: "uploading", progress: 0 } }
            : a,
        ),
      );
      startUpload(att.id, file);
    },
    [ports, startUpload, updateAttachments],
  );

  const handleRemove = React.useCallback(
    (id: string) => {
      pendingFilesRef.current.delete(id);
      updateAttachments((prev) => prev.filter((a) => a.id !== id));
    },
    [updateAttachments],
  );

  const handlePaste = (e: React.ClipboardEvent<HTMLTextAreaElement>) => {
    const dt = e.clipboardData;
    if (!dt) return;
    const files: File[] = [];
    if (dt.files && dt.files.length > 0) {
      for (const f of Array.from(dt.files)) files.push(f);
    } else if (dt.items) {
      for (const item of Array.from(dt.items)) {
        if (item.kind === "file") {
          const f = item.getAsFile();
          if (f) files.push(f);
        }
      }
    }
    if (files.length > 0) {
      e.preventDefault();
      void addFiles(files);
    }
  };

  const handleDrop = (e: React.DragEvent) => {
    e.preventDefault();
    e.stopPropagation();
    setDragging(false);
    const files = Array.from(e.dataTransfer?.files ?? []);
    if (files.length > 0) void addFiles(files);
  };

  return (
    <div
      data-testid="attachment-composer"
      data-dragging={dragging ? "true" : undefined}
      onDragOver={(e) => {
        e.preventDefault();
        e.stopPropagation();
        if (!dragging) setDragging(true);
      }}
      onDragLeave={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
          setDragging(false);
        }
      }}
      onDrop={handleDrop}
      className={cn(
        "relative flex flex-col gap-1.5 rounded-lg bg-field-fill p-1.5 transition-colors hover:bg-field-fill-hover focus-within:bg-sheet focus-within:hover:bg-sheet focus-within:focus-halo",
        dragging && "border-2 border-dashed border-ring bg-primary-soft/50",
        className,
      )}
    >
      <Textarea
        ref={areaRef}
        data-testid={textareaTestId}
        autoFocus={autoFocus}
        rows={rows}
        value={value}
        aria-label={ariaLabel ?? placeholder}
        placeholder={placeholder}
        onChange={(e) => {
          onChange(e.target.value);
          mention.sync();
        }}
        onSelect={mention.sync}
        onPaste={handlePaste}
        onKeyDown={(e) => {
          if (mention.onKeyDown(e)) return;
          if (e.nativeEvent.isComposing || e.keyCode === 229) return;
          if (e.key === "Escape" && onCancel) {
            e.preventDefault();
            onCancel();
          }
          if (e.key === "Enter" && (e.metaKey || e.ctrlKey) && onSubmit) {
            e.preventDefault();
            onSubmit();
          }
          e.stopPropagation();
        }}
        className={cn(
          "min-h-[52px] resize-none !border-0 bg-transparent px-1.5 py-1 text-xs leading-relaxed !shadow-none !outline-none !ring-0 focus-visible:!border-0 focus-visible:!ring-0 focus-visible:!outline-none md:text-xs",
          textareaClassName,
        )}
      />
      {mention.popover}
      {attachments.length > 0 ? (
        <AttachmentList
          compact
          attachments={attachments}
          onRemove={handleRemove}
          onRetry={handleRetry}
          className="px-1.5 pt-0.5"
        />
      ) : null}
      {errors.length > 0 ? (
        <div
          data-testid="attachment-error"
          role="alert"
          className="flex flex-col gap-0.5 px-1.5 text-2xs text-destructive-text"
        >
          {errors.map((err, i) => (
            <p key={i}>{err}</p>
          ))}
        </div>
      ) : null}
      {dragging ? (
        <div className="pointer-events-none absolute inset-0 flex items-center justify-center rounded-lg bg-primary/8 text-xs font-medium text-primary-text">
          {t("review.deliverable.dropHint")}
        </div>
      ) : null}
      <div className="flex items-center justify-between gap-2 px-0.5 pt-0.5">
        <input
          ref={fileInputRef}
          type="file"
          multiple
          data-testid="attachment-file-input"
          className="hidden"
          onChange={(e) => {
            const list = Array.from(e.target.files ?? []);
            e.target.value = "";
            if (list.length > 0) void addFiles(list);
          }}
        />
        <TooltipProvider delayDuration={300}>
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                data-testid="attachment-pick-btn"
                aria-label={t("review.deliverable.attachBtn")}
                onClick={() => fileInputRef.current?.click()}
                className="cursor-pointer text-muted-foreground hover:text-foreground"
              >
                <Paperclip className="size-3.5" aria-hidden="true" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="bottom">
              {t("review.deliverable.attachBtn")}
            </TooltipContent>
          </Tooltip>
        </TooltipProvider>
        <div className="flex items-center gap-1.5">{actions}</div>
      </div>
    </div>
  );
}
