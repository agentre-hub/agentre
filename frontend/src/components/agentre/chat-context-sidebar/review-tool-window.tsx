// 对话侧边「审阅」工具窗的宿主装配层：
//   1. 订阅当前会话关联审阅的待处理状态（ports.subscribe + ports.subscribeLive），驱动图标圆点；
//   2. 维护「整理成审阅」按钮状态（CanRunAgrctl / RequestReview / 整理中 / 投递失败原地报错 / 回合结束复原）；
//   3. 托管共享 ReviewSidePanel，点代码文件在对话编辑区打开单文件 diff 标签；
//   4. 把对话流审阅消息点击解析到侧边定位目标或编辑区单文件 diff。
import * as React from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";

import {
  ReviewSidePanel,
  collectWorkConversations,
  hasConversationNeedsMeReview,
  reviewsForConversation,
  useTheme,
  type ArrangeReviewState,
  type LiveSessionsMap,
  type ParsedReviewMessage,
  type ReviewNav,
  type ReviewPorts,
  type ReviewSideFocusTarget,
  type ReviewSummary,
} from "@agentre-hub/agentre-ui";

import {
  GetReview,
  ReviewRequestReview,
  ReviewSessionCanRunAgrctl,
  ReviewSourceOfSession,
} from "../../../../wailsjs/go/app/App";
import { parseCodedError } from "@/lib/app-error";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { useFilePreviewTabsStore } from "@/stores/file-preview-tabs-store";

import {
  getDesktopReviewPorts,
  recordQueuedDeliveries,
} from "../reviews/review-ports-desktop";

/** internal/pkg/code/code.go 中的 code.ReviewNotFound 数值码。 */
const CODE_REVIEW_NOT_FOUND = 21318;

/** 对话消息点击与「发起审阅」共用同一单调序号，避免两个局部计数器打平导致后一次切换被忽略。 */
let reviewFocusNonceSeq = 0;
export function mintReviewFocusNonce(): number {
  reviewFocusNonceSeq += 1;
  return reviewFocusNonceSeq;
}

const EMPTY_LIVE: LiveSessionsMap = {};

/** 按本机 sessionId 解析跨端 conversation UUID（来源：ReviewSourceOfSession）。 */
export function useSessionConversation(
  sessionId: number,
  enabled: boolean,
): string {
  const [conversation, setConversation] = React.useState("");
  React.useEffect(() => {
    if (!enabled || sessionId <= 0) {
      setConversation("");
      return;
    }
    let disposed = false;
    try {
      const req = ReviewSourceOfSession(sessionId);
      if (!req || typeof req.then !== "function") return;
      void req
        .then((src) => {
          if (!disposed) setConversation(src?.conversation ?? "");
        })
        .catch(() => {
          if (!disposed) setConversation("");
        });
    } catch {
      // 部分与审阅无关的单测仅桩了最小 App 导出集合，缺少 ReviewSourceOfSession 时静默降级。
      return;
    }
    return () => {
      disposed = true;
    };
  }, [enabled, sessionId]);
  return conversation;
}

export type ConversationReviewSnapshot = {
  reviews: ReviewSummary[];
  needsMe: boolean;
};

/**
 * 订阅当前会话关联审阅列表与待我处理状态。
 * 实时状态只走 ports.subscribeLive（不轮询、不订阅 token delta）。
 */
export function useConversationReviews(
  conversation: string,
  ports: ReviewPorts,
  enabled: boolean,
): ConversationReviewSnapshot {
  const [rows, setRows] = React.useState<ReviewSummary[]>([]);
  const [live, setLive] = React.useState<LiveSessionsMap>(EMPTY_LIVE);

  React.useEffect(() => {
    if (!enabled || !conversation) {
      setRows([]);
      return;
    }
    let disposed = false;

    const refresh = () => {
      void ports
        .list()
        .then((next) => {
          if (!disposed) setRows(next);
        })
        .catch(() => undefined);
    };

    refresh();
    const unsub = ports.subscribe(refresh);
    return () => {
      disposed = true;
      unsub();
    };
  }, [conversation, enabled, ports]);

  const matched = React.useMemo(
    () => (conversation ? reviewsForConversation(rows, conversation) : []),
    [rows, conversation],
  );

  const conversations = React.useMemo(() => {
    const seen = new Set<string>();
    for (const r of matched) {
      for (const c of collectWorkConversations(r)) seen.add(c);
    }
    return [...seen];
  }, [matched]);
  const convKey = conversations.join("\0");

  React.useEffect(() => {
    if (!enabled || !ports.liveSessions || conversations.length === 0) {
      setLive(EMPTY_LIVE);
      return;
    }
    let disposed = false;
    const convs = [...conversations];

    const refreshLive = () => {
      void Promise.resolve(ports.liveSessions!(convs))
        .then((next) => {
          if (!disposed) setLive(next);
        })
        .catch(() => undefined);
    };

    refreshLive();
    const unsub = ports.subscribeLive?.(convs, refreshLive);
    return () => {
      disposed = true;
      unsub?.();
    };
    // convKey 是 conversations 的值等价签名。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [enabled, ports, convKey]);

  const needsMe = React.useMemo(
    () =>
      conversation
        ? hasConversationNeedsMeReview(matched, conversation, live)
        : false,
    [matched, conversation, live],
  );

  return { reviews: matched, needsMe };
}

function localizedAgrctlReason(
  t: (key: string) => string,
  reasonCode?: string,
  fallback?: string,
): string {
  switch (reasonCode) {
    case "builtin":
      return t("chatContext.review.arrangeUnavailable.builtin");
    case "codex_read_only":
      return t("chatContext.review.arrangeUnavailable.codexReadOnly");
    case "no_backend":
      return t("chatContext.review.arrangeUnavailable.noBackend");
    case "unsupported":
      return t("chatContext.review.arrangeUnavailable.unsupported");
    default:
      return fallback || t("chatContext.review.arrangeUnavailable.unsupported");
  }
}

/**
 * 维护「整理成审阅」按钮的状态机：
 * - 能力与「整理中」均以 Go 侧 review_svc.SessionArrangeStatus 为单一真源，在挂载与 ports.subscribe 变更事件时刷新；
 * - 点击后调 ReviewRequestReview：若排队则同步进 useQueuedMessagesStore；投递失败或异常时停在 idle 并在原位展示错误。
 */
export function useArrangeReviewState({
  sessionId,
  agentName,
  gitAvailable,
  hasReview,
  ports,
  enabled,
}: {
  sessionId: number;
  agentName?: string;
  gitAvailable: boolean;
  hasReview: boolean;
  ports: ReviewPorts;
  enabled: boolean;
}): ArrangeReviewState | undefined {
  const { t } = useTranslation();
  const [capability, setCapability] = React.useState<{
    canRun: boolean;
    reasonCode?: string;
    reason?: string;
    arranging: boolean;
  } | null>(null);
  const [arranging, setArranging] = React.useState(false);
  const [arrangeError, setArrangeError] = React.useState<string | undefined>(
    undefined,
  );

  React.useEffect(() => {
    setArrangeError(undefined);
    if (!enabled || sessionId <= 0) {
      setCapability(null);
      setArranging(false);
      return;
    }
    let disposed = false;

    const refreshStatus = () => {
      void ReviewSessionCanRunAgrctl(sessionId)
        .then((res) => {
          if (disposed) return;
          const nextArranging = Boolean(res?.arranging);
          setCapability({
            canRun: Boolean(res?.canRun),
            reasonCode: res?.reasonCode,
            reason: res?.reason,
            arranging: nextArranging,
          });
          setArranging(nextArranging);
        })
        .catch(() => {
          if (!disposed) {
            setCapability((prev) => prev ?? { canRun: true, arranging: false });
          }
        });
    };

    refreshStatus();
    const unsub = ports.subscribe(refreshStatus);
    return () => {
      disposed = true;
      unsub();
    };
  }, [enabled, ports, sessionId]);

  React.useEffect(() => {
    if (hasReview && arranging) {
      setArranging(false);
    }
  }, [arranging, hasReview]);

  const onArrange = React.useCallback(() => {
    if (sessionId <= 0) return;
    setArrangeError(undefined);

    void ReviewRequestReview(sessionId, gitAvailable)
      .then((res) => {
        if (res?.state === "failed") {
          setArranging(false);
          setArrangeError(res.err || t("chatContext.review.arrangeFailed"));
          return;
        }
        recordQueuedDeliveries(res);
        setArranging(true);
      })
      .catch((err) => {
        setArranging(false);
        setArrangeError(
          err instanceof Error && err.message
            ? err.message
            : t("chatContext.review.arrangeFailed"),
        );
      });
  }, [gitAvailable, sessionId, t]);

  if (!enabled || sessionId <= 0) return undefined;
  if (capability && !capability.canRun) {
    return {
      state: "unavailable",
      reason: localizedAgrctlReason(
        t,
        capability.reasonCode,
        capability.reason,
      ),
    };
  }
  if (arranging) {
    return {
      state: "arranging",
      agentName,
    };
  }
  return {
    state: "idle",
    onArrange,
    error: arrangeError,
  };
}

export type ResolvedReviewMessageTarget = {
  reviewId: string;
  inConversation: boolean;
  codeFilePath?: string;
  threadId?: string;
  itemId?: string;
};

export type ResolveReviewMessageResult =
  | { ok: true; target: ResolvedReviewMessageTarget }
  | { ok: false; notFound: boolean; reason: string };

/**
 * 把对话流里点中的审阅消息解析成目标审阅与定位点：
 * 若对话串锚定在代码行上，额外返回 codeFilePath 以便在编辑区直接打开单文件 diff；
 * 读取失败或审阅已删除时返回结构化错误，不静默吞掉。
 */
export async function resolveReviewMessageTarget(
  parsed: ParsedReviewMessage,
  conversation: string,
): Promise<ResolveReviewMessageResult> {
  try {
    const dto = await GetReview(parsed.reviewShortId);
    if (!dto?.review) {
      return { ok: false, notFound: true, reason: "" };
    }
    const reviewId = dto.review.syncId || String(dto.review.id);
    const inConversation =
      Boolean(conversation) &&
      (dto.review.originConversation === conversation ||
        (dto.reviewers ?? []).some((r) => r.conversation === conversation));

    let codeFilePath: string | undefined;
    let threadId: string | undefined;
    let itemId: string | undefined;

    if (parsed.threadShortId) {
      const matched = (dto.threads ?? []).find(
        (th) =>
          th.syncId === parsed.threadShortId ||
          th.syncId.endsWith(parsed.threadShortId!),
      );
      if (matched) {
        threadId = matched.syncId || String(matched.id);
        if (matched.anchor === "code" && matched.path) {
          codeFilePath = matched.path;
        } else if (matched.anchor === "checklist" && matched.itemId) {
          itemId = matched.itemId;
        }
      }
    }

    return {
      ok: true,
      target: { reviewId, inConversation, codeFilePath, threadId, itemId },
    };
  } catch (err) {
    const raw = err instanceof Error ? err.message : String(err ?? "");
    const coded = parseCodedError(raw);
    return {
      ok: false,
      notFound: coded?.code === CODE_REVIEW_NOT_FOUND,
      reason: coded ? coded.message : raw,
    };
  }
}

export type ReviewSideToolWindowProps = {
  sessionId: number;
  conversation: string;
  agentName?: string;
  gitAvailable: boolean;
  hasReview: boolean;
  ports?: ReviewPorts;
  focusTarget?: ReviewSideFocusTarget | null;
  onOpenReviewModule?: (id: string) => void;
};

export function ReviewSideToolWindow({
  sessionId,
  conversation,
  agentName,
  gitAvailable,
  hasReview,
  ports: portsProp,
  focusTarget,
  onOpenReviewModule,
}: ReviewSideToolWindowProps) {
  const { effectiveTheme } = useTheme();
  const navigate = useNavigate();
  const openReviewPreview = useFilePreviewTabsStore((s) => s.openReviewPreview);

  const ports = portsProp ?? getDesktopReviewPorts();

  const arrange = useArrangeReviewState({
    sessionId,
    agentName,
    gitAvailable,
    hasReview,
    ports,
    enabled: Boolean(conversation),
  });

  const nav = React.useMemo<ReviewNav>(
    () => ({
      toList: () => navigate("/reviews"),
      toDetail: (id: string) => {
        if (onOpenReviewModule) {
          onOpenReviewModule(id);
        } else {
          navigate(`/reviews/${encodeURIComponent(id)}`);
        }
      },
      openSession: (sid: string) => {
        const num = Number(sid);
        if (Number.isInteger(num) && num > 0) {
          useChatTabsStore.getState().openSession(num);
          navigate("/chat");
        }
      },
      openTask: (taskId: string) => {
        navigate(`/issues?issue=${encodeURIComponent(taskId)}`);
      },
    }),
    [navigate, onOpenReviewModule],
  );

  return (
    <ReviewSidePanel
      conversation={conversation}
      ports={ports}
      nav={nav}
      theme={effectiveTheme}
      arrange={arrange}
      focusTarget={focusTarget}
      onOpenCodeFile={(path, reviewId) => {
        openReviewPreview(sessionId, reviewId, path);
      }}
      className="min-h-0 flex-1"
    />
  );
}
