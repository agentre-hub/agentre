import { act, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import {
  SAMPLE_AGENT,
  createMockNav,
  createMockPorts,
  makeDetail,
  makeSummary,
  renderWithI18n,
} from "../__testing__/test-helpers";
import { ReviewDetailPage } from "../review-detail";
import { ReviewListPage } from "../review-list";
import { ReviewSidePanel } from "../review-side-panel";
import type { LiveSessionsMap, ReviewPorts } from "../types";

function withSubscribeLive(
  base: ReviewPorts,
  initial: LiveSessionsMap,
): {
  ports: ReviewPorts;
  liveSessions: ReturnType<typeof vi.fn>;
  emitLive: (next: LiveSessionsMap) => void;
  subscribeLiveSpy: ReturnType<typeof vi.fn>;
} {
  let current = initial;
  const listeners = new Set<() => void>();
  const liveSessions = vi.fn(async () => current);
  const subscribeLiveSpy = vi.fn((_convs: string[], cb: () => void) => {
    listeners.add(cb);
    return () => {
      listeners.delete(cb);
    };
  });

  const ports: ReviewPorts = {
    ...base,
    liveSessions,
    subscribeLive: subscribeLiveSpy,
  };

  return {
    ports,
    liveSessions,
    subscribeLiveSpy,
    emitLive(next) {
      current = next;
      for (const cb of listeners) cb();
    },
  };
}

describe("ReviewPorts.subscribeLive", () => {
  const originReview = makeSummary({
    id: "rev-live-1",
    status: "changes",
    needsMe: false,
    origin: {
      kind: "session",
      sessionId: "sess-1",
      conversation: "conv-1",
      title: "Fix task",
      agent: SAMPLE_AGENT,
    },
  });
  const originDetail = makeDetail({
    ...originReview,
    description: "Note",
  });

  it("ReviewListPage reloads only liveSessions on subscribeLive without refetching list", async () => {
    const listMock = vi.fn().mockResolvedValue([originReview]);
    const base = createMockPorts({ list: listMock });
    const { ports, liveSessions, subscribeLiveSpy, emitLive } =
      withSubscribeLive(base, {
        "conv-1": { state: "running", since: 1000, queuedIds: [] },
      });

    renderWithI18n(<ReviewListPage ports={ports} nav={createMockNav()} />);

    await waitFor(() => expect(liveSessions).toHaveBeenCalledTimes(1));
    expect(subscribeLiveSpy).toHaveBeenCalledWith(
      ["conv-1"],
      expect.any(Function),
    );
    const listCallsBefore = listMock.mock.calls.length;

    act(() =>
      emitLive({
        "conv-1": {
          state: "waiting",
          since: 2000,
          ask: "Need confirmation",
          queuedIds: [],
        },
      }),
    );

    await waitFor(() => expect(liveSessions).toHaveBeenCalledTimes(2));
    expect(listMock).toHaveBeenCalledTimes(listCallsBefore);
  });

  it("ReviewDetailPage reloads only liveSessions on subscribeLive without refetching get/files/deliverables", async () => {
    const getMock = vi.fn().mockResolvedValue(originDetail);
    const filesMock = vi.fn().mockResolvedValue({ ok: true, files: [] });
    const base = createMockPorts({ get: getMock, files: filesMock });
    const { ports, liveSessions, subscribeLiveSpy, emitLive } =
      withSubscribeLive(base, {
        "conv-1": { state: "running", since: 1000, queuedIds: [] },
      });

    renderWithI18n(
      <ReviewDetailPage id="rev-live-1" ports={ports} nav={createMockNav()} />,
    );

    await waitFor(() => expect(liveSessions).toHaveBeenCalledTimes(1));
    expect(subscribeLiveSpy).toHaveBeenCalledWith(
      ["conv-1"],
      expect.any(Function),
    );
    const getCalls = getMock.mock.calls.length;
    const filesCalls = filesMock.mock.calls.length;

    act(() =>
      emitLive({
        "conv-1": { state: "idle", since: 3000, queuedIds: [] },
      }),
    );

    await waitFor(() => expect(liveSessions).toHaveBeenCalledTimes(2));
    expect(getMock).toHaveBeenCalledTimes(getCalls);
    expect(filesMock).toHaveBeenCalledTimes(filesCalls);
  });

  it("ReviewSidePanel reloads only liveSessions on subscribeLive without refetching get/files/deliverables", async () => {
    const listMock = vi.fn().mockResolvedValue([originReview]);
    const getMock = vi.fn().mockResolvedValue(originDetail);
    const filesMock = vi.fn().mockResolvedValue({ ok: true, files: [] });
    const base = createMockPorts({
      list: listMock,
      get: getMock,
      files: filesMock,
    });
    const { ports, liveSessions, subscribeLiveSpy, emitLive } =
      withSubscribeLive(base, {
        "conv-1": { state: "running", since: 1000, queuedIds: [] },
      });

    renderWithI18n(
      <ReviewSidePanel
        conversation="conv-1"
        ports={ports}
        nav={createMockNav()}
        theme="light"
        onOpenCodeFile={vi.fn()}
      />,
    );

    await waitFor(() => expect(liveSessions).toHaveBeenCalledTimes(1));
    expect(subscribeLiveSpy).toHaveBeenCalledWith(
      ["conv-1"],
      expect.any(Function),
    );
    const getCalls = getMock.mock.calls.length;
    const filesCalls = filesMock.mock.calls.length;

    act(() =>
      emitLive({
        "conv-1": { state: "waiting", since: 2500, ask: "Q?", queuedIds: [] },
      }),
    );

    await waitFor(() => expect(liveSessions).toHaveBeenCalledTimes(2));
    expect(getMock).toHaveBeenCalledTimes(getCalls);
    expect(filesMock).toHaveBeenCalledTimes(filesCalls);
  });
});
