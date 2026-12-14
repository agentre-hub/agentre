// 「提交意见」、请求重审与合并动作：桌面端用页签行浮层，窄屏（< 640px）固定页底，共用同一张表单。
import {
  AlertCircle,
  Check,
  ChevronDown,
  CloudOff,
  FilePen,
  GitMerge,
  MessageSquareText,
  RefreshCw,
  X,
  XCircle,
} from "lucide-react";
import * as React from "react";
import { toast } from "sonner";

import { useUiTranslation } from "../i18n";
import { formatRelativeTime } from "../lib/relative-time";
import { cn } from "../lib/utils";
import { Alert, AlertDescription, AlertTitle } from "../ui/alert";
import { Button } from "../ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../ui/select";
import { Textarea } from "../ui/textarea";

import {
  PersonAvatar,
  PersonChip,
  isKnownUpstreamCode,
  notifyDelivery,
  personName,
} from "./bits";
import { useRangeLabel } from "./thread";
import type {
  MergeMethod,
  MergeRefusal,
  Person,
  ReviewAgent,
  ReviewDetail,
  ReviewPorts,
  ReviewThread,
} from "./types";

export type SubmitState = ReturnType<typeof useSubmitState>;

/** 写了一半的意见、选好的修改人、浮层开关——放在详情页这一层，切页签 / 收起 / 重取均不丢。 */
export function useSubmitState(
  r: ReviewDetail | undefined,
  ports: ReviewPorts,
) {
  const { t } = useUiTranslation();
  const [summary, setSummary] = React.useState("");
  const [fixer, setFixer] = React.useState("");
  const [open, setOpen] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const [agents, setAgents] = React.useState<ReviewAgent[]>([]);
  const inFlightRef = React.useRef(false);

  React.useEffect(() => {
    let cancelled = false;
    void ports.agents().then(
      (list) => {
        if (!cancelled) setAgents(list);
      },
      () => {},
    );
    return () => {
      cancelled = true;
    };
  }, [ports]);

  const drafts = r?.threads.filter((c) => c.draft) ?? [];
  // 无来源会话/agent 或发起会话已被删除时，需修改前必须先选一个 agent。
  const needsFixer =
    r?.origin.kind === "me" ||
    (r?.origin.kind === "session" && Boolean(r.origin.gone));
  const hasContent = drafts.length > 0 || summary.trim() !== "";

  const submit = (verdict: "changes" | "approve") => {
    if (!r || inFlightRef.current) return;
    inFlightRef.current = true;
    setBusy(true);
    setError(null);
    ports
      .submit(
        r.id,
        verdict,
        summary.trim(),
        verdict === "changes" && needsFixer ? fixer : undefined,
      )
      .then(
        (res) => {
          inFlightRef.current = false;
          setBusy(false);
          setSummary("");
          setOpen(false);
          notifyDelivery(res?.delivery, t, () => {
            if (verdict === "changes") {
              toast.success(t("review.submit.sent", { round: r.round }));
            }
          });
        },
        (e: unknown) => {
          inFlightRef.current = false;
          setBusy(false);
          setError(e instanceof Error ? e.message : String(e));
        },
      );
  };

  return {
    summary,
    setSummary,
    fixer,
    setFixer,
    open,
    setOpen,
    busy,
    error,
    agents,
    drafts,
    needsFixer,
    submit,
    count: drafts.length,
    dirty: hasContent,
    canChange: hasContent && (!needsFixer || fixer !== ""),
  };
}

function DraftRow({
  th,
  onJump,
}: {
  th: ReviewThread;
  onJump: (id: string) => void;
}) {
  const range = useRangeLabel(th);
  return (
    <li>
      <button
        type="button"
        data-testid="submit-draft"
        onClick={() => onJump(th.id)}
        className="flex w-full cursor-pointer flex-col gap-0.5 rounded-md px-2 py-1.5 text-left transition-colors hover:bg-accent focus-visible:focus-outline"
      >
        <span className="flex w-full min-w-0 items-center gap-1.5 font-mono text-3xs text-muted-foreground">
          <span className="truncate">{th.path.split("/").pop()}</span>
          <span aria-hidden="true">·</span>
          <span className="shrink-0">{range}</span>
        </span>
        <span className="line-clamp-2 text-xs">
          {th.messages[0].body.replace(/`/g, "")}
        </span>
      </button>
    </li>
  );
}

function SubmitForm({
  r,
  s,
  onJump,
  onClose,
}: {
  r: ReviewDetail;
  s: SubmitState;
  onJump: (id: string) => void;
  onClose: () => void;
}) {
  const { t } = useUiTranslation();
  const ref = React.useRef<HTMLTextAreaElement>(null);
  React.useEffect(() => {
    const id = window.setTimeout(() => ref.current?.focus(), 40);
    return () => window.clearTimeout(id);
  }, []);
  const target =
    !s.needsFixer && (r.origin.kind === "session" || r.origin.kind === "agent")
      ? r.origin.agent
      : null;

  return (
    <div data-testid="submit-form" className="flex min-h-0 flex-col">
      <div className="flex h-10 shrink-0 items-center gap-2 pr-2 pl-4">
        <span className="text-sm font-semibold">
          {t("review.submit.title")}
        </span>
        <span className="text-2xs text-muted-foreground">
          {t("review.round", { n: r.round })}
        </span>
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          data-testid="submit-close"
          aria-label={t("review.submit.collapse")}
          onClick={onClose}
          className="ml-auto cursor-pointer text-muted-foreground hover:text-foreground"
        >
          <X aria-hidden="true" />
        </Button>
      </div>
      <div className="px-4">
        <Textarea
          ref={ref}
          data-testid="review-summary"
          rows={4}
          value={s.summary}
          aria-label={t("review.submit.summary")}
          placeholder={t("review.submit.summary")}
          onChange={(e) => s.setSummary(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Escape") {
              e.preventDefault();
              e.stopPropagation();
              onClose();
            }
          }}
          className="max-h-[40vh] min-h-[92px] resize-none text-sm leading-relaxed field-sizing-content md:text-sm"
        />
      </div>
      {s.error ? (
        <div className="mt-2 px-4">
          <Alert variant="destructive" data-testid="submit-error">
            <AlertCircle aria-hidden="true" />
            <AlertDescription>{s.error}</AlertDescription>
          </Alert>
        </div>
      ) : null}
      {s.count > 0 ? (
        <section className="mt-2 min-h-0 px-2">
          <p className="px-2 pb-0.5 text-2xs font-medium text-muted-foreground">
            {t("review.submit.drafts", { count: s.count })}
          </p>
          <ul className="max-h-[168px] overflow-y-auto">
            {s.drafts.map((th) => (
              <DraftRow key={th.id} th={th} onJump={onJump} />
            ))}
          </ul>
        </section>
      ) : null}
      <div className="mt-3 flex shrink-0 items-center gap-2 px-4 pb-4">
        <span className="flex min-w-0 items-center gap-1.5 text-2xs text-muted-foreground">
          <span className="shrink-0">{t("review.submit.fixer")}</span>
          {s.needsFixer ? (
            <Select value={s.fixer} onValueChange={s.setFixer}>
              <SelectTrigger
                data-testid="submit-fixer"
                aria-label={t("review.submit.fixer")}
                className="h-7 w-auto min-w-0 cursor-pointer gap-1.5 px-2 text-xs font-normal data-[size=sm]:h-7"
              >
                <SelectValue placeholder={t("review.submit.pickFixer")} />
              </SelectTrigger>
              <SelectContent>
                {s.agents.map((a) => (
                  <SelectItem
                    key={a.id}
                    value={a.id}
                    data-testid={`review-fixer-${a.id}`}
                    className="text-xs"
                  >
                    <PersonChip person={a} />
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          ) : target ? (
            <PersonChip person={target} className="text-foreground" />
          ) : null}
        </span>
        <span className="flex-1" />
        <Button
          type="button"
          size="sm"
          variant="outline"
          disabled={s.busy || !s.canChange}
          data-testid="review-request-changes"
          onClick={() => s.submit("changes")}
          className="cursor-pointer"
        >
          <FilePen data-icon="inline-start" aria-hidden="true" />
          {t("review.submit.changes")}
        </Button>
        {r.status !== "approved" ? (
          <Button
            type="button"
            size="sm"
            disabled={s.busy}
            data-testid="review-approve"
            onClick={() => s.submit("approve")}
            className="cursor-pointer"
          >
            <Check data-icon="inline-start" aria-hidden="true" />
            {t("review.submit.approve")}
          </Button>
        ) : null}
      </div>
    </div>
  );
}

const CountBadge = ({ n, onPrimary }: { n: number; onPrimary?: boolean }) =>
  n > 0 ? (
    <span
      className={cn(
        "rounded-full px-1.5 font-mono text-3xs leading-4",
        onPrimary
          ? "bg-primary-foreground/20"
          : "bg-primary/12 text-primary-text",
      )}
    >
      {n}
    </span>
  ) : null;

const isOpen = (r: ReviewDetail) =>
  r.status !== "merged" && r.status !== "closed";

/** 请求重审：同步 ref 锁防止双击重复触发。 */
export function useReady(r: ReviewDetail | undefined, ports: ReviewPorts) {
  const { t } = useUiTranslation();
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const inFlightRef = React.useRef(false);
  const status = r?.status;
  const round = r?.round;
  React.useEffect(() => {
    setError(null);
  }, [status, round]);

  const request = () => {
    if (!r || inFlightRef.current) return;
    inFlightRef.current = true;
    setBusy(true);
    setError(null);
    ports.ready(r.id).then(
      (res) => {
        inFlightRef.current = false;
        setBusy(false);
        notifyDelivery(res?.delivery, t);
      },
      (e: unknown) => {
        inFlightRef.current = false;
        setBusy(false);
        setError(e instanceof Error ? e.message : String(e));
      },
    );
  };

  return { busy, error, request };
}
export type ReadyState = ReturnType<typeof useReady>;

/** 合并按钮（分裂按钮：squash / merge 可选）与上游重试，均带双击防重锁。 */
export function useMerge(r: ReviewDetail | undefined, ports: ReviewPorts) {
  const { t } = useUiTranslation();
  const [method, setMethod] = React.useState<MergeMethod>("squash");
  const [busy, setBusy] = React.useState(false);
  const [refusal, setRefusal] = React.useState<{
    reason: MergeRefusal;
    detail?: string;
    files?: string[];
  } | null>(null);
  const [error, setError] = React.useState<string | null>(null);
  const [upstreamFailure, setUpstreamFailure] = React.useState<{
    code?: string;
    reason?: string;
  } | null>(null);
  const inFlightRef = React.useRef(false);
  const status = r?.status;

  React.useEffect(() => {
    setRefusal(null);
    setError(null);
    setUpstreamFailure(null);
  }, [status]);

  const merge = () => {
    if (!r || inFlightRef.current) return;
    inFlightRef.current = true;
    setBusy(true);
    setRefusal(null);
    setError(null);
    ports.merge(r.id, method).then(
      (res) => {
        inFlightRef.current = false;
        setBusy(false);
        if (!res.ok) {
          setRefusal({
            reason: res.reason,
            detail: res.detail,
            files: res.files,
          });
        } else {
          notifyDelivery(res.delivery, t);
          if (res.upstream && !res.upstream.ok) {
            setUpstreamFailure({
              code: res.upstream.code,
              reason: res.upstream.reason,
            });
          }
        }
      },
      (e: unknown) => {
        inFlightRef.current = false;
        setBusy(false);
        setError(e instanceof Error ? e.message : String(e));
      },
    );
  };

  const retry = () => {
    if (!r || inFlightRef.current) return;
    inFlightRef.current = true;
    setBusy(true);
    setUpstreamFailure(null);
    ports.retryUpstream(r.id).then(
      (res) => {
        inFlightRef.current = false;
        setBusy(false);
        if (!res.ok) {
          setUpstreamFailure({ code: res.code, reason: res.reason });
        }
      },
      (e: unknown) => {
        inFlightRef.current = false;
        setBusy(false);
        setUpstreamFailure({
          reason: e instanceof Error ? e.message : String(e),
        });
      },
    );
  };

  return {
    method,
    setMethod,
    busy,
    refusal,
    error,
    upstreamFailure,
    merge,
    retry,
  };
}
export type MergeState = ReturnType<typeof useMerge>;

function MergeButton({ m, disabled }: { m: MergeState; disabled?: boolean }) {
  const { t } = useUiTranslation();
  const isDisabled = m.busy || Boolean(disabled);
  return (
    <div className="flex shrink-0 items-center">
      <Button
        type="button"
        size="sm"
        disabled={isDisabled}
        data-testid="review-merge"
        onClick={m.merge}
        className="cursor-pointer rounded-r-none"
      >
        <GitMerge data-icon="inline-start" aria-hidden="true" />
        {t(`review.method.${m.method}`)}
      </Button>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            type="button"
            size="sm"
            disabled={isDisabled}
            data-testid="review-merge-method"
            aria-label={t("review.merge.button")}
            className="ml-px cursor-pointer rounded-l-none px-2"
          >
            <ChevronDown aria-hidden="true" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          {(["squash", "merge"] as const).map((x) => (
            <DropdownMenuItem
              key={x}
              data-testid={`merge-method-${x}`}
              current={x === m.method}
              onSelect={() => m.setMethod(x)}
            >
              {t(`review.method.${x}`)}
            </DropdownMenuItem>
          ))}
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  );
}

/** 已合并 / 已关闭：展示由谁、什么时候结束审阅。 */
function Outcome({ r }: { r: ReviewDetail }) {
  const { t } = useUiTranslation();
  const [now] = React.useState(() => Date.now());
  const e = [...r.timeline].reverse().find((x) => x.kind === r.status);
  const Icon = r.status === "merged" ? GitMerge : XCircle;
  return (
    <span
      data-testid="review-outcome"
      data-selectable-text="true"
      className="inline-flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground"
    >
      <Icon className="size-3.5 shrink-0" aria-hidden="true" />
      <span className="truncate">
        {r.status === "merged"
          ? e
            ? t("review.merge.doneBy", {
                name: personName(e.actor, t("review.me")),
                base: r.base,
              })
            : t("review.merge.done", { base: r.base })
          : e
            ? t("review.tl.closedBy", {
                name: personName(e.actor, t("review.me")),
              })
            : t("review.status.closed")}
      </span>
      <span className="shrink-0">
        · {formatRelativeTime(e?.at ?? r.updatedAt, now, t)}
      </span>
      {r.status === "merged" && r.upstream?.lastSync?.ok ? (
        <span className="shrink-0">· {t("review.merge.upstreamOk")}</span>
      ) : null}
    </span>
  );
}

/** 通过后又有新提交 / 合并被拒 / 推上游失败 / 请求重审或开关失败提示。 */
export function ActionNotice({
  r,
  m,
  ready,
  actionError,
  className,
}: {
  r: ReviewDetail;
  m: MergeState;
  ready: ReadyState;
  actionError?: string | null;
  className?: string;
}) {
  const { t } = useUiTranslation();
  const sync = r.upstream?.lastSync;
  const staleApproval = r.status === "approved" && (r.newCommitsCount ?? 0) > 0;
  const upstreamFailure =
    m.upstreamFailure ??
    (r.status === "merged" && sync && !sync.ok
      ? { code: sync.code, reason: sync.reason }
      : null);

  const items: React.ReactNode[] = [];

  if (staleApproval) {
    items.push(
      <Alert key="stale-approval" data-testid="review-stale-approval">
        <RefreshCw aria-hidden="true" />
        <AlertDescription className="flex flex-wrap items-center justify-between gap-2">
          <span>
            {t("review.ready.approvedNewCommits", {
              count: r.newCommitsCount ?? 0,
            })}
          </span>
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={ready.busy}
            data-testid="review-request-rereview"
            className="h-7 cursor-pointer text-2xs"
            onClick={ready.request}
          >
            <RefreshCw data-icon="inline-start" aria-hidden="true" />
            {t("review.ready.button")}
          </Button>
        </AlertDescription>
      </Alert>,
    );
  }

  if (m.refusal) {
    const detail =
      m.refusal.files && m.refusal.files.length > 0
        ? m.refusal.files.join(", ")
        : (m.refusal.detail ?? "");
    const interpolatesDetail =
      m.refusal.reason === "conflict" || m.refusal.reason === "baseCheckedOut";
    items.push(
      <Alert
        key="merge-refused"
        variant="destructive"
        data-testid="merge-refused"
      >
        <XCircle aria-hidden="true" />
        <AlertTitle>{t("review.merge.refused")}</AlertTitle>
        <AlertDescription data-selectable-text="true">
          <span>
            {t(`review.merge.${m.refusal.reason}`, { base: r.base, detail })}
          </span>
          {!interpolatesDetail && detail ? (
            <span className="mt-0.5 block text-2xs opacity-90">{detail}</span>
          ) : null}
        </AlertDescription>
      </Alert>,
    );
  } else if (m.error) {
    items.push(
      <Alert
        key="merge-error"
        variant="destructive"
        data-testid="merge-refused"
      >
        <XCircle aria-hidden="true" />
        <AlertTitle>{t("review.merge.refused")}</AlertTitle>
        <AlertDescription data-selectable-text="true">
          {m.error}
        </AlertDescription>
      </Alert>,
    );
  }

  if (r.status === "merged" && upstreamFailure !== null) {
    const knownCode = isKnownUpstreamCode(upstreamFailure.code)
      ? upstreamFailure.code
      : null;
    items.push(
      <Alert
        key="upstream-failed"
        variant="destructive"
        data-testid="upstream-failed"
      >
        <CloudOff aria-hidden="true" />
        <AlertTitle>{t("review.tl.upstreamFail")}</AlertTitle>
        <AlertDescription>
          {knownCode ? (
            <>
              <span data-selectable-text="true">
                {t(`review.upstream.${knownCode}`)}
              </span>
              {upstreamFailure.reason ? (
                <span
                  data-selectable-text="true"
                  className="mt-0.5 block text-2xs opacity-90"
                >
                  {upstreamFailure.reason}
                </span>
              ) : null}
            </>
          ) : (
            <span data-selectable-text="true">
              {upstreamFailure.reason ?? ""}
            </span>
          )}
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={m.busy}
            data-testid="review-upstream-retry"
            className="mt-1 h-7 cursor-pointer text-2xs"
            onClick={m.retry}
          >
            {t("review.merge.retry")}
          </Button>
        </AlertDescription>
      </Alert>,
    );
  }

  if (ready.error) {
    items.push(
      <Alert key="ready-error" variant="destructive" data-testid="ready-error">
        <AlertCircle aria-hidden="true" />
        <AlertDescription data-selectable-text="true">
          {ready.error}
        </AlertDescription>
      </Alert>,
    );
  }

  if (actionError) {
    items.push(
      <Alert
        key="action-error"
        variant="destructive"
        data-testid="action-error"
      >
        <AlertCircle aria-hidden="true" />
        <AlertDescription data-selectable-text="true">
          {actionError}
        </AlertDescription>
      </Alert>,
    );
  }

  return items.length > 0 ? (
    <div className={cn("flex shrink-0 flex-col gap-2 px-5", className)}>
      {items}
    </div>
  ) : null;
}

/** 页签行右端——「提交意见」浮层按钮；需修改有新提交时含「请求重审」；已通过时并排「合并」。 */
export function SubmitActions({
  r,
  s,
  m,
  ready,
  onJump,
}: {
  r: ReviewDetail;
  s: SubmitState;
  m: MergeState;
  ready: ReadyState;
  onJump: (id: string) => void;
}) {
  const { t } = useUiTranslation();
  if (!isOpen(r)) return <Outcome r={r} />;
  const primary = r.status === "pending";
  const canRequestRereview =
    r.status === "changes" && (r.newCommitsCount ?? 0) > 0;
  const staleApproval = r.status === "approved" && (r.newCommitsCount ?? 0) > 0;

  return (
    <div
      data-testid="review-action-bar"
      data-variant="popover"
      className="flex shrink-0 items-center gap-2"
    >
      {canRequestRereview ? (
        <Button
          type="button"
          size="sm"
          variant="outline"
          disabled={ready.busy}
          data-testid="review-request-rereview"
          onClick={ready.request}
          className="cursor-pointer"
        >
          <RefreshCw data-icon="inline-start" aria-hidden="true" />
          {t("review.ready.button")}
        </Button>
      ) : null}
      <Popover open={s.open} onOpenChange={s.setOpen}>
        <PopoverTrigger asChild>
          <Button
            type="button"
            size="sm"
            variant={primary ? "default" : "outline"}
            data-testid="review-submit-open"
            className="cursor-pointer gap-1.5"
          >
            <MessageSquareText data-icon="inline-start" aria-hidden="true" />
            {t("review.submit.title")}
            <CountBadge n={s.count} onPrimary={primary} />
          </Button>
        </PopoverTrigger>
        <PopoverContent
          align="end"
          onInteractOutside={(e) => e.preventDefault()}
          aria-label={t("review.submit.title")}
          className="w-[460px] max-w-[calc(100vw-2rem)] p-0 shadow-lg"
        >
          <SubmitForm
            r={r}
            s={s}
            onJump={onJump}
            onClose={() => s.setOpen(false)}
          />
        </PopoverContent>
      </Popover>
      {r.status === "approved" ? (
        <MergeButton m={m} disabled={staleApproval} />
      ) : null}
    </div>
  );
}

/** 窄屏（< 640px）：页底固定条，点开展开同一张表单。 */
export function SubmitBottom({
  r,
  s,
  m,
  ready,
  actionError,
  onJump,
}: {
  r: ReviewDetail;
  s: SubmitState;
  m: MergeState;
  ready: ReadyState;
  actionError?: string | null;
  onJump: (id: string) => void;
}) {
  const { t } = useUiTranslation();
  if (!isOpen(r)) {
    return (
      <div className="flex shrink-0 flex-col gap-2 pb-3">
        <ActionNotice
          r={r}
          m={m}
          ready={ready}
          actionError={actionError}
          className="pt-2"
        />
        <div className="flex justify-end px-5 pt-2">
          <Outcome r={r} />
        </div>
      </div>
    );
  }
  const canRequestRereview =
    r.status === "changes" && (r.newCommitsCount ?? 0) > 0;
  const staleApproval = r.status === "approved" && (r.newCommitsCount ?? 0) > 0;

  return (
    <div
      data-testid="review-action-bar"
      data-variant="bottom"
      className="flex shrink-0 flex-col gap-2 pt-2 pb-3"
    >
      <ActionNotice r={r} m={m} ready={ready} actionError={actionError} />
      <div className="mx-auto flex w-full max-w-[900px] items-end gap-2 px-5">
        {s.open ? (
          <div className="min-w-0 flex-1 rounded-xl bg-card shadow-sm">
            <SubmitForm
              r={r}
              s={s}
              onJump={onJump}
              onClose={() => s.setOpen(false)}
            />
          </div>
        ) : (
          <button
            type="button"
            data-testid="review-submit-open"
            onClick={() => s.setOpen(true)}
            className="flex h-9 min-w-0 flex-1 cursor-pointer items-center gap-2 rounded-lg bg-field-fill px-3 text-left text-sm transition-colors hover:bg-field-fill-hover focus-visible:focus-outline"
          >
            <MessageSquareText
              className="size-4 shrink-0 text-muted-foreground"
              aria-hidden="true"
            />
            <span
              className={cn(
                "min-w-0 flex-1 truncate",
                !s.summary && "text-muted-foreground",
              )}
            >
              {s.summary || t("review.submit.title")}
            </span>
            {s.count > 0 ? (
              <span className="shrink-0 text-2xs text-muted-foreground">
                {t("review.submit.drafts", { count: s.count })}
              </span>
            ) : null}
          </button>
        )}
        {canRequestRereview ? (
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={ready.busy}
            data-testid="review-request-rereview"
            onClick={ready.request}
            className="cursor-pointer"
          >
            <RefreshCw data-icon="inline-start" aria-hidden="true" />
            {t("review.ready.button")}
          </Button>
        ) : null}
        {r.status === "approved" ? (
          <MergeButton m={m} disabled={staleApproval} />
        ) : null}
      </div>
    </div>
  );
}

/** 整体意见（概览动态里的卡片）：正文 + 往来回复，发送失败时不丢已输入文字。 */
export function SummaryThread({
  r,
  eventId,
  body,
  replies,
  ports,
}: {
  r: ReviewDetail;
  eventId: string;
  body: string;
  replies: { id: string; author: Person; at: number; body: string }[];
  ports: ReviewPorts;
}) {
  const { t } = useUiTranslation();
  const [now] = React.useState(() => Date.now());
  const [text, setText] = React.useState<string | null>(null);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const inFlightRef = React.useRef(false);

  const send = () => {
    const v = (text ?? "").trim();
    if (!v || inFlightRef.current) return;
    inFlightRef.current = true;
    setBusy(true);
    setError(null);
    ports.replySummary(r.id, eventId, v).then(
      (res) => {
        inFlightRef.current = false;
        setBusy(false);
        setText(null);
        notifyDelivery(res?.delivery, t);
      },
      (e: unknown) => {
        inFlightRef.current = false;
        setBusy(false);
        setError(e instanceof Error ? e.message : String(e));
      },
    );
  };

  return (
    <div
      data-testid="summary-thread"
      className="mt-1.5 overflow-hidden rounded-lg bg-card shadow-xs"
    >
      <div
        data-selectable-text="true"
        className="px-3 py-2.5 text-sm leading-relaxed whitespace-pre-wrap"
      >
        {body}
      </div>
      {replies.map((m) => (
        <div
          key={m.id}
          data-testid="summary-reply"
          className="bg-muted/20 px-3 py-2"
        >
          <div className="flex h-5 items-center gap-2">
            <PersonAvatar person={m.author} />
            <span className="text-xs font-medium">
              {personName(m.author, t("review.me"))}
            </span>
            <span className="text-3xs text-muted-foreground">
              {formatRelativeTime(m.at, now, t)}
            </span>
          </div>
          <p
            data-selectable-text="true"
            className="mt-1 pl-7 text-xs leading-relaxed whitespace-pre-wrap"
          >
            {m.body}
          </p>
        </div>
      ))}
      {error ? (
        <p
          role="alert"
          data-testid="summary-reply-error"
          className="px-3 py-1.5 text-2xs text-destructive-text"
        >
          {error}
        </p>
      ) : null}
      {isOpen(r) ? (
        <div className="bg-muted/20 px-3 py-2">
          {text === null ? (
            <button
              type="button"
              data-testid="summary-reply-open"
              onClick={() => setText("")}
              className="h-7 w-full cursor-pointer rounded-md bg-field-fill px-2.5 text-left text-xs text-muted-foreground transition-colors hover:bg-field-fill-hover focus-visible:focus-outline"
            >
              {t("review.thread.replyPlaceholder")}
            </button>
          ) : (
            <div className="flex flex-col gap-1.5">
              <Textarea
                autoFocus
                data-testid="summary-reply-input"
                aria-label={t("review.thread.replyPlaceholder")}
                rows={2}
                value={text}
                placeholder={t("review.thread.replyPlaceholder")}
                onChange={(e) => setText(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Escape") {
                    e.preventDefault();
                    setText(null);
                    setError(null);
                  }
                  if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
                    e.preventDefault();
                    send();
                  }
                }}
                className="min-h-[52px] resize-none bg-sheet text-xs md:text-xs"
              />
              <div className="flex justify-end gap-1.5">
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  disabled={busy}
                  onClick={() => {
                    setText(null);
                    setError(null);
                  }}
                  className="cursor-pointer"
                >
                  {t("review.comment.cancel")}
                </Button>
                <Button
                  type="button"
                  size="xs"
                  data-testid="summary-reply-send"
                  disabled={busy || !text.trim()}
                  onClick={send}
                  className="cursor-pointer"
                >
                  {t("review.thread.reply")}
                </Button>
              </div>
            </div>
          )}
        </div>
      ) : null}
    </div>
  );
}
