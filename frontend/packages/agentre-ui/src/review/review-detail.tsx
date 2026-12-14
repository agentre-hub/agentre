// 审阅详情页（共享）：页头 / 概览与文件页签 / 提交意见与合并 / 宿主不可用降级。
// diff 正文经 typed slot `renderFiles` 注入，本组件不耦合具体 diff 渲染器。
import {
  AlertCircle,
  ArrowLeft,
  Check,
  CircleDot,
  CloudOff,
  GitCommitHorizontal,
  GitMerge,
  MessageCircle,
  MessagesSquare,
  MoreHorizontal,
  RotateCcw,
  Upload,
  XCircle,
} from "lucide-react";
import * as React from "react";

import { PreviewSkeleton } from "../file-preview/preview-feedback";
import { useUiTranslation } from "../i18n";
import { formatRelativeTime } from "../lib/relative-time";
import { cn } from "../lib/utils";
import { ProjectGlyph } from "../session-index/project-glyph";
import { MarkdownText } from "../transcript/markdown-text";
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

import {
  BranchPair,
  HostChip,
  PersonAvatar,
  PersonChip,
  StatusBadge,
  TaskChip,
  isKnownUpstreamCode,
  personName,
  shortSha,
  useHostLabel,
} from "./bits";
import {
  ActionNotice,
  SubmitActions,
  SubmitBottom,
  SummaryThread,
  useMerge,
  useReady,
  useSubmitState,
} from "./submit-panel";
import { ReviewFiles } from "./review-files";
import { ThreadCard, useThreadUi, type ThreadUi } from "./thread";
import type {
  DiffRange,
  HostUnavailableReason,
  RenderFileIcon,
  ReviewDetail,
  ReviewFileActions,
  ReviewFileChange,
  ReviewHost,
  ReviewNav,
  ReviewPorts,
  TimelineEvent,
} from "./types";
import { usePortsData } from "./use-ports-data";
import { useSubmitVariant } from "./use-submit-variant";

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
  renderFiles?: (props: ReviewFilesSlotProps) => React.ReactNode;
  fileActions?: ReviewFileActions;
  renderFileIcon?: RenderFileIcon;
  initialTab?: "overview" | "files";
  className?: string;
}

export function ReviewDetailPage(props: ReviewDetailPageProps) {
  // 按审阅 id 分键，切换审阅时隔离整体意见、修改人、回复草稿与范围选择；同一审阅内切页签与重取仍保留状态。
  return <ReviewDetailInner key={props.id} {...props} />;
}

function ReviewDetailInner({
  id,
  ports,
  nav,
  renderFiles,
  fileActions,
  renderFileIcon,
  initialTab = "files",
  className,
}: ReviewDetailPageProps) {
  const { t } = useUiTranslation();
  const detail = usePortsData(ports, () => ports.get(id), [id]);
  const r = detail.data ?? undefined;
  const [tab, setTab] = React.useState<"overview" | "files">(initialTab);
  const [rangeKey, setRangeKey] = React.useState("all");
  const [actionError, setActionError] = React.useState<string | null>(null);
  const [closingBusy, setClosingBusy] = React.useState(false);
  const [closeConfirmOpen, setCloseConfirmOpen] = React.useState(false);
  const [focusThread, setFocusThread] = React.useState<{
    id: string;
    seq: number;
  } | null>(null);
  const focusSeqRef = React.useRef(0);
  const closeInFlightRef = React.useRef(false);

  const range: DiffRange = React.useMemo(
    () =>
      rangeKey === "all"
        ? { kind: "all" }
        : rangeKey === "incremental"
          ? { kind: "incremental" }
          : { kind: "round", n: Number(rangeKey.slice(6)) },
    [rangeKey],
  );

  const filesQuery = usePortsData(
    ports,
    () => ports.files(id, range),
    [id, rangeKey],
    tab === "files" && r !== undefined,
  );

  const s = useSubmitState(r, ports);
  const m = useMerge(r, ports);
  const ready = useReady(r, ports);
  const threadUi = useThreadUi();
  const variant = useSubmitVariant();

  const handleSetClosed = (closed: boolean) => {
    if (!r || closeInFlightRef.current) return;
    closeInFlightRef.current = true;
    setClosingBusy(true);
    setActionError(null);
    ports.setClosed(r.id, closed).then(
      () => {
        closeInFlightRef.current = false;
        setClosingBusy(false);
        setCloseConfirmOpen(false);
      },
      (e: unknown) => {
        closeInFlightRef.current = false;
        setClosingBusy(false);
        setActionError(e instanceof Error ? e.message : String(e));
      },
    );
  };

  const draftCount = r?.threads.filter((th) => th.draft).length ?? 0;
  const hasUnsentSummary = s.summary.trim() !== "";
  const needsCloseConfirm =
    r?.status === "approved" || draftCount > 0 || hasUnsentSummary;

  const handleRequestClose = () => {
    if (needsCloseConfirm) {
      setActionError(null);
      setCloseConfirmOpen(true);
    } else {
      handleSetClosed(true);
    }
  };

  if (detail.error && !r) {
    return (
      <div
        data-testid="review-detail-error"
        className={cn("flex min-h-0 flex-1 flex-col gap-3 p-5", className)}
      >
        <Button
          type="button"
          variant="ghost"
          size="xs"
          data-testid="review-back"
          onClick={() => nav.toList()}
          className="-ml-2 self-start cursor-pointer text-muted-foreground"
        >
          <ArrowLeft aria-hidden="true" />
          {t("review.back")}
        </Button>
        <Alert variant="destructive">
          <AlertCircle aria-hidden="true" />
          <AlertDescription className="flex items-center justify-between gap-2">
            <span data-selectable-text="true">{detail.error}</span>
            <Button
              type="button"
              variant="outline"
              size="sm"
              data-testid="review-detail-retry"
              className="h-7 shrink-0 cursor-pointer text-2xs"
              onClick={detail.reload}
            >
              {t("review.retry")}
            </Button>
          </AlertDescription>
        </Alert>
      </div>
    );
  }

  if (!r) {
    return (
      <div className={cn("flex min-h-0 flex-1 flex-col", className)}>
        <PreviewSkeleton label={t("review.title")} />
      </div>
    );
  }

  const unresolved = r.threads.filter((c) => !c.resolved && !c.draft).length;
  const readOnly = r.status === "merged" || r.status === "closed";

  // 点击草稿清单中的某一条 → 切回文件页并通知文件区展开、加载并滚到对应对话串。
  const jumpToThread = (tid: string) => {
    setTab("files");
    setRangeKey("all");
    focusSeqRef.current += 1;
    setFocusThread({ id: tid, seq: focusSeqRef.current });
    if (renderFiles) {
      let left = 30;
      const tick = () => {
        const el = document.querySelector<HTMLElement>(
          `[data-testid="review-thread"][data-thread-id="${tid}"]`,
        );
        if (el) el.scrollIntoView({ block: "center" });
        else if (left-- > 0) window.setTimeout(tick, 100);
      };
      window.setTimeout(tick, 30);
    }
  };

  const renderFilesBody = () => {
    if (filesQuery.error) {
      return (
        <HostUnavailablePanel
          review={r}
          reason="hosting"
          host={r.host}
          detail={filesQuery.error}
          onRetry={filesQuery.reload}
          ports={ports}
          threadUi={threadUi}
          readOnly={readOnly}
        />
      );
    }
    if (!filesQuery.data) {
      return <PreviewSkeleton label={t("review.tabs.files")} />;
    }
    if (!filesQuery.data.ok) {
      return (
        <HostUnavailablePanel
          review={r}
          reason={filesQuery.data.reason}
          host={filesQuery.data.host}
          detail={filesQuery.data.detail}
          onRetry={filesQuery.reload}
          ports={ports}
          threadUi={threadUi}
          readOnly={readOnly}
        />
      );
    }
    const slotProps: ReviewFilesSlotProps = {
      review: r,
      range,
      files: filesQuery.data.files,
      baseCommit: filesQuery.data.baseCommit,
      headCommit: filesQuery.data.headCommit,
      baseUpdated: filesQuery.data.baseUpdated,
      truncated: filesQuery.data.truncated,
      ports,
      threadUi,
      focusThread,
    };
    if (renderFiles) return renderFiles(slotProps);
    return (
      <ReviewFiles
        {...slotProps}
        fileActions={fileActions}
        renderFileIcon={renderFileIcon}
      />
    );
  };

  return (
    <div
      data-testid="review-detail-page"
      data-status={r.status}
      className={cn("flex min-h-0 min-w-0 flex-1 flex-col", className)}
    >
      <Header
        r={r}
        nav={nav}
        closingBusy={closingBusy}
        onRequestClose={handleRequestClose}
        onReopen={() => handleSetClosed(false)}
      />
      <div className="flex h-10 shrink-0 items-center gap-2 px-5">
        <SegmentedControl
          value={tab}
          onValueChange={(v) => setTab(v as "overview" | "files")}
          aria-label={t("review.tabs.files")}
        >
          <SegmentedControlItem
            value="overview"
            data-testid="review-tab-overview"
            className="h-7 cursor-pointer px-3 text-xs"
          >
            {t("review.tabs.overview")}
          </SegmentedControlItem>
          <SegmentedControlItem
            value="files"
            data-testid="review-tab-files"
            className="h-7 cursor-pointer gap-1.5 px-3 text-xs"
          >
            {t("review.tabs.files")}
            {unresolved > 0 ? (
              <span className="font-mono text-3xs font-normal text-muted-foreground">
                {t("review.unresolved", { count: unresolved })}
              </span>
            ) : null}
          </SegmentedControlItem>
        </SegmentedControl>
        <span className="min-w-0 flex-1" />
        {tab === "files" ? (
          <Select value={rangeKey} onValueChange={setRangeKey}>
            <SelectTrigger
              data-testid="review-range"
              aria-label={t("review.range.label")}
              className="h-7 w-auto shrink-0 cursor-pointer gap-1.5 px-2.5 text-xs font-normal data-[size=sm]:h-7 data-[size=sm]:px-2.5"
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent align="end">
              <SelectItem value="all" className="text-xs">
                {t("review.range.all", { n: r.round })}
              </SelectItem>
              {r.round > 1 ? (
                <SelectItem value="incremental" className="text-xs">
                  {t("review.range.incremental", {
                    from: r.round - 1,
                    to: r.round,
                  })}
                </SelectItem>
              ) : null}
              {r.rounds
                .filter((x) => x.n < r.round)
                .reverse()
                .map((x) => (
                  <SelectItem
                    key={x.n}
                    value={`round:${x.n}`}
                    className="text-xs"
                  >
                    {t("review.range.round", { n: x.n })}{" "}
                    <span
                      title={x.head}
                      className="ml-1 font-mono text-3xs text-muted-foreground"
                    >
                      {shortSha(x.head)}
                    </span>
                  </SelectItem>
                ))}
            </SelectContent>
          </Select>
        ) : null}
        {variant === "popover" ? (
          <SubmitActions
            r={r}
            s={s}
            m={m}
            ready={ready}
            onJump={jumpToThread}
          />
        ) : null}
      </div>
      {variant === "popover" ? (
        <ActionNotice
          r={r}
          m={m}
          ready={ready}
          actionError={actionError}
          className="pt-1 pb-2"
        />
      ) : null}
      <div className="flex min-h-0 flex-1 flex-col">
        {tab === "overview" ? (
          <Overview r={r} ports={ports} />
        ) : (
          renderFilesBody()
        )}
      </div>
      {variant === "bottom" ? (
        <SubmitBottom
          r={r}
          s={s}
          m={m}
          ready={ready}
          actionError={actionError}
          onJump={jumpToThread}
        />
      ) : null}
      <DialogShell
        open={closeConfirmOpen}
        onOpenChange={setCloseConfirmOpen}
        size="sm"
        danger
        busy={closingBusy}
      >
        <DialogShellHeader
          title={t("review.closeConfirm.title")}
          danger
          onClose={() => setCloseConfirmOpen(false)}
        />
        <DialogShellBody>
          <p className="text-xs leading-relaxed text-muted-foreground">
            {r.status === "approved" && draftCount > 0
              ? t("review.closeConfirm.approvedAndDrafts", {
                  count: draftCount,
                })
              : r.status === "approved"
                ? t("review.closeConfirm.approved")
                : draftCount > 0
                  ? t("review.closeConfirm.drafts", { count: draftCount })
                  : t("review.closeConfirm.unsentSummary")}
          </p>
        </DialogShellBody>
        <DialogShellFooter error={actionError}>
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={closingBusy}
            onClick={() => setCloseConfirmOpen(false)}
            className="cursor-pointer"
          >
            {t("review.closeConfirm.cancel")}
          </Button>
          <DialogShellSubmit
            variant="destructive"
            size="sm"
            busy={closingBusy}
            data-testid="review-close-confirm"
            onClick={() => handleSetClosed(true)}
            className="cursor-pointer"
          >
            {t("review.closeConfirm.confirm")}
          </DialogShellSubmit>
        </DialogShellFooter>
      </DialogShell>
    </div>
  );
}

function HostUnavailablePanel({
  review,
  reason,
  host,
  detail,
  onRetry,
  ports,
  threadUi,
  readOnly,
}: {
  review: ReviewDetail;
  reason: HostUnavailableReason;
  host: ReviewHost;
  detail?: string;
  onRetry: () => void;
  ports: ReviewPorts;
  threadUi: ThreadUi;
  readOnly: boolean;
}) {
  const { t } = useUiTranslation();
  const hostLabel = useHostLabel()(host);
  return (
    <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
      <div className="mx-auto flex max-w-[860px] flex-col gap-5">
        <Alert data-testid="review-host-unavailable" data-reason={reason}>
          <CloudOff aria-hidden="true" />
          <AlertDescription className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-col gap-0.5">
              <span data-selectable-text="true">
                {t(`review.hostUnavailable.${reason}`, { name: hostLabel })}
              </span>
              {detail ? (
                <span
                  data-selectable-text="true"
                  className="text-2xs text-muted-foreground"
                >
                  {detail}
                </span>
              ) : null}
            </div>
            <Button
              type="button"
              variant="outline"
              size="sm"
              data-testid="review-host-retry"
              className="h-7 shrink-0 cursor-pointer text-2xs"
              onClick={onRetry}
            >
              {t("review.hostUnavailable.retry")}
            </Button>
          </AlertDescription>
        </Alert>
        {review.threads.length > 0 ? (
          <section className="flex flex-col gap-2">
            <p className="text-2xs font-semibold tracking-wide text-muted-foreground">
              {t("review.hostUnavailable.threads")}
            </p>
            {review.threads.map((th) => (
              <div key={th.id} className="flex flex-col">
                <span
                  data-selectable-text="true"
                  className="px-3 font-mono text-3xs text-muted-foreground"
                >
                  {th.path}
                </span>
                <ThreadCard
                  thread={th}
                  ui={threadUi}
                  readOnly={readOnly}
                  onReply={(body) => ports.reply(review.id, th.id, body)}
                  onResolve={(resolved) =>
                    ports.resolveThread(review.id, th.id, resolved)
                  }
                  onDeleteDraft={
                    th.draft
                      ? () => ports.deleteDraft(review.id, th.id)
                      : undefined
                  }
                />
              </div>
            ))}
          </section>
        ) : null}
      </div>
    </div>
  );
}

function Header({
  r,
  nav,
  closingBusy,
  onRequestClose,
  onReopen,
}: {
  r: ReviewDetail;
  nav: ReviewNav;
  closingBusy: boolean;
  onRequestClose: () => void;
  onReopen: () => void;
}) {
  const { t } = useUiTranslation();
  const origin = r.origin;
  return (
    <header className="shrink-0 px-5 pt-3 pb-1">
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
      <div className="mt-1 flex min-w-0 items-center gap-2">
        <StatusBadge status={r.status} />
        <h1
          data-selectable-text="true"
          className="min-w-0 truncate text-base font-semibold"
        >
          {r.title}
        </h1>
        {r.number != null ? (
          <span
            data-selectable-text="true"
            className="shrink-0 font-mono text-xs text-muted-foreground"
          >
            #{r.number}
          </span>
        ) : null}
        <span className="min-w-0 flex-1" />
        {r.status !== "merged" ? (
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                disabled={closingBusy}
                aria-label={t("review.actions.more")}
                className="cursor-pointer text-muted-foreground"
              >
                <MoreHorizontal aria-hidden="true" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              {r.status === "closed" ? (
                <DropdownMenuItem
                  disabled={closingBusy}
                  data-testid="review-reopen"
                  onSelect={onReopen}
                >
                  <RotateCcw className="size-3.5" aria-hidden="true" />
                  {t("review.actions.reopen")}
                </DropdownMenuItem>
              ) : (
                <DropdownMenuItem
                  variant="destructive"
                  disabled={closingBusy}
                  data-testid="review-close"
                  onSelect={onRequestClose}
                >
                  <XCircle className="size-3.5" aria-hidden="true" />
                  {t("review.actions.close")}
                </DropdownMenuItem>
              )}
            </DropdownMenuContent>
          </DropdownMenu>
        ) : null}
      </div>
      <div className="mt-1.5 flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-2xs text-muted-foreground">
        <span className="inline-flex items-center gap-1">
          <ProjectGlyph
            project={{
              name: r.project.name,
              color: r.project.color,
              icon: r.project.icon,
            }}
            className="size-3.5 shrink-0 rounded-[4px]"
          />
          <span className="text-foreground">{r.project.name}</span>
        </span>
        <BranchPair source={r.source} base={r.base} />
        <HostChip host={r.host} />
        <span className="inline-flex items-center gap-1.5">
          {t("review.reviewer")}
          <PersonChip
            person={r.reviewer}
            className="text-2xs text-foreground"
          />
          {r.status === "pending" && r.reviewer.kind === "agent" ? (
            <span
              data-testid="review-agent-busy"
              className="inline-flex items-center gap-1 text-primary-text"
            >
              <span
                aria-hidden="true"
                className="size-1.5 rounded-full bg-primary"
              />
              {t("review.reviewing")}
            </span>
          ) : null}
        </span>
        <span className="inline-flex items-center gap-1.5">
          {t("review.origin")}
          {origin.kind === "session" ? (
            nav.openSession && !origin.gone ? (
              <button
                type="button"
                data-testid="review-origin-session"
                onClick={() => nav.openSession!(origin.sessionId)}
                className="inline-flex cursor-pointer items-center gap-1 rounded px-1 py-0.5 text-foreground transition-colors hover:bg-accent focus-visible:focus-outline"
              >
                <MessageCircle className="size-3" aria-hidden="true" />
                {origin.title}
              </button>
            ) : (
              <span className="inline-flex items-center gap-1 text-foreground">
                <MessageCircle className="size-3" aria-hidden="true" />
                {origin.title}
              </span>
            )
          ) : origin.kind === "agent" ? (
            <PersonChip
              person={origin.agent}
              className="text-2xs text-foreground"
            />
          ) : (
            <span className="text-foreground">{t("review.originMe")}</span>
          )}
        </span>
        {r.task ? (
          <span className="inline-flex min-w-0 items-center gap-1.5">
            {t("review.task.label")}
            <TaskChip
              task={r.task}
              onOpen={
                nav.openTask ? () => nav.openTask!(r.task!.id) : undefined
              }
            />
          </span>
        ) : null}
      </div>
    </header>
  );
}

function Overview({ r, ports }: { r: ReviewDetail; ports: ReviewPorts }) {
  const { t } = useUiTranslation();
  return (
    <div
      data-testid="review-overview"
      className="min-h-0 flex-1 overflow-y-auto px-5 pt-2 pb-6"
    >
      <div className="mx-auto flex max-w-[860px] flex-col gap-5">
        <section>
          <p className="mb-1.5 text-2xs font-semibold tracking-wide text-muted-foreground">
            {t("review.description")}
          </p>
          <div
            data-selectable-text="true"
            className="rounded-lg bg-field-fill px-4 py-3 text-sm"
          >
            {r.description ? (
              <MarkdownText text={r.description} />
            ) : (
              <span className="text-muted-foreground">
                {t("review.noDescription")}
              </span>
            )}
          </div>
        </section>
        <section>
          <p className="mb-1.5 text-2xs font-semibold tracking-wide text-muted-foreground">
            {t("review.timeline")}
          </p>
          <ol className="flex flex-col">
            {[...r.timeline].reverse().map((e) => (
              <TimelineItem key={e.id} e={e} r={r} ports={ports} />
            ))}
          </ol>
        </section>
      </div>
    </div>
  );
}

function TimelineItem({
  e,
  r,
  ports,
}: {
  e: TimelineEvent;
  r: ReviewDetail;
  ports: ReviewPorts;
}) {
  const { t } = useUiTranslation();
  const [now] = React.useState(() => Date.now());
  const who = personName(e.actor, t("review.me"));
  let icon = <CircleDot className="size-3.5" aria-hidden="true" />;
  let text = "";
  let tone = "text-muted-foreground";
  let extra: React.ReactNode = null;

  switch (e.kind) {
    case "created":
      text = t("review.tl.created");
      break;
    case "pushed":
      icon = <GitCommitHorizontal className="size-3.5" aria-hidden="true" />;
      text = t("review.tl.pushed", { round: e.round, count: e.commits.length });
      extra = (
        <ul className="mt-1 flex flex-col gap-0.5">
          {e.commits.map((c) => (
            <li
              key={c.sha}
              data-selectable-text="true"
              className="flex gap-2 text-2xs"
            >
              <span title={c.sha} className="font-mono text-muted-foreground">
                {shortSha(c.sha)}
              </span>
              <span className="truncate">{c.subject}</span>
            </li>
          ))}
        </ul>
      );
      break;
    case "submitted":
      icon =
        e.verdict === "approve" ? (
          <Check className="size-3.5" aria-hidden="true" />
        ) : (
          <MessagesSquare className="size-3.5" aria-hidden="true" />
        );
      tone =
        e.verdict === "approve"
          ? "text-status-running-text"
          : "text-status-waiting-text";
      text =
        e.verdict === "approve"
          ? t("review.tl.submittedApprove", { round: e.round, count: e.count })
          : t("review.tl.submittedChanges", { round: e.round, count: e.count });
      extra = (
        <>
          {e.summary ? (
            <SummaryThread
              r={r}
              eventId={e.id}
              body={e.summary}
              replies={e.replies ?? []}
              ports={ports}
            />
          ) : null}
          {e.fixAgent ? (
            <p className="mt-1 inline-flex items-center gap-1.5 text-2xs text-muted-foreground">
              {t("review.tl.fixBy", {
                name: personName(e.fixAgent, t("review.me")),
              })}
              <PersonAvatar person={e.fixAgent} />
            </p>
          ) : null}
        </>
      );
      break;
    case "merged":
      icon = <GitMerge className="size-3.5" aria-hidden="true" />;
      tone = "text-foreground";
      text = t("review.tl.merged", {
        base: r.base,
        method: t(`review.method.${e.method}`),
      });
      extra = (
        <span
          data-selectable-text="true"
          title={e.sha}
          className="font-mono text-2xs text-muted-foreground"
        >
          {shortSha(e.sha)}
        </span>
      );
      break;
    case "upstream": {
      icon = e.ok ? (
        <Upload className="size-3.5" aria-hidden="true" />
      ) : (
        <CloudOff className="size-3.5" aria-hidden="true" />
      );
      tone = e.ok ? "text-muted-foreground" : "text-destructive-text";
      text = e.ok ? t("review.tl.upstreamOk") : t("review.tl.upstreamFail");
      const knownCode = isKnownUpstreamCode(e.code) ? e.code : null;
      extra =
        knownCode || e.reason ? (
          <div className="mt-0.5 flex flex-col gap-0.5 text-2xs text-destructive-text">
            {knownCode ? (
              <p data-selectable-text="true">
                {t(`review.upstream.${knownCode}`)}
              </p>
            ) : null}
            {e.reason ? (
              <p
                data-selectable-text="true"
                className={knownCode ? "opacity-80" : undefined}
              >
                {e.reason}
              </p>
            ) : null}
          </div>
        ) : null;
      break;
    }
    case "closed":
      icon = <XCircle className="size-3.5" aria-hidden="true" />;
      text = t("review.tl.closed");
      break;
    case "reopened":
      icon = <RotateCcw className="size-3.5" aria-hidden="true" />;
      text = t("review.tl.reopened");
      break;
  }

  return (
    <li
      data-testid="timeline-item"
      data-kind={e.kind}
      className="relative flex gap-3 pb-4 last:pb-0"
    >
      <span
        className={cn(
          "relative z-10 mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-full bg-muted",
          tone,
        )}
      >
        {icon}
      </span>
      <span
        aria-hidden="true"
        className="absolute top-7 bottom-0 left-3 w-px bg-border"
      />
      <div className="min-w-0 flex-1">
        <p className="flex flex-wrap items-center gap-1.5 text-xs">
          <PersonAvatar person={e.actor} />
          <span className="font-medium">{who}</span>
          <span className="text-muted-foreground">{text}</span>
          <span className="text-2xs text-muted-foreground">
            · {formatRelativeTime(e.at, now, t)}
          </span>
        </p>
        {extra}
      </div>
    </li>
  );
}
