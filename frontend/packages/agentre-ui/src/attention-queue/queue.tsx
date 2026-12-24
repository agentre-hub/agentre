import * as React from "react";
import { ArrowUp, Check, Ellipsis, Pencil, X } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { formatRelativeTime } from "../lib/relative-time";
import { isTimeoutFailure } from "../lib/timeout-failure";
import { failureDetailText } from "../transcript/failure-detail";
import { ToolInputBody } from "../transcript/canonical-tool/tool-permission/card";
import { useToolDisplayName } from "../transcript/canonical-tool/use-tool-display-name";
import type { AskAnswerDTO } from "../transcript/dto";
import { AgentAvatar } from "../ui/agent-avatar";
import { Button } from "../ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";
import { Spinner } from "../ui/spinner";
import { Textarea } from "../ui/textarea";
import { useTouch } from "../ui/touch";

import type {
  AttentionDetail,
  AttentionItem,
  AttentionQueueProps,
  AttentionOutcome,
} from "./types";

const OTHER_LABEL = "__other__";
/** 没有下一件可以聚焦时，焦点落在整块上，不掉到页面外。 */
const FOCUS_ROOT = "\u0000root";

type AnswerAction =
  | {
      kind: "permission";
      allow: boolean;
      alwaysAllowSession: boolean;
      variant: string;
    }
  | { kind: "question"; answers: AskAnswerDTO[]; variant: string };

/** 正在提交的一件。item 是提交那一刻的样子：宿主先把它撤下列表时照它留在原位。 */
type Pending = { item: AttentionItem; requestKey: string; variant: string };

/** 换了展开那一件之后，这么久内不接点击：连点不会落到下一件上。 */
const SWAP_LOCK_MS = 450;

type ErrorState = {
  timedOut: boolean;
  detail: string;
  action: AnswerAction;
};

type HandledLabel = "allowed" | "denied" | "answered" | "gone";

type HandledRecord = {
  item: AttentionItem;
  requestKey: string;
  label: HandledLabel;
};

type Entry = { item: AttentionItem; handled: HandledRecord | null };

/** 已处理的那一条是否仍然作数。重新读取途中的过渡状态不算新的事，换了请求才算。 */
function stillHandled(
  record: HandledRecord | undefined,
  detail: AttentionDetail,
): boolean {
  if (!record) return false;
  if (
    detail.kind === "loading" ||
    detail.kind === "failed" ||
    detail.kind === "offline"
  ) {
    return true;
  }
  return record.requestKey === detailRequestKey(detail);
}

function detailRequestKey(detail: AttentionDetail): string {
  switch (detail.kind) {
    case "permission":
      return `permission:${detail.requestId}`;
    case "question":
      return `question:${detail.requestId}`;
    case "review":
      return `review:${detail.round}:${detail.unresolved}`;
    default:
      return detail.kind;
  }
}

function metaLine(item: AttentionItem): string {
  return [item.agent.name, item.projectName, item.deviceName]
    .filter((part): part is string => !!part && part.trim() !== "")
    .join(" · ");
}

/** 要执行的内容放不进几行：任何一段文字太长、行数太多，或总量太大。 */
function isLongInput(input: Record<string, unknown>): boolean {
  let total = 0;
  for (const value of Object.values(input)) {
    const text =
      typeof value === "string" ? value : (JSON.stringify(value) ?? "");
    if (text.length > 160 || text.split("\n").length > 4) return true;
    total += text.length;
  }
  return total > 400;
}

export function attentionCount(items: readonly AttentionItem[]): number {
  return items.filter((item) => item.detail.kind !== "offline").length;
}

export function AttentionQueue({
  items,
  onOpen,
  onAnswerPermission,
  onAnswerQuestion,
  onRetry,
  readOnly = false,
  touch: touchProp,
  wide = false,
  now,
}: AttentionQueueProps): React.ReactElement | null {
  const { t } = useUiTranslation();
  const touch = useTouch(touchProp);
  // 渲染期直接调 Date.now() 是不纯的；宿主给了 now 就跟着走，否则用挂载那一刻。
  const [mountedNow] = React.useState(Date.now);
  const nowMs = now ?? mountedNow;

  const orderedProps = React.useMemo(() => {
    const active = items.filter((item) => item.detail.kind !== "offline");
    const offline = items.filter((item) => item.detail.kind === "offline");
    return [...active, ...offline];
  }, [items]);

  const [handled, setHandled] = React.useState<Record<string, HandledRecord>>(
    {},
  );
  const [openId, setOpenId] = React.useState<string | null>(
    () => orderedProps[0]?.id ?? null,
  );
  const [pending, setPending] = React.useState<Record<string, Pending>>({});
  const [errors, setErrors] = React.useState<Record<string, ErrorState>>({});
  const [locked, setLocked] = React.useState(false);
  const [pendingFocusId, setPendingFocusId] = React.useState<string | null>(
    null,
  );
  const [drafts, setDrafts] = React.useState<Record<string, string>>({});
  const [replyOpen, setReplyOpen] = React.useState<Record<string, boolean>>({});
  const [renderedOrder, setRenderedOrder] = React.useState<string[]>([]);

  const pendingRef = React.useRef<Record<string, Pending>>({});
  const rootRef = React.useRef<HTMLDivElement>(null);
  const openIdRef = React.useRef<string | null>(null);
  const handledRef = React.useRef<Record<string, HandledRecord>>(handled);
  const latestItemsRef = React.useRef(items);
  const displayIdsRef = React.useRef<string[]>([]);
  const headerRefs = React.useRef(new Map<string, HTMLButtonElement>());
  const lockTimerRef = React.useRef<number | undefined>(undefined);

  const propsById = new Map(orderedProps.map((item) => [item.id, item]));
  const nextIds = orderedProps.map((item) => item.id);
  const previousOrder = renderedOrder;
  // 处理过的与正在提交的，宿主撤下后仍留在原位，列表不跳。
  const retained = previousOrder.filter(
    (id) => (!!handled[id] || !!pending[id]) && !propsById.has(id),
  );
  for (const id of retained) {
    const oldIndex = previousOrder.indexOf(id);
    let inserted = false;
    for (let i = oldIndex - 1; i >= 0; i--) {
      const anchor = previousOrder[i];
      const at = nextIds.indexOf(anchor);
      if (at !== -1) {
        nextIds.splice(at + 1, 0, id);
        inserted = true;
        break;
      }
    }
    if (!inserted) {
      for (let i = oldIndex + 1; i < previousOrder.length; i++) {
        const anchor = previousOrder[i];
        const at = nextIds.indexOf(anchor);
        if (at !== -1) {
          nextIds.splice(at, 0, id);
          inserted = true;
          break;
        }
      }
    }
    if (!inserted) nextIds.push(id);
  }
  const entries: Entry[] = nextIds.flatMap((id) => {
    const current = propsById.get(id);
    if (current) {
      const record = handled[id];
      return [
        {
          item: current,
          handled: stillHandled(record, current.detail) ? record : null,
        },
      ];
    }
    const record = handled[id];
    if (record) return [{ item: record.item, handled: record }];
    return pending[id] ? [{ item: pending[id].item, handled: null }] : [];
  });

  // 设备离线的排在最后：只剩它们时才轮到。
  const unhandled = entries.filter((entry) => !entry.handled);
  const firstUnhandledId =
    (
      unhandled.find((entry) => entry.item.detail.kind !== "offline") ??
      unhandled[0]
    )?.item.id ?? null;

  let resolvedOpenId = openId;
  if (resolvedOpenId !== null) {
    const openEntry = entries.find((entry) => entry.item.id === resolvedOpenId);
    if (!openEntry || openEntry.handled) {
      resolvedOpenId = firstUnhandledId;
    }
  } else {
    resolvedOpenId = firstUnhandledId;
  }

  React.useEffect(() => {
    latestItemsRef.current = items;
    handledRef.current = handled;
    displayIdsRef.current = nextIds;
    setRenderedOrder((previous) => {
      if (
        previous.length === nextIds.length &&
        previous.every((id, index) => id === nextIds[index])
      ) {
        return previous;
      }
      return nextIds;
    });
  }, [handled, items, nextIds]);

  // 同一 id 换了一次新请求：旧的处理结果作废，按待处理重新展示。
  React.useEffect(() => {
    setHandled((previous) => {
      let changed = false;
      const next = { ...previous };
      for (const item of items) {
        const record = next[item.id];
        if (record && !stillHandled(record, item.detail)) {
          delete next[item.id];
          changed = true;
        }
      }
      return changed ? next : previous;
    });
  }, [items]);

  React.useEffect(() => {
    openIdRef.current = resolvedOpenId;
    if (resolvedOpenId !== openId) setOpenId(resolvedOpenId);
  }, [resolvedOpenId, openId]);

  const lockBriefly = React.useCallback(() => {
    setLocked(true);
    if (lockTimerRef.current !== undefined) {
      window.clearTimeout(lockTimerRef.current);
    }
    lockTimerRef.current = window.setTimeout(() => {
      setLocked(false);
      lockTimerRef.current = undefined;
    }, SWAP_LOCK_MS);
  }, []);

  // 展开的那一件不是被点掉的、而是自己没了（别处处理掉）：后面的顶上来，同样先锁一下。
  // 用布局副作用，赶在下一次点击之前生效。
  const vanished = openId !== null && resolvedOpenId !== openId;
  React.useLayoutEffect(() => {
    if (vanished) lockBriefly();
  }, [vanished, lockBriefly]);

  // 展开的还是那一条对话，等的却在原地换成了另一件：按钮位置没变，同样先锁一下。
  const openDetail = entries.find((entry) => entry.item.id === resolvedOpenId)
    ?.item.detail;
  const openRequestKey =
    openDetail?.kind === "permission" || openDetail?.kind === "question"
      ? detailRequestKey(openDetail)
      : null;
  const shownRequestRef = React.useRef({
    id: resolvedOpenId,
    key: openRequestKey,
  });
  React.useLayoutEffect(() => {
    const before = shownRequestRef.current;
    shownRequestRef.current = { id: resolvedOpenId, key: openRequestKey };
    if (
      before.id === resolvedOpenId &&
      before.key !== null &&
      openRequestKey !== null &&
      before.key !== openRequestKey
    ) {
      lockBriefly();
    }
  }, [resolvedOpenId, openRequestKey, lockBriefly]);

  React.useEffect(() => {
    if (!pendingFocusId) return;
    const target =
      pendingFocusId === FOCUS_ROOT
        ? rootRef.current
        : headerRefs.current.get(pendingFocusId);
    target?.focus({ preventScroll: true });
    setPendingFocusId(null);
  }, [pendingFocusId, openId, handled, pending]);

  React.useEffect(() => {
    return () => {
      if (lockTimerRef.current !== undefined) {
        window.clearTimeout(lockTimerRef.current);
      }
    };
  }, []);

  const updatePending = React.useCallback((next: Record<string, Pending>) => {
    pendingRef.current = next;
    setPending(next);
  }, []);

  const clearPendingIf = React.useCallback(
    (value: Pending) => {
      const current = pendingRef.current[value.item.id];
      if (current?.requestKey !== value.requestKey) return;
      const next = { ...pendingRef.current };
      delete next[value.item.id];
      updatePending(next);
    },
    [updatePending],
  );

  const findNext = React.useCallback(
    (afterId: string, nextHandled: Record<string, HandledRecord>) => {
      const ids = displayIdsRef.current;
      const at = ids.indexOf(afterId);
      const sequence =
        at === -1 ? ids : [...ids.slice(at + 1), ...ids.slice(0, at + 1)];
      const currentById = new Map(
        latestItemsRef.current.map((item) => [item.id, item]),
      );
      let offlineId: string | null = null;
      for (const id of sequence) {
        if (id === afterId) continue;
        const item = currentById.get(id);
        if (!item || stillHandled(nextHandled[id], item.detail)) continue;
        if (item.detail.kind !== "offline") return id;
        offlineId ??= id;
      }
      return offlineId;
    },
    [],
  );

  const runAction = React.useCallback(
    async (item: AttentionItem, action: AnswerAction) => {
      if (readOnly) return;
      const detail = item.detail;
      if (action.kind === "permission" && detail.kind !== "permission") return;
      if (action.kind === "question" && detail.kind !== "question") return;

      const requestKey = detailRequestKey(detail);
      const pendingState: Pending = {
        item,
        requestKey,
        variant: action.variant,
      };
      if (pendingRef.current[item.id]?.requestKey === requestKey) return;

      const markHandled = (label: HandledLabel, snapshot: AttentionItem) => {
        const nextHandled: Record<string, HandledRecord> = {
          ...handledRef.current,
          [item.id]: { item: snapshot, requestKey, label },
        };
        handledRef.current = nextHandled;
        setHandled(nextHandled);
        clearPendingIf(pendingState);
        lockBriefly();
        // 人已经去看别的那一件了：不抢展开，也不抢焦点。
        if (openIdRef.current !== item.id) return;
        const nextOpen = findNext(item.id, nextHandled);
        openIdRef.current = nextOpen;
        setOpenId(nextOpen);
        setPendingFocusId(nextOpen ?? FOCUS_ROOT);
      };

      const errorKey = `${item.id}:${requestKey}`;
      setErrors((previous) => {
        if (!(errorKey in previous)) return previous;
        const next = { ...previous };
        delete next[errorKey];
        return next;
      });
      updatePending({ ...pendingRef.current, [item.id]: pendingState });

      try {
        let outcome: AttentionOutcome;
        if (action.kind === "permission" && detail.kind === "permission") {
          outcome = await onAnswerPermission(item, {
            requestId: detail.requestId,
            allow: action.allow,
            alwaysAllowSession: action.alwaysAllowSession,
          });
        } else if (action.kind === "question" && detail.kind === "question") {
          outcome = await onAnswerQuestion(item, {
            requestId: detail.requestId,
            answers: action.answers,
          });
        } else {
          return;
        }

        const latest = latestItemsRef.current.find(
          (candidate) => candidate.id === item.id,
        );
        // 屏幕上已经换成新请求：旧请求的结果不能把新请求标成已处理。
        if (latest && detailRequestKey(latest.detail) !== requestKey) {
          clearPendingIf(pendingState);
          return;
        }

        const snapshot = latest ?? item;
        const label: HandledLabel =
          outcome === "gone"
            ? "gone"
            : action.kind === "permission"
              ? action.allow
                ? "allowed"
                : "denied"
              : "answered";
        markHandled(label, snapshot);
      } catch (err) {
        const latest = latestItemsRef.current.find(
          (candidate) => candidate.id === item.id,
        );
        if (latest && detailRequestKey(latest.detail) !== requestKey) {
          clearPendingIf(pendingState);
          return;
        }
        if (!latest) {
          // 提交没成，但宿主已经撤下这件事：它在别处了结了。
          markHandled("gone", item);
          return;
        }
        const timedOut = isTimeoutFailure(err);
        const detailText = failureDetailText(err);
        setErrors((previous) => ({
          ...previous,
          [errorKey]: { timedOut, detail: detailText, action },
        }));
        clearPendingIf(pendingState);
        if (timedOut) onRetry?.(latest);
      }
    },
    [
      clearPendingIf,
      findNext,
      lockBriefly,
      onAnswerPermission,
      onAnswerQuestion,
      onRetry,
      readOnly,
      updatePending,
    ],
  );

  const swallowIfLocked = React.useCallback(
    (event: React.SyntheticEvent) => {
      if (!locked) return;
      event.preventDefault();
      event.stopPropagation();
    },
    [locked],
  );

  const outcomeText = (label: HandledLabel) => {
    switch (label) {
      case "allowed":
        return t("attentionQueue.status.allowed");
      case "denied":
        return t("attentionQueue.status.denied");
      case "answered":
        return t("attentionQueue.status.answered");
      case "gone":
        return t("attentionQueue.status.gone");
    }
  };

  const categoryText = (detail: AttentionDetail) => {
    switch (detail.kind) {
      case "permission":
        return t("attentionQueue.category.approval");
      case "question":
        return t("attentionQueue.category.question");
      case "review":
        return t("attentionQueue.category.review");
      case "offline":
        return t("attentionQueue.category.offline");
      case "failed":
        return t("attentionQueue.category.failed");
      case "inConversation":
        return t("attentionQueue.category.inConversation");
      case "loading":
        return t("attentionQueue.category.loading");
    }
  };

  if (entries.length === 0) return null;

  return (
    <div
      ref={rootRef}
      tabIndex={-1}
      data-testid="attention-queue"
      className="flex flex-col gap-1 outline-none"
      onMouseDownCapture={swallowIfLocked}
      onPointerDownCapture={swallowIfLocked}
      onClickCapture={swallowIfLocked}
    >
      {entries.map((entry) => {
        const { item, handled: record } = entry;
        const requestKey = detailRequestKey(item.detail);
        const itemKey = `${item.id}:${requestKey}`;
        const isOpen = !record && item.id === resolvedOpenId;
        const waiting = formatRelativeTime(item.since, nowMs, t);
        const meta = metaLine(item);

        if (record) {
          return (
            <div
              key={item.id}
              data-handled="true"
              className="flex min-h-13 min-w-0 items-center gap-3 px-4 text-muted-foreground"
            >
              <span className="opacity-50">
                <AgentAvatar
                  name={item.agent.name}
                  color={item.agent.color}
                  iconKey={item.agent.iconKey}
                  size="sm"
                />
              </span>
              <span className="min-w-0 flex-1 truncate text-sm">
                {item.title}
              </span>
              <span
                role="status"
                className="flex shrink-0 items-center gap-1 text-xs"
              >
                {record.label === "denied" ? (
                  <X className="size-3.5" aria-hidden="true" />
                ) : (
                  <Check
                    className="size-3.5 text-status-running"
                    aria-hidden="true"
                  />
                )}
                {outcomeText(record.label)}
              </span>
            </div>
          );
        }

        if (!isOpen) {
          const offline = item.detail.kind === "offline";
          return (
            <button
              key={item.id}
              type="button"
              aria-expanded={false}
              onClick={() => setOpenId(item.id)}
              className={cn(
                "flex min-h-13 w-full min-w-0 cursor-pointer items-center gap-3 rounded-xl px-4 text-left outline-none hover:bg-field-fill focus-visible:focus-outline-inset",
                offline && "text-muted-foreground",
              )}
            >
              <AgentAvatar
                name={item.agent.name}
                color={item.agent.color}
                iconKey={item.agent.iconKey}
                size="sm"
                className={cn(offline && "opacity-50")}
              />
              <span className="min-w-0 flex-1">
                <span className="block truncate text-sm">{item.title}</span>
                {wide ? (
                  <span className="block truncate text-xs text-muted-foreground">
                    {meta}
                  </span>
                ) : null}
              </span>
              <span
                className={cn(
                  "shrink-0 text-xs",
                  offline
                    ? "text-muted-foreground"
                    : "text-status-waiting-text",
                )}
              >
                {categoryText(item.detail)}
              </span>
              {wide ? (
                <span className="w-16 shrink-0 text-right text-2xs text-muted-foreground tabular-nums">
                  {waiting}
                </span>
              ) : null}
            </button>
          );
        }

        const activePending =
          pending[item.id]?.requestKey === requestKey ? pending[item.id] : null;
        const busy = activePending !== null;
        const error = errors[itemKey];
        const draft = drafts[itemKey] ?? "";
        const replyMode = !!replyOpen[itemKey];

        return (
          <article
            key={item.id}
            aria-busy={busy || undefined}
            className="my-1 flex flex-col gap-3.5 rounded-xl bg-field-fill p-4 first:mt-0"
          >
            <button
              type="button"
              ref={(element) => {
                if (element) headerRefs.current.set(item.id, element);
                else headerRefs.current.delete(item.id);
              }}
              aria-label={t("attentionQueue.openConversation", {
                title: item.title,
              })}
              // 提交途中整张卡不能再点。不用 disabled：那会让焦点掉出卡片。
              aria-disabled={busy || undefined}
              onClick={() => {
                if (!busy) onOpen(item);
              }}
              className="-m-1.5 flex min-w-0 cursor-pointer items-center gap-3 rounded-lg p-1.5 text-left outline-none focus-visible:focus-outline aria-disabled:cursor-default"
            >
              <AgentAvatar
                name={item.agent.name}
                color={item.agent.color}
                iconKey={item.agent.iconKey}
                size="md"
              />
              <span className="min-w-0 flex-1">
                <span className="flex min-w-0 items-baseline gap-2">
                  <span className="min-w-0 flex-1 truncate text-prose leading-snug font-semibold">
                    {item.title}
                  </span>
                  <span className="shrink-0 text-xs text-muted-foreground tabular-nums">
                    {waiting}
                  </span>
                </span>
                <span className="block truncate text-xs text-muted-foreground">
                  {meta}
                </span>
              </span>
            </button>

            <DetailBody
              // 换了请求就重来：上一件打开的「更多选项」与展开状态不带过来。
              key={requestKey}
              item={item}
              detail={item.detail}
              itemKey={itemKey}
              touch={touch}
              readOnly={readOnly}
              busy={busy}
              pendingVariant={activePending?.variant ?? null}
              draft={draft}
              replyMode={replyMode}
              onDraftChange={(value) =>
                setDrafts((previous) => ({
                  ...previous,
                  [itemKey]: value,
                }))
              }
              onReplyModeChange={(open) =>
                setReplyOpen((previous) => ({
                  ...previous,
                  [itemKey]: open,
                }))
              }
              onAction={(action) => void runAction(item, action)}
              onOpen={() => onOpen(item)}
              onRetry={onRetry ? () => onRetry(item) : undefined}
            />

            {error ? (
              <div
                role="alert"
                className="flex flex-col items-start gap-1.5 text-aux text-destructive-text"
              >
                <p>
                  {error.timedOut
                    ? t("attentionQueue.submit.timeout")
                    : t("attentionQueue.submit.failed")}
                </p>
                {/* 原因要看得见：触屏没有悬停提示。 */}
                {!error.timedOut && error.detail ? (
                  <p className="max-w-full break-words text-muted-foreground">
                    {error.detail}
                  </p>
                ) : null}
                <Button
                  type="button"
                  size="sm"
                  variant="secondary"
                  disabled={readOnly || busy}
                  className={cn(touch && "min-h-11")}
                  onClick={() => void runAction(item, error.action)}
                >
                  {t("attentionQueue.retry")}
                </Button>
              </div>
            ) : null}
          </article>
        );
      })}
    </div>
  );
}

type DetailBodyProps = {
  item: AttentionItem;
  detail: AttentionDetail;
  itemKey: string;
  touch: boolean;
  readOnly: boolean;
  busy: boolean;
  pendingVariant: string | null;
  draft: string;
  replyMode: boolean;
  onDraftChange: (value: string) => void;
  onReplyModeChange: (open: boolean) => void;
  onAction: (action: AnswerAction) => void;
  onOpen: () => void;
  onRetry?: () => void;
};

function DetailBody({
  item,
  detail,
  itemKey,
  touch,
  readOnly,
  busy,
  pendingVariant,
  draft,
  replyMode,
  onDraftChange,
  onReplyModeChange,
  onAction,
  onOpen,
  onRetry,
}: DetailBodyProps) {
  const { t } = useUiTranslation();
  const disabled = readOnly || busy;

  switch (detail.kind) {
    case "loading":
      return (
        <p className="flex items-center gap-2 text-sm text-muted-foreground">
          <Spinner className="size-3.5" />
          {t("attentionQueue.loading")}
        </p>
      );
    case "permission":
      return (
        <PermissionBody
          detail={detail}
          touch={touch}
          disabled={disabled}
          busy={busy}
          pendingVariant={pendingVariant}
          onAction={onAction}
        />
      );
    case "question":
      return (
        <QuestionBody
          detail={detail}
          itemKey={itemKey}
          touch={touch}
          disabled={disabled}
          pendingVariant={pendingVariant}
          draft={draft}
          replyMode={replyMode}
          onDraftChange={onDraftChange}
          onReplyModeChange={onReplyModeChange}
          onAction={onAction}
          onOpen={onOpen}
        />
      );
    case "review":
      return (
        <div className="flex items-center gap-3">
          <span className="min-w-0 flex-1 text-sm text-muted-foreground">
            {t("attentionQueue.review.round", { round: detail.round })} ·{" "}
            {t("attentionQueue.review.unresolved", {
              unresolved: detail.unresolved,
            })}
          </span>
          <Button
            type="button"
            className={cn("min-w-24", touch && "min-h-11")}
            onClick={onOpen}
          >
            {t("attentionQueue.viewReview")}
          </Button>
        </div>
      );
    case "offline":
      return (
        <div className="flex items-center gap-3">
          <span className="min-w-0 flex-1 text-sm text-muted-foreground">
            {item.deviceName
              ? t("attentionQueue.offline.body", { device: item.deviceName })
              : t("attentionQueue.offline.bodyNoDevice")}
          </span>
          <Button
            type="button"
            variant="secondary"
            className={cn("min-w-24", touch && "min-h-11")}
            onClick={onOpen}
          >
            {t("attentionQueue.viewConversation")}
          </Button>
        </div>
      );
    case "failed":
      return (
        <div className="flex flex-wrap items-center gap-2">
          <span className="min-w-0 flex-1 text-sm text-muted-foreground">
            {t("attentionQueue.failed.body")}
          </span>
          {onRetry ? (
            <Button
              type="button"
              variant="secondary"
              className={cn("min-w-24", touch && "min-h-11")}
              onClick={onRetry}
            >
              {t("attentionQueue.retry")}
            </Button>
          ) : null}
          <Button
            type="button"
            className={cn("min-w-24", touch && "min-h-11")}
            onClick={onOpen}
          >
            {t("attentionQueue.viewConversation")}
          </Button>
        </div>
      );
    case "inConversation":
      return (
        <div className="flex items-center gap-3">
          <span className="min-w-0 flex-1 text-sm text-muted-foreground">
            {t("attentionQueue.inConversation.body")}
          </span>
          <Button
            type="button"
            variant="secondary"
            className={cn("min-w-24", touch && "min-h-11")}
            onClick={onOpen}
          >
            {t("attentionQueue.viewConversation")}
          </Button>
        </div>
      );
  }
}

function PermissionBody({
  detail,
  touch,
  disabled,
  busy,
  pendingVariant,
  onAction,
}: {
  detail: Extract<AttentionDetail, { kind: "permission" }>;
  touch: boolean;
  disabled: boolean;
  busy: boolean;
  pendingVariant: string | null;
  onAction: (action: AnswerAction) => void;
}) {
  const { t } = useUiTranslation();
  const toolLabel = useToolDisplayName(detail.toolName);
  const [expanded, setExpanded] = React.useState(false);
  const longCommand = isLongInput(detail.toolInput);
  const collapsed = longCommand && !expanded;

  return (
    <div className="flex flex-col gap-3">
      <div className="flex min-w-0 flex-col gap-1.5">
        <span className="text-sm font-medium">{toolLabel}</span>
        <div
          data-collapsed={collapsed ? "true" : "false"}
          className={cn("min-w-0", collapsed && "max-h-20 overflow-hidden")}
        >
          <ToolInputBody
            toolName={detail.toolName}
            input={detail.toolInput as Record<string, unknown>}
            full
          />
        </div>
        {longCommand ? (
          <div>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              disabled={busy}
              className={cn("px-0 text-muted-foreground", touch && "min-h-11")}
              onClick={() => setExpanded((value) => !value)}
            >
              {expanded
                ? t("attentionQueue.collapse")
                : t("attentionQueue.expand")}
            </Button>
          </div>
        ) : null}
      </div>

      <div className="flex items-center gap-2">
        <Button
          type="button"
          disabled={disabled}
          className={touch ? "min-h-11 flex-1" : "min-w-24"}
          onClick={() =>
            onAction({
              kind: "permission",
              allow: true,
              alwaysAllowSession: false,
              variant: "allow",
            })
          }
        >
          {pendingVariant === "allow" ? <Spinner className="size-4" /> : null}
          {t("attentionQueue.allow")}
        </Button>
        <Button
          type="button"
          variant="secondary"
          disabled={disabled}
          className={touch ? "min-h-11 flex-1" : "min-w-24"}
          onClick={() =>
            onAction({
              kind: "permission",
              allow: false,
              alwaysAllowSession: false,
              variant: "reject",
            })
          }
        >
          {pendingVariant === "reject" ? <Spinner className="size-4" /> : null}
          {t("attentionQueue.reject")}
        </Button>
        <Popover>
          <PopoverTrigger asChild>
            <Button
              type="button"
              size="icon"
              variant="secondary"
              disabled={disabled}
              aria-label={t("attentionQueue.moreOptions")}
              title={t("attentionQueue.moreOptions")}
              className={cn(touch && "size-11")}
            >
              <Ellipsis />
            </Button>
          </PopoverTrigger>
          <PopoverContent align="end" className="w-48 p-1.5">
            <button
              type="button"
              disabled={disabled}
              onClick={() =>
                onAction({
                  kind: "permission",
                  allow: true,
                  alwaysAllowSession: true,
                  variant: "session",
                })
              }
              className={cn(
                "flex w-full cursor-pointer items-center gap-2 rounded-md px-2.5 text-left text-sm outline-none hover:bg-accent focus-visible:focus-outline-inset disabled:pointer-events-none disabled:opacity-50",
                touch ? "min-h-11" : "min-h-9",
              )}
            >
              {pendingVariant === "session" ? (
                <Spinner className="size-4" />
              ) : null}
              {t("attentionQueue.allowSession")}
            </button>
          </PopoverContent>
        </Popover>
      </div>
    </div>
  );
}

function QuestionBody({
  detail,
  itemKey,
  touch,
  disabled,
  pendingVariant,
  draft,
  replyMode,
  onDraftChange,
  onReplyModeChange,
  onAction,
  onOpen,
}: {
  detail: Extract<AttentionDetail, { kind: "question" }>;
  itemKey: string;
  touch: boolean;
  disabled: boolean;
  pendingVariant: string | null;
  draft: string;
  replyMode: boolean;
  onDraftChange: (value: string) => void;
  onReplyModeChange: (open: boolean) => void;
  onAction: (action: AnswerAction) => void;
  onOpen: () => void;
}) {
  const { t } = useUiTranslation();
  const questions = detail.questions;
  const question = questions[0];
  const quick =
    questions.length === 1 &&
    !!question &&
    !question.multiSelect &&
    !question.isSecret &&
    (question.options?.length ?? 0) <= 4;

  if (!quick) {
    return (
      <div className="flex items-center gap-3">
        <p className="min-w-0 flex-1 text-sm">{question?.question ?? ""}</p>
        <Button
          type="button"
          variant="secondary"
          className={cn("min-w-24", touch && "min-h-11")}
          onClick={onOpen}
        >
          {t("attentionQueue.answerInConversation")}
        </Button>
      </div>
    );
  }

  if (replyMode) {
    return (
      <form
        className="flex flex-col gap-2"
        onSubmit={(event) => {
          event.preventDefault();
          if (!draft.trim() || disabled) return;
          onAction({
            kind: "question",
            answers: [
              {
                questionIndex: 0,
                labels: [OTHER_LABEL],
                otherText: draft,
              },
            ],
            variant: "reply",
          });
        }}
      >
        <p className="text-sm">{question.question}</p>
        <div className="flex items-end gap-2">
          <Textarea
            autoFocus
            rows={1}
            aria-label={t("attentionQueue.writeReply")}
            placeholder={t("attentionQueue.writeReply")}
            value={draft}
            disabled={disabled}
            onChange={(event) => onDraftChange(event.target.value)}
            onKeyDown={(event) => {
              // WebKit 在选词结束后才发那一下回车，只能认 229。
              if (event.nativeEvent.isComposing || event.keyCode === 229)
                return;
              if (event.key === "Escape" && !draft.trim()) {
                onReplyModeChange(false);
              }
              // 与对话输入框一致：桌面回车发送、Shift+回车换行；手机上回车换行。
              if (event.key === "Enter" && !event.shiftKey && !touch) {
                event.preventDefault();
                event.currentTarget.form?.requestSubmit();
              }
            }}
            className={cn("min-w-0 flex-1 resize-none", touch && "min-h-11")}
          />
          <Button
            type="submit"
            size="icon"
            aria-label={t("attentionQueue.sendReply")}
            title={t("attentionQueue.sendReply")}
            disabled={disabled || !draft.trim()}
            className={cn("rounded-full", touch && "size-11")}
          >
            {pendingVariant === "reply" ? (
              <Spinner className="size-4" />
            ) : (
              <ArrowUp />
            )}
          </Button>
        </div>
      </form>
    );
  }

  return (
    <div className="flex flex-col gap-2.5">
      <p className="text-sm">{question.question}</p>
      <div className="flex flex-wrap gap-2">
        {question.options.map((option, index) => {
          const variant = `option:${index}`;
          return (
            <Button
              key={`${itemKey}:${index}`}
              type="button"
              variant="secondary"
              disabled={disabled}
              className={touch ? "min-h-11 flex-1" : "min-w-24"}
              onClick={() =>
                onAction({
                  kind: "question",
                  answers: [
                    {
                      questionIndex: 0,
                      labels: [option.label],
                      otherText: "",
                    },
                  ],
                  variant,
                })
              }
            >
              {pendingVariant === variant ? (
                <Spinner className="size-4" />
              ) : null}
              {option.label}
            </Button>
          );
        })}
        {question.disallowOther ? null : (
          <Button
            type="button"
            size="icon"
            variant="secondary"
            disabled={disabled}
            aria-label={t("attentionQueue.writeReply")}
            title={t("attentionQueue.writeReply")}
            className={cn(touch && "size-11")}
            onClick={() => onReplyModeChange(true)}
          >
            <Pencil />
          </Button>
        )}
      </div>
    </div>
  );
}
