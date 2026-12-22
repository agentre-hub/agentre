// 文件页：所有改动文件纵向堆叠（GitHub「Files changed」），吸顶文件头、
// 「已看」折叠持久化、左侧文件树（可隐藏 / 窄屏抽屉）、统一与并排视图、
// 懒加载文件内容 + 视口外占位、跨轮过时与已不在列表中的对话串。
import { FileCode2 } from "lucide-react";
import * as React from "react";

import { PreviewNotice } from "../file-preview/preview-feedback";
import { useUiTranslation } from "../i18n";

import {
  CHECKLIST_KEY,
  DeliverableCards,
  DeliverableTreeRows,
  NOTE_KEY,
} from "./deliverables-view";
import { useFileContentLoader } from "./file-loader";
import {
  ReviewInputDraftsContext,
  useReviewInputDrafts,
  type ReviewInputDrafts,
} from "./input-drafts";
import { draftKeyFor, useLineDrafts, type EditingTarget } from "./line-drafts";
import {
  deliverableViewedKey,
  extractSnippet,
  isAttachmentLineCommentable,
  threadMatchesDeliverable,
  threadMatchesFile,
} from "./outdated";
import {
  LARGE_FILE_LINE_THRESHOLD,
  OrphanThreadsSection,
  ReviewFilesBanners,
  ReviewFilesToolbar,
  fileChangedLines,
} from "./review-file-notices";
import { ReviewFileSection } from "./review-file-section";
import { FileTree, FileTreeDrawer } from "./review-file-tree";
import { useNotifyFailure } from "./failure";
import { type ThreadUi } from "./thread";
import type {
  Attachment,
  ChecklistEvidence,
  DeliverablesResult,
  DiffRange,
  DiffViewMode,
  LineAnchor,
  LiveSessionsMap,
  RenderFileIcon,
  ReplyThreadInput,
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
import { ReviewNarrowContext, useContainerNarrow } from "./use-submit-variant";
import { loadViewedDeliverables, saveViewedDeliverables } from "./viewed-store";

export { LARGE_FILE_LINE_THRESHOLD };

const MODE_KEY = "agentre.review.diffMode";
const TREE_KEY = "agentre.review.treeHidden";

export interface ReviewFilesProps {
  review: ReviewDetail;
  range: DiffRange;
  files: ReviewFileChange[];
  deliverables?: DeliverablesResult | null;
  live?: LiveSessionsMap;
  baseCommit?: string;
  headCommit?: string;
  baseUpdated?: boolean;
  truncated?: boolean;
  ports: ReviewPorts;
  threadUi: ThreadUi;
  /** 详情页那份未发送内容；不给时按 ports 自己取。 */
  drafts?: ReviewInputDrafts;
  fileActions?: ReviewFileActions;
  renderFileIcon?: RenderFileIcon;
  highlightChecklistId?: string | null;
  onSwitchToIncremental?: () => void;
  onRetryDeliverables?: () => void;
  /** 从提交面板草稿清单或概览跳转过来时，强制加载/展开目标文件并滚到对应对话串。 */
  focusThread?: { id: string; seq: number } | null;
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
  deliverables,
  live,
  baseCommit,
  headCommit,
  baseUpdated,
  truncated,
  ports,
  threadUi,
  drafts: pageDrafts,
  fileActions,
  renderFileIcon = defaultFileIcon,
  highlightChecklistId,
  onSwitchToIncremental,
  onRetryDeliverables,
  focusThread,
}: ReviewFilesProps) {
  const { t } = useUiTranslation();
  const theme = useSafeEffectiveTheme();
  const [selfNarrow, setRootEl] = useContainerNarrow();
  const ctxNarrow = React.useContext(ReviewNarrowContext);
  const narrow = ctxNarrow ?? selfNarrow;

  const [storedMode, setStoredMode] = useStoredState<DiffViewMode>(
    MODE_KEY,
    "unified",
  );
  const mode: DiffViewMode = narrow ? "unified" : storedMode;
  const [treeHidden, setTreeHidden] = useStoredState<"0" | "1">(TREE_KEY, "0");
  const [drawerOpen, setDrawerOpen] = React.useState(false);

  const [expandedLarge, setExpandedLarge] = React.useState<Set<string>>(
    () => new Set(),
  );
  const [forcedSet, setForcedSet] = React.useState<Set<string>>(
    () => new Set(),
  );
  const [viewedDeliv, setViewedDeliv] = React.useState<Set<string>>(() =>
    loadViewedDeliverables(review.id),
  );
  React.useEffect(() => {
    setViewedDeliv(loadViewedDeliverables(review.id));
  }, [review.id]);

  const files = React.useMemo(() => sortFiles(rawFiles), [rawFiles]);
  const rKey = rangeKeyOf(range);
  const isIncremental = range.kind === "incremental";
  const prevRound = Math.max(1, review.round - 1);
  const readOnly =
    review.status === "merged" ||
    review.status === "closed" ||
    range.kind === "round";
  const shownRound = range.kind === "round" ? range.n : review.round;

  const ownDrafts = useReviewInputDrafts(ports, review.id);
  const drafts = pageDrafts ?? ownDrafts;
  const { editing, setEditing, readDraft, writeDraft, clearDraft } =
    useLineDrafts({
      drafts,
      scope: review.id,
      ready: true,
      round: review.round,
      rangeKey: rKey,
      paths: React.useMemo(() => files.map((f) => f.path), [files]),
      threads: review.threads,
      readOnly,
    });

  const hasNote = Boolean(
    deliverables &&
    (!isIncremental || deliverables.noteChanged !== false) &&
    (deliverables.note.trim() !== "" ||
      deliverables.noteAttachments.length > 0),
  );
  const hasChecklist = Boolean(
    deliverables &&
    (!isIncremental || deliverables.checklistChanged !== false) &&
    deliverables.checklist.length > 0,
  );
  // 「自上一轮以来」不展示未改动的附件（树、卡片、数量口径一致）。
  const delivItems = React.useMemo(() => {
    const raw = deliverables?.items ?? [];
    return isIncremental ? raw.filter((it) => it.status !== "unchanged") : raw;
  }, [deliverables?.items, isIncremental]);
  const filteredDeliverables = React.useMemo<DeliverablesResult | null>(() => {
    if (!deliverables) return null;
    return {
      ...deliverables,
      note: hasNote ? deliverables.note : "",
      noteAttachments: hasNote ? deliverables.noteAttachments : [],
      checklist: hasChecklist ? deliverables.checklist : [],
      items: delivItems,
    };
  }, [deliverables, delivItems, hasChecklist, hasNote]);
  const hasDeliverableSection =
    hasNote || hasChecklist || delivItems.length > 0;
  const firstDeliverableKey = hasNote
    ? NOTE_KEY
    : hasChecklist
      ? CHECKLIST_KEY
      : (delivItems[0]?.name ?? null);

  // 高度测量放在 ref 里，避免测量触发整页重绘。
  const measuredHeightsRef = React.useRef<Record<string, number>>({});
  const scrollerRef = React.useRef<HTMLDivElement>(null);

  const handleMeasure = React.useCallback((path: string, height: number) => {
    const prev = measuredHeightsRef.current[path];
    if (prev !== undefined && Math.abs(prev - height) < 4) return;
    measuredHeightsRef.current[path] = height;
  }, []);

  const { active, selectActive, nearSet } = useReviewFilesViewport(
    scrollerRef,
    files,
    firstDeliverableKey,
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
      deliverableItems: deliverables?.items,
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

  // 视口附近文件高优先级加载，离视口远的文件低优先级后台预取（供浏览器 Cmd+F 查找到未挂载 Pierre 的文本）。
  React.useEffect(() => {
    const offscreen: ReviewFileChange[] = [];
    for (const f of files) {
      if (viewedSet.has(f.path)) continue;
      const stats = fileChangedLines(f);
      const isLarge =
        stats.added + stats.deleted > LARGE_FILE_LINE_THRESHOLD &&
        !expandedLarge.has(f.path);
      if (isLarge) continue;
      const isNear = nearSet.has(f.path) || forcedSet.has(f.path);
      if (isNear) {
        loader.requestLoad(f, "high");
      } else {
        offscreen.push(f);
      }
    }
    for (const f of offscreen) {
      loader.requestLoad(f, "low");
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
      selectActive(path);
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
    [selectActive],
  );

  // 文件的「已查看」按内容版本记；说明和清单每轮都是新的一份，按轮次记。
  const viewedStoreKey = React.useCallback(
    (key: string) =>
      key === NOTE_KEY || key === CHECKLIST_KEY ? `${key}@${shownRound}` : key,
    [shownRound],
  );
  const viewedDelivShown = React.useMemo(() => {
    const shown = new Set(viewedDeliv);
    for (const key of [NOTE_KEY, CHECKLIST_KEY]) {
      if (viewedDeliv.has(viewedStoreKey(key))) shown.add(key);
    }
    return shown;
  }, [viewedDeliv, viewedStoreKey]);

  const toggleViewedDeliv = React.useCallback(
    (key: string) => {
      const stored = viewedStoreKey(key);
      setViewedDeliv((prev) => {
        const next = new Set(prev);
        if (!next.delete(stored)) next.add(stored);
        saveViewedDeliverables(review.id, next);
        return next;
      });
    },
    [review.id, viewedStoreKey],
  );

  const jumpToDeliverable = React.useCallback(
    (key: string) => {
      const matched = delivItems.find((it) => it.name === key || it.id === key);
      const viewedKey = matched
        ? deliverableViewedKey(matched)
        : viewedStoreKey(key);
      setViewedDeliv((prev) => {
        if (!prev.has(viewedKey)) return prev;
        const next = new Set(prev);
        next.delete(viewedKey);
        saveViewedDeliverables(review.id, next);
        return next;
      });
      selectActive(matched ? matched.name : key);
      setDrawerOpen(false);
      const el = scrollerRef.current;
      const lookup = matched ? matched.name : key;
      const escaped =
        typeof CSS !== "undefined" && typeof CSS.escape === "function"
          ? CSS.escape(lookup)
          : lookup;
      const sec =
        el?.querySelector<HTMLElement>(
          `[data-review-deliverable][data-name="${escaped}"]`,
        ) ??
        el?.querySelector<HTMLElement>(
          `[data-review-deliverable="${escaped}"]`,
        );
      if (el && sec) {
        if (typeof el.scrollTo === "function") {
          el.scrollTo({ top: sec.offsetTop, behavior: "smooth" });
        } else if (typeof sec.scrollIntoView === "function") {
          sec.scrollIntoView({ block: "start" });
        }
      }
    },
    [delivItems, review.id, selectActive, viewedStoreKey],
  );

  const handleJumpEvidence = React.useCallback(
    (ev: ChecklistEvidence) => {
      if (ev.kind === "attachment") {
        const matched = delivItems.find(
          (it) => it.name === ev.label || it.id === ev.attachmentId,
        );
        jumpToDeliverable(matched ? matched.name : ev.attachmentId);
      } else if (ev.kind === "file") {
        const matched = files.find(
          (f) => f.path === ev.path || f.path.endsWith(ev.path),
        );
        if (matched) jumpToFile(matched.path);
      }
    },
    [delivItems, files, jumpToDeliverable, jumpToFile],
  );

  // 响应从提交面板草稿清单或概览跳到某条对话串（含交付物与孤立对话串）：展开目标、触发加载、滚动定位。
  React.useEffect(() => {
    if (!focusThread) return;
    const target = review.threads.find((th) => th.id === focusThread.id);
    if (!target) return;
    if (target.anchor.kind === "codeLine") {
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
    } else if (target.anchor.kind === "checklistItem") {
      jumpToDeliverable(CHECKLIST_KEY);
    } else {
      const matched = delivItems.find((it) =>
        threadMatchesDeliverable(target, it),
      );
      if (matched) {
        jumpToDeliverable(matched.name);
      }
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
        initialAttachments: [],
        draftKey: draftKeyFor(path, anchor),
      });
    },
    [setEditing],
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
        initialAttachments: [],
        draftKey: draftKeyFor(f.path, anchor),
      });
    },
    [setEditing, clearViewed],
  );

  const handleEditDraft = React.useCallback(
    (th: ReviewThread, filePath: string, mappedAnchor?: LineAnchor) => {
      if (th.anchor.kind !== "codeLine") return;
      const anchor: LineAnchor = mappedAnchor ?? {
        side: th.anchor.side,
        startLine: th.anchor.startLine,
        endLine: th.anchor.endLine,
      };
      setEditing({
        ...anchor,
        path: filePath,
        id: th.id,
        initialText: th.messages[0]?.body ?? "",
        initialAttachments: th.messages[0]?.attachments ?? [],
        draftKey: draftKeyFor(filePath, anchor, th.id),
      });
    },
    [setEditing],
  );

  const handleCancelEdit = React.useCallback(
    () => setEditing(null),
    [setEditing],
  );

  const handleSubmitEdit = React.useCallback(
    (target: EditingTarget, body: string, attachments?: Attachment[]) => {
      let req: Promise<void>;
      const file = files.find((f) => f.path === target.path);
      const state = file ? loader.getState(file) : undefined;
      const loaded = state?.status === "loaded" ? state : undefined;
      const sideText =
        target.side === "original"
          ? (loaded?.original ?? file?.original)
          : (loaded?.modified ?? file?.modified);
      const snippet = extractSnippet(
        sideText,
        target.startLine,
        target.endLine,
      );
      if (target.id) {
        req = attachments
          ? ports.updateDraft(review.id, target.id, body, attachments)
          : ports.updateDraft(review.id, target.id, body);
      } else if (isIncremental && target.side === "original") {
        // 「自上一轮以来」左列是上一轮头：在左列开评论应存为上一轮的源侧对话串，
        // 重命名文件在上一轮用的是 oldPath。
        const anchorPath = file?.oldPath ?? target.path;
        req = ports.addThread(review.id, {
          anchor: {
            kind: "codeLine",
            path: anchorPath,
            startLine: target.startLine,
            endLine: target.endLine,
          },
          body,
          ...(snippet !== undefined ? { snippet } : {}),
          ...(attachments ? { attachments } : {}),
          round: prevRound,
        });
      } else {
        req = ports.addThread(review.id, {
          anchor: {
            kind: "codeLine",
            path: target.path,
            ...(target.side ? { side: target.side } : {}),
            startLine: target.startLine,
            endLine: target.endLine,
          },
          body,
          ...(snippet !== undefined ? { snippet } : {}),
          ...(attachments ? { attachments } : {}),
        });
      }
      return Promise.resolve(req).then(() => {
        setEditing(null);
      });
    },
    [setEditing, files, isIncremental, loader, ports, prevRound, review.id],
  );

  const handleReply = React.useCallback(
    (threadId: string, input: ReplyThreadInput) =>
      ports.reply(review.id, threadId, input),
    [ports, review.id],
  );
  const handleResolve = React.useCallback(
    (threadId: string, resolved: boolean) =>
      ports.resolveThread(review.id, threadId, resolved),
    [ports, review.id],
  );
  const notifyFailure = useNotifyFailure(ports);
  const handleDeleteDraft = React.useCallback(
    (threadId: string) =>
      notifyFailure(ports.deleteDraft(review.id, threadId), "deleteDraft"),
    [notifyFailure, ports, review.id],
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

  const unresolvedDelivOf = React.useCallback(
    (name: string) =>
      visibleThreads.filter(
        (th) => !th.resolved && threadMatchesDeliverable(th, { id: "", name }),
      ).length,
    [visibleThreads],
  );
  const checklistUnresolved = React.useMemo(
    () =>
      visibleThreads.filter(
        (th) => !th.resolved && th.anchor.kind === "checklistItem",
      ).length,
    [visibleThreads],
  );

  const showGroupLabels = hasDeliverableSection && files.length > 0;
  const deliverableCount =
    (hasNote ? 1 : 0) + (hasChecklist ? 1 : 0) + delivItems.length;
  const totalCount = deliverableCount + files.length;
  const showDiffModeToggle =
    files.length > 0 ||
    (isIncremental &&
      delivItems.some(
        (it) =>
          isAttachmentLineCommentable(it) &&
          it.status === "modified" &&
          it.original !== it.modified,
      ));

  if (totalCount === 0 && orphanGroups.length === 0) {
    return <PreviewNotice text={t("review.diff.noChanges")} />;
  }

  const treeContent =
    hasDeliverableSection || files.length > 0 ? (
      hasDeliverableSection ? (
        <div
          role="tree"
          aria-label={t("review.tabs.files")}
          className="flex flex-col gap-0.5 px-2 py-2"
        >
          {showGroupLabels ? (
            <p
              data-testid="tree-group-deliverables"
              className="px-2 pt-0.5 pb-1 text-2xs font-semibold tracking-wide text-muted-foreground"
            >
              {t("review.deliverable.groupDeliverables")}
            </p>
          ) : null}
          <DeliverableTreeRows
            hasNote={hasNote}
            hasChecklist={hasChecklist}
            checklistUnresolved={checklistUnresolved}
            items={delivItems}
            activeKey={active ?? firstDeliverableKey}
            viewed={viewedDelivShown}
            commentCount={unresolvedDelivOf}
            onSelect={jumpToDeliverable}
          />
          {files.length > 0 ? (
            <>
              {showGroupLabels ? (
                <p
                  data-testid="tree-group-code"
                  className="px-2 pt-3 pb-1 text-2xs font-semibold tracking-wide text-muted-foreground"
                >
                  {t("review.deliverable.groupCode")}
                </p>
              ) : null}
              <FileTree
                files={files}
                activePath={active ?? files[0].path}
                viewed={viewedSet}
                unresolvedByPath={unresolvedByPath}
                onSelect={jumpToFile}
                renderFileIcon={renderFileIcon}
              />
            </>
          ) : null}
        </div>
      ) : (
        <FileTree
          files={files}
          activePath={active ?? files[0].path}
          viewed={viewedSet}
          unresolvedByPath={unresolvedByPath}
          onSelect={jumpToFile}
          renderFileIcon={renderFileIcon}
        />
      )
    ) : null;

  return (
    <div
      ref={setRootEl}
      data-testid="review-files"
      data-mode={mode}
      className="relative flex min-h-0 flex-1 flex-col"
    >
      <ReviewFilesToolbar
        fileCount={delivItems.length + files.length}
        totals={totals}
        showStats={files.length > 0}
        showDiffModeToggle={showDiffModeToggle}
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
          {hasDeliverableSection && filteredDeliverables ? (
            <ReviewInputDraftsContext.Provider value={drafts}>
              <DeliverableCards
                review={review}
                deliverables={filteredDeliverables}
                range={range}
                mode={mode}
                theme={theme}
                threads={visibleThreads}
                ui={threadUi}
                live={live}
                viewed={viewedDelivShown}
                readOnly={readOnly}
                highlightChecklistId={highlightChecklistId}
                onToggleViewed={toggleViewedDeliv}
                onRetry={() => onRetryDeliverables?.()}
                onSwitchToIncremental={onSwitchToIncremental}
                onJumpEvidence={handleJumpEvidence}
                ports={ports}
              />
            </ReviewInputDraftsContext.Provider>
          ) : null}

          {files.length === 0 &&
          !hasDeliverableSection &&
          orphanGroups.length === 0 ? (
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
              readDraft={readDraft}
              writeDraft={writeDraft}
              clearDraft={clearDraft}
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
