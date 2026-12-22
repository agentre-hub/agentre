// 行间 / 标点 / 整文件 / 清单项讨论卡片：开题 + 回复、带附件的回复框、标记已解决 / 重新打开；
// 已解决默认收成一行；「已过时」带上开题时那几行原文。
import {
  Check,
  ChevronRight,
  Pencil,
  RotateCcw,
  Trash2,
  type LucideIcon,
} from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { formatRelativeTime } from "../lib/relative-time";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "../ui/tooltip";
import { TOUCH_HIT_AREA, useTouch } from "../ui/touch";

import { QueuedBadge, WithdrawContext } from "./agent-work";
import {
  AttachmentComposer,
  AttachmentList,
  hasUnsentAttachment,
} from "./attachments";
import { PersonAvatar, notifyDelivery, personName } from "./bits";
import { FailureText, useDescribeFailure } from "./failure";
import type { ReviewInputDrafts } from "./input-drafts";
import {
  MentionContext,
  MentionText,
  extractMentionAgentIds,
} from "./mentions";
import { TOUCH_TALL_BUTTON } from "./touch-classes";
import type {
  Attachment,
  LineAnchor,
  LiveSessionsMap,
  ReplyThreadInput,
  ReviewFailure,
  ReviewThread,
  ThreadAnchor,
  WithdrawResult,
} from "./types";
import { isQueued } from "./work";

/** 讨论的界面状态（回复框里写了一半的字与附件、已解决的是否展开）——放在渲染器外面，切换不丢。 */
export type ThreadUi = {
  reply: Record<string, string | undefined>;
  replyAttachments: Record<string, Attachment[] | undefined>;
  expanded: Set<string>;
  /** 打开页面时恢复出来的回复：不抢焦点。 */
  restored?: ReadonlySet<string>;
  setReply: (id: string, text: string | undefined) => void;
  setReplyAttachments: (id: string, atts: Attachment[] | undefined) => void;
  toggleExpanded: (id: string, open: boolean) => void;
};

export function useThreadUi(
  resetKey?: string,
  drafts?: ReviewInputDrafts,
): ThreadUi {
  const [reply, setReplyState] = React.useState<
    Record<string, string | undefined>
  >({});
  const [replyAttachments, setReplyAttsState] = React.useState<
    Record<string, Attachment[] | undefined>
  >({});
  const [expanded, setExpanded] = React.useState<Set<string>>(() => new Set());
  const [restored, setRestored] = React.useState<ReadonlySet<string>>(
    () => new Set(),
  );

  React.useEffect(() => {
    if (resetKey === undefined) return;
    const saved = Object.entries(drafts?.readAll("replies") ?? {});
    setReplyState(Object.fromEntries(saved.map(([k, v]) => [k, v.text])));
    setReplyAttsState(
      Object.fromEntries(saved.map(([k, v]) => [k, v.attachments])),
    );
    setRestored(new Set(saved.map(([k]) => k)));
    setExpanded(new Set());
    // 只跟着审阅走：端口换身份时不该把正在写的回复重置一遍。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [resetKey]);

  return React.useMemo(
    () => ({
      reply,
      replyAttachments,
      expanded,
      restored,
      setReply: (id, text) => {
        setReplyState((r) => ({ ...r, [id]: text }));
        drafts?.write(
          "replies",
          id,
          text === undefined
            ? null
            : {
                text,
                attachments: drafts.read("replies", id)?.attachments ?? [],
              },
        );
      },
      setReplyAttachments: (id, atts) => {
        setReplyAttsState((r) => ({ ...r, [id]: atts }));
        drafts?.write("replies", id, {
          text: drafts.read("replies", id)?.text ?? "",
          attachments: atts ?? [],
        });
      },
      toggleExpanded: (id, open) =>
        setExpanded((s) => {
          const n = new Set(s);
          if (open) n.add(id);
          else n.delete(id);
          return n;
        }),
    }),
    [reply, replyAttachments, expanded, restored, drafts],
  );
}

function ActionIcon({
  label,
  icon: Icon,
  onClick,
}: {
  label: string;
  icon: LucideIcon;
  onClick: () => void;
}) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          aria-label={label}
          onClick={onClick}
          className="cursor-pointer text-muted-foreground hover:text-foreground"
        >
          <Icon className="size-3.5" aria-hidden="true" />
        </Button>
      </TooltipTrigger>
      <TooltipContent side="bottom">{label}</TooltipContent>
    </Tooltip>
  );
}

/** 行范围标签（代码行 / 文本附件行）。 */
export function useRangeLabel(anchor: LineAnchor): string {
  const { t } = useUiTranslation();
  const r =
    anchor.startLine === anchor.endLine
      ? t("review.comment.lineOne", { line: anchor.startLine })
      : t("review.comment.lineRange", {
          start: anchor.startLine,
          end: anchor.endLine,
        });
  return anchor.side === "original" ? `${t("review.comment.base")} · ${r}` : r;
}

/** 任意锚点类型的可读位置标签。 */
export function useAnchorLabel(anchor: ThreadAnchor | LineAnchor): string {
  const { t } = useUiTranslation();
  if (!("kind" in anchor)) {
    const r =
      anchor.startLine === anchor.endLine
        ? t("review.comment.lineOne", { line: anchor.startLine })
        : t("review.comment.lineRange", {
            start: anchor.startLine,
            end: anchor.endLine,
          });
    return anchor.side === "original"
      ? `${t("review.comment.base")} · ${r}`
      : r;
  }
  switch (anchor.kind) {
    case "codeLine":
    case "attachmentLine": {
      const r =
        anchor.startLine === anchor.endLine
          ? t("review.comment.lineOne", { line: anchor.startLine })
          : t("review.comment.lineRange", {
              start: anchor.startLine,
              end: anchor.endLine,
            });
      return anchor.side === "original"
        ? `${t("review.comment.base")} · ${r}`
        : r;
    }
    case "imagePin":
      return t("review.comment.pinLabel", { pin: anchor.pin });
    case "attachmentFile":
      return t("review.comment.wholeFile");
    case "checklistItem":
      return t("review.checklist.anchorLabel");
  }
}

/** 交付说明在锚点里的附件标识（交付说明不是附件，没有自己的名字）。 */
export const NOTE_KEY = "__note__";

/** 锚点目标的可读名字：交付说明上的按行评论显示「交付说明」，不显示内部标识。 */
export function useAnchorTargetName(anchor: ThreadAnchor): string {
  const { t } = useUiTranslation();
  if (anchor.kind === "attachmentLine" && anchor.attachmentId === NOTE_KEY) {
    return t("review.deliverable.noteTitle");
  }
  return anchorTargetName(anchor);
}

export function anchorTargetName(anchor: ThreadAnchor): string {
  if (anchor.kind === "codeLine") {
    return anchor.path.split("/").pop() ?? anchor.path;
  }
  if (anchor.kind === "checklistItem") return anchor.title;
  return anchor.name;
}

const Tag = ({
  tone,
  children,
  title,
}: {
  tone: "draft" | "outdated" | "resolved";
  children: React.ReactNode;
  title?: string;
}) => (
  <span
    title={title}
    className={cn(
      "rounded px-1.5 py-px text-2xs font-medium",
      tone === "draft"
        ? "bg-primary/12 text-primary-text"
        : tone === "outdated"
          ? "bg-status-waiting-bg text-status-waiting-text"
          : "bg-status-running-bg text-status-running-text",
    )}
  >
    {children}
  </span>
);

export function ThreadCard({
  thread: th,
  ui,
  live,
  readOnly,
  highlighted,
  onHoverChange,
  onReply,
  onResolve,
  onEditDraft,
  onDeleteDraft,
  compactPadding,
  removed,
  oldImageRound,
  onSelectOldImageRound,
  onJumpChatReply,
  hideAnchorHeader,
  bare,
}: {
  thread: ReviewThread;
  ui: ThreadUi;
  live?: LiveSessionsMap;
  readOnly?: boolean;
  highlighted?: boolean;
  onHoverChange?: (hovered: boolean) => void;
  onReply: (input: ReplyThreadInput) => void | Promise<unknown>;
  onResolve: (resolved: boolean) => void | Promise<unknown>;
  onEditDraft?: () => void;
  onDeleteDraft?: () => void;
  compactPadding?: boolean;
  removed?: boolean;
  oldImageRound?: number;
  onSelectOldImageRound?: () => void;
  onJumpChatReply?: (ref: NonNullable<ReviewThread["chatReplyRef"]>) => void;
  hideAnchorHeader?: boolean;
  bare?: boolean;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const withdraw = React.useContext(WithdrawContext);
  const { agents } = React.useContext(MentionContext);
  const pickedMentionsRef = React.useRef<Map<string, string>>(new Map());
  const range = useAnchorLabel(th.anchor);
  const replyText = ui.reply[th.id];
  const replyAtts = ui.replyAttachments[th.id] ?? [];
  const [sending, setSending] = React.useState(false);
  const [resolving, setResolving] = React.useState(false);
  const [error, setError] = React.useState<ReviewFailure | null>(null);
  const describeFailure = useDescribeFailure();
  const [now] = React.useState(() => Date.now());

  const attrs = {
    "data-testid": "review-thread",
    "data-thread-id": th.id,
    "data-draft": th.draft ? "true" : undefined,
    "data-outdated": th.outdated ? "true" : undefined,
    "data-resolved": th.resolved ? "true" : undefined,
  };

  if (th.resolved && !ui.expanded.has(th.id)) {
    const first = th.messages[0];
    return (
      <div
        className={cn(compactPadding ? "py-1" : "px-3 py-1.5", "font-sans")}
        onMouseEnter={() => onHoverChange?.(true)}
        onMouseLeave={() => onHoverChange?.(false)}
      >
        <button
          type="button"
          {...attrs}
          aria-expanded="false"
          onClick={() => ui.toggleExpanded(th.id, true)}
          className={cn(
            "flex w-full cursor-pointer items-center gap-2 rounded-lg bg-field-fill px-2.5 py-1.5 text-left text-xs text-muted-foreground transition-colors hover:bg-field-fill-hover focus-visible:focus-outline",
            !bare && "max-w-[760px]",
            highlighted && "bg-primary-soft",
            isTouch && "min-h-11",
          )}
        >
          <ChevronRight className="size-3.5 shrink-0" aria-hidden="true" />
          <Tag tone="resolved">{t("review.comment.resolved")}</Tag>
          {first ? <PersonAvatar person={first.author} /> : null}
          <span className="min-w-0 flex-1 truncate">
            {first?.body ||
              first?.attachments?.map((a) => a.name).join(", ") ||
              ""}
          </span>
          {th.messages.length > 1 ? (
            <span className="shrink-0 text-2xs">
              {t("review.thread.replies", { count: th.messages.length - 1 })}
            </span>
          ) : null}
        </button>
      </div>
    );
  }

  const canSendReply =
    !sending &&
    !hasUnsentAttachment(replyAtts) &&
    ((replyText ?? "").trim().length > 0 || replyAtts.length > 0);

  const sendReply = () => {
    if (!canSendReply) return;
    const v = (replyText ?? "").trim();
    const atts = replyAtts.length > 0 ? replyAtts : undefined;
    const toAgentIds = extractMentionAgentIds(
      v,
      agents,
      pickedMentionsRef.current,
    );
    const input: ReplyThreadInput = {
      body: v,
      ...(atts ? { attachments: atts } : {}),
      ...(toAgentIds.length > 0 ? { toAgentIds } : {}),
    };
    setSending(true);
    setError(null);
    const promise = onReply(input);
    void Promise.resolve(promise).then(
      (res) => {
        setSending(false);
        pickedMentionsRef.current.clear();
        ui.setReply(th.id, undefined);
        ui.setReplyAttachments(th.id, undefined);
        if (res && typeof res === "object" && "delivery" in res) {
          notifyDelivery(
            (res as { delivery?: Parameters<typeof notifyDelivery>[0] })
              .delivery,
            t,
          );
        }
      },
      (err: unknown) => {
        setSending(false);
        setError(describeFailure(err, "reply"));
      },
    );
  };

  const handleResolveClick = () => {
    if (resolving) return;
    setResolving(true);
    setError(null);
    let p: Promise<unknown>;
    try {
      p = Promise.resolve(onResolve(!th.resolved));
    } catch (err) {
      setResolving(false);
      setError(describeFailure(err, th.resolved ? "unresolve" : "resolve"));
      return;
    }
    void p.then(
      () => {
        setResolving(false);
      },
      (err: unknown) => {
        setResolving(false);
        setError(describeFailure(err, th.resolved ? "unresolve" : "resolve"));
      },
    );
  };

  const handleWithdraw = (messageId: string) => {
    if (!withdraw) return;
    setError(null);
    let p: Promise<WithdrawResult>;
    try {
      p = Promise.resolve(withdraw(messageId));
    } catch (err) {
      setError(describeFailure(err, "withdraw"));
      return;
    }
    return p.then(
      (res) => {
        const body = typeof res === "string" ? res : res.body;
        const atts = typeof res === "string" ? undefined : res.attachments;
        ui.setReply(th.id, body);
        if (atts && atts.length > 0) ui.setReplyAttachments(th.id, atts);
      },
      (err: unknown) => {
        setError(describeFailure(err, "withdraw"));
      },
    );
  };

  const showMetaHeader =
    !bare &&
    (!hideAnchorHeader ||
      th.draft ||
      !!th.outdated ||
      !!removed ||
      !!oldImageRound ||
      th.resolved);

  const lineAnchor =
    th.anchor.kind === "codeLine" || th.anchor.kind === "attachmentLine"
      ? th.anchor
      : null;

  return (
    <div
      className={cn(compactPadding ? "py-1" : "px-3 py-2", "font-sans")}
      onMouseEnter={() => onHoverChange?.(true)}
      onMouseLeave={() => onHoverChange?.(false)}
    >
      <div
        {...attrs}
        className={cn(
          !bare && "max-w-[760px]",
          "rounded-lg transition-colors",
          hideAnchorHeader ? "py-1" : "bg-field-fill px-3 py-2",
          highlighted && "bg-primary-soft",
        )}
      >
        {showMetaHeader ? (
          <div className="mb-1.5 flex min-h-5 flex-wrap items-center gap-1.5 text-2xs text-muted-foreground">
            {!hideAnchorHeader ? (
              th.anchor.kind === "imagePin" ? (
                <span
                  aria-label={t("review.comment.pinLabel", {
                    pin: th.anchor.pin,
                  })}
                  className="inline-flex size-4 shrink-0 items-center justify-center rounded-full bg-primary font-mono text-2xs font-semibold text-primary-foreground"
                >
                  {th.anchor.pin}
                </span>
              ) : (
                <span className="font-mono">{range}</span>
              )
            ) : null}
            {th.draft ? (
              <Tag tone="draft">{t("review.comment.draft")}</Tag>
            ) : null}
            {th.outdated || oldImageRound ? (
              <Tag tone="outdated" title={t("review.comment.staleHint")}>
                {t("review.thread.outdated")}
              </Tag>
            ) : null}
            {removed ? (
              <Tag tone="outdated">{t("review.deliverable.removedBadge")}</Tag>
            ) : null}
            {oldImageRound ? (
              <button
                type="button"
                data-testid="image-pin-old-round-btn"
                onClick={onSelectOldImageRound}
                className={cn(
                  isTouch && TOUCH_HIT_AREA,
                  "cursor-pointer rounded bg-button-fill px-1.5 py-px text-2xs font-medium text-foreground transition-colors hover:bg-button-fill-hover focus-visible:focus-outline",
                )}
              >
                {t("review.deliverable.pinOldRound", { round: oldImageRound })}
              </button>
            ) : null}
            {th.resolved ? (
              <Tag tone="resolved">{t("review.comment.resolved")}</Tag>
            ) : null}
            <span className="flex-1" />
            {th.draft && !readOnly ? (
              <TooltipProvider delayDuration={300}>
                <div
                  className={cn(
                    "flex items-center gap-0.5",
                    isTouch && "gap-2",
                  )}
                >
                  {onEditDraft ? (
                    <ActionIcon
                      label={t("review.comment.edit")}
                      icon={Pencil}
                      onClick={onEditDraft}
                    />
                  ) : null}
                  {onDeleteDraft ? (
                    <ActionIcon
                      label={t("review.comment.delete")}
                      icon={Trash2}
                      onClick={onDeleteDraft}
                    />
                  ) : null}
                </div>
              </TooltipProvider>
            ) : null}
            {th.resolved ? (
              <button
                type="button"
                onClick={() => ui.toggleExpanded(th.id, false)}
                className={cn(
                  isTouch && TOUCH_HIT_AREA,
                  "cursor-pointer rounded px-1.5 py-0.5 text-2xs hover:bg-accent hover:text-foreground focus-visible:focus-outline",
                )}
              >
                {t("review.thread.collapse")}
              </button>
            ) : null}
          </div>
        ) : null}

        {th.outdated && !bare ? (
          <pre
            data-testid="thread-outdated-snippet"
            data-selectable-text="true"
            className="mb-2 overflow-x-auto rounded-md bg-muted/60 px-2.5 py-1.5 font-mono text-2xs leading-relaxed text-muted-foreground"
          >
            {th.outdated.lines.map((l, i) => {
              const n = th.outdated!.startLine + i;
              const hit =
                lineAnchor !== null &&
                n >= lineAnchor.startLine &&
                n <= lineAnchor.endLine;
              return (
                <div
                  key={n}
                  className={cn(
                    "px-1",
                    hit && "rounded-xs bg-status-waiting-bg/50 text-foreground",
                  )}
                >
                  {`${String(n).padStart(3)}  ${l}`}
                </div>
              );
            })}
          </pre>
        ) : null}

        <ol className="flex flex-col gap-3">
          {th.messages.map((m, i) => {
            const msgQueued = isQueued(m, live ?? {});
            return (
              <li key={m.id} data-testid="thread-message">
                <div className="flex h-5 items-center gap-2">
                  <PersonAvatar
                    person={m.author}
                    className="size-5 rounded-[5px] text-2xs"
                  />
                  <span className="text-sm font-medium text-foreground">
                    {personName(m.author, t("review.me"))}
                  </span>
                  <span className="text-xs text-muted-foreground">
                    {th.draft && i === 0
                      ? t("review.comment.draft")
                      : formatRelativeTime(m.at, now, t)}
                  </span>
                  {msgQueued && withdraw ? (
                    <span className="ml-auto">
                      <QueuedBadge onWithdraw={() => handleWithdraw(m.id)} />
                    </span>
                  ) : null}
                </div>
                {m.body ? (
                  <div
                    data-selectable-text="true"
                    className={cn(
                      "mt-0.5 pl-7 text-sm leading-relaxed [&_.markdown-body]:text-sm [&_.markdown-body]:leading-relaxed",
                      th.resolved && "text-muted-foreground",
                    )}
                  >
                    <MentionText text={m.body} />
                  </div>
                ) : null}
                {m.attachments && m.attachments.length > 0 ? (
                  <AttachmentList
                    attachments={m.attachments}
                    compact
                    className="mt-1.5 pl-7"
                  />
                ) : null}
              </li>
            );
          })}
        </ol>

        {th.chatReplyRef ? (
          <div className="mt-2.5 pl-7">
            <button
              type="button"
              data-testid="thread-chat-reply-link"
              onClick={() => onJumpChatReply?.(th.chatReplyRef!)}
              className={cn(
                isTouch && TOUCH_HIT_AREA,
                "inline-flex cursor-pointer items-center gap-1 rounded bg-primary-soft px-2 py-0.5 text-xs text-primary-text transition-colors hover:bg-primary/15 focus-visible:focus-outline",
              )}
            >
              <span>
                {t("review.thread.repliedInChat", {
                  name: personName(th.chatReplyRef.agent, t("review.me")),
                })}
              </span>
              <ChevronRight className="size-3.5" aria-hidden="true" />
            </button>
          </div>
        ) : null}

        {error ? (
          <div
            role="alert"
            className="mt-2 pl-7 text-2xs text-destructive-text"
          >
            <FailureText failure={error} />
          </div>
        ) : null}

        {!readOnly && !th.draft ? (
          <div className="mt-3 pl-7">
            {replyText !== undefined ? (
              <AttachmentComposer
                autoFocus={!ui.restored?.has(th.id)}
                rows={2}
                value={replyText}
                onChange={(v) => ui.setReply(th.id, v)}
                attachments={replyAtts}
                onAttachmentsChange={(next) =>
                  ui.setReplyAttachments(
                    th.id,
                    typeof next === "function" ? next(replyAtts) : next,
                  )
                }
                placeholder={t("review.thread.replyPlaceholder")}
                ariaLabel={t("review.thread.replyPlaceholder")}
                textareaTestId="thread-reply-input"
                onPickMention={(a) =>
                  pickedMentionsRef.current.set(a.name, a.id)
                }
                onSubmit={sendReply}
                onCancel={() => {
                  ui.setReply(th.id, undefined);
                  ui.setReplyAttachments(th.id, undefined);
                }}
                actions={
                  <>
                    <Button
                      type="button"
                      size="xs"
                      variant="ghost"
                      disabled={sending}
                      onClick={() => {
                        ui.setReply(th.id, undefined);
                        ui.setReplyAttachments(th.id, undefined);
                      }}
                      className="cursor-pointer"
                    >
                      {t("review.comment.cancel")}
                    </Button>
                    <Button
                      type="button"
                      size="xs"
                      data-testid="thread-reply-send"
                      disabled={!canSendReply}
                      onClick={sendReply}
                      className="cursor-pointer"
                    >
                      {t("review.thread.reply")}
                    </Button>
                  </>
                }
              />
            ) : (
              <div className="flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  data-testid="thread-reply-open"
                  onClick={() => ui.setReply(th.id, "")}
                  className={cn(
                    "h-7 min-w-[140px] flex-1 cursor-pointer rounded-md bg-sheet/80 px-2.5 text-left text-xs text-muted-foreground transition-colors hover:bg-sheet hover:text-foreground focus-visible:focus-outline",
                    isTouch && "min-h-11",
                  )}
                >
                  {t("review.thread.replyPlaceholder")}
                </button>
                <Button
                  type="button"
                  size="xs"
                  variant="ghost"
                  data-testid={th.resolved ? "thread-reopen" : "thread-resolve"}
                  disabled={resolving}
                  onClick={handleResolveClick}
                  className={cn(
                    "cursor-pointer text-muted-foreground hover:text-foreground",
                    isTouch && TOUCH_TALL_BUTTON,
                  )}
                >
                  {th.resolved ? (
                    <>
                      <RotateCcw data-icon="inline-start" aria-hidden="true" />
                      {t("review.comment.reopen")}
                    </>
                  ) : (
                    <>
                      <Check data-icon="inline-start" aria-hidden="true" />
                      {t("review.comment.resolve")}
                    </>
                  )}
                </Button>
              </div>
            )}
          </div>
        ) : null}
      </div>
    </div>
  );
}

/** 新建或编辑草稿行评论的编辑器（受控模式，与 ReviewFileSection / 交付物卡片共用）。 */
export function CommentEditor({
  anchor,
  text,
  existing,
  compactPadding,
  autoFocus = true,
  attachments = [],
  onAttachmentsChange,
  onChange,
  onCancel,
  onSubmit,
}: {
  anchor: LineAnchor | ThreadAnchor;
  text: string;
  existing?: boolean;
  compactPadding?: boolean;
  autoFocus?: boolean;
  attachments?: Attachment[];
  onAttachmentsChange?: (
    next: Attachment[] | ((prev: Attachment[]) => Attachment[]),
  ) => void;
  onChange: (next: string) => void;
  onCancel: () => void;
  onSubmit: () => void | Promise<unknown>;
}) {
  const { t } = useUiTranslation();
  const range = useAnchorLabel(anchor);
  const [localAtts, setLocalAtts] = React.useState<Attachment[]>(attachments);
  const [submitting, setSubmitting] = React.useState(false);
  const [error, setError] = React.useState<ReviewFailure | null>(null);
  const describeFailure = useDescribeFailure();
  const effectiveAtts = onAttachmentsChange ? attachments : localAtts;
  const setEffectiveAtts = onAttachmentsChange ?? setLocalAtts;
  const canSend =
    !submitting &&
    !hasUnsentAttachment(effectiveAtts) &&
    (text.trim().length > 0 || effectiveAtts.length > 0);

  const handleSubmit = () => {
    if (!canSend) return;
    setSubmitting(true);
    setError(null);
    let req: Promise<unknown>;
    try {
      req = Promise.resolve(onSubmit());
    } catch (err) {
      setSubmitting(false);
      setError(describeFailure(err, "saveComment"));
      return;
    }
    void req.then(
      () => {
        setSubmitting(false);
      },
      (err: unknown) => {
        setSubmitting(false);
        setError(describeFailure(err, "saveComment"));
      },
    );
  };

  return (
    <div
      data-testid="review-comment-editor"
      className={cn(compactPadding ? "py-1" : "px-3 py-2", "font-sans")}
    >
      <div className="max-w-[760px] rounded-lg bg-field-fill p-2.5">
        <p className="mb-1.5 font-mono text-2xs text-muted-foreground">
          {range}
        </p>
        <AttachmentComposer
          autoFocus={autoFocus}
          rows={3}
          value={text}
          onChange={onChange}
          attachments={effectiveAtts}
          onAttachmentsChange={setEffectiveAtts}
          placeholder={t("review.comment.placeholder")}
          ariaLabel={t("review.comment.placeholder")}
          textareaTestId="comment-editor-input"
          className="bg-sheet/80 hover:bg-sheet"
          onSubmit={canSend ? handleSubmit : undefined}
          onCancel={submitting ? undefined : onCancel}
          actions={
            <>
              <Button
                type="button"
                size="xs"
                variant="ghost"
                disabled={submitting}
                onClick={onCancel}
                className="cursor-pointer"
              >
                {t("review.comment.cancel")}
              </Button>
              <Button
                type="button"
                size="xs"
                data-testid="comment-editor-submit"
                disabled={!canSend}
                onClick={handleSubmit}
                className="cursor-pointer"
              >
                {existing ? t("review.comment.save") : t("review.comment.add")}
              </Button>
            </>
          }
        />
        {error ? (
          <div role="alert" className="mt-1.5 text-2xs text-destructive-text">
            <FailureText failure={error} />
          </div>
        ) : null}
      </div>
    </div>
  );
}
