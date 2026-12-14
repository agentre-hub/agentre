import { describe, expect, it } from "vitest";

import { buildTimeline, isThreadCollapsed, samePerson } from "../timeline";
import type { ReviewAgent, ReviewDetail, ReviewThread } from "../types";

const AUTHOR: ReviewAgent = {
  kind: "agent",
  id: "agent-author",
  name: "Backend",
  color: "agent-1",
};

const REVIEWER: ReviewAgent = {
  kind: "agent",
  id: "agent-rev",
  name: "Reviewer",
  color: "agent-2",
};

function makeDetail(overrides: Partial<ReviewDetail> = {}): ReviewDetail {
  return {
    id: "rev-1",
    title: "Token refresh",
    project: { id: "p-1", name: "api", color: "agent-1", icon: "code" },
    code: { source: "fix/token", base: "main" },
    status: "pending",
    round: 1,
    unresolved: 0,
    reviewer: { kind: "me" },
    origin: {
      kind: "session",
      sessionId: "sess-1",
      title: "Fix token",
      agent: AUTHOR,
    },
    host: { kind: "local", deviceName: "Mac", online: true },
    updatedAt: 1000,
    needsMe: true,
    description: "Initial note",
    rounds: [
      {
        n: 1,
        head: "abc1234",
        at: 1000,
        commits: [{ sha: "abc1234", subject: "feat: refresh" }],
        updatedFiles: ["report.md"],
      },
    ],
    threads: [],
    timeline: [{ id: "e-created", at: 1000, actor: AUTHOR, kind: "created" }],
    ...overrides,
  };
}

function makeCodeThread(overrides: Partial<ReviewThread> = {}): ReviewThread {
  return {
    id: "th-1",
    round: 1,
    anchor: { kind: "codeLine", path: "auth.go", startLine: 10, endLine: 12 },
    messages: [
      { id: "m-1", author: { kind: "me" }, at: 2000, body: "Check nil" },
    ],
    resolved: false,
    ...overrides,
  };
}

describe("buildTimeline", () => {
  it("Given created event without round-1 push When built Then emits delivery card followed by commits row", () => {
    const items = buildTimeline(makeDetail());
    expect(items.map((x) => x.type)).toEqual(["delivery", "commits"]);
    const delivery = items[0];
    expect(delivery.type === "delivery" && delivery.latest).toBe(true);
    expect(delivery.type === "delivery" && delivery.note).toBe("Initial note");
    expect(delivery.type === "delivery" && delivery.files).toEqual([
      "report.md",
    ]);
  });

  it("Given round 2 pushed When built Then earlier round is short (latest=false) and round 2 is latest", () => {
    const detail = makeDetail({
      round: 2,
      description: "Round 2 note",
      descriptionAttachments: [
        { id: "att-1", name: "shot.png", size: 123, mime: "image/png" },
      ],
      rounds: [
        { n: 1, head: "aaa", at: 1000, commits: [], note: "Round 1 note" },
        {
          n: 2,
          head: "bbb",
          at: 5000,
          commits: [{ sha: "bbb", subject: "fix: race" }],
        },
      ],
      timeline: [
        { id: "e-1", at: 1000, actor: AUTHOR, kind: "created" },
        {
          id: "e-2",
          at: 5000,
          actor: AUTHOR,
          kind: "pushed",
          round: 2,
          commits: [{ sha: "bbb", subject: "fix: race" }],
        },
      ],
    });
    const items = buildTimeline(detail);
    const deliveries = items.filter((x) => x.type === "delivery");
    expect(deliveries).toHaveLength(2);
    expect(deliveries[0]).toMatchObject({
      round: 1,
      latest: false,
      note: "Round 1 note",
      attachments: [],
    });
    expect(deliveries[1]).toMatchObject({
      round: 2,
      latest: true,
      note: "Round 2 note",
      attachments: [{ id: "att-1", name: "shot.png" }],
    });
  });

  it("Given threads published with a submission When built Then attaches them under that submission and excludes drafts", () => {
    const thSubmitted = makeCodeThread({
      id: "th-sub",
      messages: [
        { id: "m-1", author: { kind: "me" }, at: 2950, body: "Fix lock" },
      ],
    });
    const thExplicit = makeCodeThread({
      id: "th-explicit",
      submissionId: "e-sub",
      messages: [
        // Even outside time window, explicit submissionId binds it.
        { id: "m-2", author: { kind: "me" }, at: 100, body: "Early draft" },
      ],
    });
    const thDraft = makeCodeThread({ id: "th-draft", draft: true });

    const detail = makeDetail({
      threads: [thSubmitted, thExplicit, thDraft],
      timeline: [
        { id: "e-1", at: 1000, actor: AUTHOR, kind: "created" },
        {
          id: "e-sub",
          at: 3000,
          actor: { kind: "me" },
          kind: "submitted",
          round: 1,
          verdict: "changes",
          count: 2,
          summary: "Please fix",
        },
      ],
    });

    const items = buildTimeline(detail);
    const opinion = items.find((x) => x.type === "opinion");
    expect(opinion?.type).toBe("opinion");
    if (opinion?.type === "opinion") {
      expect(opinion.threads.map((t) => t.id)).toEqual([
        "th-sub",
        "th-explicit",
      ]);
    }
    expect(items.some((x) => x.type === "threads")).toBe(false);
  });

  it("Given standalone threads outside any submission When built Then groups nearby threads by same author and orders chronologically", () => {
    const thA1 = makeCodeThread({
      id: "th-a1",
      messages: [{ id: "m-1", author: REVIEWER, at: 4000, body: "One" }],
    });
    const thA2 = makeCodeThread({
      id: "th-a2",
      messages: [{ id: "m-2", author: REVIEWER, at: 4100, body: "Two" }],
    });
    const thLater = makeCodeThread({
      id: "th-later",
      messages: [
        { id: "m-3", author: REVIEWER, at: 4000 + 20 * 60_000, body: "Later" },
      ],
    });

    const detail = makeDetail({
      threads: [thLater, thA2, thA1],
      timeline: [
        { id: "e-1", at: 1000, actor: AUTHOR, kind: "created" },
        {
          id: "e-comment",
          at: 5000,
          actor: { kind: "me" },
          kind: "commented",
          body: "Thanks",
        },
        {
          id: "e-req",
          at: 3500,
          actor: { kind: "me" },
          kind: "requested",
          to: REVIEWER,
        },
      ],
    });

    const items = buildTimeline(detail);
    expect(items.map((x) => x.type)).toEqual([
      "delivery",
      "commits",
      "requested",
      "threads",
      "comment",
      "threads",
    ]);
    const firstGroup = items[3];
    if (firstGroup.type === "threads") {
      expect(firstGroup.threads.map((t) => t.id)).toEqual(["th-a1", "th-a2"]);
    }
  });
});

describe("isThreadCollapsed & samePerson", () => {
  it("Given resolved thread When not in expanded set Then is collapsed; when expanded Then not collapsed", () => {
    const resolved = makeCodeThread({ id: "th-r", resolved: true });
    const open = makeCodeThread({ id: "th-o", resolved: false });
    expect(isThreadCollapsed(resolved, new Set())).toBe(true);
    expect(isThreadCollapsed(resolved, new Set(["th-r"]))).toBe(false);
    expect(isThreadCollapsed(open, new Set())).toBe(false);
  });

  it("compares me and agent persons accurately", () => {
    expect(samePerson({ kind: "me" }, { kind: "me" })).toBe(true);
    expect(samePerson({ kind: "me" }, AUTHOR)).toBe(false);
    expect(samePerson(AUTHOR, { ...AUTHOR })).toBe(true);
    expect(samePerson(AUTHOR, REVIEWER)).toBe(false);
  });
});
