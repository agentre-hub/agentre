import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const { reviewsOfIssuesMock, eventsHandlers } = vi.hoisted(() => ({
  reviewsOfIssuesMock: vi.fn(),
  eventsHandlers: new Map<string, Set<(payload: unknown) => void>>(),
}));

vi.mock("../../../../../wailsjs/go/app/App", async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>();
  return {
    ...actual,
    ReviewsOfIssues: reviewsOfIssuesMock,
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

import { useIssueReviews } from "../use-issue-reviews";

function emitEvent(name: string, payload: unknown) {
  for (const cb of eventsHandlers.get(name) ?? []) {
    cb(payload);
  }
}

describe("useIssueReviews", () => {
  beforeEach(() => {
    reviewsOfIssuesMock.mockReset();
    eventsHandlers.clear();
  });

  it("hydrates review chips for multiple visible issues in a single batch call", async () => {
    reviewsOfIssuesMock.mockResolvedValueOnce([
      {
        issueId: 10,
        reviews: [
          {
            reviewId: 1,
            reviewSyncId: "rev-1",
            shortId: "rev-1",
            title: "重构登录流程",
            status: "pending",
            round: 2,
            unresolvedCount: 3,
          },
        ],
      },
      {
        issueId: 11,
        reviews: [
          {
            reviewId: 2,
            reviewSyncId: "rev-2",
            shortId: "rev-2",
            status: "approved",
            round: 1,
            unresolvedCount: 0,
          },
        ],
      },
    ]);

    const { result } = renderHook(() => useIssueReviews([10, 11, 12]));

    await waitFor(() => {
      expect(result.current.get(10)?.[0]?.id).toBe("rev-1");
    });
    expect(reviewsOfIssuesMock).toHaveBeenCalledTimes(1);
    expect(reviewsOfIssuesMock).toHaveBeenCalledWith([10, 11, 12]);
    expect(result.current.get(10)?.[0]?.title).toBe("重构登录流程");
    expect(result.current.get(10)?.[0]?.unresolved).toBe(3);
    expect(result.current.get(11)?.[0]?.status).toBe("approved");
    expect(result.current.get(12)).toBeUndefined();

    // 无关事件不刷新；review 事件触发刷新。
    act(() => emitEvent("config:changed", ["memory"]));
    expect(reviewsOfIssuesMock).toHaveBeenCalledTimes(1);

    reviewsOfIssuesMock.mockResolvedValueOnce([{ issueId: 10, reviews: [] }]);
    act(() => emitEvent("config:changed", ["review"]));
    await waitFor(() => expect(reviewsOfIssuesMock).toHaveBeenCalledTimes(2));
  });

  it("does not call backend when there are no visible issues", () => {
    const { result } = renderHook(() => useIssueReviews([]));
    expect(result.current.size).toBe(0);
    expect(reviewsOfIssuesMock).not.toHaveBeenCalled();
  });
});
