// 对话流中的紧凑审阅消息卡片：
// 当一条对话消息经 parseReviewMessage 识别为审阅消息时，渲染为紧凑卡片（带可点的审阅标识
// 回调宿主定位到侧边审阅或对应对话串），并支持展开/收起完整原文。
import { ChevronDown, ChevronRight, GitPullRequestArrow } from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { TOUCH_HIT_AREA, useTouch } from "../ui/touch";

import {
  parseReviewMessage,
  type ParsedReviewMessage,
} from "./review-message-parser";

export interface ChatReviewMessageProps {
  /** 消息原文（如果已解析，也可通过 parsed 传入避免重复解析）。 */
  text: string;
  parsed?: ParsedReviewMessage;
  /** 点击审阅标识时回调宿主（例如打开右侧审阅面板并定位到对应审阅或对话串）。 */
  onOpenReview?: (target: ParsedReviewMessage) => void;
  className?: string;
}

export function ChatReviewMessage({
  text,
  parsed: parsedProp,
  onOpenReview,
  className,
}: ChatReviewMessageProps) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const [showRaw, setShowRaw] = React.useState(false);

  const parsed = React.useMemo(
    () => parsedProp ?? parseReviewMessage(text),
    [parsedProp, text],
  );

  if (!parsed) {
    return (
      <p
        data-selectable-text="true"
        className={cn("whitespace-pre-wrap break-words", className)}
      >
        {text}
      </p>
    );
  }

  const kindLabel = (() => {
    switch (parsed.kind) {
      case "changes":
        return t("review.chatMsg.changes");
      case "commentReply":
        return t("review.chatMsg.commentReply");
      case "comment":
        return t("review.chatMsg.comment");
      case "merged":
        return t("review.chatMsg.merged");
      case "approved":
        return t("review.chatMsg.approved");
      case "reviewerPrompt":
        return t("review.chatMsg.reviewerPrompt");
      case "nextRound":
        return t("review.chatMsg.nextRound", { round: parsed.round ?? 1 });
      case "mention":
        return t("review.chatMsg.mention", {
          actor: parsed.actor ?? t("review.me"),
        });
      case "resumeReview":
        return t("review.chatMsg.resumeReview");
      case "resumeFix":
        return t("review.chatMsg.resumeFix");
    }
  })();

  const refLabel = parsed.threadShortId
    ? `${parsed.reviewShortId} · ${parsed.threadShortId}`
    : parsed.reviewShortId;

  return (
    <div
      data-testid="chat-review-message"
      data-review-kind={parsed.kind}
      data-review-short-id={parsed.reviewShortId}
      className={cn("flex min-w-0 flex-col gap-1.5", className)}
    >
      <div className="flex min-w-0 flex-wrap items-center gap-1.5">
        <button
          type="button"
          data-testid="chat-review-ref"
          data-review-short-id={parsed.reviewShortId}
          data-thread-short-id={parsed.threadShortId ?? ""}
          onClick={() => onOpenReview?.(parsed)}
          className={cn(
            isTouch && TOUCH_HIT_AREA,
            "inline-flex max-w-full cursor-pointer items-center gap-1 rounded-md bg-primary-soft px-2 py-0.5 font-mono text-2xs font-medium text-primary-text transition-colors hover:bg-primary/20 focus-visible:focus-outline",
          )}
        >
          <GitPullRequestArrow className="size-3 shrink-0" aria-hidden="true" />
          <span className="truncate">{refLabel}</span>
        </button>
        <span className="text-xs font-medium text-foreground">{kindLabel}</span>
        {parsed.round !== undefined && parsed.kind !== "nextRound" ? (
          <span className="text-2xs text-muted-foreground">
            {t("review.round", { n: parsed.round })}
          </span>
        ) : null}
      </div>

      <p
        data-selectable-text="true"
        className="min-w-0 truncate text-xs text-muted-foreground"
        title={parsed.title}
      >
        {parsed.title}
      </p>

      <div>
        <button
          type="button"
          data-testid="chat-review-toggle-raw"
          aria-expanded={showRaw}
          onClick={() => setShowRaw((v) => !v)}
          className={cn(
            isTouch && TOUCH_HIT_AREA,
            "inline-flex cursor-pointer items-center gap-1 text-2xs text-muted-foreground transition-colors hover:text-foreground focus-visible:focus-outline",
          )}
        >
          {showRaw ? (
            <ChevronDown className="size-3" aria-hidden="true" />
          ) : (
            <ChevronRight className="size-3" aria-hidden="true" />
          )}
          <span>
            {showRaw
              ? t("review.chatMsg.hideRaw")
              : t("review.chatMsg.showRaw")}
          </span>
        </button>
      </div>

      {showRaw ? (
        <pre
          data-testid="chat-review-raw"
          data-selectable-text="true"
          className="max-h-64 overflow-auto rounded-md bg-muted/40 p-2.5 font-mono text-2xs leading-relaxed whitespace-pre-wrap break-words text-foreground"
        >
          {text}
        </pre>
      ) : null}
    </div>
  );
}
