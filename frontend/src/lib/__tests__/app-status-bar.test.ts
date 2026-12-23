import { describe, expect, it } from "vitest";

import {
  classifySessionAttention,
  deriveAppStatusBarState,
  deriveSessionClassifications,
  railApprovalCount,
} from "../app-status-bar";

describe("deriveAppStatusBarState", () => {
  it("counts actual agents and running sessions", () => {
    const state = deriveAppStatusBarState(
      [
        {
          sessions: [
            { id: 1, status: "running" },
            { id: 2, status: "idle" },
          ],
        },
        { sessions: [{ id: 3, status: "running" }] },
      ],
      new Map(),
      new Map(),
      new Map(),
    );

    expect(state).toMatchObject({
      agentCount: 2,
      runningCount: 2,
      approvalIds: [],
      unreadIds: [],
      indicatorStatus: "running",
    });
  });

  it("uses live status overlays before stale list snapshots", () => {
    const state = deriveAppStatusBarState(
      [{ sessions: [{ id: 1, status: "idle" }] }],
      new Map([[1, { agentStatus: "running", needsAttention: false }]]),
      new Map(),
      new Map(),
    );

    expect(state.agentCount).toBe(1);
    expect(state.runningCount).toBe(1);
    expect(state.approvalIds).toEqual([]);
    expect(state.unreadIds).toEqual([]);
    expect(state.indicatorStatus).toBe("running");
  });

  it("counts a session whose subagents still work as running, not as unread", () => {
    const state = deriveAppStatusBarState(
      [
        {
          sessions: [
            { id: 1, status: "idle", lastMessageAt: 200, lastReadAt: 100 },
            { id: 2, status: "waiting", needsAttention: true },
          ],
        },
      ],
      new Map([
        [1, { agentStatus: "idle", needsAttention: false, bgRunning: true }],
        [2, { agentStatus: "waiting", needsAttention: true, bgRunning: true }],
      ]),
      new Map(),
      new Map(),
    );

    expect(state.runningCount).toBe(1);
    expect(state.unreadIds).toEqual([]);
    expect(state.approvalIds).toEqual([2]);
  });

  it("collects approval and unread session ids for attention", () => {
    const state = deriveAppStatusBarState(
      [
        {
          sessions: [
            { id: 1, status: "waiting", needsAttention: true },
            { id: 2, status: "idle", lastMessageAt: 200, lastReadAt: 100 },
            { id: 3, status: "running", lastMessageAt: 300, lastReadAt: 0 },
          ],
        },
      ],
      new Map(),
      new Map(),
      new Map(),
    );

    expect(state.agentCount).toBe(1);
    expect(state.runningCount).toBe(1);
    expect(state.approvalIds).toEqual([1]);
    expect(state.unreadIds).toEqual([2]);
    expect(state.indicatorStatus).toBe("waiting");
  });

  it("uses read overrides when deciding whether a session is unread", () => {
    const state = deriveAppStatusBarState(
      [{ sessions: [{ id: 1, status: "idle", lastMessageAt: 200 }] }],
      new Map(),
      new Map(),
      new Map([[1, 200]]),
    );

    expect(state.approvalIds).toEqual([]);
    expect(state.unreadIds).toEqual([]);
    expect(state.indicatorStatus).toBe("idle");
  });

  it("keeps the indicator running/idle when sessions are only unread", () => {
    const unreadOnly = deriveAppStatusBarState(
      [{ sessions: [{ id: 1, status: "idle", lastMessageAt: 200 }] }],
      new Map(),
      new Map(),
      new Map(),
    );
    expect(unreadOnly.unreadIds).toEqual([1]);
    expect(unreadOnly.indicatorStatus).toBe("idle");

    const unreadWhileRunning = deriveAppStatusBarState(
      [
        {
          sessions: [
            { id: 1, status: "idle", lastMessageAt: 200 },
            { id: 2, status: "running" },
          ],
        },
      ],
      new Map(),
      new Map(),
      new Map(),
    );
    expect(unreadWhileRunning.indicatorStatus).toBe("running");
  });

  it("resolves attention items with the session title and its agent identity", () => {
    const state = deriveAppStatusBarState(
      [
        {
          name: "Reviewer",
          avatarColor: "agent-3",
          avatarIcon: "bot",
          avatarDataUrl: "",
          sessions: [
            {
              id: 1,
              title: "Fix login",
              status: "waiting",
              needsAttention: true,
            },
            { id: 2, title: "", status: "idle", lastMessageAt: 5 },
          ],
        },
      ],
      new Map(),
      new Map(),
      new Map(),
    );

    expect(state.approvals).toEqual([
      expect.objectContaining({
        id: 1,
        title: "Fix login",
        agentName: "Reviewer",
        avatarColor: "agent-3",
        avatarIcon: "bot",
      }),
    ]);
    expect(state.unread).toEqual([
      expect.objectContaining({ id: 2, title: "", agentName: "Reviewer" }),
    ]);
  });

  it("folds unread errors into status bar unread while exposing error as its own pendingTier", () => {
    const agents = [
      {
        sessions: [
          { id: 1, status: "error", lastMessageAt: 200, lastReadAt: 100 },
          { id: 2, status: "error", lastMessageAt: 200, lastReadAt: 200 },
          { id: 3, status: "idle", lastMessageAt: 200, lastReadAt: 100 },
        ],
      },
    ];

    const state = deriveAppStatusBarState(
      agents,
      new Map(),
      new Map(),
      new Map(),
    );
    expect(state.approvalIds).toEqual([]);
    expect(state.unreadIds).toEqual([1, 3]);
    expect(state.runningCount).toBe(0);

    const classified = deriveSessionClassifications(
      agents,
      new Map(),
      new Map(),
      new Map(),
    );
    expect(classified.map((c) => ({ id: c.id, tier: c.pendingTier }))).toEqual([
      { id: 1, tier: "error" },
      { id: 2, tier: null },
      { id: 3, tier: "unread" },
    ]);

    expect(
      classifySessionAttention({
        agentStatus: "error",
        needsAttention: false,
        lastMessageAt: 200,
        lastReadAt: 100,
      }),
    ).toEqual({ isRunning: false, pendingTier: "error" });
  });
});

describe("railApprovalCount", () => {
  it("shows pending approvals on the rail only away from the chat page", () => {
    expect(railApprovalCount(3, false)).toBe(3);
    expect(railApprovalCount(3, true)).toBe(0);
    expect(railApprovalCount(0, false)).toBe(0);
  });
});
