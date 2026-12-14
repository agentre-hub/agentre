// 纯函数模块：把宿主上报的实时会话状态（liveSessions）映射为审阅上的 AgentWork[]、
// 排队判定（isQueued）与「轮到我处理」（needsMe）。两端共用，保证口径一致。
import type {
  AgentWork,
  LiveSessionState,
  LiveSessionsMap,
  ReviewDetail,
  ReviewSummary,
  TimelineEvent,
} from "./types";

type WorkReviewInput = Pick<
  ReviewSummary,
  | "status"
  | "round"
  | "reviewers"
  | "reviewerConversations"
  | "reviewerVerdicts"
  | "origin"
> & {
  timeline?: readonly TimelineEvent[];
};

function mapLiveState(
  state: LiveSessionState["state"],
): AgentWork["state"] | null {
  if (state === "unknown") return null;
  if (state === "idle") return "stopped";
  return state;
}

function hasNewerRoundAfterChanges(
  timeline: readonly TimelineEvent[] | undefined,
): boolean {
  if (!timeline || timeline.length === 0) return false;
  let lastChangesRound = -1;
  let maxPushedRound = -1;
  for (const e of timeline) {
    if (e.kind === "submitted" && e.verdict === "changes") {
      if (e.round > lastChangesRound) lastChangesRound = e.round;
    } else if (e.kind === "pushed") {
      if (e.round > maxPushedRound) maxPushedRound = e.round;
    }
  }
  return lastChangesRound >= 0 && maxPushedRound > lastChangesRound;
}

function hasVerdictInRound(review: WorkReviewInput, agentId: string): boolean {
  if (review.reviewerVerdicts?.[agentId]?.round === review.round) {
    return true;
  }
  if (!review.timeline) return false;
  return review.timeline.some(
    (e) =>
      e.kind === "submitted" &&
      e.round === review.round &&
      e.actor.kind === "agent" &&
      e.actor.id === agentId,
  );
}

/**
 * 依据 C6 契约，把审阅现状与宿主上报的 liveSessions 派生为 AgentWork[]：
 * - role=fix：状态为 changes 且尚未交付新一轮时，对应修改人会话；
 * - role=review：在审阅者列表中、本轮尚未给结论的 agent 审阅者；
 * - idle 在上述情形下映射为 stopped；unknown 或无记录时不展示。
 */
export function deriveWork(
  review: WorkReviewInput,
  live: LiveSessionsMap,
): AgentWork[] {
  if (review.status === "merged" || review.status === "closed") {
    return [];
  }

  const out: AgentWork[] = [];

  if (
    review.status === "changes" &&
    !hasNewerRoundAfterChanges(review.timeline)
  ) {
    if (
      review.origin.kind === "session" &&
      review.origin.agent.kind === "agent"
    ) {
      const conv = review.origin.conversation ?? review.origin.sessionId;
      const entry = conv ? live[conv] : undefined;
      const mapped = entry ? mapLiveState(entry.state) : null;
      if (entry && mapped) {
        out.push({
          agent: review.origin.agent,
          role: "fix",
          state: mapped,
          since: entry.since,
          step: entry.step,
          ask: entry.ask,
          sessionId: entry.sessionId ?? review.origin.sessionId,
        });
      }
    }
  }

  const seenAgents = new Set<string>();
  for (const person of review.reviewers) {
    if (person.kind !== "agent") continue;
    if (seenAgents.has(person.id)) continue;
    seenAgents.add(person.id);

    if (hasVerdictInRound(review, person.id)) continue;

    const conv = review.reviewerConversations?.[person.id];
    const entry = conv ? live[conv] : undefined;
    if (!entry) continue;
    // 审阅 agent 处于 idle 时，仅在审阅仍为 pending 状态才算 stopped；其他状态不展示。
    if (entry.state === "idle" && review.status !== "pending") continue;
    const mapped = mapLiveState(entry.state);
    if (!mapped) continue;

    out.push({
      agent: person,
      role: "review",
      state: mapped,
      since: entry.since,
      step: entry.step,
      ask: entry.ask,
      sessionId: entry.sessionId,
    });
  }

  return out;
}

/** 判定一条评论或回复是否仍在对方会话的待取队列中。 */
export function isQueued(
  comment: {
    queued?: boolean;
    deliveredConversation?: string;
    deliveredQueueId?: string;
  },
  live: LiveSessionsMap,
): boolean {
  if (comment.deliveredConversation && comment.deliveredQueueId) {
    const entry = live[comment.deliveredConversation];
    return Boolean(entry?.queuedIds.includes(comment.deliveredQueueId));
  }
  return Boolean(comment.queued);
}

/** 「轮到我处理」= 后端 needsMe ∨ 任意活动行正处于等我回答（waiting）。 */
export function needsMe(
  review: Pick<ReviewSummary, "needsMe">,
  work: readonly AgentWork[],
): boolean {
  return review.needsMe || work.some((w) => w.state === "waiting");
}

/** 收集单份审阅需要向 liveSessions 查询的全部会话键（去重，保序）。 */
export function collectWorkConversations(
  review: Pick<ReviewSummary, "origin" | "reviewerConversations"> &
    Partial<Pick<ReviewDetail, "threads" | "timeline">>,
): string[] {
  const seen = new Set<string>();
  const add = (id?: string) => {
    if (id) seen.add(id);
  };

  if (review.origin.kind === "session") {
    add(review.origin.conversation ?? review.origin.sessionId);
  }
  if (review.reviewerConversations) {
    for (const conv of Object.values(review.reviewerConversations)) {
      add(conv);
    }
  }
  if (review.threads) {
    for (const th of review.threads) {
      for (const m of th.messages) {
        add(m.deliveredConversation);
      }
    }
  }
  if (review.timeline) {
    for (const e of review.timeline) {
      if (e.kind === "commented") {
        add(e.deliveredConversation);
      }
    }
  }

  return [...seen];
}
