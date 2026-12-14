// 审阅详情页（共享）：头部 + 「概览 / 文件」两个页签。概览是时间线与信息栏，文件是代码改动（diff 经 renderFiles 插槽或默认 ReviewFiles 渲染）。
import { AlertCircle, ArrowLeft, CloudOff, MoreHorizontal } from "lucide-react";
import * as React from "react";

import { PreviewSkeleton } from "../file-preview/preview-feedback";
import { useUiTranslation } from "../i18n";
import { copyTextWithToast } from "../lib/clipboard-toast";
import { formatRelativeTime } from "../lib/relative-time";
import { cn } from "../lib/utils";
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

import { WithdrawContext, WorkMark, useWorkText } from "./agent-work";
import { AttachmentPortsContext } from "./attachments";
import { StatusBadge, personName, shortSha, useHostLabel } from "./bits";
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
  ReviewFileActions,
  ReviewFileChange,
  ReviewHost,
  ReviewNav,
  ReviewPorts,
} from "./types";
import { usePortsData } from "./use-ports-data";
import { useSubmitVariant } from "./use-submit-variant";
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

const EMPTY_LIVE: LiveSessionsMap = {};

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
  const detail = usePortsData(ports, () => ports.get(id), [id]);
  const r = detail.data;
  const [tab, setTab] = React.useState<DetailTab>(initialTab);
  const [rangeKey, setRangeKey] = React.useState("all");
  const [focusThread, setFocusThread] = React.useState<{
    id: string;
    seq: number;
  } | null>(null);
  const [confirmClose, setConfirmClose] = React.useState(false);
  const [actionError, setActionError] = React.useState<string | null>(null);
  // 正在看「文件」时来了新一轮：不换掉眼前的轮次，顶部提示等用户点「查看改动」才切换。
  const [pinned, setPinned] = React.useState<ReviewDetail | null>(null);

  const s = useSubmitState(r ?? undefined, ports);
  const m = useMerge(r ?? undefined, ports);
  const ready = useReady(r ?? undefined, ports);
  const variant = useSubmitVariant();
  const ui = useThreadUi(id);

  React.useEffect(() => {
    setRangeKey("all");
    setFocusThread(null);
    setConfirmClose(false);
    setActionError(null);
    setPinned(null);
  }, [id]);

  // 实时会话状态：宿主提供 liveSessions 端口时经 deriveWork 派生 AgentWork[]；否则退回 review.work。
  const conversations = React.useMemo(
    () => (r ? collectWorkConversations(r) : []),
    [r],
  );
  const convKey = conversations.join(",");
  const liveData = usePortsData(
    ports,
    () =>
      ports.liveSessions && conversations.length > 0
        ? Promise.resolve(ports.liveSessions(conversations))
        : Promise.resolve<LiveSessionsMap>(EMPTY_LIVE),
    [id, convKey],
  );
  const live = liveData.data ?? EMPTY_LIVE;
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

  const range: DiffRange = React.useMemo(() => {
    if (rangeKey === "all") return { kind: "all" };
    if (rangeKey === "incremental") return { kind: "incremental" };
    const n = Number(rangeKey.slice(6));
    return Number.isFinite(n) ? { kind: "round", n } : { kind: "all" };
  }, [rangeKey]);

  const shownRound = shown?.round ?? 0;
  const hasCode = Boolean(r?.code);
  const filesData = usePortsData(
    ports,
    () =>
      tab === "files" && hasCode
        ? ports.files(id, range)
        : Promise.resolve(null),
    [id, tab, hasCode, rangeKey, shownRound],
  );

  const mentionScope = React.useMemo(() => {
    const agentIds = r?.reviewers ?? (r ? [r.reviewer] : []);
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
    }),
    [ports],
  );

  const doSetClosed = React.useCallback(
    (closed: boolean) => {
      setActionError(null);
      void ports.setClosed(id, closed).catch((err: unknown) => {
        setActionError(err instanceof Error ? err.message : String(err));
      });
    },
    [ports, id],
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

  if (detail.loading && !r) {
    return (
      <div className={cn("flex min-h-0 flex-1 flex-col", className)}>
        <PreviewSkeleton label={t("review.title")} />
      </div>
    );
  }

  if (detail.error && !r) {
    return (
      <div className={cn("flex min-h-0 flex-1 flex-col p-5", className)}>
        <Alert variant="destructive">
          <AlertCircle aria-hidden="true" />
          <AlertDescription className="flex items-center justify-between gap-2">
            <span>{detail.error}</span>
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
    );
  }

  if (!r || !shown) return null;

  const open = r.status !== "merged" && r.status !== "closed";
  const sub: SubmitState = stale
    ? { ...s, canApprove: false, newRound: r.round }
    : s;

  const jumpToThread = (threadId: string) => {
    setTab("files");
    setFocusThread((prev) => ({ id: threadId, seq: (prev?.seq ?? 0) + 1 }));
  };

  const openFile = () => {
    setTab("files");
  };

  const openChecklist = () => {
    setTab("files");
  };

  const focusComposer = () => {
    const el = document.querySelector<HTMLElement>("#review-composer");
    el?.scrollIntoView({ block: "end" });
    el?.querySelector<HTMLTextAreaElement>("textarea")?.focus();
  };

  const showWork = () => {
    setTab("overview");
    window.setTimeout(() => {
      document
        .querySelector('[data-testid="agent-work"]')
        ?.scrollIntoView({ block: "center" });
    }, 50);
  };

  const filesRes = filesData.data;

  return (
    <AttachmentPortsContext.Provider value={attachmentPorts}>
      <MentionContext.Provider value={mentionScope}>
        <WithdrawContext.Provider value={withdraw}>
          <div
            data-testid="review-detail-page"
            data-review-id={r.id}
            data-status={r.status}
            className={cn("flex min-h-0 min-w-0 flex-1 flex-col", className)}
          >
            <DetailHeader
              r={r}
              work={work}
              nav={nav}
              onRequestClose={requestClose}
              onReopen={() => doSetClosed(false)}
              onShowWork={showWork}
            />

            <div className="flex shrink-0 flex-wrap items-center gap-3 px-5 py-2">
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
                >
                  {t("review.tabs.files")}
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
                        : t("review.range.allDeliverable", { n: shown.round })}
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
                className="mx-5 mb-2 flex items-center gap-3 rounded-lg bg-primary-soft px-3 py-2 text-sm text-primary-text"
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

            <div className="flex min-h-0 min-w-0 flex-1 flex-col">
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
                  onOpenFile={openFile}
                  onOpenThread={jumpToThread}
                  onOpenChecklist={openChecklist}
                />
              ) : !hasCode ? (
                <div className="flex flex-1 items-center justify-center p-8 text-sm text-muted-foreground">
                  {t("review.diff.noChanges")}
                </div>
              ) : filesData.loading && !filesRes ? (
                <PreviewSkeleton label={t("review.tabs.files")} />
              ) : filesData.error && !filesRes ? (
                <div className="p-5">
                  <Alert variant="destructive">
                    <AlertCircle aria-hidden="true" />
                    <AlertDescription className="flex items-center justify-between gap-2">
                      <span>{filesData.error}</span>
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
                    key={shown.round}
                    review={shown}
                    range={range}
                    files={filesRes.files}
                    baseCommit={filesRes.baseCommit}
                    headCommit={filesRes.headCommit}
                    baseUpdated={filesRes.baseUpdated}
                    truncated={filesRes.truncated}
                    ports={ports}
                    threadUi={ui}
                    fileActions={fileActions}
                    renderFileIcon={renderFileIcon}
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
        </WithdrawContext.Provider>
      </MentionContext.Provider>
    </AttachmentPortsContext.Provider>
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
  const workText = useWorkText();
  const [now] = React.useState(() => Date.now());
  const open = r.status !== "merged" && r.status !== "closed";
  const author =
    r.origin.kind === "me"
      ? t("review.me")
      : personName(r.origin.agent, t("review.me"));
  const commits = r.rounds.reduce((n, x) => n + x.commits.length, 0);

  return (
    <header className="shrink-0 px-5 pt-3 pb-2">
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
      <div className="mt-1 flex min-w-0 items-start gap-2">
        <h1
          data-selectable-text="true"
          className="min-w-0 text-xl leading-7 font-semibold break-words"
        >
          {r.title}{" "}
          {r.number !== undefined ? (
            <span className="font-normal text-muted-foreground">
              #{r.number}
            </span>
          ) : null}
        </h1>
        <span className="flex-1" />
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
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
            <span>· {formatRelativeTime(r.updatedAt, now, t)}</span>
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
              "inline-flex h-6 cursor-pointer items-center gap-1.5 rounded-full px-2.5 text-xs font-medium transition-colors focus-visible:focus-outline",
              w.state === "waiting"
                ? "bg-status-waiting-bg text-status-waiting-text"
                : "bg-button-fill text-foreground hover:bg-button-fill-hover",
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
      className="min-h-0 flex-1 overflow-y-auto px-5 py-6"
    >
      <div className="mx-auto flex max-w-[760px] flex-col gap-4">
        <Alert>
          <CloudOff aria-hidden="true" />
          <AlertDescription className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <p>
                {t(`review.hostUnavailable.${reason}`, { name: hostLabel })}
              </p>
              {detail ? (
                <p className="mt-0.5 text-2xs text-muted-foreground">
                  {detail}
                </p>
              ) : null}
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
                  onReply={(body, atts) =>
                    atts
                      ? ports.reply(review.id, th.id, body, atts)
                      : ports.reply(review.id, th.id, body)
                  }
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
