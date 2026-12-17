// 「提交意见」：输入框（支持附件与 @）+ 折叠概要行 + 禁用原因 + 排队提示 + 评论 / 需修改 / 通过；
// 以及合并分裂按钮、请求重审、行动提示（过时通过 / 合并拒绝 / 上游推送失败）。
import {
  Check,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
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

import { authorWork } from "./agent-work";
import { AttachmentComposer, hasUnsentAttachment } from "./attachments";
import {
  PersonChip,
  isKnownUpstreamCode,
  notifyDelivery,
  personName,
  useHostLabel,
} from "./bits";
import { effectiveChecklistMark } from "./checklist-rows";
import { extractMentionAgentIds } from "./mentions";
import { useAnchorLabel, useAnchorTargetName } from "./thread";
import type {
  ActionResult,
  AgentWork,
  Attachment,
  ChecklistItem,
  MergeMethod,
  MergeRefusal,
  ReviewAgent,
  ReviewDetail,
  ReviewPorts,
  ReviewThread,
  UpstreamErrorCode,
} from "./types";

export type SubmitState = ReturnType<typeof useSubmitState>;

/** 写了一半的意见、附件、选好的修改人、开没开——放在详情页这一层，切页签 / 失败都不丢。 */
export function useSubmitState(
  r: ReviewDetail | undefined,
  ports: ReviewPorts,
  viewedRound?: number,
) {
  const { t } = useUiTranslation();
  const [summary, setSummary] = React.useState("");
  const [attachments, setAttachments] = React.useState<Attachment[]>([]);
  const [fixer, setFixer] = React.useState("");
  const [open, setOpen] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const [agents, setAgents] = React.useState<ReviewAgent[]>([]);
  const pickedMentionsRef = React.useRef<Map<string, string>>(new Map());

  const reviewId = r?.id;
  React.useEffect(() => {
    setSummary("");
    setAttachments([]);
    setFixer("");
    setOpen(false);
    setError(null);
    pickedMentionsRef.current.clear();
  }, [reviewId]);

  const recordMentionPick = React.useCallback((agent: ReviewAgent) => {
    pickedMentionsRef.current.set(agent.name, agent.id);
  }, []);

  React.useEffect(() => {
    let alive = true;
    void ports.agents().then(
      (list) => {
        if (alive) setAgents(list);
      },
      () => {
        // 列表取不到时保持空数组
      },
    );
    return () => {
      alive = false;
    };
  }, [ports]);

  const drafts = r?.threads.filter((c) => c.draft) ?? [];
  const draftChecklistChanges = (r?.checklist ?? []).filter(
    (it) => it.draftMark === "changes",
  );
  const allChecklistChanges = (r?.checklist ?? []).filter(
    (it) => effectiveChecklistMark(it) === "changes",
  );
  const unbound =
    r?.origin.kind === "me" ||
    (r?.origin.kind === "session" && Boolean(r.origin.gone));
  // 还有没传成的附件（上传中 / 失败 / 配额已满）时不能发：临时 id 会让整条被拒。
  const uploading = hasUnsentAttachment(attachments);
  const hasContent =
    drafts.length > 0 ||
    draftChecklistChanges.length > 0 ||
    summary.trim() !== "" ||
    attachments.length > 0;
  const canComment =
    !uploading && (summary.trim() !== "" || attachments.length > 0);

  const comment = () => {
    if (!r || !canComment || busy) return;
    setBusy(true);
    setError(null);
    const body = summary.trim();
    const atts = attachments.length > 0 ? attachments : undefined;
    const toAgentIds = extractMentionAgentIds(
      body,
      agents,
      pickedMentionsRef.current,
    );
    void ports
      .comment(r.id, {
        body,
        ...(atts ? { attachments: atts } : {}),
        ...(toAgentIds.length > 0 ? { toAgentIds } : {}),
      })
      .then(
        (res) => {
          setBusy(false);
          pickedMentionsRef.current.clear();
          setSummary("");
          setAttachments([]);
          setOpen(false);
          if (res && typeof res === "object" && "delivery" in res) {
            notifyDelivery((res as ActionResult).delivery, t);
          }
        },
        (err: unknown) => {
          // 发送失败：保留输入框文字与附件不丢失
          setBusy(false);
          setError(err instanceof Error ? err.message : String(err));
        },
      );
  };

  const submit = (verdict: "changes" | "approve") => {
    if (!r || busy || uploading) return;
    if (verdict === "approve" && allChecklistChanges.length > 0) return;
    setBusy(true);
    setError(null);
    const trimmed = summary.trim();
    const atts = attachments.length > 0 ? attachments : undefined;
    const fixAgentId = verdict === "changes" && unbound ? fixer : undefined;
    const toAgentIds = extractMentionAgentIds(
      trimmed,
      agents,
      pickedMentionsRef.current,
    );
    const roundOnScreen = viewedRound ?? r.round;
    void ports
      .submit(r.id, {
        verdict,
        summary: trimmed,
        ...(fixAgentId ? { fixAgentId } : {}),
        ...(atts ? { attachments: atts } : {}),
        ...(toAgentIds.length > 0 ? { toAgentIds } : {}),
        viewedRound: roundOnScreen,
      })
      .then(
        (res) => {
          setBusy(false);
          pickedMentionsRef.current.clear();
          setSummary("");
          setAttachments([]);
          setOpen(false);
          const delivery =
            res && typeof res === "object" && "delivery" in res
              ? (res as ActionResult).delivery
              : undefined;
          notifyDelivery(delivery, t);
          if (
            verdict === "changes" &&
            delivery?.state !== "queued" &&
            delivery?.state !== "failed"
          ) {
            toast.success(t("review.submit.sent", { round: r.round }));
          }
        },
        (err: unknown) => {
          setBusy(false);
          setError(err instanceof Error ? err.message : String(err));
        },
      );
  };

  return {
    summary,
    setSummary,
    attachments,
    setAttachments,
    fixer,
    setFixer,
    open,
    setOpen,
    busy,
    error,
    agents,
    recordMentionPick,
    drafts,
    checklistChanges: draftChecklistChanges,
    blockingChecklistCount: allChecklistChanges.length,
    unbound,
    submit,
    comment,
    canComment,
    uploading,
    count: drafts.length + draftChecklistChanges.length,
    dirty: hasContent,
    canChange: !uploading && hasContent && (!unbound || fixer !== ""),
    canApprove: !uploading && allChecklistChanges.length === 0,
    /** 眼前看的不是最新一轮时，最新是第几轮（通过不了没看过的那一轮）。 */
    newRound: 0,
  };
}

function ChecklistChangeRow({
  item,
  onJump,
}: {
  item: ChecklistItem;
  onJump?: (itemId: string) => void;
}) {
  const { t } = useUiTranslation();
  return (
    <li>
      <button
        type="button"
        data-testid="submit-checklist-change"
        data-checklist-id={item.id}
        onClick={() => onJump?.(item.id)}
        className="flex w-full cursor-pointer flex-col gap-0.5 rounded-md px-2 py-1.5 text-left transition-colors hover:bg-accent focus-visible:focus-outline"
      >
        <span className="flex w-full min-w-0 items-center gap-1.5 text-2xs text-status-waiting-text">
          <span className="rounded bg-status-waiting-bg px-1 py-px font-medium">
            {t("review.checklist.changes")}
          </span>
          <span className="truncate text-muted-foreground">
            {t("review.checklist.title")}
          </span>
        </span>
        <span className="line-clamp-2 text-xs text-foreground">
          {item.title}
        </span>
      </button>
    </li>
  );
}

function DraftRow({
  th,
  onJump,
}: {
  th: ReviewThread;
  onJump: (id: string) => void;
}) {
  const range = useAnchorLabel(th.anchor);
  const name = useAnchorTargetName(th.anchor);
  const first = th.messages[0];
  const preview =
    first?.body.replace(/`/g, "") ||
    (first?.attachments?.map((a) => a.name).join(", ") ?? "");
  return (
    <li>
      <button
        type="button"
        data-testid="submit-draft"
        onClick={() => onJump(th.id)}
        className="flex w-full cursor-pointer flex-col gap-0.5 rounded-md px-2 py-1.5 text-left transition-colors hover:bg-accent focus-visible:focus-outline"
      >
        <span className="flex w-full min-w-0 items-center gap-1.5 font-mono text-2xs text-muted-foreground">
          <span className="truncate">{name}</span>
          <span aria-hidden="true">·</span>
          <span className="shrink-0">{range}</span>
        </span>
        <span className="line-clamp-2 text-xs">{preview}</span>
      </button>
    </li>
  );
}

export function SubmitForm({
  r,
  s,
  work,
  onJump,
  onJumpChecklist,
  onClose,
  fullHeight = false,
  inline = false,
}: {
  r: ReviewDetail;
  s: SubmitState;
  work?: readonly AgentWork[];
  onJump: (id: string) => void;
  onJumpChecklist?: (itemId: string) => void;
  onClose: () => void;
  fullHeight?: boolean;
  /** 概览末尾常驻的那一份：没有标题栏，不抢焦点，Cmd/Ctrl+Enter 发普通评论。 */
  inline?: boolean;
}) {
  const { t } = useUiTranslation();
  const [detailsOpen, setDetailsOpen] = React.useState(false);
  const ref = React.useRef<HTMLTextAreaElement>(null);

  React.useEffect(() => {
    if (inline) return;
    const id = window.setTimeout(() => ref.current?.focus(), 40);
    return () => window.clearTimeout(id);
  }, [inline]);

  const target =
    r.origin.kind === "session" || r.origin.kind === "agent"
      ? r.origin.agent
      : null;

  const chgN = s.checklistChanges.length;
  const cmtN = s.drafts.length;
  const summaryText =
    chgN > 0 && cmtN > 0
      ? t("review.submit.summaryLine", { changes: chgN, comments: cmtN })
      : chgN > 0
        ? t("review.submit.summaryChangesOnly", { changes: chgN })
        : cmtN > 0
          ? t("review.submit.summaryCommentsOnly", { comments: cmtN })
          : "";

  let disabledReason = "";
  if (s.newRound > 0) {
    disabledReason = t("review.work.approveNewRound", { n: s.newRound });
  } else if (!s.canApprove && r.status !== "approved") {
    disabledReason = t("review.checklist.changesBlockApprove", {
      count: s.blockingChecklistCount,
    });
  } else if (!s.canChange && !s.uploading) {
    disabledReason = !s.dirty
      ? t("review.submit.needContent")
      : t("review.submit.needFixer");
  }

  const activeWork = work ?? r.work;
  const fix = authorWork(activeWork);
  const willQueue =
    !!fix &&
    (fix.state === "running" ||
      fix.state === "queued" ||
      fix.state === "waiting") &&
    s.canComment &&
    !/@\S/.test(s.summary);

  return (
    <div
      data-testid="submit-form"
      className={cn(
        "flex min-h-0 flex-col",
        inline ? "" : fullHeight ? "h-full flex-1" : "max-h-[calc(100vh-5rem)]",
      )}
    >
      {inline ? null : (
        <div className="flex h-10 shrink-0 items-center gap-2 pr-2 pl-3">
          {fullHeight ? (
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              data-testid="submit-close"
              aria-label={t("review.side.back")}
              onClick={onClose}
              className="cursor-pointer text-muted-foreground hover:text-foreground"
            >
              <ChevronLeft className="size-4" aria-hidden="true" />
            </Button>
          ) : null}
          <span className="text-sm font-semibold">
            {t("review.submit.title")}
          </span>
          <span className="text-2xs text-muted-foreground">
            {t("review.round", { n: r.round })}
          </span>
          {!fullHeight ? (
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
          ) : null}
        </div>
      )}

      <div
        className={cn("min-h-0 flex-1", !inline && "overflow-y-auto px-3 pt-1")}
      >
        <AttachmentComposer
          textareaRef={ref}
          textareaTestId="review-summary"
          rows={fullHeight ? 5 : 4}
          value={s.summary}
          onChange={s.setSummary}
          attachments={s.attachments}
          onAttachmentsChange={s.setAttachments}
          ariaLabel={t("review.submit.summary")}
          placeholder={
            inline ? t("review.conv.write") : t("review.submit.summary")
          }
          onPickMention={s.recordMentionPick}
          onSubmit={inline ? s.comment : undefined}
          onCancel={inline ? undefined : onClose}
          textareaClassName="min-h-[84px] max-h-[28vh] text-sm md:text-sm"
        />

        {s.count > 0 ? (
          <div className="mt-2.5">
            <button
              type="button"
              data-testid="submit-summary-toggle"
              aria-expanded={detailsOpen}
              onClick={() => setDetailsOpen((v) => !v)}
              className="flex w-full cursor-pointer items-center gap-1.5 rounded-md px-1.5 py-1 text-left text-xs text-muted-foreground transition-colors hover:bg-field-fill hover:text-foreground focus-visible:focus-outline"
            >
              {detailsOpen ? (
                <ChevronDown className="size-3.5 shrink-0" aria-hidden="true" />
              ) : (
                <ChevronRight
                  className="size-3.5 shrink-0"
                  aria-hidden="true"
                />
              )}
              <span>{summaryText}</span>
            </button>
            {detailsOpen ? (
              <ul
                data-testid="submit-summary-details"
                className="mt-1 max-h-[160px] overflow-y-auto"
              >
                {s.checklistChanges.map((item) => (
                  <ChecklistChangeRow
                    key={item.id}
                    item={item}
                    onJump={onJumpChecklist}
                  />
                ))}
                {s.drafts.map((th) => (
                  <DraftRow key={th.id} th={th} onJump={onJump} />
                ))}
              </ul>
            ) : null}
          </div>
        ) : null}
      </div>

      <div
        className={cn(
          "mt-3 flex shrink-0 flex-col gap-2",
          !inline && "px-3 pb-3",
        )}
      >
        {s.error ? (
          <p
            data-testid="submit-error"
            role="alert"
            className="text-xs text-destructive-text"
          >
            {s.error}
          </p>
        ) : null}

        {disabledReason ? (
          <p
            data-testid={
              !s.canApprove && r.status !== "approved"
                ? "submit-approve-blocked"
                : "submit-disabled-reason"
            }
            className={cn(
              "text-2xs",
              !s.canApprove && r.status !== "approved"
                ? "text-status-waiting-text"
                : "text-muted-foreground",
            )}
          >
            {disabledReason}
          </p>
        ) : null}

        {willQueue && target ? (
          <p
            data-testid="submit-will-queue"
            className="text-xs text-muted-foreground"
          >
            {t("review.work.willQueue", {
              name: personName(target, t("review.me")),
            })}
          </p>
        ) : null}

        {fullHeight ? (
          <div className="flex min-w-0 flex-col gap-2">
            {s.unbound || target ? (
              <div
                data-testid="submit-fixer-row"
                className="flex min-w-0 items-center gap-1.5 text-2xs text-muted-foreground"
              >
                <span className="shrink-0">{t("review.submit.fixer")}</span>
                {s.unbound ? (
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
              </div>
            ) : null}
            <div
              data-testid="submit-buttons-row"
              className="flex min-w-0 items-center gap-1"
            >
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={s.busy || !s.canComment}
                data-testid="review-comment"
                onClick={s.comment}
                className="min-w-0 flex-auto cursor-pointer px-2 text-2xs"
              >
                <span className="truncate">{t("review.submit.comment")}</span>
              </Button>
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={s.busy || !s.canChange}
                data-testid="review-request-changes"
                onClick={() => s.submit("changes")}
                className="min-w-0 flex-auto cursor-pointer px-2 text-2xs"
              >
                <span className="truncate">{t("review.submit.changes")}</span>
              </Button>
              {r.status !== "approved" ? (
                <Button
                  type="button"
                  size="sm"
                  disabled={s.busy || !s.canApprove}
                  data-testid="review-approve"
                  onClick={() => s.submit("approve")}
                  className="min-w-0 flex-auto cursor-pointer px-2 text-2xs"
                >
                  <span className="truncate">{t("review.submit.approve")}</span>
                </Button>
              ) : null}
            </div>
          </div>
        ) : (
          <div className="flex flex-wrap items-center gap-2">
            {s.unbound || target ? (
              <span className="flex min-w-0 items-center gap-1.5 text-2xs text-muted-foreground">
                <span className="shrink-0">{t("review.submit.fixer")}</span>
                {s.unbound ? (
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
            ) : null}
            <span className="flex-1" />
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={s.busy || !s.canComment}
              data-testid="review-comment"
              onClick={s.comment}
              className="cursor-pointer"
            >
              <MessageSquareText data-icon="inline-start" aria-hidden="true" />
              {t("review.submit.comment")}
            </Button>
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
                disabled={s.busy || !s.canApprove}
                data-testid="review-approve"
                onClick={() => s.submit("approve")}
                className="cursor-pointer"
              >
                <Check data-icon="inline-start" aria-hidden="true" />
                {t("review.submit.approve")}
              </Button>
            ) : null}
          </div>
        )}
      </div>
    </div>
  );
}

const CountBadge = ({ n, onPrimary }: { n: number; onPrimary?: boolean }) =>
  n > 0 ? (
    <span
      className={cn(
        "rounded-full px-1.5 font-mono text-2xs leading-4",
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

/** 请求重审：源分支有新提交或交付物有变化时触发，防重复点击。 */
export function useReady(r: ReviewDetail | undefined, ports: ReviewPorts) {
  const { t } = useUiTranslation();
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const inFlight = React.useRef(false);

  const request = () => {
    if (!r || inFlight.current) return;
    inFlight.current = true;
    setBusy(true);
    setError(null);
    void ports.ready(r.id).then(
      (res) => {
        inFlight.current = false;
        setBusy(false);
        if (res && typeof res === "object" && "delivery" in res) {
          notifyDelivery((res as ActionResult).delivery, t);
        }
      },
      (err: unknown) => {
        inFlight.current = false;
        setBusy(false);
        setError(err instanceof Error ? err.message : String(err));
      },
    );
  };

  return { busy, error, request };
}
export type ReadyState = ReturnType<typeof useReady>;

/** 合并按钮（分裂按钮：方式可换）。无代码审阅没有合并步骤。 */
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
    code?: UpstreamErrorCode | (string & {});
    reason?: string;
  } | null>(null);
  const status = r?.status;
  React.useEffect(() => {
    setRefusal(null);
    setError(null);
  }, [status]);

  const merge = () => {
    if (!r || busy) return;
    setBusy(true);
    setRefusal(null);
    setError(null);
    void ports.merge(r.id, method).then(
      (res) => {
        setBusy(false);
        if (!res.ok) {
          setRefusal({
            reason: res.reason,
            detail: res.detail,
            files: res.files,
          });
          return;
        }
        notifyDelivery(res.delivery, t);
        if (res.upstream && !res.upstream.ok) {
          setUpstreamFailure({
            code: res.upstream.code,
            reason: res.upstream.reason,
          });
        } else {
          setUpstreamFailure(null);
        }
      },
      (err: unknown) => {
        setBusy(false);
        setError(err instanceof Error ? err.message : String(err));
      },
    );
  };

  const retry = () => {
    if (!r || busy) return;
    setBusy(true);
    void ports.retryUpstream(r.id).then(
      (res) => {
        setBusy(false);
        if (!res.ok) {
          setUpstreamFailure({ code: res.code, reason: res.reason });
        } else {
          setUpstreamFailure(null);
          toast.success(t("review.merge.upstreamOk"));
        }
      },
      (err: unknown) => {
        setBusy(false);
        setUpstreamFailure({
          reason: err instanceof Error ? err.message : String(err),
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

export function MergeButton({
  m,
  disabled,
}: {
  m: MergeState;
  disabled?: boolean;
}) {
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

/** 已合并 / 已关闭：谁、什么时候收的尾。 */
export function Outcome({ r }: { r: ReviewDetail }) {
  const { t } = useUiTranslation();
  const [now] = React.useState(() => Date.now());
  const e = [...r.timeline].reverse().find((x) => x.kind === r.status);
  const Icon = r.status === "merged" ? GitMerge : XCircle;
  const who = e ? personName(e.actor, t("review.me")) : null;
  const base = r.code?.base ?? "";
  const text =
    r.status === "merged"
      ? who
        ? t("review.merge.doneBy", { base, name: who })
        : t("review.merge.done", { base })
      : who
        ? t("review.tl.closedBy", { name: who })
        : t("review.tl.closed");
  return (
    <span
      data-testid="review-outcome"
      className="inline-flex items-center gap-1.5 text-2xs text-muted-foreground"
    >
      <Icon className="size-3.5 shrink-0" aria-hidden="true" />
      <span>{text}</span>
      {e ? <span>· {formatRelativeTime(e.at, now, t)}</span> : null}
    </span>
  );
}

/** 过时通过提示 / 合并拒绝 / 上游推送失败 / 动作错误。 */
export function ActionNotice({
  r,
  m,
  ready,
  actionError,
  className,
}: {
  r: ReviewDetail;
  m: MergeState;
  ready?: ReadyState;
  actionError?: string | null;
  className?: string;
}) {
  const { t } = useUiTranslation();
  const hostLabel = useHostLabel();
  const base = r.code?.base ?? "";
  const staleApproval =
    r.status === "approved" && Boolean(r.code) && (r.newCommitsCount ?? 0) > 0;
  const sync = r.upstream?.lastSync;
  const upstreamFailure =
    m.upstreamFailure ??
    (r.status === "merged" && sync && !sync.ok
      ? { code: sync.code, reason: sync.reason }
      : null);

  const items: React.ReactNode[] = [];

  if (staleApproval && ready) {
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
            {t(`review.merge.${m.refusal.reason}`, {
              base,
              detail,
              name: r.host ? hostLabel(r.host) : "",
            })}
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

  if (ready?.error) {
    items.push(
      <Alert key="ready-error" variant="destructive">
        <XCircle aria-hidden="true" />
        <AlertDescription>{ready.error}</AlertDescription>
      </Alert>,
    );
  }

  if (actionError) {
    items.push(
      <Alert
        key="action-error"
        variant="destructive"
        data-testid="review-action-error"
      >
        <XCircle aria-hidden="true" />
        <AlertDescription>{actionError}</AlertDescription>
      </Alert>,
    );
  }

  if (items.length === 0) return null;
  return (
    <div className={cn("flex flex-col gap-2 px-5 pb-2", className)}>
      {items}
    </div>
  );
}

/** 宽屏（≥ 640px）：页签栏右侧的「提交意见」浮层按钮 + 合并按钮。 */
export function SubmitActions({
  r,
  s,
  m,
  ready,
  work,
  onJump,
  onJumpChecklist,
}: {
  r: ReviewDetail;
  s: SubmitState;
  m: MergeState;
  ready?: ReadyState;
  work?: readonly AgentWork[];
  onJump: (id: string) => void;
  onJumpChecklist?: (itemId: string) => void;
}) {
  const { t } = useUiTranslation();
  if (!isOpen(r)) return <Outcome r={r} />;
  const canRequestRereview =
    ready && r.status === "changes" && (r.newCommitsCount ?? 0) > 0;
  const staleApproval =
    r.status === "approved" && Boolean(r.code) && (r.newCommitsCount ?? 0) > 0;
  const primary = r.status !== "approved" || !r.code;

  return (
    <div className="flex shrink-0 items-center gap-2">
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
            work={work}
            onJump={onJump}
            onJumpChecklist={onJumpChecklist}
            onClose={() => s.setOpen(false)}
          />
        </PopoverContent>
      </Popover>
      {r.status === "approved" && r.code ? (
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
  work,
  actionError,
  onJump,
  onJumpChecklist,
}: {
  r: ReviewDetail;
  s: SubmitState;
  m: MergeState;
  ready?: ReadyState;
  work?: readonly AgentWork[];
  actionError?: string | null;
  onJump: (id: string) => void;
  onJumpChecklist?: (itemId: string) => void;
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
    ready && r.status === "changes" && (r.newCommitsCount ?? 0) > 0;
  const staleApproval =
    r.status === "approved" && Boolean(r.code) && (r.newCommitsCount ?? 0) > 0;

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
              work={work}
              onJump={onJump}
              onJumpChecklist={onJumpChecklist}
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
        {!s.open && canRequestRereview ? (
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
        {!s.open && r.status === "approved" && r.code ? (
          <MergeButton m={m} disabled={staleApproval} />
        ) : null}
      </div>
    </div>
  );
}
