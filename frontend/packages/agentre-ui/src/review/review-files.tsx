// 文件页：所有改动文件纵向堆叠（GitHub「Files changed」），吸顶文件头、
// 「已看」折叠持久化、左侧文件树（可隐藏 / 窄屏抽屉）、统一与并排视图、
// 懒加载文件内容 + 视口外占位、跨轮过时与已不在列表中的对话串。
import { FileCode2 } from "lucide-react";
import * as React from "react";

import { PreviewNotice } from "../file-preview/preview-feedback";
import { useUiTranslation } from "../i18n";

import { useFileContentLoader } from "./file-loader";
import { threadMatchesFile } from "./outdated";
import {
  LARGE_FILE_LINE_THRESHOLD,
  OrphanThreadsSection,
  ReviewFilesBanners,
  ReviewFilesToolbar,
  fileChangedLines,
} from "./review-file-notices";
import { ReviewFileSection, type EditingTarget } from "./review-file-section";
import { FileTree, FileTreeDrawer } from "./review-file-tree";
import type { ThreadUi } from "./thread";
import type {
  DiffRange,
  DiffViewMode,
  LineAnchor,
  RenderFileIcon,
  ReviewDetail,
  ReviewFileActions,
  ReviewFileChange,
  ReviewPorts,
  ReviewThread,
} from "./types";
import {
  rangeKeyOf,
  sortFiles,
  useGroupedReviewThreads,
  useReviewFilesViewport,
  useSafeEffectiveTheme,
  useStoredState,
  useViewedFiles,
} from "./use-review-files-viewport";
import { useSubmitVariant } from "./use-submit-variant";

export { LARGE_FILE_LINE_THRESHOLD };

const MODE_KEY = "agentre.review.diffMode";
const TREE_KEY = "agentre.review.treeHidden";

export interface ReviewFilesProps {
  review: ReviewDetail;
  range: DiffRange;
  files: ReviewFileChange[];
  baseCommit?: string;
  headCommit?: string;
  baseUpdated?: boolean;
  truncated?: boolean;
  ports: ReviewPorts;
  threadUi: ThreadUi;
  fileActions?: ReviewFileActions;
  renderFileIcon?: RenderFileIcon;
  /** 从提交面板草稿清单或概览跳转过来时，强制加载/展开目标文件并滚到对应对话串。 */
  focusThread?: { id: string; seq: number } | null;
}

function draftKeyFor(path: string, anchor: LineAnchor, id?: string): string {
  if (id) return `draft:${id}`;
  return `new:${path}:${anchor.side ?? "modified"}:${anchor.startLine}:${anchor.endLine}`;
}

const defaultFileIcon: RenderFileIcon = () => (
  <FileCode2
    className="size-3.5 shrink-0 text-muted-foreground"
    aria-hidden="true"
  />
);

export function ReviewFiles({
  review,
  range,
  files: rawFiles,
  baseCommit,
  headCommit,
  baseUpdated,
  truncated,
  ports,
  threadUi,
  fileActions,
  renderFileIcon = defaultFileIcon,
  focusThread,
}: ReviewFilesProps) {
  const { t } = useUiTranslation();
  const theme = useSafeEffectiveTheme();
  const variant = useSubmitVariant();
  const narrow = variant === "bottom";

  const [storedMode, setStoredMode] = useStoredState<DiffViewMode>(
    MODE_KEY,
    "unified",
  );
  const mode: DiffViewMode = narrow ? "unified" : storedMode;
  const [treeHidden, setTreeHidden] = useStoredState<"0" | "1">(TREE_KEY, "0");
  const [drawerOpen, setDrawerOpen] = React.useState(false);

  const [editing, setEditing] = React.useState<EditingTarget | null>(null);
  const [expandedLarge, setExpandedLarge] = React.useState<Set<string>>(
    () => new Set(),
  );
  const [forcedSet, setForcedSet] = React.useState<Set<string>>(
    () => new Set(),
  );

  // 高度测量与评论未发送草稿放在 ref 里，避免测量与打字触发整页重绘。
  const measuredHeightsRef = React.useRef<Record<string, number>>({});
  const draftTextsRef = React.useRef<Map<string, string>>(new Map());
  const scrollerRef = React.useRef<HTMLDivElement>(null);

  const handleMeasure = React.useCallback((path: string, height: number) => {
    const prev = measuredHeightsRef.current[path];
    if (prev !== undefined && Math.abs(prev - height) < 4) return;
    measuredHeightsRef.current[path] = height;
  }, []);

  const readDraftText = React.useCallback(
    (key: string) => draftTextsRef.current.get(key),
    [],
  );
  const writeDraftText = React.useCallback((key: string, text: string) => {
    draftTextsRef.current.set(key, text);
  }, []);
  const clearDraftText = React.useCallback((key: string) => {
    draftTextsRef.current.delete(key);
  }, []);

  const files = React.useMemo(() => sortFiles(rawFiles), [rawFiles]);
  const rKey = rangeKeyOf(range);
  const isIncremental = range.kind === "incremental";
  const prevRound = Math.max(1, review.round - 1);
  const readOnly =
    review.status === "merged" ||
    review.status === "closed" ||
    range.kind === "round";
  const shownRound = range.kind === "round" ? range.n : review.round;

  const { active, setActive, nearSet } = useReviewFilesViewport(
    scrollerRef,
    files,
  );

  const loader = useFileContentLoader({
    reviewId: review.id,
    rangeKey: rKey,
    files,
    baseCommit,
    headCommit,
    ports,
  });

  const roundsByN = React.useMemo(
    () => new Map(review.rounds.map((rd) => [rd.n, rd])),
    [review.rounds],
  );

  const { visibleThreads, threadsByPath, unresolvedByPath, orphanGroups } =
    useGroupedReviewThreads({
      files,
      threads: review.threads,
      range,
      roundsByN,
      getHistoricalContent: loader.getHistoricalContent,
    });

  const { viewedSet, toggleViewed, clearViewed } = useViewedFiles({
    reviewId: review.id,
    files,
    headCommit,
    getFileState: loader.getState,
  });

  React.useEffect(() => {
    if (!narrow) setDrawerOpen(false);
  }, [narrow]);

  React.useEffect(() => {
    if (!drawerOpen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setDrawerOpen(false);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [drawerOpen]);

  // 为视口附近且未折叠的文件按需拉取两侧正文。
  React.useEffect(() => {
    for (const f of files) {
      const isNear = nearSet.has(f.path) || forcedSet.has(f.path);
      if (!isNear || viewedSet.has(f.path)) continue;
      const stats = fileChangedLines(f);
      const isLarge =
        stats.added + stats.deleted > LARGE_FILE_LINE_THRESHOLD &&
        !expandedLarge.has(f.path);
      if (isLarge) continue;
      loader.requestLoad(f);
    }
  }, [expandedLarge, files, forcedSet, loader, nearSet, viewedSet]);

  // 为早期轮次对话串按需拉取历史提交正文，以便准确计算行号映射与「已过时」。
  React.useEffect(() => {
    if (!ports.fileAt) return;
    for (const th of visibleThreads) {
      if (th.anchor.kind !== "codeLine") continue;
      if (th.round >= shownRound) continue;
      if (isIncremental && th.anchor.side === "original") continue;
      if (
        !files.some((f) =>
          threadMatchesFile(
            th.anchor.kind === "codeLine" ? th.anchor.path : "",
            f,
          ),
        )
      )
        continue;
      const rd = roundsByN.get(th.round);
      if (!rd) continue;
      const commit = th.anchor.side === "original" ? rd.base : rd.head;
      if (commit) loader.requestHistorical(commit, th.anchor.path);
    }
  }, [
    files,
    isIncremental,
    loader,
    ports.fileAt,
    roundsByN,
    shownRound,
    visibleThreads,
  ]);

  const jumpToFile = React.useCallback(
    (path: string) => {
      setForcedSet((prev) => (prev.has(path) ? prev : new Set(prev).add(path)));
      setActive(path);
      setDrawerOpen(false);
      const el = scrollerRef.current;
      const sec = el?.querySelector<HTMLElement>(
        `[data-review-file="${CSS.escape(path)}"]`,
      );
      if (el && sec) {
        if (typeof el.scrollTo === "function") {
          el.scrollTo({ top: sec.offsetTop, behavior: "smooth" });
        } else if (typeof sec.scrollIntoView === "function") {
          sec.scrollIntoView({ block: "start" });
        }
      }
    },
    [setActive],
  );

  // 响应从提交面板草稿清单或概览跳到某条对话串（含孤立对话串）：展开文件、触发加载、滚动定位。
  React.useEffect(() => {
    if (!focusThread) return;
    const target = review.threads.find((th) => th.id === focusThread.id);
    if (!target || target.anchor.kind !== "codeLine") return;
    const targetPath = target.anchor.path;
    const targetFile = files.find((f) => threadMatchesFile(targetPath, f));
    if (targetFile) {
      clearViewed(targetFile.path);
      setExpandedLarge((prev) =>
        prev.has(targetFile.path) ? prev : new Set(prev).add(targetFile.path),
      );
      setForcedSet((prev) =>
        prev.has(targetFile.path) ? prev : new Set(prev).add(targetFile.path),
      );
      loader.requestLoad(targetFile);
      jumpToFile(targetFile.path);
    }

    let left = 30;
    let timer = 0;
    const tick = () => {
      const el = document.querySelector<HTMLElement>(
        `[data-testid="review-thread"][data-thread-id="${CSS.escape(focusThread.id)}"]`,
      );
      if (el) {
        if (typeof el.scrollIntoView === "function") {
          el.scrollIntoView({ block: "center" });
        }
      } else if (left-- > 0) {
        timer = window.setTimeout(tick, 80);
      }
    };
    timer = window.setTimeout(tick, 30);
    return () => window.clearTimeout(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [focusThread?.seq]);

  const handleExpandLarge = React.useCallback(
    (file: ReviewFileChange) => {
      setExpandedLarge((prev) =>
        prev.has(file.path) ? prev : new Set(prev).add(file.path),
      );
      loader.requestLoad(file);
    },
    [loader],
  );

  const handleStartComment = React.useCallback(
    (path: string, anchor: LineAnchor) => {
      setEditing({
        ...anchor,
        path,
        initialText: "",
        draftKey: draftKeyFor(path, anchor),
      });
    },
    [],
  );

  const handleKeyboardAddComment = React.useCallback(
    (f: ReviewFileChange) => {
      clearViewed(f.path);
      setExpandedLarge((prev) =>
        prev.has(f.path) ? prev : new Set(prev).add(f.path),
      );
      setForcedSet((prev) =>
        prev.has(f.path) ? prev : new Set(prev).add(f.path),
      );
      const anchor: LineAnchor = {
        side: f.status === "deleted" ? "original" : undefined,
        startLine: 1,
        endLine: 1,
      };
      setEditing({
        ...anchor,
        path: f.path,
        initialText: "",
        draftKey: draftKeyFor(f.path, anchor),
      });
    },
    [clearViewed],
  );

  const handleEditDraft = React.useCallback((th: ReviewThread) => {
    if (th.anchor.kind !== "codeLine") return;
    const anchor: LineAnchor = {
      side: th.anchor.side,
      startLine: th.anchor.startLine,
      endLine: th.anchor.endLine,
    };
    setEditing({
      ...anchor,
      path: th.anchor.path,
      id: th.id,
      initialText: th.messages[0]?.body ?? "",
      draftKey: draftKeyFor(th.anchor.path, anchor, th.id),
    });
  }, []);

  const handleCancelEdit = React.useCallback(() => setEditing(null), []);

  const handleSubmitEdit = React.useCallback(
    (target: EditingTarget, body: string) => {
      setEditing(null);
      if (target.id) {
        void ports.updateDraft(review.id, target.id, body);
        return;
      }
      // 「自上一轮以来」左列是上一轮头：在左列开评论应存为上一轮的源侧对话串。
      if (isIncremental && target.side === "original") {
        void ports.addThread(review.id, {
          anchor: {
            kind: "codeLine",
            path: target.path,
            startLine: target.startLine,
            endLine: target.endLine,
          },
          body,
          round: prevRound,
        });
        return;
      }
      void ports.addThread(review.id, {
        anchor: {
          kind: "codeLine",
          path: target.path,
          side: target.side,
          startLine: target.startLine,
          endLine: target.endLine,
        },
        body,
      });
    },
    [isIncremental, ports, prevRound, review.id],
  );

  const handleReply = React.useCallback(
    (threadId: string, body: string) => ports.reply(review.id, threadId, body),
    [ports, review.id],
  );
  const handleResolve = React.useCallback(
    (threadId: string, resolved: boolean) =>
      ports.resolveThread(review.id, threadId, resolved),
    [ports, review.id],
  );
  const handleDeleteDraft = React.useCallback(
    (threadId: string) => ports.deleteDraft(review.id, threadId),
    [ports, review.id],
  );

  const totals = React.useMemo(
    () =>
      files.reduce(
        (acc, f) => {
          const st = fileChangedLines(f, loader.getState(f));
          return { a: acc.a + st.added, d: acc.d + st.deleted };
        },
        { a: 0, d: 0 },
      ),
    [files, loader],
  );

  if (files.length === 0 && orphanGroups.length === 0) {
    return <PreviewNotice text={t("review.diff.noChanges")} />;
  }

  const treeContent =
    files.length > 0 ? (
      <FileTree
        files={files}
        activePath={active ?? files[0].path}
        viewed={viewedSet}
        unresolvedByPath={unresolvedByPath}
        onSelect={jumpToFile}
        renderFileIcon={renderFileIcon}
      />
    ) : null;

  return (
    <div
      data-testid="review-files"
      data-mode={mode}
      className="relative flex min-h-0 flex-1 flex-col"
    >
      <ReviewFilesToolbar
        fileCount={files.length}
        totals={totals}
        mode={mode}
        narrow={narrow}
        treePressed={narrow ? drawerOpen : treeHidden === "0"}
        onToggleTree={() => {
          if (narrow) setDrawerOpen((v) => !v);
          else setTreeHidden(treeHidden === "1" ? "0" : "1");
        }}
        onChangeMode={setStoredMode}
      />

      <ReviewFilesBanners baseUpdated={baseUpdated} truncated={truncated} />

      <div className="relative flex min-h-0 flex-1">
        {!narrow && treeHidden !== "1" && treeContent ? (
          <div
            data-testid="review-tree"
            className="w-[240px] shrink-0 overflow-auto bg-chrome/60"
          >
            {treeContent}
          </div>
        ) : null}

        {narrow && drawerOpen && treeContent ? (
          <FileTreeDrawer onClose={() => setDrawerOpen(false)}>
            {treeContent}
          </FileTreeDrawer>
        ) : null}

        <div
          ref={scrollerRef}
          data-testid="review-stack"
          className="relative min-h-0 min-w-0 flex-1 overflow-auto"
        >
          {files.length === 0 ? (
            <PreviewNotice text={t("review.diff.noChanges")} />
          ) : null}

          {files.map((f) => (
            <ReviewFileSection
              key={f.path}
              file={f}
              fileState={loader.getState(f)}
              fileThreads={threadsByPath.get(f.path)!}
              roundsByN={roundsByN}
              getHistoricalContent={loader.getHistoricalContent}
              seen={viewedSet.has(f.path)}
              isNear={
                nearSet.has(f.path) ||
                forcedSet.has(f.path) ||
                editing?.path === f.path
              }
              isLargeExpanded={expandedLarge.has(f.path)}
              mode={mode}
              theme={theme}
              readOnly={readOnly}
              shownRound={shownRound}
              isIncremental={isIncremental}
              prevRound={prevRound}
              editing={editing && editing.path === f.path ? editing : null}
              threadUi={threadUi}
              fileActions={fileActions}
              measuredHeightsRef={measuredHeightsRef}
              onToggleViewed={toggleViewed}
              onExpandLarge={handleExpandLarge}
              onStartComment={handleStartComment}
              onKeyboardAddComment={handleKeyboardAddComment}
              onEditDraft={handleEditDraft}
              onDeleteDraft={handleDeleteDraft}
              onReply={handleReply}
              onResolve={handleResolve}
              onCancelEdit={handleCancelEdit}
              onSubmitEdit={handleSubmitEdit}
              onRetryLoad={loader.retry}
              onMeasure={handleMeasure}
              readDraftText={readDraftText}
              writeDraftText={writeDraftText}
              clearDraftText={clearDraftText}
            />
          ))}

          <OrphanThreadsSection
            groups={orphanGroups}
            threadUi={threadUi}
            readOnly={readOnly}
            onReply={handleReply}
            onResolve={handleResolve}
            onDeleteDraft={handleDeleteDraft}
          />
        </div>
      </div>
    </div>
  );
}
