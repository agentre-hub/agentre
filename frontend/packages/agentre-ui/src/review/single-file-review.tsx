// 单文件审阅区块的独立封装：自带审阅详情、文件列表与单文件按需加载、本地草稿与行间评论交互，
// 供桌面端在对话编辑区里直接打开某一代码文件的 diff 并写行评论。
import { AlertCircle, CloudOff, FileCode2, Loader2 } from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { FailureDetail } from "../transcript/failure-detail";
import { Alert, AlertDescription } from "../ui/alert";
import { Button } from "../ui/button";

import { WithdrawContext } from "./agent-work";
import { AttachmentPortsContext } from "./attachments";
import { useHostLabel } from "./bits";
import { useFileContentLoader } from "./file-loader";
import { MentionContext } from "./mentions";
import { useReviewInputDrafts } from "./input-drafts";
import { draftKeyFor, useLineDrafts, type EditingTarget } from "./line-drafts";
import { extractSnippet, threadMatchesFile } from "./outdated";
import { ReviewFileSection } from "./review-file-section";
import {
  FailureText,
  ReviewFailureContext,
  useDescribeFailure,
  useNotifyFailure,
} from "./failure";
import { useThreadUi } from "./thread";
import type {
  Attachment,
  DiffRange,
  DiffViewMode,
  FilesResult,
  LineAnchor,
  ReplyThreadInput,
  ReviewAgent,
  ReviewDetail,
  ReviewFileActions,
  ReviewPorts,
  ReviewThread,
} from "./types";
import { usePortsData } from "./use-ports-data";
import { useViewedFiles } from "./use-review-files-viewport";

const DEFAULT_RANGE: DiffRange = { kind: "all" };

function rangeKeyOf(range: DiffRange): string {
  return range.kind === "round" ? `round:${range.n}` : range.kind;
}

export interface SingleFileReviewProps {
  reviewId: string;
  path: string;
  ports: ReviewPorts;
  theme: "light" | "dark";
  mode?: DiffViewMode;
  range?: DiffRange;
  fileActions?: ReviewFileActions;
  className?: string;
}

export function SingleFileReview({
  reviewId,
  path,
  ports,
  theme,
  mode = "unified",
  range = DEFAULT_RANGE,
  fileActions,
  className,
}: SingleFileReviewProps) {
  const { t } = useUiTranslation();
  const hostLabel = useHostLabel();
  const describeFailure = useDescribeFailure(ports);
  const notifyFailure = useNotifyFailure(ports);
  const [retrySeq, setRetrySeq] = React.useState(0);
  const [isLargeExpanded, setIsLargeExpanded] = React.useState(false);
  const measuredHeightsRef = React.useRef<Record<string, number>>({});

  const rangeKey = rangeKeyOf(range);
  const drafts = useReviewInputDrafts(ports, reviewId);

  const reviewRes = usePortsData<ReviewDetail>(
    ports,
    () => ports.get(reviewId),
    [reviewId],
  );
  const agentsRes = usePortsData<ReviewAgent[]>(
    ports,
    () => ports.agents(),
    [],
  );
  const filesRes = usePortsData<FilesResult>(
    ports,
    () => ports.files(reviewId, range),
    [reviewId, rangeKey, retrySeq],
  );

  const review = reviewRes.data;
  const filesData = filesRes.data;
  const matchedFile = React.useMemo(() => {
    if (!filesData || !filesData.ok) return null;
    return filesData.files.find((f) => f.path === path) ?? null;
  }, [filesData, path]);

  const singleFileList = React.useMemo(
    () => (matchedFile ? [matchedFile] : []),
    [matchedFile],
  );

  const loader = useFileContentLoader({
    reviewId,
    rangeKey,
    files: singleFileList,
    baseCommit: filesData && filesData.ok ? filesData.baseCommit : undefined,
    headCommit: filesData && filesData.ok ? filesData.headCommit : undefined,
    ports,
    maxConcurrency: 2,
  });

  const { viewedSet, toggleViewed } = useViewedFiles({
    reviewId,
    files: singleFileList,
    headCommit: filesData && filesData.ok ? filesData.headCommit : undefined,
    getFileState: loader.getState,
  });

  // 自动触发当前单文件的内容加载
  React.useEffect(() => {
    if (!matchedFile) return;
    loader.requestLoad(matchedFile);
  }, [loader, matchedFile]);

  const roundsByN = React.useMemo(() => {
    const map = new Map<number, ReviewDetail["rounds"][number]>();
    for (const rd of review?.rounds ?? []) map.set(rd.n, rd);
    return map;
  }, [review?.rounds]);

  const fileThreads = React.useMemo(() => {
    if (!review || !matchedFile) return [];
    return review.threads.filter(
      (th) =>
        th.anchor.kind === "codeLine" &&
        threadMatchesFile(th.anchor.path, matchedFile),
    );
  }, [review, matchedFile]);

  // 触发历史轮次内容加载以支持跨轮过时检测
  React.useEffect(() => {
    if (!matchedFile || fileThreads.length === 0) return;
    for (const th of fileThreads) {
      if (th.anchor.kind !== "codeLine") continue;
      const rd = roundsByN.get(th.round);
      const commit = th.anchor.side === "original" ? rd?.base : rd?.head;
      if (commit) loader.requestHistorical(commit, th.anchor.path);
    }
  }, [fileThreads, loader, matchedFile, roundsByN]);

  const ui = useThreadUi(reviewId, drafts);
  const withdraw = React.useCallback(
    (mid: string) => ports.withdraw(reviewId, mid),
    [ports, reviewId],
  );

  const scope = React.useMemo(
    () => ({
      agents: agentsRes.data ?? [],
      authorId:
        review &&
        review.origin.kind !== "me" &&
        review.origin.agent.kind === "agent"
          ? review.origin.agent.id
          : undefined,
      reviewerIds: (review?.reviewers ?? []).flatMap((p) =>
        p.kind === "agent" ? [p.id] : [],
      ),
    }),
    [agentsRes.data, review],
  );

  const attachmentPorts = React.useMemo(
    () => ({
      uploadAttachment: ports.uploadAttachment,
      attachmentUrl: ports.attachmentUrl,
      downloadAttachment: ports.downloadAttachment,
    }),
    [ports.uploadAttachment, ports.attachmentUrl, ports.downloadAttachment],
  );

  const shownRound = range.kind === "round" ? range.n : (review?.round ?? 1);
  const isIncremental = range.kind === "incremental";
  const prevRound = Math.max(1, (review?.round ?? 1) - 1);
  const readOnly =
    !review || review.status === "merged" || review.status === "closed";

  const { editing, setEditing, readDraft, writeDraft, clearDraft } =
    useLineDrafts({
      drafts,
      scope: `${reviewId}|${path}`,
      ready: Boolean(review && matchedFile),
      round: review?.round ?? 1,
      rangeKey,
      paths: matchedFile ? [matchedFile.path] : [],
      threads: review?.threads ?? [],
      readOnly,
    });

  const handleStartComment = React.useCallback(
    (filePath: string, anchor: LineAnchor) => {
      setEditing({
        ...anchor,
        path: filePath,
        initialText: "",
        initialAttachments: [],
        draftKey: draftKeyFor(filePath, anchor),
      });
    },
    [setEditing],
  );

  const handleEditDraft = React.useCallback(
    (thread: ReviewThread, filePath: string, mappedAnchor?: LineAnchor) => {
      const first = thread.messages[0];
      const baseAnchor: LineAnchor =
        mappedAnchor ??
        (thread.anchor.kind === "codeLine"
          ? {
              side: thread.anchor.side,
              startLine: thread.anchor.startLine,
              endLine: thread.anchor.endLine,
            }
          : { startLine: 1, endLine: 1 });
      setEditing({
        ...baseAnchor,
        path: filePath,
        id: thread.id,
        initialText: first?.body ?? "",
        initialAttachments: first?.attachments ?? [],
        draftKey: draftKeyFor(filePath, baseAnchor, thread.id),
      });
    },
    [setEditing],
  );

  const handleSubmitEdit = React.useCallback(
    (target: EditingTarget, body: string, attachments?: Attachment[]) => {
      const state = matchedFile ? loader.getState(matchedFile) : undefined;
      const loaded = state?.status === "loaded" ? state : undefined;
      const sideText =
        target.side === "original"
          ? (loaded?.original ?? matchedFile?.original)
          : (loaded?.modified ?? matchedFile?.modified);
      const snippet = extractSnippet(
        sideText,
        target.startLine,
        target.endLine,
      );
      const req = target.id
        ? ports.updateDraft(reviewId, target.id, body, attachments)
        : ports.addThread(reviewId, {
            anchor: {
              kind: "codeLine",
              path: target.path,
              side: target.side,
              startLine: target.startLine,
              endLine: target.endLine,
            },
            body,
            ...(snippet !== undefined ? { snippet } : {}),
            ...(attachments ? { attachments } : {}),
            ...(isIncremental && target.side === "original"
              ? { round: prevRound }
              : { round: shownRound }),
          });
      return req.then(() => {
        setEditing(null);
      });
    },
    [
      setEditing,
      isIncremental,
      loader,
      matchedFile,
      ports,
      prevRound,
      reviewId,
      shownRound,
    ],
  );

  const handleDeleteDraft = React.useCallback(
    (tid: string) =>
      notifyFailure(ports.deleteDraft(reviewId, tid), "deleteDraft"),
    [notifyFailure, ports, reviewId],
  );

  const handleReply = React.useCallback(
    (tid: string, input: ReplyThreadInput) => ports.reply(reviewId, tid, input),
    [ports, reviewId],
  );

  const handleResolve = React.useCallback(
    (tid: string, resolved: boolean) =>
      ports.resolveThread(reviewId, tid, resolved),
    [ports, reviewId],
  );

  if (!review || !filesData) {
    const loadError = reviewRes.error ?? filesRes.error;
    const loadFailure = reviewRes.error
      ? describeFailure(reviewRes.cause, "detail")
      : describeFailure(filesRes.cause, "files");
    if (loadError) {
      return (
        <div
          data-testid="single-file-review"
          className={cn("flex min-h-0 min-w-0 flex-1 flex-col p-4", className)}
        >
          <Alert variant="destructive" data-testid="single-file-review-error">
            <AlertCircle aria-hidden="true" />
            <AlertDescription className="flex flex-wrap items-center justify-between gap-2">
              <FailureText failure={loadFailure} />
              <Button
                type="button"
                variant="outline"
                size="sm"
                data-testid="single-file-review-retry"
                className="h-7 shrink-0 cursor-pointer text-2xs"
                onClick={() => {
                  if (reviewRes.error) reviewRes.reload();
                  if (filesRes.error) filesRes.reload();
                }}
              >
                {t("review.retry")}
              </Button>
            </AlertDescription>
          </Alert>
        </div>
      );
    }
    return (
      <div
        data-testid="single-file-review"
        data-loading="true"
        className={cn(
          "flex min-h-0 min-w-0 flex-1 items-center justify-center p-6",
          className,
        )}
      >
        <Loader2
          className="size-4 animate-spin text-muted-foreground motion-reduce:animate-none"
          aria-hidden="true"
        />
      </div>
    );
  }

  if (!filesData.ok) {
    return (
      <div
        data-testid="review-host-unavailable"
        className={cn(
          "flex min-h-0 min-w-0 flex-1 flex-col items-center justify-center gap-3 p-6 text-center",
          className,
        )}
      >
        <CloudOff className="size-6 text-muted-foreground" aria-hidden="true" />
        <p className="text-xs text-muted-foreground">
          {t(`review.hostUnavailable.${filesData.reason}`, {
            name: hostLabel(filesData.host),
          })}
        </p>
        <FailureDetail
          detail={filesData.detail}
          className="max-w-full text-2xs text-muted-foreground"
        />
        <Button
          type="button"
          size="sm"
          variant="outline"
          data-testid="review-host-retry"
          onClick={() => setRetrySeq((n) => n + 1)}
          className="cursor-pointer"
        >
          {t("review.hostUnavailable.retry")}
        </Button>
      </div>
    );
  }

  if (!matchedFile) {
    return (
      <div
        data-testid="single-file-review-missing"
        className={cn(
          "flex min-h-0 min-w-0 flex-1 flex-col items-center justify-center gap-2 p-6 text-center text-xs text-muted-foreground",
          className,
        )}
      >
        <FileCode2 className="size-5 opacity-60" aria-hidden="true" />
        <p>{t("review.side.fileNotFound")}</p>
      </div>
    );
  }

  const fileState = loader.getState(matchedFile);

  return (
    <AttachmentPortsContext.Provider value={attachmentPorts}>
      <MentionContext.Provider value={scope}>
        <WithdrawContext.Provider value={withdraw}>
          <ReviewFailureContext.Provider value={ports}>
            <div
              data-testid="single-file-review"
              data-review-id={reviewId}
              data-path={matchedFile.path}
              className={cn(
                "min-h-0 min-w-0 flex-1 overflow-auto p-3",
                className,
              )}
            >
              <ReviewFileSection
                file={matchedFile}
                fileState={fileState}
                fileThreads={fileThreads}
                roundsByN={roundsByN}
                getHistoricalContent={loader.getHistoricalContent}
                seen={viewedSet.has(matchedFile.path)}
                isNear={true}
                isLargeExpanded={isLargeExpanded}
                mode={mode}
                theme={theme}
                readOnly={readOnly}
                shownRound={shownRound}
                isIncremental={isIncremental}
                prevRound={prevRound}
                editing={editing}
                threadUi={ui}
                fileActions={fileActions}
                measuredHeightsRef={measuredHeightsRef}
                onToggleViewed={toggleViewed}
                onExpandLarge={() => setIsLargeExpanded(true)}
                onStartComment={handleStartComment}
                onKeyboardAddComment={(f) =>
                  handleStartComment(f.path, { startLine: 1, endLine: 1 })
                }
                onEditDraft={handleEditDraft}
                onDeleteDraft={handleDeleteDraft}
                onReply={handleReply}
                onResolve={handleResolve}
                onCancelEdit={() => setEditing(null)}
                onSubmitEdit={handleSubmitEdit}
                onRetryLoad={(f) => loader.retry(f)}
                onMeasure={(p, h) => {
                  measuredHeightsRef.current[p] = h;
                }}
                readDraft={readDraft}
                writeDraft={writeDraft}
                clearDraft={clearDraft}
              />
            </div>
          </ReviewFailureContext.Provider>
        </WithdrawContext.Provider>
      </MentionContext.Provider>
    </AttachmentPortsContext.Provider>
  );
}
