import {
  act,
  render,
  renderHook,
  screen,
  waitFor,
} from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { ReviewDetailPage } from "@agentre-hub/agentre-ui";

import "@/i18n";

const {
  listReviewsMock,
  getReviewMock,
  lookupConversationsMock,
  eventsHandlers,
} = vi.hoisted(() => ({
  listReviewsMock: vi.fn(),
  getReviewMock: vi.fn(),
  lookupConversationsMock: vi.fn(),
  eventsHandlers: new Map<string, Set<(payload: unknown) => void>>(),
}));

vi.mock("../../../../../wailsjs/go/app/App", async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>();
  return {
    ...actual,
    ListReviews: listReviewsMock,
    GetReview: getReviewMock,
    ReviewLookupConversations: lookupConversationsMock,
    ReviewPendingCommits: vi.fn().mockResolvedValue({ count: 0 }),
    ReviewFiles: vi.fn().mockResolvedValue({ files: [] }),
    ProjectListTree: vi.fn().mockResolvedValue([]),
    LoadOrg: vi.fn().mockResolvedValue({
      agents: [{ id: 20, syncId: "ag-rev", name: "Reviewer Bot", color: "" }],
    }),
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
import {
  __resetDesktopReviewPortsForTest,
  createDesktopReviewPorts,
} from "../review-ports-desktop";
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

  it("updates needs-me count and detail activity row live on review_live waiting/running transitions without reloading review", async () => {
    __resetDesktopReviewPortsForTest();
    getReviewMock.mockReset();
    const reviewSummary = {
      id: 9,
      syncId: "rev-9",
      shortId: "rev-9",
      projectId: 1,
      title: "Reviewer bot waiting",
      hasCode: false,
      originKind: "user",
      reviewers: [
        {
          kind: "agent",
          agentId: 20,
          agentSyncId: "ag-rev",
          conversation: "conv-rev-9",
        },
      ],
      status: "pending",
      round: 1,
      needsMe: false,
      createtime: 1000,
      updatetime: 1000,
    };
    listReviewsMock.mockResolvedValueOnce({
      items: [reviewSummary],
      statusCounts: {},
      needsMeCount: 0,
    });
    getReviewMock.mockResolvedValue({
      review: reviewSummary,
      rounds: [],
      checklist: [],
      reviewers: reviewSummary.reviewers,
      activities: [],
      plainComments: [],
      threads: [],
      needsMe: false,
    });
    lookupConversationsMock.mockResolvedValue([
      {
        conversation: "conv-rev-9",
        sessionId: 88,
        exists: true,
        agentStatus: "running",
        updatedAt: 1000,
      },
    ]);

    const { result } = renderHook(() => useReviewNeedsMe());
    await waitFor(() => expect(listReviewsMock).toHaveBeenCalledTimes(1));
    expect(result.current).toBe(0);

    const ports = createDesktopReviewPorts();
    const nav = {
      toList: vi.fn(),
      toDetail: vi.fn(),
      openSession: vi.fn(),
    };
    render(<ReviewDetailPage id="rev-9" ports={ports} nav={nav} />);

    // 初始：活动行处于 running 态，显示「停止」而非「去回答」。
    await waitFor(() => {
      const row = screen.getByTestId("agent-work");
      expect(row).toHaveAttribute("data-state", "running");
    });
    expect(screen.queryByTestId("agent-work-answer")).toBeNull();
    const initialGetCalls = getReviewMock.mock.calls.length;

    // 会话进入 waiting（等待批准 / 提问）→ 后端推 review_live，待我处理实时 +1，活动行实时变成「去回答」。
    lookupConversationsMock.mockResolvedValue([
      {
        conversation: "conv-rev-9",
        sessionId: 88,
        exists: true,
        agentStatus: "waiting",
        updatedAt: 2000,
      },
    ]);
    act(() => emitEvent("config:changed", ["review_live"]));

    await waitFor(() => expect(result.current).toBe(1));
    await waitFor(() => {
      const row = screen.getByTestId("agent-work");
      expect(row).toHaveAttribute("data-state", "waiting");
    });
    expect(screen.getByTestId("agent-work-answer")).toBeInTheDocument();
    expect(listReviewsMock).toHaveBeenCalledTimes(1);
    expect(getReviewMock).toHaveBeenCalledTimes(initialGetCalls);

    // 回答后恢复 running → 后端推 review_live，待我处理实时回 0，活动行回到 running。
    lookupConversationsMock.mockResolvedValue([
      {
        conversation: "conv-rev-9",
        sessionId: 88,
        exists: true,
        agentStatus: "running",
        updatedAt: 3000,
      },
    ]);
    act(() => emitEvent("config:changed", ["review_live"]));

    await waitFor(() => expect(result.current).toBe(0));
    await waitFor(() => {
      const row = screen.getByTestId("agent-work");
      expect(row).toHaveAttribute("data-state", "running");
    });
    expect(screen.queryByTestId("agent-work-answer")).toBeNull();
    expect(listReviewsMock).toHaveBeenCalledTimes(1);
    expect(getReviewMock).toHaveBeenCalledTimes(initialGetCalls);
  });
});
