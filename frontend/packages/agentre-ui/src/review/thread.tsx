// 行间对话串：开题 + 回复、回复框、标记已解决 / 重新打开；已解决收成一行；「已过时」附带原代码片段。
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
import { MarkdownText } from "../transcript/markdown-text";
import { Button } from "../ui/button";
import { Textarea } from "../ui/textarea";
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "../ui/tooltip";

import { PersonAvatar, notifyDelivery, personName } from "./bits";
import type { ActionResult, ReviewThread } from "./types";

/** 对话串的界面状态（回复框草稿、已解决展开态）——挂在详情页外层，切页签与重取不丢。 */
export type ThreadUi = {
  reply: Record<string, string | undefined>;
  expanded: Set<string>;
  setReply: (id: string, text: string | undefined) => void;
  toggleExpanded: (id: string, open: boolean) => void;
};

export function useThreadUi(): ThreadUi {
  const [reply, setReplyState] = React.useState<
    Record<string, string | undefined>
  >({});
  const [expanded, setExpanded] = React.useState<Set<string>>(() => new Set());
  return React.useMemo(
    () => ({
      reply,
      expanded,
      setReply: (id, text) => setReplyState((r) => ({ ...r, [id]: text })),
      toggleExpanded: (id, open) =>
        setExpanded((s) => {
          const n = new Set(s);
          if (open) n.add(id);
          else n.delete(id);
          return n;
        }),
    }),
    [reply, expanded],
  );
}

function ActionIcon({
  label,
  icon: Icon,
  onClick,
  disabled,
}: {
  label: string;
  icon: LucideIcon;
  onClick: () => void;
  disabled?: boolean;
}) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          aria-label={label}
          disabled={disabled}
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

export function useRangeLabel(c: {
  startLine: number;
  endLine: number;
  side?: "original";
}) {
  const { t } = useUiTranslation();
  const r =
    c.startLine === c.endLine
      ? t("review.comment.lineOne", { line: c.startLine })
      : t("review.comment.lineRange", { start: c.startLine, end: c.endLine });
  return c.side === "original" ? `${t("review.comment.base")} · ${r}` : r;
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
      "rounded px-1.5 py-px text-3xs font-medium",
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
  readOnly,
  onReply,
  onResolve,
  onEditDraft,
  onDeleteDraft,
}: {
  thread: ReviewThread;
  ui: ThreadUi;
  readOnly?: boolean;
  onReply: (body: string) => Promise<void | ActionResult> | void;
  onResolve: (resolved: boolean) => Promise<void> | void;
  onEditDraft?: () => void;
  onDeleteDraft?: () => Promise<void> | void;
}) {
  const { t } = useUiTranslation();
  const range = useRangeLabel(th);
  const first = th.messages[0];
  const replies = th.messages.length - 1;
  const open = ui.expanded.has(th.id);
  const [now] = React.useState(() => Date.now());
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const inFlightRef = React.useRef(false);

  const attrs = {
    "data-testid": "review-thread",
    "data-thread-id": th.id,
    "data-resolved": th.resolved ? "true" : undefined,
    "data-draft": th.draft ? "true" : undefined,
    "data-outdated": th.outdated ? "true" : undefined,
  };

  if (th.resolved && !open) {
    return (
      <div className="px-3 py-1.5 font-sans">
        <button
          type="button"
          {...attrs}
          onClick={() => ui.toggleExpanded(th.id, true)}
          className="flex w-full max-w-[760px] cursor-pointer items-center gap-2 rounded-lg bg-field-fill px-3 py-1.5 text-left text-2xs text-muted-foreground transition-colors hover:bg-field-fill-hover focus-visible:focus-outline"
        >
          <ChevronRight className="size-3 shrink-0" aria-hidden="true" />
          <Check
            className="size-3 shrink-0 text-status-running-text"
            aria-hidden="true"
          />
          <span className="shrink-0">{t("review.comment.resolved")}</span>
          <span className="shrink-0 font-mono text-3xs">{range}</span>
          <span className="min-w-0 truncate">
            {`${personName(first.author, t("review.me"))}: ${first.body.replace(/`/g, "")}`}
          </span>
          {replies > 0 ? (
            <span className="ml-auto shrink-0">
              {t("review.thread.replies", { count: replies })}
            </span>
          ) : null}
        </button>
      </div>
    );
  }

  const replyText = ui.reply[th.id];

  const runAction = <T,>(fn: () => Promise<T> | T, onOk?: (res: T) => void) => {
    if (inFlightRef.current) return;
    inFlightRef.current = true;
    setBusy(true);
    setError(null);
    Promise.resolve()
      .then(() => fn())
      .then(
        (res) => {
          inFlightRef.current = false;
          setBusy(false);
          onOk?.(res);
        },
        (e: unknown) => {
          inFlightRef.current = false;
          setBusy(false);
          setError(e instanceof Error ? e.message : String(e));
        },
      );
  };

  const sendReply = () => {
    const v = (replyText ?? "").trim();
    if (!v) return;
    // 失败时保留输入内容，成功后才清空。
    runAction(
      () => onReply(v),
      (res) => {
        ui.setReply(th.id, undefined);
        if (res && typeof res === "object" && "delivery" in res) {
          notifyDelivery(res.delivery, t);
        }
      },
    );
  };

  return (
    <div className="px-3 py-2 font-sans">
      <div
        {...attrs}
        className="max-w-[760px] overflow-hidden rounded-lg bg-card text-foreground shadow-xs"
      >
        <div className="flex h-8 items-center gap-2 bg-muted/40 px-3">
          {th.resolved ? (
            <button
              type="button"
              aria-label={t("review.thread.collapse")}
              onClick={() => ui.toggleExpanded(th.id, false)}
              className="-ml-1 flex size-5 cursor-pointer items-center justify-center rounded text-muted-foreground transition-colors hover:bg-accent focus-visible:focus-outline"
            >
              <ChevronRight className="size-3 rotate-90" aria-hidden="true" />
            </button>
          ) : null}
          <span className="font-mono text-3xs text-muted-foreground">
            {range}
          </span>
          {th.draft ? (
            <Tag tone="draft">{t("review.comment.draft")}</Tag>
          ) : null}
          {th.outdated ? (
            <Tag tone="outdated" title={t("review.comment.staleHint")}>
              {t("review.thread.outdated")}
            </Tag>
          ) : null}
          {th.resolved ? (
            <Tag tone="resolved">{t("review.comment.resolved")}</Tag>
          ) : null}
          {th.draft && !readOnly ? (
            <TooltipProvider delayDuration={200}>
              <div className="ml-auto flex items-center gap-0.5">
                {onEditDraft ? (
                  <ActionIcon
                    label={t("review.comment.edit")}
                    icon={Pencil}
                    disabled={busy}
                    onClick={onEditDraft}
                  />
                ) : null}
                {onDeleteDraft ? (
                  <ActionIcon
                    label={t("review.comment.delete")}
                    icon={Trash2}
                    disabled={busy}
                    onClick={() => runAction(() => onDeleteDraft())}
                  />
                ) : null}
              </div>
            </TooltipProvider>
          ) : null}
        </div>
        {th.outdated && th.outdated.lines.length > 0 ? (
          <pre
            data-testid="thread-outdated-snippet"
            data-selectable-text="true"
            className="m-0 overflow-x-auto bg-muted/30 py-1 font-mono text-2xs leading-5 text-muted-foreground"
          >
            {th.outdated.lines.map((l, i) => {
              const n = th.outdated!.startLine + i;
              const hit = n >= th.startLine && n <= th.endLine;
              return (
                <div
                  key={i}
                  className={cn(
                    "flex",
                    hit && "bg-status-waiting-bg/60 text-foreground",
                  )}
                >
                  <span className="w-10 shrink-0 select-none pr-2 text-right">
                    {n}
                  </span>
                  <span className="whitespace-pre">{l}</span>
                </div>
              );
            })}
          </pre>
        ) : null}
        <ol className="flex flex-col gap-0.5">
          {th.messages.map((m, i) => (
            <li key={m.id} data-testid="thread-message" className="px-3 py-2">
              <div className="flex h-5 items-center gap-2">
                <PersonAvatar person={m.author} />
                <span className="text-xs font-medium">
                  {personName(m.author, t("review.me"))}
                </span>
                <span className="text-3xs text-muted-foreground">
                  {th.draft && i === 0
                    ? t("review.comment.draft")
                    : formatRelativeTime(m.at, now, t)}
                </span>
              </div>
              <div
                data-selectable-text="true"
                className={cn(
                  "mt-1 pl-7 text-xs leading-relaxed [&_.markdown-body]:text-xs",
                  th.resolved && "text-muted-foreground",
                )}
              >
                <MarkdownText text={m.body} />
              </div>
            </li>
          ))}
        </ol>
        {error ? (
          <p
            role="alert"
            data-testid="thread-error"
            className="px-3 py-1.5 text-2xs text-destructive-text"
          >
            {error}
          </p>
        ) : null}
        {th.draft || readOnly ? null : (
          <div className="flex items-start gap-2 bg-muted/20 px-3 py-2">
            {replyText === undefined ? (
              <button
                type="button"
                data-testid="thread-reply-open"
                onClick={() => ui.setReply(th.id, "")}
                className="h-7 min-w-0 flex-1 cursor-pointer rounded-md bg-field-fill px-2.5 text-left text-xs text-muted-foreground transition-colors hover:bg-field-fill-hover focus-visible:focus-outline"
              >
                {t("review.thread.replyPlaceholder")}
              </button>
            ) : (
              <div className="flex min-w-0 flex-1 flex-col gap-1.5">
                <Textarea
                  data-testid="thread-reply-input"
                  aria-label={t("review.thread.replyPlaceholder")}
                  autoFocus
                  rows={2}
                  value={replyText}
                  placeholder={t("review.thread.replyPlaceholder")}
                  onChange={(e) => ui.setReply(th.id, e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Escape") {
                      e.preventDefault();
                      ui.setReply(th.id, undefined);
                    }
                    if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
                      e.preventDefault();
                      sendReply();
                    }
                    e.stopPropagation();
                  }}
                  className="min-h-[52px] resize-none bg-sheet text-xs md:text-xs"
                />
                <div className="flex justify-end gap-1.5">
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    disabled={busy}
                    onClick={() => ui.setReply(th.id, undefined)}
                    className="cursor-pointer"
                  >
                    {t("review.comment.cancel")}
                  </Button>
                  <Button
                    type="button"
                    size="xs"
                    data-testid="thread-reply-send"
                    disabled={busy || !replyText.trim()}
                    onClick={sendReply}
                    className="cursor-pointer"
                  >
                    {t("review.thread.reply")}
                  </Button>
                </div>
              </div>
            )}
            <Button
              type="button"
              variant="ghost"
              size="xs"
              disabled={busy}
              data-testid={th.resolved ? "thread-reopen" : "thread-resolve"}
              onClick={() =>
                runAction(
                  () => onResolve(!th.resolved),
                  () => {
                    if (th.resolved) ui.toggleExpanded(th.id, false);
                  },
                )
              }
              className="h-7 shrink-0 cursor-pointer gap-1 text-muted-foreground hover:text-foreground"
            >
              {th.resolved ? (
                <RotateCcw className="size-3.5" aria-hidden="true" />
              ) : (
                <Check className="size-3.5" aria-hidden="true" />
              )}
              {th.resolved
                ? t("review.comment.reopen")
                : t("review.comment.resolve")}
            </Button>
          </div>
        )}
      </div>
    </div>
  );
}

export function CommentEditor({
  anchor,
  text,
  existing,
  error,
  busy,
  onChange,
  onCancel,
  onSubmit,
}: {
  anchor: { startLine: number; endLine: number; side?: "original" };
  text: string;
  existing?: boolean;
  error?: string | null;
  busy?: boolean;
  onChange: (t: string) => void;
  onCancel: () => void;
  onSubmit: () => void;
}) {
  const { t } = useUiTranslation();
  const range = useRangeLabel(anchor);
  const ref = React.useRef<HTMLTextAreaElement>(null);
  React.useEffect(() => {
    const id = window.setTimeout(() => {
      ref.current?.focus();
      const n = ref.current?.value.length ?? 0;
      ref.current?.setSelectionRange(n, n);
    }, 60);
    return () => window.clearTimeout(id);
  }, []);
  return (
    <div className="px-3 py-2 font-sans">
      <div
        data-testid="review-comment-editor"
        className="max-w-[760px] rounded-lg bg-card p-2 shadow-xs"
      >
        <div className="flex h-5 items-center px-1">
          <span className="font-mono text-3xs text-muted-foreground">
            {range}
          </span>
        </div>
        <Textarea
          ref={ref}
          rows={3}
          value={text}
          aria-label={t("review.comment.placeholder")}
          placeholder={t("review.comment.placeholder")}
          onChange={(e) => onChange(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Escape") {
              e.preventDefault();
              onCancel();
            }
            if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
              e.preventDefault();
              if (!busy && text.trim()) onSubmit();
            }
            e.stopPropagation();
          }}
          className="mt-1 min-h-[68px] resize-none bg-sheet text-xs leading-relaxed md:text-xs"
        />
        {error ? (
          <p
            role="alert"
            data-testid="comment-editor-error"
            className="mt-1 px-1 text-2xs text-destructive-text"
          >
            {error}
          </p>
        ) : null}
        <div className="mt-2 flex items-center justify-end gap-1.5">
          <Button
            type="button"
            variant="ghost"
            size="xs"
            disabled={busy}
            onClick={onCancel}
            className="cursor-pointer"
          >
            {t("review.comment.cancel")}
          </Button>
          <Button
            type="button"
            size="xs"
            onClick={onSubmit}
            disabled={busy || !text.trim()}
            className="cursor-pointer"
          >
            {existing ? t("review.comment.save") : t("review.comment.add")}
          </Button>
        </div>
      </div>
    </div>
  );
}
