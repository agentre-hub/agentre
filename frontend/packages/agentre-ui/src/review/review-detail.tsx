// 审阅详情页（共享）：头部 + 「概览 / 文件」两个页签。概览是时间线与信息栏，文件是代码改动（diff 经 renderFiles 插槽或默认 ReviewFiles 渲染）。
import {
  AlertCircle,
  ArrowLeft,
  CloudOff,
  MessageSquare,
  MoreHorizontal,
} from "lucide-react";
import * as React from "react";

import { PreviewSkeleton } from "../file-preview/preview-feedback";
import { useUiTranslation } from "../i18n";
import { copyTextWithToast } from "../lib/clipboard-toast";
import { formatRelativeTime } from "../lib/relative-time";
import { cn } from "../lib/utils";
import { FailureDetail } from "../transcript/failure-detail";
import { Alert, AlertDescription } from "../ui/alert";
import { Button } from "../ui/button";
import {
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
} from "../ui/dialog-shell";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";
import {
  PageHeaderAction,
  PageHeaderFrame,
  usePageHeaderSlot,
} from "../ui/page-header-slot";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "../ui/segmented-control";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../ui/select";
import { TOUCH_HIT_AREA, useTouch } from "../ui/touch";

import { WithdrawContext, WorkMark, useWorkText } from "./agent-work";
import { AttachmentPortsContext } from "./attachments";
import { StatusBadge, personName, shortSha, useHostLabel } from "./bits";
import {
  FailureText,
  ReviewFailureContext,
  useDescribeFailure,
} from "./failure";
import { useReviewInputDrafts } from "./input-drafts";
import { MentionContext } from "./mentions";
import { ReviewOverview } from "./overview";
import { ReviewFiles } from "./review-files";
import {
  ActionNotice,
  SubmitActions,
  SubmitBottom,
  useMerge,
  useReady,
  useSubmitState,
  type SubmitState,
} from "./submit-panel";
import { ThreadCard, useThreadUi, type ThreadUi } from "./thread";
import type {
  AgentWork,
  DiffRange,
  HostUnavailableReason,
  LiveSessionsMap,
  RenderFileIcon,
  ReviewDetail,
  ReviewFailure,
  ReviewFileActions,
  ReviewFileChange,
  ReviewHost,
  ReviewNav,
  ReviewPorts,
} from "./types";
import { useLiveSessions, usePortsData } from "./use-ports-data";
import { ReviewNarrowContext, useContainerNarrow } from "./use-submit-variant";
import { collectWorkConversations, deriveWork } from "./work";

export interface ReviewFilesSlotProps {
  review: ReviewDetail;
  range: DiffRange;
  files: ReviewFileChange[];
  baseCommit?: string;
  headCommit?: string;
  baseUpdated?: boolean;
  truncated?: boolean;
  ports: ReviewPorts;
  threadUi: ThreadUi;
  focusThread?: { id: string; seq: number } | null;
}

export interface ReviewDetailPageProps {
  id: string;
  ports: ReviewPorts;
  nav: ReviewNav;
  /** diff 正文渲染插槽；省略时使用默认的 ReviewFiles（@pierre/diffs）。 */
  renderFiles?: (props: ReviewFilesSlotProps) => React.ReactNode;
  renderFileIcon?: RenderFileIcon;
  fileActions?: ReviewFileActions;
  initialTab?: "overview" | "files";
  className?: string;
}

type DetailTab = "overview" | "files";

/** 图片与 diff 后到会把目标顶走：定位后继续跟到高度稳定，用户一动手就放开。返回的函数让它停下。 */
function scrollUntilSettled(
  find: () => Element | null,
  block: ScrollLogicalPosition,
): () => void {
  const until = Date.now() + 4000;
  let calm = 0;
  let last = Number.NaN;
  let stop = false;
  let timer = 0;
  const cancel = () => {
    stop = true;
  };
  const events = ["wheel", "pointerdown", "keydown", "touchstart"] as const;
  const tick = () => {
    const el = stop ? null : find();
    if (el) {
      const top = el.getBoundingClientRect().top;
      calm = Math.abs(top - last) < 1 ? calm + 1 : 0;
      if (calm === 0 && typeof el.scrollIntoView === "function") {
        el.scrollIntoView({ block });
      }
      last = el.getBoundingClientRect().top;
    }
    if (!stop && calm < 8 && Date.now() < until) {
      timer = window.setTimeout(tick, 100);
    } else {
      release();
    }
  };
  const release = () =>
    events.forEach((e) => window.removeEventListener(e, cancel, true));
  timer = window.setTimeout(() => {
    events.forEach((e) =>
      window.addEventListener(e, cancel, { capture: true, passive: true }),
    );
    tick();
  }, 30);
  return () => {
    window.clearTimeout(timer);
    release();
  };
}

export function ReviewDetailPage({
  id,
  ports,
  nav,
  renderFiles,
  renderFileIcon,
  fileActions,
  initialTab = "overview",
  className,
}: ReviewDetailPageProps) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const detail = usePortsData(ports, () => ports.get(id), [id]);
  const r = detail.data;
  const [tab, setTab] = React.useState<DetailTab>(initialTab);
  const [rangeKey, setRangeKey] = React.useState("all");
  const [focusThread, setFocusThread] = React.useState<{
    id: string;
    seq: number;
  } | null>(null);
  const [highlightChecklistId, setHighlightChecklistId] = React.useState<
    string | null
  >(null);
  const [confirmClose, setConfirmClose] = React.useState(false);
  const [actionError, setActionError] = React.useState<ReviewFailure | null>(
    null,
  );
  const describeFailure = useDescribeFailure(ports);
  // 正在看「文件」时来了新一轮：不换掉眼前的轮次，顶部提示等用户点「查看改动」才切换。
  const [pinned, setPinned] = React.useState<ReviewDetail | null>(null);

  const stale =
    tab === "files" && pinned && r && pinned.round < r.round ? pinned : null;
  const shown = React.useMemo(() => {
    if (!r) return null;
    if (!stale) return r;
    return {
      ...r,
      round: stale.round,
      rounds: r.rounds.filter((x) => x.n <= stale.round),
    };
  }, [r, stale]);

  const s = useSubmitState(r ?? undefined, ports, shown?.round);
  const m = useMerge(r ?? undefined, ports);
  const ready = useReady(r ?? undefined, ports);
  const [narrow, setRootEl] = useContainerNarrow();
  const variant = narrow ? "bottom" : "popover";
  const drafts = useReviewInputDrafts(ports, id);
  const ui = useThreadUi(id, drafts);

  // 换一次跳转或离开页面，上一次还没找到目标的就停下。
  const stopJump = React.useRef<(() => void) | null>(null);
  React.useEffect(() => () => stopJump.current?.(), [id]);

  React.useEffect(() => {
    setRangeKey("all");
    setFocusThread(null);
    setHighlightChecklistId(null);
    setConfirmClose(false);
    setActionError(null);
    setPinned(null);
  }, [id]);

  // 实时会话状态：宿主提供 liveSessions 端口时经 deriveWork 派生 AgentWork[]；否则退回 review.work。
  const conversations = React.useMemo(
    () => (r ? collectWorkConversations(r) : []),
    [r],
  );
  const live = useLiveSessions(ports, conversations);
  const work: AgentWork[] = React.useMemo(() => {
    if (!r) return [];
    if (ports.liveSessions) return deriveWork(r, live);
    return r.work ?? [];
  }, [r, ports, live]);

  React.useEffect(() => {
    if (tab !== "files") {
      setPinned(null);
    } else if (r) {
      setPinned((prev) => prev ?? r);
    }
  }, [tab, r]);

  const range: DiffRange = React.useMemo(() => {
    if (rangeKey === "all") return { kind: "all" };
    if (rangeKey === "incremental") return { kind: "incremental" };
    const n = Number(rangeKey.slice(6));
    return Number.isFinite(n) ? { kind: "round", n } : { kind: "all" };
  }, [rangeKey]);

  const shownRound = shown?.round ?? 0;
  const hasCode = Boolean(r?.code);
  const pinnedRef = React.useRef<ReviewDetail | null>(null);
  React.useLayoutEffect(() => {
    pinnedRef.current = tab === "files" ? pinned : null;
  }, [tab, pinned]);
  const filePorts = React.useMemo<ReviewPorts>(
    () => ({
      ...ports,
      subscribe: (cb) =>
        ports.subscribe(() => {
          void ports.get(id).then(
            (next) => {
              if (
                !pinnedRef.current ||
                pinnedRef.current.round === next.round
              ) {
                cb();
              }
            },
            // 读不到最新审阅时判断不了轮次是否变了：照常刷新，由文件读取自己报错。
            () => cb(),
          );
        }),
    }),
    [ports, id],
  );

  const filesData = usePortsData(
    filePorts,
    () =>
      tab === "files" && shownRound > 0 && hasCode
        ? ports.files(id, range)
        : Promise.resolve(null),
    [id, tab, hasCode, rangeKey, shownRound],
  );
  const deliverablesData = usePortsData(
    filePorts,
    () =>
      tab === "files" && shownRound > 0 && ports.deliverables
        ? ports.deliverables(id, range)
        : Promise.resolve(null),
    [id, tab, rangeKey, shownRound],
  );

  const mentionScope = React.useMemo(() => {
    const agentIds = r?.reviewers ?? [];
    return {
      agents: s.agents,
      authorId:
        r && r.origin.kind !== "me" && r.origin.agent.kind === "agent"
          ? r.origin.agent.id
          : undefined,
      reviewerIds: agentIds.flatMap((p) => (p.kind === "agent" ? [p.id] : [])),
    };
  }, [s.agents, r]);

  const withdraw = React.useCallback(
    (mid: string) => ports.withdraw(id, mid),
    [ports, id],
  );

  const attachmentPorts = React.useMemo(
    () => ({
      uploadAttachment: ports.uploadAttachment,
      attachmentUrl: ports.attachmentUrl,
      downloadAttachment: ports.downloadAttachment,
      attachmentText: ports.attachmentText,
    }),
    [ports],
  );

  const doSetClosed = React.useCallback(
    (closed: boolean) => {
      setActionError(null);
      void ports.setClosed(id, closed).catch((err: unknown) => {
        setActionError(describeFailure(err, closed ? "close" : "reopen"));
      });
    },
    [describeFailure, ports, id],
  );

  const requestClose = React.useCallback(() => {
    if (!r) return;
    const needConfirm =
      r.status === "approved" ||
      s.drafts.length > 0 ||
      s.summary.trim().length > 0;
    if (needConfirm) {
      setConfirmClose(true);
    } else {
      doSetClosed(true);
    }
  }, [r, s.drafts.length, s.summary, doSetClosed]);

  // 还没有详情可画时，手机页头也要有名字和返回，不然走不出去。
  const bareHeader = {
    title: t("review.detailTitle"),
    onBack: () => nav.toList(),
  };

  if (detail.loading && !r) {
    return (
      <PageHeaderFrame {...bareHeader}>
        <div className={cn("flex min-h-0 flex-1 flex-col", className)}>
          <PreviewSkeleton label={t("review.title")} />
        </div>
      </PageHeaderFrame>
    );
  }

  if (detail.error && !r) {
    return (
      <PageHeaderFrame {...bareHeader}>
        <div className={cn("flex min-h-0 flex-1 flex-col p-5", className)}>
          <Alert variant="destructive">
            <AlertCircle aria-hidden="true" />
            <AlertDescription className="flex items-center justify-between gap-2">
              <FailureText failure={describeFailure(detail.cause, "detail")} />
              <Button
                type="button"
                size="xs"
                variant="outline"
                onClick={detail.reload}
                className="cursor-pointer"
              >
                {t("review.retry")}
              </Button>
            </AlertDescription>
          </Alert>
        </div>
      </PageHeaderFrame>
    );
  }

  if (!r || !shown) {
    return <PageHeaderFrame {...bareHeader}>{null}</PageHeaderFrame>;
  }

  const open = r.status !== "merged" && r.status !== "closed";
  const sub: SubmitState = stale
    ? { ...s, canApprove: false, newRound: r.round }
    : s;

  const unresolvedCount = r.threads.filter(
    (c) => !c.resolved && !c.draft,
  ).length;

  const jump = (find: () => Element | null, block: ScrollLogicalPosition) => {
    stopJump.current?.();
    stopJump.current = scrollUntilSettled(find, block);
  };

  const jumpToThread = (threadId: string) => {
    setRangeKey("all");
    setTab("files");
    setFocusThread((prev) => ({ id: threadId, seq: (prev?.seq ?? 0) + 1 }));
    const escaped =
      typeof CSS !== "undefined" && typeof CSS.escape === "function"
        ? CSS.escape(threadId)
        : threadId;
    jump(
      () =>
        document.querySelector(
          `[data-testid="review-files"] [data-testid="review-thread"][data-thread-id="${escaped}"], [data-testid="review-host-unavailable"] [data-thread-id="${escaped}"]`,
        ),
      "center",
    );
  };

  const openFile = (name: string) => {
    setRangeKey("all");
    setTab("files");
    jump(
      () =>
        [
          ...document.querySelectorAll<HTMLElement>(
            "[data-review-file], [data-review-deliverable]",
          ),
        ].find(
          (x) =>
            x.dataset.name === name ||
            x.dataset.reviewDeliverable === name ||
            x.dataset.reviewFile === name ||
            x.dataset.reviewFile?.endsWith(name),
        ) ?? null,
      "start",
    );
  };

  const openChecklist = (itemId?: string) => {
    setRangeKey("all");
    setTab("files");
    setHighlightChecklistId(itemId ?? null);
    const escaped =
      itemId && typeof CSS !== "undefined" && typeof CSS.escape === "function"
        ? CSS.escape(itemId)
        : itemId;
    jump(
      () =>
        document.querySelector(
          escaped
            ? `[data-testid="checklist-item"][data-checklist-id="${escaped}"]`
            : `[data-review-deliverable="__checklist__"]`,
        ),
      escaped ? "center" : "start",
    );
  };

  const focusComposer = () => {
    const el = document.querySelector<HTMLElement>("#review-composer");
    el?.scrollIntoView({ block: "end" });
    el?.querySelector<HTMLTextAreaElement>("textarea")?.focus();
  };

  const showWork = () => {
    setTab("overview");
    jump(() => document.querySelector('[data-testid="agent-work"]'), "center");
  };

  const filesRes = filesData.data;

  return (
    <ReviewNarrowContext.Provider value={narrow}>
      <AttachmentPortsContext.Provider value={attachmentPorts}>
        <MentionContext.Provider value={mentionScope}>
          <WithdrawContext.Provider value={withdraw}>
            <ReviewFailureContext.Provider value={ports}>
              <div
                ref={setRootEl}
                data-testid="review-detail-page"
                data-review-id={r.id}
                data-status={r.status}
                className={cn(
                  "flex min-h-0 min-w-0 flex-1 flex-col",
                  className,
                )}
              >
                <DetailHeader
                  r={r}
                  work={work}
                  nav={nav}
                  onRequestClose={requestClose}
                  onReopen={() => doSetClosed(false)}
                  onShowWork={showWork}
                />

                <div className="flex shrink-0 flex-wrap items-center gap-3 px-4 py-2 sm:px-5">
                  <SegmentedControl
                    value={tab}
                    onValueChange={(v) => setTab(v as DetailTab)}
                  >
                    <SegmentedControlItem
                      value="overview"
                      data-testid="review-tab-overview"
                    >
                      {t("review.tabs.overview")}
                    </SegmentedControlItem>
                    <SegmentedControlItem
                      value="files"
                      data-testid="review-tab-files"
                      className="gap-1.5"
                    >
                      {t("review.tabs.files")}
                      {unresolvedCount > 0 ? (
                        <span
                          data-testid="review-tab-files-unresolved"
                          title={t("review.unresolved", {
                            count: unresolvedCount,
                          })}
                          aria-label={t("review.unresolved", {
                            count: unresolvedCount,
                          })}
                          className="inline-flex items-center gap-0.5 font-mono text-2xs text-primary-text tabular-nums"
                        >
                          <MessageSquare
                            className="size-3"
                            aria-hidden="true"
                          />
                          {unresolvedCount}
                        </span>
                      ) : null}
                    </SegmentedControlItem>
                  </SegmentedControl>

                  <span className="flex-1" />

                  {tab === "files" && shown.round > 1 ? (
                    <Select value={rangeKey} onValueChange={setRangeKey}>
                      <SelectTrigger
                        data-testid="review-range"
                        aria-label={t("review.range.label")}
                        className="h-7 w-auto min-w-0 cursor-pointer gap-1.5 px-2.5 text-xs data-[size=sm]:h-7"
                      >
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent align="end">
                        <SelectItem value="all" className="text-xs">
                          {hasCode
                            ? t("review.range.all", { n: shown.round })
                            : t("review.range.allDeliverable", {
                                n: shown.round,
                              })}
                        </SelectItem>
                        <SelectItem value="incremental" className="text-xs">
                          {t("review.range.incremental", {
                            from: shown.round - 1,
                            to: shown.round,
                          })}
                        </SelectItem>
                        {shown.rounds
                          .filter((x) => x.n < shown.round)
                          .reverse()
                          .map((x) => (
                            <SelectItem
                              key={x.n}
                              value={`round:${x.n}`}
                              className="text-xs"
                            >
                              {t("review.range.round", { n: x.n })}
                              {hasCode && x.head ? (
                                <span
                                  title={x.head}
                                  className="ml-1 font-mono text-2xs text-muted-foreground"
                                >
                                  {shortSha(x.head)}
                                </span>
                              ) : null}
                            </SelectItem>
                          ))}
                      </SelectContent>
                    </Select>
                  ) : null}

                  {tab === "files" && variant === "popover" ? (
                    <SubmitActions
                      r={shown}
                      s={sub}
                      m={m}
                      ready={ready}
                      work={work}
                      onJump={jumpToThread}
                      onJumpChecklist={openChecklist}
                    />
                  ) : null}

                  {tab === "overview" && open ? (
                    <Button
                      type="button"
                      size="sm"
                      data-testid="review-submit-open"
                      onClick={focusComposer}
                      className="h-7 cursor-pointer gap-1.5 text-xs"
                    >
                      {t("review.submit.title")}
                      {s.count > 0 ? (
                        <span className="rounded-full bg-primary-foreground/20 px-1.5 font-mono text-2xs leading-4">
                          {s.count}
                        </span>
                      ) : null}
                    </Button>
                  ) : null}
                </div>

                {tab === "files" && variant === "popover" ? (
                  <ActionNotice
                    r={r}
                    m={m}
                    ready={ready}
                    actionError={actionError}
                    className="pt-1 pb-2"
                  />
                ) : null}

                {stale ? (
                  <div
                    data-testid="review-new-round"
                    className="mx-4 mb-2 flex items-center sm:mx-5 gap-3 rounded-lg bg-primary-soft px-3 py-2 text-sm text-primary-text"
                  >
                    <span className="min-w-0 flex-1">
                      {t("review.work.newRound", { n: r.round })}
                    </span>
                    <Button
                      type="button"
                      size="xs"
                      data-testid="review-new-round-open"
                      onClick={() => {
                        setPinned(r);
                        setRangeKey("incremental");
                      }}
                      className="cursor-pointer"
                    >
                      {t("review.work.seeChanges")}
                    </Button>
                  </div>
                ) : null}

                <div
                  className={cn(
                    "flex min-h-0 min-w-0 flex-1 flex-col",
                    // 提交表单占满剩下的高度时，文件页的工具条不能盖到它上面。
                    isTouch && "overflow-hidden",
                  )}
                >
                  {tab === "overview" ? (
                    <ReviewOverview
                      r={r}
                      ports={ports}
                      nav={nav}
                      ui={ui}
                      s={s}
                      m={m}
                      ready={ready}
                      work={work}
                      live={live}
                      actionError={actionError}
                      onActionError={setActionError}
                      onOpenFile={openFile}
                      onOpenThread={jumpToThread}
                      onOpenChecklist={openChecklist}
                    />
                  ) : !hasCode ? (
                    deliverablesData.loading && !deliverablesData.data ? (
                      <PreviewSkeleton label={t("review.tabs.files")} />
                    ) : (
                      <ReviewFiles
                        key={`${shown.id}:${shown.round}`}
                        review={shown}
                        range={range}
                        files={[]}
                        deliverables={deliverablesData.data}
                        live={live}
                        ports={filePorts}
                        threadUi={ui}
                        drafts={drafts}
                        fileActions={fileActions}
                        renderFileIcon={renderFileIcon}
                        highlightChecklistId={highlightChecklistId}
                        onSwitchToIncremental={() => setRangeKey("incremental")}
                        onRetryDeliverables={deliverablesData.reload}
                        focusThread={focusThread}
                      />
                    )
                  ) : filesData.loading && !filesRes ? (
                    <PreviewSkeleton label={t("review.tabs.files")} />
                  ) : filesData.error && !filesRes ? (
                    <div className="p-5">
                      <Alert variant="destructive">
                        <AlertCircle aria-hidden="true" />
                        <AlertDescription className="flex items-center justify-between gap-2">
                          <FailureText
                            failure={describeFailure(filesData.cause, "files")}
                          />
                          <Button
                            type="button"
                            size="xs"
                            variant="outline"
                            onClick={filesData.reload}
                            className="cursor-pointer"
                          >
                            {t("review.retry")}
                          </Button>
                        </AlertDescription>
                      </Alert>
                    </div>
                  ) : filesRes && !filesRes.ok ? (
                    <HostUnavailableView
                      reason={filesRes.reason}
                      host={filesRes.host}
                      detail={filesRes.detail}
                      review={shown}
                      ports={ports}
                      ui={ui}
                      live={live}
                      onRetry={filesData.reload}
                    />
                  ) : filesRes && filesRes.ok ? (
                    renderFiles ? (
                      renderFiles({
                        review: shown,
                        range,
                        files: filesRes.files,
                        baseCommit: filesRes.baseCommit,
                        headCommit: filesRes.headCommit,
                        baseUpdated: filesRes.baseUpdated,
                        truncated: filesRes.truncated,
                        ports,
                        threadUi: ui,
                        focusThread,
                      })
                    ) : (
                      <ReviewFiles
                        key={`${shown.id}:${shown.round}`}
                        review={shown}
                        range={range}
                        files={filesRes.files}
                        deliverables={deliverablesData.data}
                        live={live}
                        baseCommit={filesRes.baseCommit}
                        headCommit={filesRes.headCommit}
                        baseUpdated={filesRes.baseUpdated}
                        truncated={filesRes.truncated}
                        ports={filePorts}
                        threadUi={ui}
                        drafts={drafts}
                        fileActions={fileActions}
                        renderFileIcon={renderFileIcon}
                        highlightChecklistId={highlightChecklistId}
                        onSwitchToIncremental={() => setRangeKey("incremental")}
                        onRetryDeliverables={deliverablesData.reload}
                        focusThread={focusThread}
                      />
                    )
                  ) : null}
                </div>

                {tab === "files" && variant === "bottom" ? (
                  <SubmitBottom
                    r={shown}
                    s={sub}
                    m={m}
                    ready={ready}
                    work={work}
                    actionError={actionError}
                    onJump={jumpToThread}
                    onJumpChecklist={openChecklist}
                  />
                ) : null}

                <CloseReviewDialog
                  open={confirmClose}
                  onOpenChange={setConfirmClose}
                  approved={r.status === "approved"}
                  draftCount={s.drafts.length}
                  hasUnsentSummary={s.summary.trim().length > 0}
                  onConfirm={() => {
                    setConfirmClose(false);
                    doSetClosed(true);
                  }}
                />
              </div>
            </ReviewFailureContext.Provider>
          </WithdrawContext.Provider>
        </MentionContext.Provider>
      </AttachmentPortsContext.Provider>
    </ReviewNarrowContext.Provider>
  );
}

function DetailHeader({
  r,
  work,
  nav,
  onRequestClose,
  onReopen,
  onShowWork,
}: {
  r: ReviewDetail;
  work: readonly AgentWork[];
  nav: ReviewNav;
  onRequestClose: () => void;
  onReopen: () => void;
  onShowWork: () => void;
}) {
  const { t } = useUiTranslation();
  const headerSlot = usePageHeaderSlot();
  const isTouch = useTouch();
  const workText = useWorkText();
  const [now] = React.useState(() => Date.now());
  const open = r.status !== "merged" && r.status !== "closed";
  const author =
    r.origin.kind === "me"
      ? t("review.me")
      : personName(r.origin.agent, t("review.me"));
  // 每轮的 commits 已是 base..head 全量列表，展示最新一轮的提交数而非跨轮累加。
  const latestRound = r.rounds.find((x) => x.n === r.round) ?? r.rounds.at(-1);
  const commits = latestRound?.commits.length ?? 0;

  const moreMenu = (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        {headerSlot ? (
          <PageHeaderAction
            data-testid="review-more"
            aria-label={t("review.actions.more")}
          >
            <MoreHorizontal aria-hidden="true" />
          </PageHeaderAction>
        ) : (
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            data-testid="review-more"
            aria-label={t("review.actions.more")}
            className="mt-0.5 cursor-pointer text-muted-foreground hover:text-foreground"
          >
            <MoreHorizontal aria-hidden="true" />
          </Button>
        )}
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        {r.code ? (
          <DropdownMenuItem
            onSelect={() =>
              void copyTextWithToast(r.code!.source, {
                successTitle: t("common.copied"),
              })
            }
          >
            {t("review.actions.copyBranch")}
          </DropdownMenuItem>
        ) : null}
        {open ? (
          <DropdownMenuItem
            data-testid="review-close"
            onSelect={onRequestClose}
          >
            {t("review.actions.close")}
          </DropdownMenuItem>
        ) : r.status === "closed" ? (
          <DropdownMenuItem data-testid="review-reopen" onSelect={onReopen}>
            {t("review.actions.reopen")}
          </DropdownMenuItem>
        ) : null}
      </DropdownMenuContent>
    </DropdownMenu>
  );
  const Title = headerSlot ? "h2" : "h1";

  return (
    <>
      {headerSlot?.({
        title:
          r.number !== undefined
            ? `${t("review.detailTitle")} #${r.number}`
            : t("review.detailTitle"),
        onBack: () => nav.toList(),
        actions: moreMenu,
      })}
      <header className="shrink-0 px-4 pt-3 pb-2 sm:px-5">
        {headerSlot ? null : (
          <Button
            type="button"
            variant="ghost"
            size="xs"
            data-testid="review-back"
            onClick={() => nav.toList()}
            className="-ml-2 cursor-pointer text-muted-foreground"
          >
            <ArrowLeft aria-hidden="true" />
            {t("review.back")}
          </Button>
        )}
        <div
          className={cn(
            "mt-1 flex min-w-0 items-start gap-2",
            headerSlot && "mt-0",
          )}
        >
          <Title
            data-selectable-text="true"
            className="min-w-0 text-xl leading-7 font-semibold break-words"
          >
            {r.title}{" "}
            {r.number !== undefined ? (
              <span className="font-normal text-muted-foreground">
                #{r.number}
              </span>
            ) : null}
          </Title>
          <span className="flex-1" />
          {headerSlot ? null : moreMenu}
        </div>
        <div
          data-testid="review-meta"
          className="mt-2 flex flex-wrap items-center gap-x-2 gap-y-1 text-sm text-muted-foreground"
        >
          <StatusBadge
            status={r.status}
            className="mr-1 h-7 gap-1.5 px-3 text-sm [&_svg]:size-4"
          />
          <span className="font-semibold text-foreground">{author}</span>
          {r.code ? (
            <>
              <span>{t("review.conv.wantsMerge")}</span>
              <code
                data-selectable-text="true"
                className="rounded bg-button-fill px-1.5 py-0.5 font-mono text-xs text-foreground"
              >
                {r.code.base}
              </code>
              <span aria-hidden="true">←</span>
              <code
                data-selectable-text="true"
                className="rounded bg-button-fill px-1.5 py-0.5 font-mono text-xs text-foreground"
              >
                {r.code.source}
              </code>
              {commits > 0 ? (
                <span>· {t("review.conv.commits", { count: commits })}</span>
              ) : null}
            </>
          ) : (
            <>
              <span>{t("review.conv.delivered", { round: r.round })}</span>
              <span>
                · {formatRelativeTime(latestRound?.at ?? r.updatedAt, now, t)}
              </span>
            </>
          )}
          {work.map((w) => (
            <button
              key={`${w.agent.id}-${w.role}`}
              type="button"
              data-testid="review-work-chip"
              data-state={w.state}
              onClick={onShowWork}
              className={cn(
                isTouch && TOUCH_HIT_AREA,
                "inline-flex h-6 cursor-pointer items-center gap-1.5 rounded-full px-2.5 text-xs font-medium transition-colors focus-visible:focus-outline",
                w.state === "waiting"
                  ? "bg-status-waiting-bg text-status-waiting-text"
                  : "bg-button-fill text-foreground hover:bg-button-fill-hover",
                // 换行后上下两颗的点按区不能叠在一起。
                isTouch && "my-2.5",
              )}
            >
              <WorkMark w={w} className="size-3.5" />
              <span>
                {personName(w.agent, t("review.me"))} {workText(w)}
              </span>
            </button>
          ))}
        </div>
      </header>
    </>
  );
}

function HostUnavailableView({
  reason,
  host,
  detail,
  review,
  ports,
  ui,
  live,
  onRetry,
}: {
  reason: HostUnavailableReason;
  host: ReviewHost;
  detail?: string;
  review: ReviewDetail;
  ports: ReviewPorts;
  ui: ThreadUi;
  live: LiveSessionsMap;
  onRetry: () => void;
}) {
  const { t } = useUiTranslation();
  const hostLabel = useHostLabel()(host);
  const readOnly = review.status === "merged" || review.status === "closed";

  return (
    <div
      data-testid="review-host-unavailable"
      data-reason={reason}
      className="min-h-0 flex-1 overflow-y-auto px-4 py-6 sm:px-5"
    >
      <div className="mx-auto flex max-w-[760px] flex-col gap-4">
        <Alert>
          <CloudOff aria-hidden="true" />
          <AlertDescription className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <p>
                {t(`review.hostUnavailable.${reason}`, { name: hostLabel })}
              </p>
              <FailureDetail
                detail={detail}
                className="mt-0.5 text-2xs text-muted-foreground"
              />
            </div>
            <Button
              type="button"
              size="xs"
              variant="outline"
              data-testid="review-host-retry"
              onClick={onRetry}
              className="cursor-pointer"
            >
              {t("review.hostUnavailable.retry")}
            </Button>
          </AlertDescription>
        </Alert>

        {review.threads.length > 0 ? (
          <section>
            <h2 className="mb-2 text-xs font-semibold text-muted-foreground">
              {t("review.hostUnavailable.threads")} ({review.threads.length})
            </h2>
            <div className="flex flex-col gap-2">
              {review.threads.map((th) => (
                <ThreadCard
                  key={th.id}
                  thread={th}
                  ui={ui}
                  live={live}
                  readOnly={readOnly}
                  onReply={(input) => ports.reply(review.id, th.id, input)}
                  onResolve={(v) => ports.resolveThread(review.id, th.id, v)}
                />
              ))}
            </div>
          </section>
        ) : null}
      </div>
    </div>
  );
}

function CloseReviewDialog({
  open,
  onOpenChange,
  approved,
  draftCount,
  hasUnsentSummary,
  onConfirm,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  approved: boolean;
  draftCount: number;
  hasUnsentSummary: boolean;
  onConfirm: () => void;
}) {
  const { t } = useUiTranslation();
  const body =
    approved && draftCount > 0
      ? t("review.closeConfirm.approvedAndDrafts", { count: draftCount })
      : approved
        ? t("review.closeConfirm.approved")
        : draftCount > 0
          ? t("review.closeConfirm.drafts", { count: draftCount })
          : t("review.closeConfirm.unsentSummary");

  return (
    <DialogShell open={open} onOpenChange={onOpenChange}>
      <DialogShellHeader title={t("review.closeConfirm.title")} />
      <DialogShellBody>
        <p className="text-sm text-muted-foreground">{body}</p>
        {hasUnsentSummary && (approved || draftCount > 0) ? (
          <p className="mt-2 text-xs text-muted-foreground">
            {t("review.closeConfirm.unsentSummary")}
          </p>
        ) : null}
      </DialogShellBody>
      <DialogShellFooter>
        <Button
          type="button"
          variant="ghost"
          size="sm"
          onClick={() => onOpenChange(false)}
          className="cursor-pointer"
        >
          {t("review.closeConfirm.cancel")}
        </Button>
        <DialogShellSubmit
          variant="destructive"
          data-testid="review-close-confirm"
          onClick={onConfirm}
        >
          {t("review.closeConfirm.confirm")}
        </DialogShellSubmit>
      </DialogShellFooter>
    </DialogShell>
  );
}
