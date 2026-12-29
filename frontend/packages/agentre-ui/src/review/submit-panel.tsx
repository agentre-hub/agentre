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
import { FailureDetail } from "../transcript/failure-detail";
import { Alert, AlertDescription, AlertTitle } from "../ui/alert";
import { Button } from "../ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";
import {
  Popover,
  PopoverAnchor,
  PopoverContent,
  PopoverTrigger,
} from "../ui/popover";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../ui/select";
import { useTouch } from "../ui/touch";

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
import { FailureText, useDescribeFailure } from "./failure";
import { useReviewInputDrafts, type ReviewInputValue } from "./input-drafts";
import { extractMentionAgentIds } from "./mentions";
import { useAnchorLabel, useAnchorTargetName } from "./thread";
import { TOUCH_ICON_BUTTON, TOUCH_TALL_BUTTON } from "./touch-classes";
import type {
  ActionResult,
  AgentWork,
  Attachment,
  ChecklistItem,
  MergeMethod,
  MergeRefusal,
  ReviewAgent,
  ReviewDetail,
  ReviewFailure,
  ReviewPorts,
  ReviewThread,
  UpstreamErrorCode,
} from "./types";

/** 手机上三颗提交按钮等宽排满一行，真的 44px 高。 */
const TOUCH_SUBMIT = "h-11 min-w-0 flex-1 px-2 text-sm";

const EMPTY_FORM = { text: "", attachments: [] as Attachment[], fixer: "" };

export type SubmitState = ReturnType<typeof useSubmitState>;

type SavedForm = ReviewInputValue & { fixer?: string };

/** 写了一半的意见、附件、选好的修改人、开没开——按审阅随写随存，切页签 / 失败 / 离开都不丢。 */
export function useSubmitState(
  r: ReviewDetail | undefined,
  ports: ReviewPorts,
  viewedRound?: number,
) {
  const { t } = useUiTranslation();
  const [form, setForm] = React.useState<Required<SavedForm>>(EMPTY_FORM);
  const { text: summary, attachments, fixer } = form;
  const [open, setOpen] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<ReviewFailure | null>(null);
  const describeFailure = useDescribeFailure(ports);
  const [agents, setAgents] = React.useState<ReviewAgent[]>([]);
  const pickedMentionsRef = React.useRef<Map<string, string>>(new Map());

  const reviewId = r?.id;
  const drafts = useReviewInputDrafts(ports, reviewId);
  const draftsRef = React.useRef(drafts);
  const formRef = React.useRef(form);
  const patchForm = React.useCallback(
    (
      patch:
        | Partial<Required<SavedForm>>
        | ((prev: Required<SavedForm>) => Partial<Required<SavedForm>>),
    ) => {
      const prev = formRef.current;
      const next = {
        ...prev,
        ...(typeof patch === "function" ? patch(prev) : patch),
      };
      formRef.current = next;
      setForm(next);
      draftsRef.current.write<SavedForm>("submit", "form", next);
    },
    [],
  );
  const setSummary = React.useCallback(
    (next: string | ((prev: string) => string)) =>
      patchForm((prev) => ({
        text: typeof next === "function" ? next(prev.text) : next,
      })),
    [patchForm],
  );
  const setFixer = React.useCallback(
    (id: string) => patchForm({ fixer: id }),
    [patchForm],
  );
  const setAttachments = React.useCallback(
    (next: Attachment[] | ((prev: Attachment[]) => Attachment[])) =>
      patchForm((prev) => ({
        attachments: typeof next === "function" ? next(prev.attachments) : next,
      })),
    [patchForm],
  );

  React.useEffect(() => {
    draftsRef.current = drafts;
    const saved = drafts.read<SavedForm>("submit", "form");
    formRef.current = saved
      ? { ...EMPTY_FORM, ...saved, fixer: saved.fixer ?? "" }
      : EMPTY_FORM;
    setForm(formRef.current);
    setOpen(false);
    setError(null);
    pickedMentionsRef.current.clear();
    // 端口换了身份但还是同一条审阅时不重来：表单开着的话会被关掉。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [reviewId]);

  /** 发出去了：清掉这条审阅存下的内容；人还停在这条上时表单一起清空收起。 */
  const finishSent = (sent: typeof drafts) => {
    sent.write("submit", "form", null);
    if (draftsRef.current.reviewId !== sent.reviewId) return;
    pickedMentionsRef.current.clear();
    formRef.current = EMPTY_FORM;
    setForm(EMPTY_FORM);
    setOpen(false);
  };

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

  const draftThreads = r?.threads.filter((c) => c.draft) ?? [];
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
    draftThreads.length > 0 ||
    draftChecklistChanges.length > 0 ||
    summary.trim() !== "" ||
    attachments.length > 0;
  const pendingCount = draftThreads.length + draftChecklistChanges.length;
  const publishDrafts =
    Boolean(ports.commentPublishesDrafts) && pendingCount > 0;
  const canComment =
    !uploading &&
    (summary.trim() !== "" || attachments.length > 0 || publishDrafts);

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
        ...(publishDrafts ? { publishDrafts } : {}),
      })
      .then(
        (res) => {
          setBusy(false);
          finishSent(drafts);
          if (res && typeof res === "object" && "delivery" in res) {
            notifyDelivery((res as ActionResult).delivery, t);
          }
        },
        (err: unknown) => {
          // 发送失败：保留输入框文字与附件不丢失
          setBusy(false);
          setError(describeFailure(err, "comment"));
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
          finishSent(drafts);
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
          setError(describeFailure(err, "submit"));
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
    drafts: draftThreads,
    checklistChanges: draftChecklistChanges,
    blockingChecklistCount: allChecklistChanges.length,
    unbound,
    submit,
    comment,
    canComment,
    uploading,
    count: pendingCount,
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
  const isTouch = useTouch();
  return (
    <li>
      <button
        type="button"
        data-testid="submit-checklist-change"
        data-checklist-id={item.id}
        onClick={() => onJump?.(item.id)}
        className={cn(
          "flex w-full cursor-pointer flex-col gap-0.5 rounded-md px-2 py-1.5 text-left transition-colors hover:bg-accent focus-visible:focus-outline",
          isTouch && "min-h-11",
        )}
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
  const isTouch = useTouch();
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
        className={cn(
          "flex w-full cursor-pointer flex-col gap-0.5 rounded-md px-2 py-1.5 text-left transition-colors hover:bg-accent focus-visible:focus-outline",
          isTouch && "min-h-11",
        )}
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
  const isTouch = useTouch();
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
        <div
          className={cn(
            "flex h-10 shrink-0 items-center gap-2 pr-2 pl-3",
            isTouch && cn("h-11", fullHeight ? "pl-0" : "pr-0"),
          )}
        >
          {fullHeight ? (
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              data-testid="submit-close"
              aria-label={t("review.side.back")}
              onClick={onClose}
              className={cn(
                "cursor-pointer text-muted-foreground hover:text-foreground",
                isTouch && TOUCH_ICON_BUTTON,
              )}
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
              className={cn(
                "ml-auto cursor-pointer text-muted-foreground hover:text-foreground",
                isTouch && TOUCH_ICON_BUTTON,
              )}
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
              className={cn(
                "flex w-full cursor-pointer items-center gap-1.5 rounded-md px-1.5 py-1 text-left text-xs text-muted-foreground transition-colors hover:bg-field-fill hover:text-foreground focus-visible:focus-outline",
                isTouch && "min-h-11",
              )}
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
          <div
            data-testid="submit-error"
            role="alert"
            className="text-xs text-destructive-text"
          >
            <FailureText failure={s.error} />
          </div>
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
                className={cn(
                  "min-w-0 flex-auto cursor-pointer px-2 text-2xs",
                  isTouch && TOUCH_TALL_BUTTON,
                )}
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
                className={cn(
                  "min-w-0 flex-auto cursor-pointer px-2 text-2xs",
                  isTouch && TOUCH_TALL_BUTTON,
                )}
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
                  className={cn(
                    "min-w-0 flex-auto cursor-pointer px-2 text-2xs",
                    isTouch && TOUCH_TALL_BUTTON,
                  )}
                >
                  <span className="truncate">{t("review.submit.approve")}</span>
                </Button>
              ) : null}
            </div>
          </div>
        ) : (
          <div className={cn("flex flex-wrap items-center gap-2")}>
            {s.unbound || target ? (
              <span
                className={cn(
                  "flex min-w-0 items-center gap-1.5 text-2xs text-muted-foreground",
                  isTouch && "w-full",
                )}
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
              </span>
            ) : null}
            {isTouch ? null : <span className="flex-1" />}
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={s.busy || !s.canComment}
              data-testid="review-comment"
              onClick={s.comment}
              className={cn("cursor-pointer", isTouch && TOUCH_SUBMIT)}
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
              className={cn("cursor-pointer", isTouch && TOUCH_SUBMIT)}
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
                className={cn("cursor-pointer", isTouch && TOUCH_SUBMIT)}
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
  const [error, setError] = React.useState<ReviewFailure | null>(null);
  const describeFailure = useDescribeFailure(ports);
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
        setError(describeFailure(err, "ready"));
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
  const [error, setError] = React.useState<ReviewFailure | null>(null);
  const describeFailure = useDescribeFailure(ports);
  const [upstreamFailure, setUpstreamFailure] = React.useState<{
    code?: UpstreamErrorCode | (string & {});
    /** 请求本身没成时的事实句；推送被拒时由 code 说明。 */
    message?: string;
    reason?: string;
  } | null>(null);
  const [confirming, setConfirming] = React.useState(false);
  const status = r?.status;
  const reviewId = r?.id;
  React.useEffect(() => {
    setRefusal(null);
    setError(null);
    setConfirming(false);
  }, [reviewId, status]);

  // 只在合并会带来别的后果时才问：讨论还没说完，或者会推到别人也看得到的远端。
  const unresolved =
    r?.threads.filter((x) => !x.resolved && !x.draft).length ?? 0;
  const pushTarget = r?.mergePushTarget ?? (r?.upstream?.url || undefined);

  const requestMerge = () => {
    if (!r || busy) return;
    if (unresolved > 0 || pushTarget) setConfirming(true);
    else merge();
  };

  const merge = () => {
    if (!r || busy) return;
    setConfirming(false);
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
        setError(describeFailure(err, "merge"));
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
        const { message, detail } = describeFailure(err, "upstream");
        setUpstreamFailure({ message, reason: detail });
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
    merge: requestMerge,
    /** 就地确认开着时的内容；没开为 null。 */
    confirm: confirming
      ? { base: r?.code?.base ?? "", unresolved, pushTarget }
      : null,
    confirmMerge: merge,
    cancelMerge: () => setConfirming(false),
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
  const isTouch = useTouch();
  const isDisabled = m.busy || Boolean(disabled);
  const { confirm } = m;
  return (
    <Popover
      open={confirm !== null}
      onOpenChange={(open) => {
        if (!open) m.cancelMerge();
      }}
    >
      <PopoverAnchor className="flex shrink-0 items-center">
        <Button
          type="button"
          size="sm"
          disabled={isDisabled}
          data-testid="review-merge"
          onClick={m.merge}
          className={cn(
            "cursor-pointer rounded-r-none",
            isTouch && TOUCH_TALL_BUTTON,
          )}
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
              className={cn(
                "ml-px cursor-pointer rounded-l-none px-2",
                isTouch && cn("min-w-11", TOUCH_TALL_BUTTON),
              )}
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
      </PopoverAnchor>
      {confirm ? (
        <PopoverContent
          align="end"
          data-testid="merge-confirm"
          aria-label={t("review.merge.confirmTitle", { base: confirm.base })}
          className="w-80 max-w-[calc(100vw-2rem)]"
        >
          <p className="text-sm font-semibold">
            {t("review.merge.confirmTitle", { base: confirm.base })}
          </p>
          <ul className="mt-1.5 flex flex-col gap-1 text-xs text-muted-foreground">
            {confirm.unresolved > 0 ? (
              <li>
                {t("review.box.unresolved", { count: confirm.unresolved })}
              </li>
            ) : null}
            {confirm.pushTarget !== undefined ? (
              <li className="break-all" data-selectable-text="true">
                {confirm.pushTarget
                  ? t("review.merge.willPush", { target: confirm.pushTarget })
                  : t("review.merge.wontPush")}
              </li>
            ) : null}
          </ul>
          <div className="mt-3 flex justify-end gap-2">
            <Button
              type="button"
              variant="ghost"
              size="sm"
              data-testid="merge-confirm-cancel"
              onClick={m.cancelMerge}
              className="cursor-pointer"
            >
              {t("common.cancel")}
            </Button>
            <Button
              type="button"
              size="sm"
              data-testid="merge-confirm-ok"
              onClick={m.confirmMerge}
              className="cursor-pointer"
            >
              {t(`review.method.${m.method}`)}
            </Button>
          </div>
        </PopoverContent>
      ) : null}
    </Popover>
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
  actionError?: ReviewFailure | null;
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
      ? { code: sync.code, reason: sync.reason, message: undefined }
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
          {!interpolatesDetail ? (
            <FailureDetail detail={detail} className="mt-0.5 text-2xs" />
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
        <AlertDescription>
          <FailureText failure={m.error} />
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
          <FailureText
            failure={{
              message: knownCode
                ? t(`review.upstream.${knownCode}`)
                : (upstreamFailure.message ?? t("review.failure.upstream")),
              detail: upstreamFailure.reason,
            }}
          />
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
        <AlertDescription>
          <FailureText failure={ready.error} />
        </AlertDescription>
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
        <AlertDescription>
          <FailureText failure={actionError} />
        </AlertDescription>
      </Alert>,
    );
  }

  if (items.length === 0) return null;
  return (
    <div className={cn("flex flex-col gap-2 px-4 pb-2 sm:px-5", className)}>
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
  actionError?: ReviewFailure | null;
  onJump: (id: string) => void;
  onJumpChecklist?: (itemId: string) => void;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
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
        <div className="flex justify-end px-4 pt-2 sm:px-5">
          <Outcome r={r} />
        </div>
      </div>
    );
  }
  const canRequestRereview =
    ready && r.status === "changes" && (r.newCommitsCount ?? 0) > 0;
  const staleApproval =
    r.status === "approved" && Boolean(r.code) && (r.newCommitsCount ?? 0) > 0;

  // 手机上表单比页头剩下的地方高时缩到放得下，中间那段自己滚，提交按钮不会掉出屏幕。
  const shrinks = isTouch && s.open && "min-h-0 shrink";

  return (
    <div
      data-testid="review-action-bar"
      data-variant="bottom"
      className={cn("flex shrink-0 flex-col gap-2 pt-2 pb-3", shrinks)}
    >
      <ActionNotice r={r} m={m} ready={ready} actionError={actionError} />
      <div
        className={cn(
          "mx-auto flex w-full max-w-[900px] items-end gap-2 px-4 sm:px-5",
          shrinks,
        )}
      >
        {s.open ? (
          <div
            className={cn(
              "min-w-0 flex-1 rounded-xl bg-card shadow-sm",
              isTouch && "flex min-h-0 flex-col self-stretch",
            )}
          >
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
            className={cn(
              "flex h-9 min-w-0 flex-1 cursor-pointer items-center gap-2 rounded-lg bg-field-fill px-3 text-left text-sm transition-colors hover:bg-field-fill-hover focus-visible:focus-outline",
              isTouch && "min-h-11",
            )}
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
