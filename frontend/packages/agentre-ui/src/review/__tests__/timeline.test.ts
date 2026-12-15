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
    reviewers: [{ kind: "me" }],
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

  it("Given a pushed round whose round diff changed one of three re-delivered attachments When built Then the delivery lists only the changed file and keeps the description attachment", () => {
    const detail = makeDetail({
      round: 2,
      description: "Round 2 note",
      descriptionAttachments: [
        { id: "att-a", name: "a.png", size: 1, mime: "image/png" },
      ],
      rounds: [
        { n: 1, head: "aaa", at: 1000, commits: [] },
        { n: 2, head: "bbb", at: 5000, commits: [], updatedFiles: ["b.png"] },
      ],
      timeline: [
        { id: "e-1", at: 1000, actor: AUTHOR, kind: "created" },
        {
          id: "e-2",
          at: 5000,
          actor: AUTHOR,
          kind: "pushed",
          round: 2,
          // 宿主可能把整份清单（而非本轮变化）带在 pushed 上。
          updatedFiles: ["a.png", "b.png", "c.png"],
        },
      ],
    });
    const deliveries = buildTimeline(detail).filter(
      (x) => x.type === "delivery",
    );
    expect(deliveries[1]).toMatchObject({
      round: 2,
      files: ["b.png"],
      attachments: [{ id: "att-a", name: "a.png" }],
    });
  });

  it("Given threads and submissions When built Then groups threads ONLY via explicit threadIds on submitted event and leaves unreferenced threads standalone", () => {
    const thListed = makeCodeThread({
      id: "th-listed",
      messages: [
        // Even far from submission timestamp, explicit threadIds binds it.
        { id: "m-1", author: { kind: "me" }, at: 100, body: "Early draft" },
      ],
    });
    const thUnlistedNear = makeCodeThread({
      id: "th-unlisted-near",
      messages: [
        // Same author and 50ms before submission, but NOT in threadIds → must NOT be grouped under submission.
        {
          id: "m-2",
          author: { kind: "me" },
          at: 2950,
          body: "Standalone thread",
        },
      ],
    });
    const thDraft = makeCodeThread({ id: "th-draft", draft: true });

    const detail = makeDetail({
      threads: [thListed, thUnlistedNear, thDraft],
      timeline: [
        { id: "e-1", at: 1000, actor: AUTHOR, kind: "created" },
        {
          id: "e-sub",
          at: 3000,
          actor: { kind: "me" },
          kind: "submitted",
          round: 1,
          verdict: "changes",
          count: 1,
          summary: "Needs fixes",
          threadIds: ["th-listed"],
        },
      ],
    });
    const items = buildTimeline(detail);
    const opinion = items.find((x) => x.type === "opinion");
    expect(opinion?.type).toBe("opinion");
    if (opinion?.type === "opinion") {
      expect(opinion.threads.map((t) => t.id)).toEqual(["th-listed"]);
    }
    const standalone = items.filter((x) => x.type === "threads");
    expect(standalone).toHaveLength(1);
    if (standalone[0]?.type === "threads") {
      expect(standalone[0].threads.map((t) => t.id)).toEqual([
        "th-unlisted-near",
      ]);
    }
  });

  it("Given standalone threads outside any submission When built Then each unreferenced thread stands on its own in chronological order", () => {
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
      "threads",
      "comment",
      "threads",
    ]);
    const first = items[3];
    if (first.type === "threads") {
      expect(first.threads.map((t) => t.id)).toEqual(["th-a1"]);
    }
    const second = items[4];
    if (second.type === "threads") {
      expect(second.threads.map((t) => t.id)).toEqual(["th-a2"]);
    }
  });

  it("Given cumulative commit lists across rounds When built Then each push row lists only commits new in that round and omits empty push rows", () => {
    const c1 = { sha: "1111111", subject: "add count" };
    const c2 = { sha: "2222222", subject: "doc count" };
    const c3 = { sha: "3333333", subject: "address review" };
    const detail = makeDetail({
      round: 3,
      rounds: [
        { n: 1, head: c2.sha, at: 1000, commits: [c1, c2], note: "r1" },
        { n: 2, head: c3.sha, at: 2000, commits: [c1, c2, c3], note: "r2" },
        { n: 3, head: c3.sha, at: 3000, commits: [c1, c2, c3], note: "r3" },
      ],
      timeline: [
        { id: "e-1", at: 1000, actor: AUTHOR, kind: "created" },
        {
          id: "e-2",
          at: 2000,
          actor: AUTHOR,
          kind: "pushed",
          round: 2,
          commits: [c1, c2, c3],
        },
        {
          id: "e-3",
          at: 3000,
          actor: AUTHOR,
          kind: "pushed",
          round: 3,
          commits: [c1, c2, c3],
        },
      ],
    });

    const commitRows = buildTimeline(detail).filter(
      (x) => x.type === "commits",
    );
    expect(commitRows).toHaveLength(2);
    expect(commitRows[0]).toMatchObject({ round: 1, commits: [c1, c2] });
    expect(commitRows[1]).toMatchObject({ round: 2, commits: [c3] });
  });

  it("Given round-1 delivery with both descriptionAttachments and updatedFiles listing the same attachments When built Then does not duplicate them in delivery.attachments", () => {
    const detail = makeDetail({
      round: 1,
      descriptionAttachments: [
        { id: "att-1", name: "report.md", size: 100, mime: "text/markdown" },
        { id: "att-2", name: "extra.txt", size: 50, mime: "text/plain" },
      ],
      rounds: [
        {
          n: 1,
          head: "abc1234",
          at: 1000,
          commits: [],
          updatedFiles: ["report.md"],
        },
      ],
    });

    const delivery = buildTimeline(detail).find((x) => x.type === "delivery");
    expect(delivery?.type).toBe("delivery");
    if (delivery?.type === "delivery") {
      expect(delivery.files).toEqual(["report.md"]);
      expect(delivery.attachments.map((a) => a.name)).toEqual(["extra.txt"]);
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
