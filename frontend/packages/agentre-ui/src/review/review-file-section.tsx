// 单个文件区块：memo 化隔绝打字与滚动重绘，封装行间讨论解析与本地评论草稿框。
import * as React from "react";

import { useUiTranslation } from "../i18n";

import type { LoadedFileState } from "./file-loader";
import type { EditingTarget, LineDrafts } from "./line-drafts";
import {
  applyResolvedThread,
  resolveThreadAnchor,
  type ResolvedThread,
} from "./outdated";
import { FileHeader } from "./review-file-header";
import {
  BinaryNotice,
  FileErrorNotice,
  FilePlaceholder,
  LARGE_FILE_LINE_THRESHOLD,
  LargeFileNotice,
  TooLargeNotice,
  buildPlaceholderPlainText,
  estimateFileHeight,
  fileChangedLines,
} from "./review-file-notices";
import { CommentEditor, ThreadCard, type ThreadUi } from "./thread";
import type {
  ActionResult,
  AnchoredItem,
  Attachment,
  DiffViewMode,
  LineAnchor,
  ReplyThreadInput,
  ReviewFileActions,
  ReviewFileChange,
  ReviewThread,
  Round,
} from "./types";

// 懒加载 @pierre/diffs，看板 / 对话等主路径不承担其打包体积。
const LazyPierreDiff = React.lazy(() => import("./pierre-diff"));

export interface ReviewFileSectionProps {
  file: ReviewFileChange;
  fileState: LoadedFileState;
  fileThreads: ReviewThread[];
  roundsByN: Map<number, Round>;
  getHistoricalContent: (
    commit: string,
    path: string,
  ) => string | null | undefined;
  seen: boolean;
  isNear: boolean;
  isLargeExpanded: boolean;
  mode: DiffViewMode;
  theme: "light" | "dark";
  readOnly: boolean;
  shownRound: number;
  isIncremental: boolean;
  prevRound: number;
  editing: EditingTarget | null;
  threadUi: ThreadUi;
  fileActions?: ReviewFileActions;
  measuredHeightsRef: React.RefObject<Record<string, number>>;
  onToggleViewed: (path: string) => void;
  onExpandLarge: (file: ReviewFileChange) => void;
  onStartComment: (path: string, anchor: LineAnchor) => void;
  onKeyboardAddComment: (file: ReviewFileChange) => void;
  onEditDraft: (
    thread: ReviewThread,
    filePath: string,
    mappedAnchor?: LineAnchor,
  ) => void;
  onDeleteDraft: (threadId: string) => Promise<void> | void;
  onReply: (
    threadId: string,
    input: ReplyThreadInput,
  ) => Promise<void | ActionResult> | void;
  onResolve: (threadId: string, resolved: boolean) => Promise<void> | void;
  onCancelEdit: () => void;
  onSubmitEdit: (
    target: EditingTarget,
    body: string,
    attachments?: Attachment[],
  ) => Promise<unknown> | void;
  onRetryLoad: (file: ReviewFileChange) => void;
  onMeasure: (path: string, height: number) => void;
  readDraft: LineDrafts["readDraft"];
  writeDraft: LineDrafts["writeDraft"];
  clearDraft: LineDrafts["clearDraft"];
}

/** 评论输入框的本地态封装：输入文本留在局部状态并同步写入 ref，打字不触发整页或其它文件重绘。 */
function LocalCommentEditor({
  target,
  readDraft,
  writeDraft,
  clearDraft,
  onCancel,
  onSubmit,
}: {
  target: EditingTarget;
  readDraft: LineDrafts["readDraft"];
  writeDraft: LineDrafts["writeDraft"];
  clearDraft: LineDrafts["clearDraft"];
  onCancel: () => void;
  onSubmit: (
    target: EditingTarget,
    body: string,
    attachments?: Attachment[],
  ) => Promise<unknown> | void;
}) {
  const [text, setText] = React.useState(
    () => readDraft(target.draftKey)?.text ?? target.initialText,
  );
  const [attachments, setAttachments] = React.useState<Attachment[]>(
    () => readDraft(target.draftKey)?.attachments ?? target.initialAttachments,
  );
  const latestRef = React.useRef({ text, attachments });
  const persist = React.useCallback(
    (patch: Partial<{ text: string; attachments: Attachment[] }>) => {
      latestRef.current = { ...latestRef.current, ...patch };
      writeDraft(target, latestRef.current);
    },
    [target, writeDraft],
  );

  const handleChange = React.useCallback(
    (next: string) => {
      setText(next);
      persist({ text: next });
    },
    [persist],
  );
  const handleAttachmentsChange = React.useCallback(
    (next: Attachment[] | ((prev: Attachment[]) => Attachment[])) => {
      const value =
        typeof next === "function" ? next(latestRef.current.attachments) : next;
      setAttachments(value);
      persist({ attachments: value });
    },
    [persist],
  );

  const handleCancel = React.useCallback(() => {
    clearDraft(target.draftKey);
    onCancel();
  }, [clearDraft, onCancel, target.draftKey]);

  const handleSubmit = React.useCallback(() => {
    const trimmed = text.trim();
    if (!trimmed && attachments.length === 0) return;
    const atts = attachments.length > 0 ? attachments : undefined;
    return Promise.resolve(onSubmit(target, trimmed, atts)).then(() => {
      clearDraft(target.draftKey);
    });
  }, [attachments, clearDraft, onSubmit, target, text]);

  return (
    <CommentEditor
      anchor={target}
      text={text}
      attachments={attachments}
      autoFocus={!target.restored}
      onAttachmentsChange={handleAttachmentsChange}
      existing={Boolean(target.id)}
      onChange={handleChange}
      onCancel={handleCancel}
      onSubmit={handleSubmit}
    />
  );
}

export const ReviewFileSection = React.memo(function ReviewFileSection({
  file: f,
  fileState: state,
  fileThreads,
  roundsByN,
  getHistoricalContent,
  seen,
  isNear,
  isLargeExpanded,
  mode,
  theme,
  readOnly,
  shownRound,
  isIncremental,
  prevRound,
  editing,
  threadUi,
  fileActions,
  measuredHeightsRef,
  onToggleViewed,
  onExpandLarge,
  onStartComment,
  onKeyboardAddComment,
  onEditDraft,
  onDeleteDraft,
  onReply,
  onResolve,
  onCancelEdit,
  onSubmitEdit,
  onRetryLoad,
  onMeasure,
  readDraft,
  writeDraft,
  clearDraft,
}: ReviewFileSectionProps) {
  const { t } = useUiTranslation();

  const stats = React.useMemo(() => fileChangedLines(f, state), [f, state]);
  const estimatedHeight = React.useMemo(() => estimateFileHeight(f), [f]);
  const totalChanged = stats.added + stats.deleted;
  const isLargeCollapsed =
    !f.binary &&
    !f.tooLarge &&
    totalChanged > LARGE_FILE_LINE_THRESHOLD &&
    !isLargeExpanded;

  const unresolved = React.useMemo(
    () => fileThreads.filter((th) => !th.resolved).length,
    [fileThreads],
  );

  // 解析每条对话串的落点（行内 vs 文件头下方）与过时状态。
  const resolvedList = React.useMemo(
    () =>
      fileThreads.map((th) => {
        const side = th.anchor.kind === "codeLine" ? th.anchor.side : undefined;
        const thPath = th.anchor.kind === "codeLine" ? th.anchor.path : f.path;
        // 「自上一轮以来」左列是上一轮头而非基线：基线侧对话串放到文件头下方，且不因此标为已过时。
        if (isIncremental && side === "original") {
          const resolved: ResolvedThread = {
            outdated: Boolean(th.outdated),
            placement: "header",
            snippet: th.outdated,
          };
          return {
            thread: applyResolvedThread(th, resolved),
            resolved,
          };
        }

        const rd = roundsByN.get(th.round);
        const histCommit =
          th.round < shownRound && rd
            ? side === "original"
              ? rd.base
              : rd.head
            : undefined;
        let histContent = histCommit
          ? getHistoricalContent(histCommit, thPath)
          : undefined;
        // 增量视图里左列本身就是上一轮源头，上一轮的源侧对话串可直接复用左列正文做映射。
        if (
          histContent === undefined &&
          isIncremental &&
          th.round === prevRound &&
          side !== "original" &&
          state.status === "loaded"
        ) {
          histContent = state.original;
        }

        const targetContent =
          state.status === "loaded"
            ? side === "original"
              ? state.original
              : state.modified
            : undefined;

        const resolved = resolveThreadAnchor(th, {
          shownRound,
          filePath: f.path,
          oldPath: f.oldPath,
          fileStatus: f.status,
          threadFileContent: histContent,
          targetFileContent: targetContent,
        });
        return {
          thread: applyResolvedThread(th, resolved),
          resolved,
        };
      }),
    [
      f.oldPath,
      f.path,
      f.status,
      fileThreads,
      getHistoricalContent,
      isIncremental,
      prevRound,
      roundsByN,
      shownRound,
      state,
    ],
  );

  const headerThreads = React.useMemo(
    () => resolvedList.filter((x) => x.resolved.placement === "header"),
    [resolvedList],
  );

  const lineThreads = React.useMemo(
    () =>
      resolvedList.filter(
        (x) => x.resolved.placement === "line" && x.resolved.anchor,
      ),
    [resolvedList],
  );

  const editingId = editing?.id;
  const items: AnchoredItem[] = React.useMemo(
    () =>
      lineThreads
        .filter((x) => x.thread.id !== editingId)
        .map(({ thread, resolved }) => ({
          key: thread.id,
          anchor: resolved.anchor!,
          tone: thread.resolved
            ? "resolved"
            : thread.draft
              ? "draft"
              : resolved.outdated
                ? "outdated"
                : "open",
        })),
    [editingId, lineThreads],
  );

  const byKey = React.useMemo(
    () => new Map(lineThreads.map((x) => [x.thread.id, x])),
    [lineThreads],
  );

  const pierreFile = React.useMemo(
    () =>
      state.status === "loaded"
        ? {
            path: f.path,
            oldPath: f.oldPath,
            status: f.status,
            original: state.original,
            modified: state.modified,
          }
        : null,
    [f.oldPath, f.path, f.status, state],
  );

  const renderThreadCard = React.useCallback(
    (th: ReviewThread, mappedAnchor?: LineAnchor) => (
      <ThreadCard
        key={th.id}
        thread={th}
        ui={threadUi}
        readOnly={readOnly}
        onReply={(input) => onReply(th.id, input)}
        onResolve={(resolved) => onResolve(th.id, resolved)}
        onEditDraft={
          th.draft ? () => onEditDraft(th, f.path, mappedAnchor) : undefined
        }
        onDeleteDraft={th.draft ? () => onDeleteDraft(th.id) : undefined}
      />
    ),
    [
      f.path,
      onDeleteDraft,
      onEditDraft,
      onReply,
      onResolve,
      readOnly,
      threadUi,
    ],
  );

  const handleToggleViewed = React.useCallback(
    () => onToggleViewed(f.path),
    [f.path, onToggleViewed],
  );

  const handleKeyboardComment = React.useCallback(
    () => onKeyboardAddComment(f),
    [f, onKeyboardAddComment],
  );

  const handleExpandLarge = React.useCallback(
    () => onExpandLarge(f),
    [f, onExpandLarge],
  );

  const handleRetry = React.useCallback(() => onRetryLoad(f), [f, onRetryLoad]);

  const handleStartComment = React.useCallback(
    (a: LineAnchor) => onStartComment(f.path, a),
    [f.path, onStartComment],
  );

  const renderItem = React.useCallback(
    (key: string) => {
      const entry = byKey.get(key);
      return entry
        ? renderThreadCard(entry.thread, entry.resolved.anchor)
        : null;
    },
    [byKey, renderThreadCard],
  );

  const renderEditor = React.useCallback(
    () =>
      editing ? (
        <LocalCommentEditor
          key={editing.draftKey}
          target={editing}
          readDraft={readDraft}
          writeDraft={writeDraft}
          clearDraft={clearDraft}
          onCancel={onCancelEdit}
          onSubmit={onSubmitEdit}
        />
      ) : null,
    [clearDraft, editing, onCancelEdit, onSubmitEdit, readDraft, writeDraft],
  );

  return (
    <section
      data-review-file={f.path}
      data-testid={`review-file-section-${f.path}`}
      className="mb-2 bg-sheet"
    >
      <FileHeader
        file={f}
        stats={stats}
        seen={seen}
        readOnly={readOnly}
        unresolved={unresolved}
        fileActions={fileActions}
        onToggleViewed={handleToggleViewed}
        onKeyboardAddComment={handleKeyboardComment}
      />

      {seen ? null : (
        <>
          {headerThreads.length > 0 ? (
            <div
              data-testid={`review-header-threads-${f.path}`}
              className="flex flex-col gap-2 bg-muted/20 px-2 py-2"
            >
              {headerThreads.map((x) =>
                renderThreadCard(x.thread, x.resolved.anchor),
              )}
            </div>
          ) : null}

          {f.binary ? (
            <BinaryNotice file={f} />
          ) : f.tooLarge || (state.status === "loaded" && state.tooLarge) ? (
            <TooLargeNotice path={f.path} />
          ) : isLargeCollapsed ? (
            <LargeFileNotice onExpand={handleExpandLarge} />
          ) : state.status === "error" && isNear ? (
            // 只有滚到附近的文件才显示错误卡：屏外后台预取失败仍保持占位高度，
            // 不让视口上方的文件换成重试卡而跳动。
            <FileErrorNotice
              path={f.path}
              error={state.error}
              cause={state.cause}
              onRetry={handleRetry}
            />
          ) : !isNear ? (
            <FilePlaceholder
              path={f.path}
              estimatedHeight={estimatedHeight}
              measuredHeightsRef={measuredHeightsRef}
              plainText={
                state.status === "loaded" && !state.tooLarge
                  ? buildPlaceholderPlainText(
                      state.original,
                      state.modified,
                      f.status,
                    )
                  : undefined
              }
            />
          ) : state.status !== "loaded" || !pierreFile ? (
            <FilePlaceholder
              path={f.path}
              estimatedHeight={estimatedHeight}
              measuredHeightsRef={measuredHeightsRef}
              label={t("review.diff.loadingFile")}
            />
          ) : (
            <MeasuredDiffBody path={f.path} onMeasure={onMeasure}>
              <React.Suspense
                fallback={
                  <FilePlaceholder
                    path={f.path}
                    estimatedHeight={estimatedHeight}
                    measuredHeightsRef={measuredHeightsRef}
                  />
                }
              >
                <LazyPierreDiff
                  file={pierreFile}
                  mode={mode}
                  theme={theme}
                  items={items}
                  editing={editing}
                  readOnly={readOnly}
                  onStartComment={handleStartComment}
                  renderItem={renderItem}
                  renderEditor={renderEditor}
                />
              </React.Suspense>
            </MeasuredDiffBody>
          )}
        </>
      )}
    </section>
  );
});

function MeasuredDiffBody({
  path,
  onMeasure,
  children,
}: {
  path: string;
  onMeasure: (path: string, height: number) => void;
  children: React.ReactNode;
}) {
  const ref = React.useRef<HTMLDivElement>(null);
  React.useEffect(() => {
    const el = ref.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver((entries) => {
      const h = entries[0]?.contentRect.height;
      if (h && h > 0) onMeasure(path, Math.round(h));
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, [path, onMeasure]);

  return (
    <div ref={ref} data-selectable-text="true">
      {children}
    </div>
  );
}
