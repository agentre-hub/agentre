import { describe, expect, it } from "vitest";

import type {
  LiveSessionsMap,
  ReviewAgent,
  ReviewDetail,
  ReviewSummary,
} from "../types";
import {
  collectWorkConversations,
  deriveWork,
  isQueued,
  needsMe,
} from "../work";

const AUTHOR: ReviewAgent = {
  kind: "agent",
  id: "agent-author",
  name: "Backend",
  color: "agent-1",
};

const REVIEWER_A: ReviewAgent = {
  kind: "agent",
  id: "agent-rev-a",
  name: "CodeReviewer",
  color: "agent-2",
};

const REVIEWER_B: ReviewAgent = {
  kind: "agent",
  id: "agent-rev-b",
  name: "SecReviewer",
  color: "agent-3",
};

function baseReview(overrides: Partial<ReviewSummary> = {}): ReviewSummary {
  return {
    id: "rev-1",
    title: "Token refresh",
    project: { id: "p-1", name: "api", color: "agent-1", icon: "code" },
    status: "pending",
    round: 1,
    unresolved: 0,
    reviewers: [{ kind: "me" }],
    origin: {
      kind: "session",
      sessionId: "sess-author",
      conversation: "conv-author",
      title: "Fix token refresh",
      agent: AUTHOR,
    },
    updatedAt: 1000,
    needsMe: false,
    ...overrides,
  };
}

describe("deriveWork", () => {
  it("Given status=changes and live author session running When deriving work Then emits role=fix running entry", () => {
    const r = baseReview({ status: "changes" });
    const live: LiveSessionsMap = {
      "conv-author": {
        state: "running",
        since: 500,
        step: "go test ./...",
        sessionId: "sess-author",
        queuedIds: [],
      },
    };
    expect(deriveWork(r, live)).toEqual([
      {
        agent: AUTHOR,
        role: "fix",
        state: "running",
        since: 500,
        step: "go test ./...",
        ask: undefined,
        sessionId: "sess-author",
      },
    ]);
  });

  it("Given status=changes and author session is idle When deriving work Then maps idle to stopped", () => {
    const r = baseReview({ status: "changes" });
    const live: LiveSessionsMap = {
      "conv-author": { state: "idle", since: 600, queuedIds: [] },
    };
    const work = deriveWork(r, live);
    expect(work).toHaveLength(1);
    expect(work[0]).toMatchObject({
      agent: AUTHOR,
      role: "fix",
      state: "stopped",
      since: 600,
      sessionId: "sess-author",
    });
  });

  it("Given status=changes and author session is unknown or missing When deriving work Then emits nothing", () => {
    const r = baseReview({ status: "changes" });
    expect(
      deriveWork(r, {
        "conv-author": { state: "unknown", since: 0, queuedIds: [] },
      }),
    ).toEqual([]);
    expect(deriveWork(r, {})).toEqual([]);
  });

  it("Given status=changes with a newer pushed round in timeline When deriving work Then does not emit fix work", () => {
    const r: ReviewDetail = {
      ...baseReview({ status: "changes", round: 2 }),
      description: "",
      rounds: [],
      threads: [],
      timeline: [
        {
          id: "e1",
          at: 100,
          actor: { kind: "me" },
          kind: "submitted",
          round: 1,
          verdict: "changes",
          count: 1,
        },
        {
          id: "e2",
          at: 200,
          actor: AUTHOR,
          kind: "pushed",
          round: 2,
          commits: [],
        },
      ],
    };
    const live: LiveSessionsMap = {
      "conv-author": { state: "running", since: 210, queuedIds: [] },
    };
    expect(deriveWork(r, live)).toEqual([]);
  });

  it("Given status=changes or approved and agent reviewer is idle When deriving work Then idle reviewer is not shown while running/waiting/queued are shown", () => {
    const rChanges = baseReview({
      status: "changes",
      reviewers: [{ kind: "me" }, REVIEWER_A, REVIEWER_B],
      reviewerConversations: {
        [REVIEWER_A.id]: "conv-rev-a",
        [REVIEWER_B.id]: "conv-rev-b",
      },
    });
    const live: LiveSessionsMap = {
      "conv-rev-a": { state: "idle", since: 400, queuedIds: [] },
      "conv-rev-b": {
        state: "running",
        since: 500,
        step: "reading",
        queuedIds: [],
      },
    };
    const workChanges = deriveWork(rChanges, live);
    expect(workChanges.map((w) => [w.agent.id, w.state])).toEqual([
      [REVIEWER_B.id, "running"],
    ]);

    const rApproved = baseReview({
      status: "approved",
      reviewers: [{ kind: "me" }, REVIEWER_A, REVIEWER_B],
      reviewerConversations: {
        [REVIEWER_A.id]: "conv-rev-a",
        [REVIEWER_B.id]: "conv-rev-b",
      },
    });
    const liveApproved: LiveSessionsMap = {
      "conv-rev-a": { state: "idle", since: 400, queuedIds: [] },
      "conv-rev-b": {
        state: "waiting",
        since: 500,
        ask: "Confirm?",
        queuedIds: [],
      },
    };
    expect(
      deriveWork(rApproved, liveApproved).map((w) => [w.agent.id, w.state]),
    ).toEqual([[REVIEWER_B.id, "waiting"]]);

    const rPending = baseReview({
      status: "pending",
      reviewers: [{ kind: "me" }, REVIEWER_A],
      reviewerConversations: { [REVIEWER_A.id]: "conv-rev-a" },
    });
    expect(
      deriveWork(rPending, {
        "conv-rev-a": { state: "idle", since: 400, queuedIds: [] },
      }).map((w) => [w.agent.id, w.state]),
    ).toEqual([[REVIEWER_A.id, "stopped"]]);
  });

  it("Given status=pending and agent reviewer without verdict this round When deriving work Then emits role=review", () => {
    const r = baseReview({
      status: "pending",
      reviewers: [{ kind: "me" }, REVIEWER_A, REVIEWER_B],
      reviewerConversations: {
        [REVIEWER_A.id]: "conv-rev-a",
        [REVIEWER_B.id]: "conv-rev-b",
      },
      reviewerVerdicts: {
        [REVIEWER_B.id]: { verdict: "approve", round: 1 },
      },
    });
    const live: LiveSessionsMap = {
      "conv-rev-a": {
        state: "waiting",
        since: 700,
        ask: "Allow Redis flush?",
        sessionId: "sess-rev-a",
        queuedIds: [],
      },
      "conv-rev-b": {
        state: "idle",
        since: 800,
        queuedIds: [],
      },
    };
    expect(deriveWork(r, live)).toEqual([
      {
        agent: REVIEWER_A,
        role: "review",
        state: "waiting",
        since: 700,
        step: undefined,
        ask: "Allow Redis flush?",
        sessionId: "sess-rev-a",
      },
    ]);
  });

  it("Given agent reviewer submitted in round 1 and review is now round 2 When deriving work Then reviewer is active again", () => {
    const r: ReviewDetail = {
      ...baseReview({
        status: "pending",
        round: 2,
        reviewers: [REVIEWER_A],
        reviewerConversations: { [REVIEWER_A.id]: "conv-rev-a" },
      }),
      description: "",
      rounds: [],
      threads: [],
      timeline: [
        {
          id: "e1",
          at: 100,
          actor: REVIEWER_A,
          kind: "submitted",
          round: 1,
          verdict: "changes",
          count: 1,
        },
      ],
    };
    const live: LiveSessionsMap = {
      "conv-rev-a": { state: "idle", since: 900, queuedIds: [] },
    };
    expect(deriveWork(r, live)).toEqual([
      {
        agent: REVIEWER_A,
        role: "review",
        state: "stopped",
        since: 900,
        step: undefined,
        ask: undefined,
        sessionId: undefined,
      },
    ]);
  });

  it("Given merged or closed review When deriving work Then always returns empty", () => {
    const live: LiveSessionsMap = {
      "conv-author": { state: "running", since: 1, queuedIds: [] },
      "conv-rev-a": { state: "running", since: 1, queuedIds: [] },
    };
    for (const status of ["merged", "closed"] as const) {
      expect(
        deriveWork(
          baseReview({
            status,
            reviewers: [REVIEWER_A],
            reviewerConversations: { [REVIEWER_A.id]: "conv-rev-a" },
          }),
          live,
        ),
      ).toEqual([]);
    }
  });
});

describe("isQueued", () => {
  it("Given deliveredConversation and deliveredQueueId present in live queuedIds When checked Then returns true", () => {
    const live: LiveSessionsMap = {
      "conv-author": {
        state: "running",
        since: 1,
        queuedIds: ["q-1", "q-2"],
      },
    };
    expect(
      isQueued(
        { deliveredConversation: "conv-author", deliveredQueueId: "q-2" },
        live,
      ),
    ).toBe(true);
    expect(
      isQueued(
        { deliveredConversation: "conv-author", deliveredQueueId: "q-9" },
        live,
      ),
    ).toBe(false);
  });

  it("Given direct queued=true without deliveredQueueId When checked Then falls back to boolean flag", () => {
    expect(isQueued({ queued: true }, {})).toBe(true);
    expect(isQueued({ queued: false }, {})).toBe(false);
    expect(isQueued({}, {})).toBe(false);
  });
});

describe("needsMe", () => {
  it("Given backend needsMe=false and waiting work When checked Then returns true", () => {
    expect(
      needsMe({ needsMe: false }, [
        { agent: AUTHOR, role: "fix", state: "waiting", since: 1 },
      ]),
    ).toBe(true);
    expect(
      needsMe({ needsMe: false }, [
        { agent: AUTHOR, role: "fix", state: "running", since: 1 },
      ]),
    ).toBe(false);
    expect(needsMe({ needsMe: true }, [])).toBe(true);
  });
});

describe("collectWorkConversations", () => {
  it("Given origin session, reviewer conversations, and queued comment conversations When collected Then deduplicates all", () => {
    const r: ReviewDetail = {
      ...baseReview({
        reviewers: [REVIEWER_A],
        reviewerConversations: { [REVIEWER_A.id]: "conv-rev-a" },
      }),
      description: "",
      rounds: [],
      threads: [
        {
          id: "th-1",
          round: 1,
          anchor: {
            kind: "codeLine",
            path: "a.go",
            startLine: 1,
            endLine: 1,
          },
          resolved: false,
          messages: [
            {
              id: "m-1",
              author: { kind: "me" },
              at: 1,
              body: "hi",
              deliveredConversation: "conv-author",
              deliveredQueueId: "q-1",
            },
          ],
        },
      ],
      timeline: [
        {
          id: "c-1",
          at: 2,
          actor: { kind: "me" },
          kind: "commented",
          body: "yo",
          deliveredConversation: "conv-extra",
          deliveredQueueId: "q-2",
        },
      ],
    };
    expect(collectWorkConversations(r)).toEqual([
      "conv-author",
      "conv-rev-a",
      "conv-extra",
    ]);
  });
});
