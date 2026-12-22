// 对话侧边的「审阅」工具窗（桌面端与网页端共用，从 280px 起可用）：
// 顺序：一行头（状态 + 轮次/切换器 + ↗ 在审阅模块打开）→ 完成清单 → 附件 → 代码文件清单 → 往来记录（不带代码评论正文）。
// 底部固定一行：「还有 N 条没看」+「提交意见」按钮；点开后表单盖住整列（带返回）。
// 空态：「这个会话还没有审阅」+「整理成审阅」按钮（可点 / 整理中 / 不可用带原因）。
import {
  AlertCircle,
  CloudOff,
  ExternalLink,
  FileCode2,
  Loader2,
  MessageSquare,
} from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { FailureDetail } from "../transcript/failure-detail";
import { Alert, AlertDescription } from "../ui/alert";
import { Button } from "../ui/button";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../ui/select";
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "../ui/tooltip";
import { useTouch } from "../ui/touch";

import { WithdrawContext } from "./agent-work";
import { AttachmentSection } from "./attachment-section";
import { AttachmentPortsContext } from "./attachments";
import { StatusBadge, useHostLabel } from "./bits";
import { ChecklistSection, effectiveChecklistMark } from "./checklist-rows";
import { ReviewConversation } from "./conversation";
import { ReviewInputDraftsContext, useReviewInputDrafts } from "./input-drafts";
import { MentionContext } from "./mentions";
import { fileChangedLines } from "./review-file-notices";
import {
  ActionNotice,
  Outcome,
  SubmitForm,
  useMerge,
  useSubmitState,
} from "./submit-panel";
import {
  FailureText,
  ReviewFailureContext,
  useDescribeFailure,
  useNotifyFailure,
} from "./failure";
import { useThreadUi } from "./thread";
import type {
  ChecklistEvidence,
  DeliverablesResult,
  DiffRange,
  FilesResult,
  LiveSessionsMap,
  ReviewDetail,
  ReviewFailure,
  ReviewNav,
  ReviewPorts,
  ReviewSummary,
} from "./types";
import { useLiveSessions, usePortsData } from "./use-ports-data";
import { ReviewNarrowContext } from "./use-submit-variant";
import { collectWorkConversations, deriveWork, needsMe } from "./work";

/** 「整理成审阅」按钮的三种状态。 */
export type ArrangeReviewState =
  | { state: "idle"; onArrange: () => void; error?: string }
  | {
      state: "arranging";
      agentName?: string;
      onFocusMessage?: () => void;
    }
  | { state: "unavailable"; reason: string };

/** 从对话消息点击跳转时，宿主传给侧边栏的定位目标。 */
export interface ReviewSideFocusTarget {
  reviewId: string;
  itemId?: string;
  threadId?: string;
  nonce?: number;
}

/** 等内容画出来后要滚到的位置；滚过一次（或内容齐了仍找不到）就清掉。 */
type SideJump = { kind: "item" | "thread"; id: string };

/** 筛出属于指定会话（来源会话或被指派审阅会话）的审阅，未结束的排在前面，各自按更新时间降序。 */
export function reviewsForConversation(
  reviews: readonly ReviewSummary[],
  conversation: string,
): ReviewSummary[] {
  return reviews
    .filter((r) => {
      if (
        r.origin.kind === "session" &&
        (r.origin.conversation ?? r.origin.sessionId) === conversation
      ) {
        return true;
      }
      if (r.reviewerConversations) {
        return Object.values(r.reviewerConversations).includes(conversation);
      }
      return false;
    })
    .sort((a, b) => {
      const aOpen = a.status !== "merged" && a.status !== "closed" ? 1 : 0;
      const bOpen = b.status !== "merged" && b.status !== "closed" ? 1 : 0;
      if (aOpen !== bOpen) return bOpen - aOpen;
      return b.updatedAt - a.updatedAt;
    });
}

/**
 * 纯函数圆点规则：判断指定会话是否存在待我处理的审阅（用于对话右侧工具窗图标圆点）。
 * 结合后端 needsMe 与 liveSessions 中的 waiting 状态。
 */
export function hasConversationNeedsMeReview(
  reviews: readonly ReviewSummary[],
  conversation: string,
  live?: LiveSessionsMap,
): boolean {
  const matched = reviewsForConversation(reviews, conversation);
  return matched.some((r) => {
    const work = live ? deriveWork(r, live) : (r.work ?? []);
    return needsMe(r, work);
  });
}

export interface ReviewSidePanelProps {
  /** 当前会话标识（匹配 origin.conversation / origin.sessionId 或 reviewerConversations）。 */
  conversation: string;
  ports: ReviewPorts;
  nav: ReviewNav;
  theme: "light" | "dark";
  /** 空态「整理成审阅」按钮的状态与回调。 */
  arrange?: ArrangeReviewState;
  /** 点开代码文件时的回调（桌面端在编辑区打开单文件 diff；网页端可回退到审阅模块）。 */
  onOpenCodeFile: (path: string, reviewId: string) => void;
  /** 外部定位目标（例如点左侧对话流里的审阅消息时传入）。 */
  focusTarget?: ReviewSideFocusTarget | null;
  className?: string;
}

export function ReviewSidePanel({
  conversation,
  ports,
  nav,
  theme,
  arrange,
  onOpenCodeFile,
  focusTarget,
  className,
}: ReviewSidePanelProps) {
  const { t } = useUiTranslation();
  const describeFailure = useDescribeFailure(ports);
  const listRes = usePortsData<ReviewSummary[]>(ports, () => ports.list(), [
    conversation,
  ]);
  const sessionReviews = React.useMemo(
    () => reviewsForConversation(listRes.data ?? [], conversation),
    [listRes.data, conversation],
  );

  const [selectedId, setSelectedId] = React.useState<string | null>(null);
  const [highlightChecklistId, setHighlightChecklistId] = React.useState<
    string | null
  >(null);
  const [jump, setJump] = React.useState<SideJump | null>(null);
  const appliedFocusRef = React.useRef<ReviewSideFocusTarget | number | null>(
    null,
  );

  React.useEffect(() => {
    setHighlightChecklistId(null);
    setJump(null);
  }, [conversation]);

  // 每个 focusTarget（按 nonce 或对象引用去重）最多生效一次；若目标审阅尚未出现在列表中，
  // 待其到达后应用一次，后续列表刷新不再重复选中或滚动，避免打断用户阅读。
  React.useEffect(() => {
    if (!focusTarget) return;
    const identity =
      focusTarget.nonce !== undefined ? focusTarget.nonce : focusTarget;
    if (appliedFocusRef.current === identity) return;
    if (!sessionReviews.some((r) => r.id === focusTarget.reviewId)) return;
    appliedFocusRef.current = identity;
    setSelectedId(focusTarget.reviewId);
    if (focusTarget.itemId) {
      setHighlightChecklistId(focusTarget.itemId);
      setJump({ kind: "item", id: focusTarget.itemId });
    } else if (focusTarget.threadId) {
      setJump({ kind: "thread", id: focusTarget.threadId });
    }
  }, [focusTarget, sessionReviews]);

  const activeId = React.useMemo(() => {
    if (selectedId && sessionReviews.some((r) => r.id === selectedId)) {
      return selectedId;
    }
    return sessionReviews[0]?.id ?? null;
  }, [selectedId, sessionReviews]);

  if (listRes.data === null) {
    if (listRes.error) {
      return (
        <div
          data-testid="review-side-panel"
          className={cn(
            "@container/side flex min-h-0 min-w-0 flex-1 flex-col p-3",
            className,
          )}
        >
          <Alert variant="destructive" data-testid="side-review-error">
            <AlertCircle aria-hidden="true" />
            <AlertDescription className="flex flex-wrap items-center justify-between gap-2">
              <FailureText failure={describeFailure(listRes.cause, "list")} />
              <Button
                type="button"
                variant="outline"
                size="sm"
                data-testid="side-review-retry"
                className="h-7 shrink-0 cursor-pointer text-2xs"
                onClick={listRes.reload}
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
        data-testid="review-side-panel"
        className={cn(
          "@container/side flex min-h-0 min-w-0 flex-1 items-center justify-center p-4",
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

  if (activeId === null) {
    const isArranging = arrange?.state === "arranging";
    const isUnavailable = arrange?.state === "unavailable";
    return (
      <div
        data-testid="review-side-panel"
        data-empty="true"
        className={cn(
          "@container/side flex min-h-0 min-w-0 flex-1 flex-col items-center justify-center gap-3 px-4 py-8 text-center",
          className,
        )}
      >
        <p className="text-sm font-medium text-foreground">
          {t("review.side.emptyTitle")}
        </p>
        {arrange ? (
          <>
            <Button
              type="button"
              size="sm"
              variant={isArranging ? "outline" : "default"}
              disabled={isUnavailable}
              data-testid="side-review-organize"
              data-organizing={isArranging ? "true" : undefined}
              onClick={() => {
                if (arrange.state === "idle") arrange.onArrange();
                else if (arrange.state === "arranging") {
                  arrange.onFocusMessage?.();
                }
              }}
              className="max-w-full cursor-pointer gap-1.5"
            >
              {isArranging ? (
                <>
                  <Loader2
                    className="size-3.5 shrink-0 animate-spin motion-reduce:animate-none"
                    aria-hidden="true"
                  />
                  <span className="truncate">
                    {arrange.agentName
                      ? t("review.side.organizingSent", {
                          name: arrange.agentName,
                        })
                      : t("review.side.organizing")}
                  </span>
                </>
              ) : (
                <span className="truncate">{t("review.side.organizeBtn")}</span>
              )}
            </Button>
            {isUnavailable ? (
              <p
                data-testid="side-review-arrange-reason"
                className="max-w-full text-2xs text-muted-foreground break-words"
              >
                {arrange.reason}
              </p>
            ) : null}
            {arrange.state === "idle" && arrange.error ? (
              <Alert
                variant="destructive"
                data-testid="side-review-arrange-error"
                className="w-full text-left"
              >
                <AlertCircle aria-hidden="true" />
                <AlertDescription
                  data-selectable-text="true"
                  className="break-words text-2xs"
                >
                  {arrange.error}
                </AlertDescription>
              </Alert>
            ) : null}
          </>
        ) : null}
      </div>
    );
  }

  // 按审阅 id 重挂：草稿意见、合并 / 上游重试等本地状态都属于某一份审阅，换审阅不能带过去。
  return (
    <ReviewSideBody
      key={activeId}
      reviewId={activeId}
      sessionReviews={sessionReviews}
      onSelectReview={setSelectedId}
      ports={ports}
      nav={nav}
      theme={theme}
      highlightChecklistId={highlightChecklistId}
      onHighlightChecklist={setHighlightChecklistId}
      jump={jump}
      onJump={setJump}
      onOpenCodeFile={onOpenCodeFile}
      className={className}
    />
  );
}

function ReviewSideBody({
  reviewId,
  sessionReviews,
  onSelectReview,
  ports,
  nav,
  theme,
  highlightChecklistId,
  onHighlightChecklist,
  jump,
  onJump,
  onOpenCodeFile,
  className,
}: {
  reviewId: string;
  sessionReviews: ReviewSummary[];
  onSelectReview: (id: string) => void;
  ports: ReviewPorts;
  nav: ReviewNav;
  theme: "light" | "dark";
  highlightChecklistId: string | null;
  onHighlightChecklist: (id: string | null) => void;
  jump: SideJump | null;
  onJump: (jump: SideJump | null) => void;
  onOpenCodeFile: (path: string, reviewId: string) => void;
  className?: string;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const hostLabel = useHostLabel();
  const describeFailure = useDescribeFailure(ports);
  const notifyFailure = useNotifyFailure(ports);
  const [actionError, setActionError] = React.useState<ReviewFailure | null>(
    null,
  );
  const range: DiffRange = React.useMemo(() => ({ kind: "all" }), []);
  const [retrySeq, setRetrySeq] = React.useState(0);
  const [expandedAttId, setExpandedAttId] = React.useState<string | null>(null);

  const reviewRes = usePortsData<ReviewDetail>(
    ports,
    () => ports.get(reviewId),
    [reviewId],
  );
  const review = reviewRes.data;

  const delivRes = usePortsData<DeliverablesResult | null>(
    ports,
    () =>
      ports.deliverables
        ? ports.deliverables(reviewId, range)
        : Promise.resolve(null),
    [reviewId, retrySeq],
  );
  const codeRes = usePortsData<FilesResult>(
    ports,
    () =>
      review?.code
        ? ports.files(reviewId, range)
        : Promise.resolve({ ok: true, files: [] }),
    [reviewId, Boolean(review?.code), retrySeq],
  );

  const conversations = React.useMemo(
    () => (review ? collectWorkConversations(review) : []),
    [review],
  );
  const live = useLiveSessions(ports, conversations);
  const work = React.useMemo(() => {
    if (!review) return [];
    return ports.liveSessions ? deriveWork(review, live) : (review.work ?? []);
  }, [review, ports.liveSessions, live]);

  const drafts = useReviewInputDrafts(ports, reviewId);
  const ui = useThreadUi(reviewId, drafts);
  const s = useSubmitState(review ?? undefined, ports);
  const m = useMerge(review ?? undefined, ports);
  const withdraw = React.useCallback(
    (mid: string) => ports.withdraw(review?.id ?? "", mid),
    [ports, review?.id],
  );

  const scope = React.useMemo(
    () => ({
      agents: s.agents,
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
    [s.agents, review],
  );

  const attachmentPorts = React.useMemo(
    () => ({
      uploadAttachment: ports.uploadAttachment,
      attachmentUrl: ports.attachmentUrl,
      downloadAttachment: ports.downloadAttachment,
      attachmentText: ports.attachmentText,
    }),
    [
      ports.uploadAttachment,
      ports.attachmentUrl,
      ports.downloadAttachment,
      ports.attachmentText,
    ],
  );

  // 目标要等详情和清单都画出来才找得到：内容齐了找一次，找到就滚过去，之后刷新不再滚。
  const contentReady = review !== null && !delivRes.loading && !s.open;
  React.useEffect(() => {
    if (!jump || !contentReady) return;
    const selector =
      jump.kind === "item"
        ? `[data-testid="checklist-item"][data-checklist-id="${CSS.escape(jump.id)}"]`
        : `[data-testid="review-thread"][data-thread-id="${CSS.escape(jump.id)}"]`;
    document
      .querySelector<HTMLElement>(
        `[data-testid="review-side-panel"] ${selector}`,
      )
      ?.scrollIntoView?.({ block: "center", behavior: "smooth" });
    onJump(null);
  }, [jump, contentReady, onJump]);

  const provide = (node: React.ReactNode) => (
    <ReviewNarrowContext.Provider value={true}>
      <AttachmentPortsContext.Provider value={attachmentPorts}>
        <MentionContext.Provider value={scope}>
          <ReviewInputDraftsContext.Provider value={drafts}>
            <WithdrawContext.Provider value={withdraw}>
              <ReviewFailureContext.Provider value={ports}>
                {node}
              </ReviewFailureContext.Provider>
            </WithdrawContext.Provider>
          </ReviewInputDraftsContext.Provider>
        </MentionContext.Provider>
      </AttachmentPortsContext.Provider>
    </ReviewNarrowContext.Provider>
  );

  if (!review) {
    if (reviewRes.error) {
      return provide(
        <div
          data-testid="review-side-panel"
          className={cn(
            "@container/side flex min-h-0 min-w-0 flex-1 flex-col p-3",
            className,
          )}
        >
          <Alert variant="destructive" data-testid="side-review-error">
            <AlertCircle aria-hidden="true" />
            <AlertDescription className="flex flex-wrap items-center justify-between gap-2">
              <FailureText
                failure={describeFailure(reviewRes.cause, "detail")}
              />
              <Button
                type="button"
                variant="outline"
                size="sm"
                data-testid="side-review-retry"
                className="h-7 shrink-0 cursor-pointer text-2xs"
                onClick={reviewRes.reload}
              >
                {t("review.retry")}
              </Button>
            </AlertDescription>
          </Alert>
        </div>,
      );
    }
    return provide(
      <div
        data-testid="review-side-panel"
        className={cn(
          "@container/side flex min-h-0 min-w-0 flex-1 items-center justify-center p-4",
          className,
        )}
      >
        <Loader2
          className="size-4 animate-spin text-muted-foreground motion-reduce:animate-none"
          aria-hidden="true"
        />
      </div>,
    );
  }

  const readOnly = review.status === "merged" || review.status === "closed";
  const deliv = delivRes.data;
  const checklist = deliv?.checklist ?? review.checklist ?? [];
  const attachments = deliv?.items ?? [];
  const codeFiles = codeRes.data && codeRes.data.ok ? codeRes.data.files : [];
  const unreviewedCount = checklist.filter(
    (it) => it.changed !== "removed" && !effectiveChecklistMark(it),
  ).length;
  // 切换器在窄栏里只有一行的宽度：完整标题挂在 title 上供悬停读，行内只按可用宽度省略。
  const switcherLabel =
    review.number !== undefined
      ? `#${review.number} ${review.title}`
      : review.title;

  const jumpToChecklist = (itemId: string) => {
    s.setOpen(false);
    onHighlightChecklist(itemId);
    onJump({ kind: "item", id: itemId });
  };

  const jumpToThread = (tid: string) => {
    s.setOpen(false);
    onJump({ kind: "thread", id: tid });
  };

  const handleJumpEvidence = (ev: ChecklistEvidence) => {
    if (ev.kind === "attachment") {
      const matched = attachments.find(
        (it) => it.name === ev.label || it.id === ev.attachmentId,
      );
      setExpandedAttId(matched ? matched.name : ev.attachmentId);
    } else if (ev.kind === "file") {
      onOpenCodeFile(ev.path, review.id);
    }
  };

  // 提交意见表单：点开后盖住整列（带返回）
  if (s.open) {
    return provide(
      <div
        data-testid="review-side-panel"
        data-review-id={review.id}
        data-submit-overlay="true"
        className={cn(
          "@container/side flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-sheet",
          className,
        )}
      >
        <SubmitForm
          fullHeight
          r={review}
          s={s}
          onJump={jumpToThread}
          onJumpChecklist={jumpToChecklist}
          onClose={() => s.setOpen(false)}
        />
      </div>,
    );
  }

  return provide(
    <div
      data-testid="review-side-panel"
      data-review-id={review.id}
      data-status={review.status}
      className={cn(
        "@container/side flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden",
        className,
      )}
    >
      {/* 一行头：状态 + 第 N 轮（多份审阅时变切换下拉）+ ↗ 在审阅模块打开 */}
      <div className="flex min-w-0 shrink-0 items-center gap-1.5 px-3 py-2">
        <StatusBadge status={review.status} />
        {sessionReviews.length > 1 ? (
          <Select value={review.id} onValueChange={onSelectReview}>
            <SelectTrigger
              size="sm"
              data-testid="side-review-switcher"
              aria-label={t("review.side.switchReview")}
              title={switcherLabel}
              className="h-6 min-w-0 flex-1 cursor-pointer px-2 text-xs"
            >
              {/* 编号不省略，标题自己省略：整段裁切会把标题挤成两三个字（#1 Ac）。 */}
              <SelectValue asChild>
                <span
                  data-testid="side-review-switcher-label"
                  className="flex min-w-0 items-center gap-1"
                >
                  {review.number !== undefined ? (
                    <span className="shrink-0 font-mono tabular-nums">
                      #{review.number}
                    </span>
                  ) : null}
                  <span
                    data-testid="side-review-switcher-title"
                    className="min-w-0 truncate"
                  >
                    {review.title}
                  </span>
                </span>
              </SelectValue>
            </SelectTrigger>
            <SelectContent align="start">
              {sessionReviews.map((sr) => (
                <SelectItem key={sr.id} value={sr.id} className="text-xs">
                  {sr.number !== undefined ? `#${sr.number} ` : ""}
                  {sr.title}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        ) : null}
        {/* 尾部成组、不参与收缩：切换器拿下全部剩余宽度，轮次与「在审阅模块打开」不被挤掉。 */}
        <div
          data-testid="side-review-header-end"
          className="ml-auto flex min-w-0 shrink-0 items-center gap-1.5"
        >
          <span
            data-testid="side-review-round"
            className="min-w-0 shrink-0 truncate text-2xs text-muted-foreground"
          >
            {t("review.round", { n: review.round })}
          </span>
          <TooltipProvider delayDuration={300}>
            <Tooltip>
              <TooltipTrigger asChild>
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  data-testid="side-review-open-module"
                  aria-label={t("review.side.openInModule")}
                  onClick={() => nav.toDetail(review.id)}
                  className="h-6 shrink-0 cursor-pointer gap-1 px-1.5 text-2xs text-muted-foreground hover:text-foreground"
                >
                  <ExternalLink
                    className="size-3 shrink-0"
                    aria-hidden="true"
                  />
                  <span className="@max-[340px]/side:hidden">
                    {t("review.side.openInModule")}
                  </span>
                </Button>
              </TooltipTrigger>
              <TooltipContent side="bottom">
                {t("review.side.openInModule")}
              </TooltipContent>
            </Tooltip>
          </TooltipProvider>
        </div>
      </div>

      {/* 主体：从完成清单开始，禁止水平溢出 */}
      <div
        data-testid="side-review-scroll"
        className="min-h-0 min-w-0 flex-1 space-y-5 overflow-x-hidden overflow-y-auto px-2 pb-4"
      >
        {/* 1. 完成清单 */}
        {checklist.length > 0 ? (
          <ChecklistSection
            compact
            items={checklist}
            threads={review.threads}
            ui={ui}
            live={live}
            readOnly={readOnly}
            highlightItemId={highlightChecklistId}
            onSetMark={(itemId, mark) =>
              notifyFailure(
                ports.setChecklistMark?.(review.id, itemId, mark),
                "mark",
              )
            }
            onApproveAll={() => {
              if (ports.approveAllChecklist) {
                notifyFailure(ports.approveAllChecklist(review.id), "mark");
                return;
              }
              if (!ports.setChecklistMark) return;
              for (const it of checklist) {
                if (
                  it.changed !== "removed" &&
                  it.state === "done" &&
                  !effectiveChecklistMark(it)
                ) {
                  notifyFailure(
                    ports.setChecklistMark(review.id, it.id, "approved"),
                    "mark",
                  );
                }
              }
            }}
            onAddThread={(item, body, atts) =>
              ports.addThread(review.id, {
                anchor: {
                  kind: "checklistItem",
                  itemId: item.id,
                  title: item.title,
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
            onJumpEvidence={handleJumpEvidence}
          />
        ) : null}

        {/* 2. 附件（交付物加载完成后才渲染，避免加载中把未知态误判为已移除，并支持最后一份附件被移除后仍可看到其讨论） */}
        {deliv ? (
          <AttachmentSection
            compact
            review={review}
            items={attachments}
            range={range}
            theme={theme}
            threads={review.threads}
            ui={ui}
            live={live}
            readOnly={readOnly}
            expandedId={expandedAttId}
            onExpandedChange={setExpandedAttId}
            ports={ports}
            onRetry={() => setRetrySeq((n) => n + 1)}
          />
        ) : null}

        {/* 3. 代码文件清单（宿主不可用时紧凑提示原因并允许重试） */}
        {review.code && codeRes.data && !codeRes.data.ok ? (
          <section data-testid="side-review-code-files" className="min-w-0">
            <div className="mb-1 flex items-center gap-1.5 px-1">
              <FileCode2
                className="size-3.5 shrink-0 text-muted-foreground"
                aria-hidden="true"
              />
              <h2 className="truncate text-xs font-semibold text-foreground">
                {t("review.side.codeFiles")}
              </h2>
            </div>
            <div
              data-testid="side-review-code-unavailable"
              className="flex flex-col gap-2 rounded-lg bg-field-fill px-2.5 py-2 text-2xs text-muted-foreground"
            >
              <div className="flex items-start gap-1.5">
                <CloudOff
                  className="mt-0.5 size-3.5 shrink-0"
                  aria-hidden="true"
                />
                <div className="min-w-0 flex-1 space-y-0.5">
                  <p data-selectable-text="true" className="break-words">
                    {t(`review.hostUnavailable.${codeRes.data.reason}`, {
                      name: hostLabel(codeRes.data.host),
                    })}
                  </p>
                  <FailureDetail detail={codeRes.data.detail} />
                </div>
              </div>
              <div>
                <Button
                  type="button"
                  size="xs"
                  variant="outline"
                  data-testid="side-review-code-retry"
                  onClick={() => setRetrySeq((n) => n + 1)}
                  className="cursor-pointer"
                >
                  {t("review.hostUnavailable.retry")}
                </Button>
              </div>
            </div>
          </section>
        ) : review.code && codeFiles.length > 0 ? (
          <section data-testid="side-review-code-files" className="min-w-0">
            <div className="mb-1 flex items-center gap-1.5 px-1">
              <FileCode2
                className="size-3.5 shrink-0 text-muted-foreground"
                aria-hidden="true"
              />
              <h2 className="truncate text-xs font-semibold text-foreground">
                {t("review.side.codeFiles")}
              </h2>
              <span className="shrink-0 font-mono text-2xs text-muted-foreground">
                {codeFiles.length}
              </span>
            </div>
            <ul role="list" className="flex min-w-0 flex-col gap-0.5">
              {codeFiles.map((f) => {
                const st = fileChangedLines(f, { status: "idle" });
                const thCount = review.threads.filter(
                  (c) =>
                    c.anchor.kind === "codeLine" &&
                    c.anchor.path === f.path &&
                    !c.resolved,
                ).length;
                const name = f.path.split("/").pop() ?? f.path;
                const dir = f.path.includes("/")
                  ? f.path.slice(0, f.path.lastIndexOf("/") + 1)
                  : "";
                return (
                  <li key={f.path} className="min-w-0">
                    <button
                      type="button"
                      data-testid="side-review-code-file"
                      data-path={f.path}
                      title={f.path}
                      onClick={() => onOpenCodeFile(f.path, review.id)}
                      className={cn(
                        "flex w-full min-w-0 cursor-pointer items-center gap-2 rounded-lg px-2 py-1.5 text-left text-xs transition-colors hover:bg-field-fill focus-visible:focus-outline",
                        isTouch && "min-h-11",
                      )}
                    >
                      <span className="min-w-0 flex-1 truncate font-mono">
                        <span className="font-medium text-foreground">
                          {name}
                        </span>
                        {dir ? (
                          <span className="ml-1 text-2xs text-muted-foreground">
                            {dir}
                          </span>
                        ) : null}
                      </span>
                      <span className="inline-flex shrink-0 items-center gap-1 font-mono text-2xs font-medium tabular-nums">
                        {st.added > 0 ? (
                          <span className="text-status-running-text">
                            +{st.added}
                          </span>
                        ) : null}
                        {st.deleted > 0 ? (
                          <span className="text-destructive-text">
                            −{st.deleted}
                          </span>
                        ) : null}
                      </span>
                      {thCount > 0 ? (
                        <span className="inline-flex shrink-0 items-center gap-0.5 font-mono text-2xs text-primary-text">
                          <MessageSquare
                            className="size-3"
                            aria-hidden="true"
                          />
                          {thCount}
                        </span>
                      ) : null}
                    </button>
                  </li>
                );
              })}
            </ul>
          </section>
        ) : null}

        {/* 4. 往来记录（compact 模式不展开代码评论，只显示条数） */}
        <section data-testid="review-activity" className="min-w-0 px-1">
          <h2 className="mb-2 text-xs font-semibold text-foreground">
            {t("review.section.activity")}
          </h2>
          <ReviewConversation
            compact
            review={review}
            ports={ports}
            work={work}
            live={live}
            ui={ui}
            nav={nav}
            onActionError={setActionError}
            onRestoreDraft={(restored) => {
              const body =
                typeof restored === "string" ? restored : restored.body;
              s.setSummary((v) => (v.trim() ? `${body}\n${v}` : body));
              if (
                typeof restored !== "string" &&
                restored.attachments?.length
              ) {
                s.setAttachments((prev) => [...prev, ...restored.attachments!]);
              }
              s.setOpen(true);
            }}
          />
        </section>
      </div>

      {/* 底部固定一行：「还有 N 条没看」+「提交意见」按钮 */}
      <ActionNotice
        r={review}
        m={m}
        actionError={actionError}
        className="px-3 pt-1"
      />
      <footer
        data-testid="review-action-bar"
        className="flex min-w-0 shrink-0 items-center gap-2 bg-field-fill/40 px-3 py-2"
      >
        {readOnly ? (
          // 已合并 / 已关闭：与详情页同一位置写明由谁、什么时候合并或关闭。
          <span className="min-w-0 flex-1 truncate">
            <Outcome r={review} />
          </span>
        ) : (
          <span className="min-w-0 flex-1 truncate text-2xs text-muted-foreground">
            {checklist.length > 0
              ? unreviewedCount > 0
                ? t("review.checklist.unreviewedLeft", {
                    count: unreviewedCount,
                  })
                : t("review.checklist.allReviewed")
              : t("review.round", { n: review.round })}
          </span>
        )}
        {!readOnly ? (
          <Button
            type="button"
            size="sm"
            data-testid="review-submit-open"
            onClick={() => s.setOpen(true)}
            className="shrink-0 cursor-pointer gap-1.5"
          >
            {t("review.submit.title")}
            {s.count > 0 ? (
              <span className="rounded-full bg-primary-foreground/20 px-1.5 font-mono text-2xs leading-4">
                {s.count}
              </span>
            ) : null}
          </Button>
        ) : null}
      </footer>
    </div>,
  );
}
