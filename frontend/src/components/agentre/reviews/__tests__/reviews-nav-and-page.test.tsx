import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const { listReviewsMock, lookupConversationsMock, eventsHandlers } = vi.hoisted(
  () => ({
    listReviewsMock: vi.fn(),
    lookupConversationsMock: vi.fn(),
    eventsHandlers: new Map<string, Set<(payload: unknown) => void>>(),
  }),
);

vi.mock("../../../../../wailsjs/go/app/App", async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>();
  return {
    ...actual,
    ListReviews: listReviewsMock,
    ReviewLookupConversations: lookupConversationsMock,
    ProjectListTree: vi.fn().mockResolvedValue([]),
    LoadOrg: vi.fn().mockResolvedValue({ agents: [] }),
    RemoteDeviceList: vi.fn().mockResolvedValue([]),
    IssueList: vi.fn().mockResolvedValue({ issues: [] }),
  };
});

vi.mock("../../../../../wailsjs/runtime/runtime", async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>();
  return {
    ...actual,
    EventsOn: (name: string, cb: (payload: unknown) => void) => {
      if (!eventsHandlers.has(name)) eventsHandlers.set(name, new Set());
      eventsHandlers.get(name)!.add(cb);
      return () => {
        eventsHandlers.get(name)?.delete(cb);
      };
    },
  };
});

import {
  breadcrumbKeyForPath,
  navItems,
  pageBreadcrumbKeys,
} from "@/lib/app-routing";
import { getDef } from "@/components/agentre/shortcuts/registry";
import { useSessionStatusStore } from "@/stores/session-status-store";

import { joinHostFilePath } from "../reviews-page";
import { useReviewNeedsMe } from "../use-review-needs-me";

function emitEvent(name: string, payload: unknown) {
  for (const cb of eventsHandlers.get(name) ?? []) {
    cb(payload);
  }
}

describe("reviews nav, routing, shortcut, and needs-me badge", () => {
  beforeEach(() => {
    listReviewsMock.mockReset();
    lookupConversationsMock.mockReset();
    lookupConversationsMock.mockResolvedValue([]);
    eventsHandlers.clear();
    useSessionStatusStore.getState().__reset();
  });

  it("places /reviews right after /issues in navItems with breadcrumb and shortcut", () => {
    const paths = navItems.map((i) => i.path);
    const issuesIdx = paths.indexOf("/issues");
    const reviewsIdx = paths.indexOf("/reviews");
    expect(issuesIdx).toBeGreaterThanOrEqual(0);
    expect(reviewsIdx).toBe(issuesIdx + 1);
    expect(pageBreadcrumbKeys["/reviews"]).toBe("nav.reviews");
    expect(breadcrumbKeyForPath("/reviews")).toBe("nav.reviews");
    expect(breadcrumbKeyForPath("/reviews/rev-123")).toBe("nav.reviews");
    expect(getDef("nav.reviews")).toBeDefined();
  });

  it("joins hostPath and relative file path safely for local openWith", () => {
    expect(joinHostFilePath("/repo/app", "src/main.go")).toBe(
      "/repo/app/src/main.go",
    );
    expect(joinHostFilePath("/repo/app/", "src/main.go")).toBe(
      "/repo/app/src/main.go",
    );
    expect(joinHostFilePath("", "src/main.go")).toBe("");
    expect(joinHostFilePath("/repo/app", "../secret")).toBe("");
  });

  it("tracks needs-me count and refreshes only on review/issue events", async () => {
    listReviewsMock.mockResolvedValueOnce({
      items: [
        {
          id: 1,
          syncId: "rev-1",
          shortId: "rev-1",
          projectId: 1,
          title: "R1",
          hasCode: false,
          originKind: "user",
          reviewers: [{ kind: "user" }],
          status: "pending",
          round: 1,
          needsMe: true,
        },
        {
          id: 2,
          syncId: "rev-2",
          shortId: "rev-2",
          projectId: 1,
          title: "R2",
          hasCode: false,
          originKind: "session",
          originAgentId: 10,
          originAgentSyncId: "ag-1",
          originConversation: "conv-wait",
          reviewers: [{ kind: "user" }],
          status: "changes",
          round: 1,
          needsMe: false,
        },
      ],
      statusCounts: {},
      needsMeCount: 1,
    });
    lookupConversationsMock.mockResolvedValue([
      {
        conversation: "conv-wait",
        sessionId: 55,
        exists: true,
        agentStatus: "running",
        updatedAt: 1000,
      },
    ]);
    useSessionStatusStore
      .getState()
      .upsert(55, { agentStatus: "running", needsAttention: true });

    const { result } = renderHook(() => useReviewNeedsMe());

    // 1 条后端 needsMe + 1 条 agent 正在等我回答 = 2。
    await waitFor(() => expect(result.current).toBe(2));
    expect(listReviewsMock).toHaveBeenCalledTimes(1);

    // 会话从 waiting 变成 idle 后，无需审阅事件即实时降为 1。
    act(() =>
      useSessionStatusStore
        .getState()
        .upsert(55, { agentStatus: "idle", needsAttention: false }),
    );
    await waitFor(() => expect(result.current).toBe(1));
    expect(listReviewsMock).toHaveBeenCalledTimes(1);

    // 无关事件不触发重拉。
    act(() => emitEvent("config:changed", ["memory"]));
    expect(listReviewsMock).toHaveBeenCalledTimes(1);

    // 审阅事件触发重拉并更新数量。
    listReviewsMock.mockResolvedValueOnce({
      items: [],
      statusCounts: {},
      needsMeCount: 0,
    });
    act(() => emitEvent("sync:applied", ["review"]));
    await waitFor(() => expect(result.current).toBe(0));
    expect(listReviewsMock).toHaveBeenCalledTimes(2);
  });
});
