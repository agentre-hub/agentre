// 文件页的通用状态提示、顶部工具栏、占位块与「已不在改动列表中的对话串」区块。
import { AlertCircle, Info, PanelLeft } from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Alert, AlertDescription } from "../ui/alert";
import { Button } from "../ui/button";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "../ui/segmented-control";
import { useTouch } from "../ui/touch";

import { FailureText, useDescribeFailure } from "./failure";
import type { LoadedFileState } from "./file-loader";
import { splitLines, toOutdatedThread } from "./outdated";
import { ThreadCard, type ThreadUi } from "./thread";
import { TOUCH_ICON_BUTTON } from "./touch-classes";
import type {
  ActionResult,
  DiffViewMode,
  ReplyThreadInput,
  ReviewFileChange,
  ReviewThread,
} from "./types";

export const LARGE_FILE_LINE_THRESHOLD = 3000;

export const STATUS_META: Record<
  string,
  { letter: string; className: string }
> = {
  modified: { letter: "M", className: "text-status-waiting-text" },
  added: { letter: "A", className: "text-status-running-text" },
  deleted: { letter: "D", className: "text-destructive-text" },
  renamed: { letter: "R", className: "text-primary-text" },
};

export function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export function fileChangedLines(
  f: ReviewFileChange,
  loaded?: LoadedFileState,
): { added: number; deleted: number } {
  if (f.added !== undefined || f.deleted !== undefined) {
    return { added: f.added ?? 0, deleted: f.deleted ?? 0 };
  }
  const orig =
    loaded?.status === "loaded" ? loaded.original : (f.original ?? "");
  const mod =
    loaded?.status === "loaded" ? loaded.modified : (f.modified ?? "");
  if (f.status === "added") {
    return { added: splitLines(mod).length, deleted: 0 };
  }
  if (f.status === "deleted") {
    return { added: 0, deleted: splitLines(orig).length };
  }
  const a = splitLines(orig);
  const b = splitLines(mod);
  if (a.length === 0 && b.length === 0) return { added: 0, deleted: 0 };
  // 轻量统计（用于未给 added/deleted 的预加载文件）
  let common = 0;
  const counts = new Map<string, number>();
  for (const line of a) counts.set(line, (counts.get(line) ?? 0) + 1);
  for (const line of b) {
    const c = counts.get(line) ?? 0;
    if (c > 0) {
      counts.set(line, c - 1);
      common++;
    }
  }
  return { added: b.length - common, deleted: a.length - common };
}

/** 视口外文件的预估高度，避免快速滚动时大幅跳动。 */
export function estimateFileHeight(f: ReviewFileChange): number {
  if (f.binary || f.tooLarge) return 72;
  const stats = fileChangedLines(f);
  const lines = Math.max(6, Math.min(80, stats.added + stats.deleted + 6));
  return Math.max(120, lines * 20);
}

export function PathLabel({
  path,
  oldPath,
}: {
  path: string;
  oldPath?: string;
}) {
  const { t } = useUiTranslation();
  const i = path.lastIndexOf("/");
  return (
    <span
      data-selectable-text="true"
      className="min-w-0 truncate font-mono text-xs"
      title={
        oldPath
          ? `${path} (${t("review.diff.renamedFrom", { oldPath })})`
          : path
      }
    >
      {i >= 0 ? (
        <span className="text-muted-foreground">{path.slice(0, i + 1)}</span>
      ) : null}
      <span className="font-semibold">{path.slice(i + 1)}</span>
    </span>
  );
}

/** 为离视口远的文件拼出轻量纯文本（无行号），保证浏览器 Cmd+F 可找到修改与删除行，又不挂载重型 Pierre。 */
export function buildPlaceholderPlainText(
  original: string,
  modified: string,
  status: ReviewFileChange["status"],
): string {
  if (status === "added") return modified;
  if (status === "deleted") return original;
  if (!original) return modified;
  if (!modified) return original;
  const modLines = modified.split("\n");
  const modSet = new Set(modLines);
  const removed = original
    .split("\n")
    .filter((line) => line.length > 0 && !modSet.has(line));
  return removed.length > 0 ? `${modified}\n${removed.join("\n")}` : modified;
}

export function FilePlaceholder({
  path,
  estimatedHeight,
  measuredHeightsRef,
  label,
  plainText,
}: {
  path: string;
  estimatedHeight: number;
  measuredHeightsRef: React.RefObject<Record<string, number>>;
  label?: string;
  plainText?: string;
}) {
  const elRef = React.useRef<HTMLDivElement>(null);

  // 从 ref 读取已测量的真实高度并在绘制前同步写入，避免渲染期读 ref 也避免把高度放进 state 触发重绘。
  React.useLayoutEffect(() => {
    const measured = measuredHeightsRef.current[path];
    if (elRef.current && measured && measured > 0) {
      elRef.current.style.height = `${measured}px`;
    }
  }, [measuredHeightsRef, path]);

  return (
    <div
      ref={elRef}
      data-testid="review-file-placeholder"
      style={{ height: `${estimatedHeight}px` }}
      className={
        plainText
          ? "overflow-hidden bg-sheet text-muted-foreground"
          : "flex items-center justify-center bg-muted/20 text-2xs text-muted-foreground"
      }
    >
      {plainText ? (
        <pre
          data-selectable-text="true"
          className="h-full w-full overflow-hidden px-4 py-2 font-mono text-xs leading-5 whitespace-pre"
        >
          {plainText}
        </pre>
      ) : (
        (label ?? null)
      )}
    </div>
  );
}

export function BinaryNotice({ file }: { file: ReviewFileChange }) {
  const { t } = useUiTranslation();
  let sizeText: string | null = null;
  if (file.oldSize !== undefined && file.newSize !== undefined) {
    sizeText = t("review.diff.binarySize", {
      old: formatBytes(file.oldSize),
      new: formatBytes(file.newSize),
    });
  } else if (file.newSize !== undefined) {
    sizeText = t("review.diff.binarySizeAdded", {
      new: formatBytes(file.newSize),
    });
  } else if (file.oldSize !== undefined) {
    sizeText = t("review.diff.binarySizeDeleted", {
      old: formatBytes(file.oldSize),
    });
  }

  return (
    <div
      data-testid={`review-file-binary-${file.path}`}
      className="flex items-center justify-center gap-2 px-4 py-6 text-xs text-muted-foreground"
    >
      <span>{t("review.diff.binaryChanged")}</span>
      {sizeText ? <span className="font-mono text-2xs">{sizeText}</span> : null}
    </div>
  );
}

export function TooLargeNotice({ path }: { path: string }) {
  const { t } = useUiTranslation();
  return (
    <div
      data-testid={`review-file-toolarge-${path}`}
      className="px-4 py-6 text-center text-xs text-muted-foreground"
    >
      {t("review.diff.tooLargeNotice")}
    </div>
  );
}

export function LargeFileNotice({ onExpand }: { onExpand: () => void }) {
  const { t } = useUiTranslation();
  return (
    <div
      data-testid="review-large-file-notice"
      className="flex flex-col items-center gap-2 px-4 py-6 text-center text-xs text-muted-foreground"
    >
      <span>
        {t("review.diff.largeFileNotice", {
          lines: LARGE_FILE_LINE_THRESHOLD,
        })}
      </span>
      <Button
        type="button"
        variant="outline"
        size="sm"
        data-testid="review-large-file-expand"
        onClick={onExpand}
        className="h-7 cursor-pointer text-2xs"
      >
        {t("review.diff.loadLargeFile")}
      </Button>
    </div>
  );
}

export function FileErrorNotice({
  path,
  error,
  cause,
  onRetry,
}: {
  path: string;
  error: string;
  cause?: unknown;
  onRetry: () => void;
}) {
  const { t } = useUiTranslation();
  const describeFailure = useDescribeFailure();
  return (
    <div data-testid={`review-file-error-${path}`} className="p-3">
      <Alert variant="destructive">
        <AlertCircle aria-hidden="true" />
        <AlertDescription className="flex items-center justify-between gap-2">
          <FailureText failure={describeFailure(cause ?? error, "file")} />
          <Button
            type="button"
            variant="outline"
            size="sm"
            data-testid="review-file-retry"
            onClick={onRetry}
            className="h-7 shrink-0 cursor-pointer text-2xs"
          >
            {t("review.retry")}
          </Button>
        </AlertDescription>
      </Alert>
    </div>
  );
}

export interface OrphanThreadGroup {
  path: string;
  /** "removedAttachment" 表示较早轮次已被移除的附件，标「已移除」；缺省为代码文件孤立对话串，标「已过时」。 */
  kind?: "code" | "removedAttachment";
  threads: { thread: ReviewThread; histContent?: string | null }[];
}

/**
 * 全部改动视图下，挂在已不在展示列表里的文件（如后续轮次还原、多次重命名、列表截断或较早轮次已移除的附件）上的对话串：
 * 按文件路径/附件名分组列在最后一个文件之后，代码标「已过时」、移除附件标「已移除」，回复/解决正常可用。
 */
export const OrphanThreadsSection = React.memo(function OrphanThreadsSection({
  groups,
  threadUi,
  readOnly,
  onReply,
  onResolve,
  onDeleteDraft,
}: {
  groups: OrphanThreadGroup[];
  threadUi: ThreadUi;
  readOnly: boolean;
  onReply: (
    threadId: string,
    input: ReplyThreadInput,
  ) => Promise<void | ActionResult> | void;
  onResolve: (threadId: string, resolved: boolean) => Promise<void> | void;
  onDeleteDraft: (threadId: string) => Promise<void> | void;
}) {
  const { t } = useUiTranslation();
  if (groups.length === 0) return null;

  return (
    <div
      data-testid="review-orphan-threads"
      className="mt-4 flex flex-col gap-2"
    >
      {groups.map((group) => {
        const isRemovedAttachment = group.kind === "removedAttachment";
        return (
          <section
            key={`${group.kind ?? "code"}:${group.path}`}
            data-testid={`review-orphan-group-${group.path}`}
            className="bg-sheet"
          >
            <div className="flex h-9 items-center gap-2 bg-field-fill px-3">
              <PathLabel path={group.path} />
              <span className="rounded bg-status-waiting-bg px-1.5 py-px text-3xs font-medium text-status-waiting-text">
                {isRemovedAttachment
                  ? t("review.deliverable.removedBadge")
                  : t("review.thread.outdated")}
              </span>
            </div>
            <div className="flex flex-col gap-2 bg-muted/20 px-2 py-2">
              {group.threads.map(({ thread, histContent }) => {
                const displayThread =
                  isRemovedAttachment && thread.anchor.kind !== "attachmentLine"
                    ? thread
                    : toOutdatedThread(thread, histContent);
                return (
                  <ThreadCard
                    key={thread.id}
                    thread={displayThread}
                    ui={threadUi}
                    readOnly={readOnly}
                    removed={isRemovedAttachment}
                    onReply={(input) => onReply(thread.id, input)}
                    onResolve={(resolved) => onResolve(thread.id, resolved)}
                    onDeleteDraft={
                      thread.draft ? () => onDeleteDraft(thread.id) : undefined
                    }
                  />
                );
              })}
            </div>
          </section>
        );
      })}
    </div>
  );
});

export function ReviewFilesToolbar({
  fileCount,
  totals,
  showStats = true,
  showDiffModeToggle,
  mode,
  narrow,
  treePressed,
  onToggleTree,
  onChangeMode,
}: {
  fileCount: number;
  totals: { a: number; d: number };
  showStats?: boolean;
  showDiffModeToggle?: boolean;
  mode: DiffViewMode;
  narrow: boolean;
  treePressed: boolean;
  onToggleTree: () => void;
  onChangeMode: (next: DiffViewMode) => void;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const canToggleMode = showDiffModeToggle ?? !narrow;
  return (
    <div
      className={cn(
        "flex h-10 shrink-0 items-center gap-2 bg-sheet px-3",
        isTouch && "h-11 pl-0",
      )}
    >
      <Button
        type="button"
        variant="ghost"
        size="icon-xs"
        data-testid="review-tree-toggle"
        aria-pressed={treePressed}
        aria-label={t("review.diff.tree")}
        title={t("review.diff.tree")}
        onClick={onToggleTree}
        className={cn(
          "cursor-pointer text-muted-foreground hover:text-foreground",
          isTouch && TOUCH_ICON_BUTTON,
        )}
      >
        <PanelLeft aria-hidden="true" />
      </Button>
      {fileCount > 0 ? (
        <span className="text-2xs text-muted-foreground">
          {t("review.diff.summary", { count: fileCount })}
        </span>
      ) : null}
      {showStats ? (
        <span className="font-mono text-3xs font-medium">
          <span className="text-status-running-text">+{totals.a}</span>{" "}
          <span className="text-destructive-text">−{totals.d}</span>
        </span>
      ) : null}
      <div className="flex-1" />
      {!narrow && canToggleMode ? (
        <SegmentedControl
          value={mode}
          onValueChange={(v) => v && onChangeMode(v as DiffViewMode)}
          aria-label={t("review.diff.viewMode")}
        >
          <SegmentedControlItem
            value="unified"
            data-testid="review-mode-unified"
            className="h-6 cursor-pointer px-2.5 text-2xs"
          >
            {t("review.diff.unified")}
          </SegmentedControlItem>
          <SegmentedControlItem
            value="split"
            data-testid="review-mode-split"
            className="h-6 cursor-pointer px-2.5 text-2xs"
          >
            {t("review.diff.split")}
          </SegmentedControlItem>
        </SegmentedControl>
      ) : null}
    </div>
  );
}

export function ReviewFilesBanners({
  baseUpdated,
  truncated,
}: {
  baseUpdated?: boolean;
  truncated?: boolean;
}) {
  const { t } = useUiTranslation();
  return (
    <>
      {baseUpdated ? (
        <div
          data-testid="review-base-updated"
          className="flex shrink-0 items-center gap-1.5 bg-status-waiting-bg/50 px-4 py-1.5 text-2xs text-status-waiting-text"
        >
          <Info className="size-3.5 shrink-0" aria-hidden="true" />
          <span>{t("review.range.baseUpdated")}</span>
        </div>
      ) : null}

      {truncated ? (
        <div
          data-testid="review-files-truncated"
          className="flex shrink-0 items-center gap-1.5 bg-muted/50 px-4 py-1.5 text-2xs text-muted-foreground"
        >
          <Info className="size-3.5 shrink-0" aria-hidden="true" />
          <span>{t("review.diff.truncatedNotice")}</span>
        </div>
      ) : null}
    </>
  );
}
