import { describe, expect, it } from "vitest";

import {
  classifyPendingSession,
  comparePendingSessions,
  derivePendingSessions,
  nextPending,
  type PendingSessionEntry,
} from "../next-pending-session";

describe("classifyPendingSession", () => {
  it("Given a session waiting for user approval, When classified, Then returns approval even if running or bgRunning", () => {
    expect(
      classifyPendingSession({
        agentStatus: "waiting",
        needsAttention: true,
        lastMessageAt: 100,
        lastReadAt: 100,
      }),
    ).toBe("approval");

    expect(
      classifyPendingSession({
        agentStatus: "waiting",
        needsAttention: false,
        lastMessageAt: 100,
        lastReadAt: 100,
      }),
    ).toBe("approval");

    expect(
      classifyPendingSession({
        agentStatus: "running",
        needsAttention: true,
        bgRunning: true,
        lastMessageAt: 100,
        lastReadAt: 100,
      }),
    ).toBe("approval");
  });

  it("Given a running or background-running session without approval, When classified, Then returns null even when unread", () => {
    expect(
      classifyPendingSession({
        agentStatus: "running",
        needsAttention: false,
        lastMessageAt: 200,
        lastReadAt: 100,
      }),
    ).toBeNull();

    expect(
      classifyPendingSession({
        agentStatus: "idle",
        needsAttention: false,
        bgRunning: true,
        lastMessageAt: 200,
        lastReadAt: 100,
      }),
    ).toBeNull();
  });

  it("Given an error session, When unread it returns error, and When already read it returns null", () => {
    expect(
      classifyPendingSession({
        agentStatus: "error",
        needsAttention: false,
        lastMessageAt: 200,
        lastReadAt: 100,
      }),
    ).toBe("error");

    expect(
      classifyPendingSession({
        agentStatus: "error",
        needsAttention: false,
        lastMessageAt: 200,
        lastReadAt: 200,
      }),
    ).toBeNull();

    expect(
      classifyPendingSession({
        agentStatus: "error",
        needsAttention: false,
        bgRunning: true,
        lastMessageAt: 200,
        lastReadAt: 200,
      }),
    ).toBeNull();
  });

  it("Given an idle session, When unread it returns unread, and When already read it returns null", () => {
    expect(
      classifyPendingSession({
        agentStatus: "idle",
        needsAttention: false,
        lastMessageAt: 200,
        lastReadAt: 100,
      }),
    ).toBe("unread");

    expect(
      classifyPendingSession({
        agentStatus: "idle",
        needsAttention: false,
        lastMessageAt: 200,
        lastReadAt: 200,
      }),
    ).toBeNull();

    expect(
      classifyPendingSession({
        agentStatus: "idle",
        needsAttention: false,
        lastMessageAt: 0,
        lastReadAt: 0,
      }),
    ).toBeNull();
  });
});

describe("comparePendingSessions & derivePendingSessions", () => {
  it("Given entries across all tiers and ties, When sorted, Then orders approval > error > unread, then lastMessageAt desc, then higher id first", () => {
    const entries: PendingSessionEntry[] = [
      { id: 1, tier: "unread", lastMessageAt: 500 },
      { id: 2, tier: "unread", lastMessageAt: 500 },
      { id: 3, tier: "unread", lastMessageAt: 600 },
      { id: 4, tier: "error", lastMessageAt: 200 },
      { id: 5, tier: "error", lastMessageAt: 300 },
      { id: 6, tier: "approval", lastMessageAt: 100 },
      { id: 7, tier: "approval", lastMessageAt: 100 },
      { id: 8, tier: "approval", lastMessageAt: 150 },
    ];

    const sorted = [...entries].sort(comparePendingSessions);
    expect(sorted.map((e) => e.id)).toEqual([8, 7, 6, 5, 4, 3, 2, 1]);
  });

  it("Given the status bar session pool and live overlays, When derived, Then applies status/meta/read overrides and excludes non-pending sessions", () => {
    const pending = derivePendingSessions(
      [
        {
          sessions: [
            // 审批（较旧）
            {
              id: 10,
              status: "waiting",
              needsAttention: true,
              lastMessageAt: 100,
            },
            // 审批（较新，来自 live status 覆盖）
            { id: 11, status: "idle", lastMessageAt: 200, lastReadAt: 200 },
            // 未读 error
            { id: 20, status: "error", lastMessageAt: 300, lastReadAt: 100 },
            // 已读 error（经 readOverride 消掉）
            { id: 21, status: "error", lastMessageAt: 350, lastReadAt: 100 },
            // 未读 idle（meta 更新了更晚的 lastMessageAt）
            { id: 30, status: "idle", lastMessageAt: 100, lastReadAt: 50 },
            // 另一个未读 idle（同时间但 id 更大）
            { id: 31, status: "idle", lastMessageAt: 400, lastReadAt: 50 },
            // 运行中（不算待处理）
            { id: 40, status: "running", lastMessageAt: 900, lastReadAt: 0 },
            // 后台子代理运行中（不算待处理）
            { id: 41, status: "idle", lastMessageAt: 900, lastReadAt: 0 },
            // 无效 id 忽略
            { id: 0, status: "waiting", needsAttention: true },
          ],
        },
      ],
      new Map([
        [11, { agentStatus: "waiting", needsAttention: true }],
        [41, { agentStatus: "idle", needsAttention: false, bgRunning: true }],
      ]),
      new Map([[30, { lastMessageAt: 400, lastReadAt: 50 }]]),
      new Map([[21, 350]]),
    );

    expect(pending).toEqual([
      { id: 11, tier: "approval", lastMessageAt: 200 },
      { id: 10, tier: "approval", lastMessageAt: 100 },
      { id: 20, tier: "error", lastMessageAt: 300 },
      { id: 31, tier: "unread", lastMessageAt: 400 },
      { id: 30, tier: "unread", lastMessageAt: 400 },
    ]);
  });

  it("Given an agent whose waiting chat fell out of its five recent rows and sits only in attentionSessions, When derived, Then it is still pending and the overlapping chat is listed once", () => {
    const overlapping = {
      id: 12,
      status: "waiting",
      needsAttention: true,
      lastMessageAt: 50,
      lastReadAt: 50,
    };

    const pending = derivePendingSessions(
      [
        {
          sessions: [
            {
              id: 10,
              status: "waiting",
              needsAttention: true,
              lastMessageAt: 100,
              lastReadAt: 100,
            },
            overlapping,
          ],
          attentionSessions: [
            overlapping,
            {
              id: 13,
              status: "waiting",
              needsAttention: true,
              lastMessageAt: 40,
              lastReadAt: 40,
            },
          ],
        },
      ],
      new Map(),
      new Map(),
      new Map(),
    );

    expect(pending.map((entry) => entry.id)).toEqual([10, 12, 13]);
  });
});

describe("nextPending", () => {
  it("Given an empty list, When picking next, Then returns null", () => {
    expect(nextPending([], null)).toBeNull();
    expect(nextPending([], 10)).toBeNull();
  });

  it("Given only the current chat is pending, When picking next, Then returns null", () => {
    expect(nextPending([10], 10)).toBeNull();
    expect(nextPending([10, 10], 10)).toBeNull();
  });

  it("Given current chat is not in the pending list or absent, When picking next, Then returns the first pending chat", () => {
    expect(nextPending([10, 20, 30], null)).toBe(10);
    expect(nextPending([10, 20, 30], undefined)).toBe(10);
    expect(nextPending([10, 20, 30], 99)).toBe(10);
    expect(nextPending([10], 99)).toBe(10);
  });

  it("Given current chat is in the pending list, When picking next, Then advances and wraps around to the first", () => {
    expect(nextPending([10, 20, 30], 10)).toBe(20);
    expect(nextPending([10, 20, 30], 20)).toBe(30);
    expect(nextPending([10, 20, 30], 30)).toBe(10);
  });
});
