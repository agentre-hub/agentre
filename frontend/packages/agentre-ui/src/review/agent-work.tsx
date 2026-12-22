// agent 正在这份审阅上干活：时间线末尾的活动行、页头的小签、信息栏里的标记，都读同一份 AgentWork。
import { CircleHelp, CirclePause, Clock3, type LucideIcon } from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { formatRelativeTime } from "../lib/relative-time";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import { StatusMark } from "../ui/status-mark";
import { useTouch } from "../ui/touch";

import { PersonAvatar, personName } from "./bits";
import { FailureText, useDescribeFailure } from "./failure";
import type {
  AgentWork,
  ReviewFailure,
  ReviewNav,
  ReviewPorts,
  WithdrawResult,
} from "./types";

/** 撤回排队消息：返回原文（及可选附件），调用处放回自己的输入框。 */
export const WithdrawContext = React.createContext<
  ((messageId: string) => Promise<WithdrawResult>) | null
>(null);

export const authorWork = (work?: readonly AgentWork[]) =>
  work?.find((w) => w.role === "fix");

/** 「正在修改」「在等你回答」……一处写，到处用。 */
export function useWorkText() {
  const { t } = useUiTranslation();
  return (w: AgentWork) => {
    if (w.state === "running") {
      return t(
        w.role === "fix" ? "review.work.fixing" : "review.work.reviewing",
      );
    }
    if (w.state === "queued") return t("review.work.queued");
    if (w.state === "waiting") return t("review.work.waiting");
    return t(
      w.role === "review" ? "review.work.stoppedReview" : "review.work.stopped",
    );
  };
}

const STATIC_ICON: Record<
  "waiting" | "stopped" | "queued",
  { icon: LucideIcon; tone: string }
> = {
  waiting: { icon: CircleHelp, tone: "text-status-waiting-text" },
  stopped: { icon: CirclePause, tone: "text-muted-foreground" },
  queued: { icon: Clock3, tone: "text-muted-foreground" },
};

export function WorkMark({
  w,
  className,
}: {
  w: AgentWork;
  className?: string;
}) {
  if (w.state === "running") {
    return (
      <StatusMark
        state="running"
        className={cn("size-4 shrink-0", className)}
      />
    );
  }
  const { icon: Icon, tone } = STATIC_ICON[w.state];
  return (
    <Icon
      className={cn("size-4 shrink-0", tone, className)}
      aria-hidden="true"
    />
  );
}

const ELAPSED_TICK_MS = 30_000;

/** 共享的分钟级计时器：有活动行挂载时才运转，避免每行各起一个定时器。 */
const tickListeners = new Set<() => void>();
let tickTimer: ReturnType<typeof setInterval> | null = null;

function subscribeNowTick(listener: () => void): () => void {
  tickListeners.add(listener);
  if (tickTimer === null) {
    tickTimer = setInterval(() => {
      for (const fn of tickListeners) fn();
    }, ELAPSED_TICK_MS);
  }
  return () => {
    tickListeners.delete(listener);
    if (tickListeners.size === 0 && tickTimer !== null) {
      clearInterval(tickTimer);
      tickTimer = null;
    }
  };
}

function useTickingNow(): number {
  const [now, setNow] = React.useState(() => Date.now());
  React.useEffect(() => subscribeNowTick(() => setNow(Date.now())), []);
  return now;
}

/** 时间线末尾的活动行：谁在做什么、做到哪一步，以及这时能做的事。 */
export function WorkRow({
  w,
  reviewId,
  ports,
  nav,
  rail,
  compact,
  onActionError,
}: {
  w: AgentWork;
  reviewId: string;
  ports: ReviewPorts;
  nav?: ReviewNav;
  rail: string;
  compact: boolean;
  onActionError?: (failure: ReviewFailure | null) => void;
}) {
  const { t } = useUiTranslation();
  const now = useTickingNow();
  const [pending, setPending] = React.useState(false);
  const [localError, setLocalError] = React.useState<ReviewFailure | null>(
    null,
  );
  const describeFailure = useDescribeFailure(ports);
  const text = useWorkText()(w);
  const openSession =
    w.sessionId && nav?.openSession
      ? () => nav.openSession!(w.sessionId!)
      : undefined;
  const detail =
    w.state === "waiting" ? w.ask : w.state === "running" ? w.step : undefined;

  const runAction = (action: "stop" | "resume", fn: () => Promise<void>) => {
    if (pending) return;
    setPending(true);
    setLocalError(null);
    onActionError?.(null);
    let p: Promise<void>;
    try {
      p = Promise.resolve(fn());
    } catch (err) {
      setPending(false);
      const failure = describeFailure(err, action);
      if (onActionError) onActionError(failure);
      else setLocalError(failure);
      return;
    }
    void p.then(
      () => {
        setPending(false);
      },
      (err: unknown) => {
        setPending(false);
        const failure = describeFailure(err, action);
        if (onActionError) onActionError(failure);
        else setLocalError(failure);
      },
    );
  };

  return (
    <li
      data-testid="agent-work"
      data-state={w.state}
      data-role={w.role}
      className={cn("pb-5", rail)}
    >
      {compact ? null : (
        <span className="absolute top-0 -left-14 hidden @3xl:block">
          <PersonAvatar
            person={w.agent}
            size="sm"
            className="size-10 rounded-lg text-sm"
          />
        </span>
      )}
      <div className="relative flex min-w-0 gap-2.5">
        <span className="size-8 shrink-0 rounded-full bg-sheet p-0.5">
          <span
            className={cn(
              "flex size-7 items-center justify-center rounded-full",
              w.state === "waiting" ? "bg-status-waiting-bg" : "bg-secondary",
            )}
          >
            <WorkMark w={w} />
          </span>
        </span>
        <div className="flex min-w-0 flex-1 flex-wrap items-start gap-x-4 gap-y-2">
          <div className="min-w-48 flex-1">
            <p
              aria-live="polite"
              className="flex min-h-8 flex-wrap items-center gap-x-1.5 text-sm text-muted-foreground"
            >
              <PersonAvatar
                person={w.agent}
                className={cn(
                  "mr-0.5 size-5 rounded-[5px] text-2xs",
                  !compact && "@3xl:hidden",
                )}
              />
              <span className="font-semibold text-foreground">
                {personName(w.agent, t("review.me"))}
              </span>
              <span
                className={
                  w.state === "waiting"
                    ? "font-medium text-status-waiting-text"
                    : undefined
                }
              >
                {text}
              </span>
              <time
                dateTime={new Date(w.since).toISOString()}
                title={new Date(w.since).toLocaleString()}
              >
                {formatRelativeTime(w.since, now, t)}
              </time>
            </p>
            {detail ? (
              <p
                data-testid="agent-work-step"
                className={cn(
                  "text-xs leading-5",
                  w.state === "waiting"
                    ? "text-foreground"
                    : "truncate text-muted-foreground",
                )}
              >
                {detail}
              </p>
            ) : null}
            {localError ? (
              <div role="alert" className="mt-1 text-2xs text-destructive-text">
                <FailureText failure={localError} />
              </div>
            ) : null}
          </div>
          <div className="flex min-h-8 shrink-0 items-center gap-2">
            {w.state === "waiting" && openSession ? (
              <Button
                type="button"
                size="xs"
                data-testid="agent-work-answer"
                onClick={openSession}
                className="cursor-pointer"
              >
                {t("review.work.answer")}
              </Button>
            ) : null}
            {w.state === "stopped" ? (
              <Button
                type="button"
                size="xs"
                data-testid="agent-work-resume"
                disabled={pending}
                onClick={() =>
                  runAction("resume", () =>
                    ports.resumeWork(reviewId, w.agent.id),
                  )
                }
                className="cursor-pointer"
              >
                {t("review.work.resume")}
              </Button>
            ) : null}
            {w.state === "running" ? (
              <Button
                type="button"
                size="xs"
                variant="outline"
                data-testid="agent-work-stop"
                disabled={pending}
                onClick={() =>
                  runAction("stop", () => ports.stopWork(reviewId, w.agent.id))
                }
                className="cursor-pointer"
              >
                {t("review.work.stop")}
              </Button>
            ) : null}
            {openSession && w.state !== "waiting" && !compact ? (
              <Button
                type="button"
                size="xs"
                variant="ghost"
                data-testid="agent-work-session"
                onClick={openSession}
                className="cursor-pointer"
              >
                {t("review.work.openSession")}
              </Button>
            ) : null}
          </div>
        </div>
      </div>
    </li>
  );
}

/** 还没被 agent 取走的消息：可以撤回，正文（与附件）回到输入框。 */
export function QueuedBadge({
  onWithdraw,
}: {
  onWithdraw: () => void | Promise<unknown>;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const [pending, setPending] = React.useState(false);

  const handleClick = () => {
    if (pending) return;
    setPending(true);
    let p: Promise<unknown>;
    try {
      p = Promise.resolve(onWithdraw());
    } catch {
      setPending(false);
      return;
    }
    void p.finally(() => {
      setPending(false);
    });
  };

  return (
    <span
      data-testid="queued-badge"
      className="inline-flex items-center gap-2 text-xs text-muted-foreground"
    >
      <span className="inline-flex items-center gap-1">
        <Clock3 className="size-3.5" aria-hidden="true" />
        {t("review.work.queuedMsg")}
      </span>
      <button
        type="button"
        data-testid="queued-withdraw"
        disabled={pending}
        onClick={handleClick}
        className={cn(
          "cursor-pointer rounded text-primary-text hover:underline disabled:pointer-events-none disabled:opacity-50 focus-visible:focus-outline",
          // 评论卡头会裁掉透明区：真的加高，用负边距抵掉卡头的上下留白。
          isTouch && "-my-1.5 min-h-11 px-2",
        )}
      >
        {t("review.work.withdraw")}
      </button>
    </span>
  );
}
