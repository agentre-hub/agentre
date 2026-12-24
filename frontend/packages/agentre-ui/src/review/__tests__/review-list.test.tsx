import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { useState } from "react";
import { describe, expect, it, vi } from "vitest";

import { ReviewListPage, type ReviewListFilters } from "../review-list";
import {
  SAMPLE_AGENT,
  SAMPLE_REVIEWER_AGENT,
  SAMPLE_PROJECT_2,
  createMockNav,
  createMockPorts,
  makeSummary,
  renderWithI18n,
} from "../__testing__/test-helpers";

describe("ReviewListPage", () => {
  it("Given an agent reviewer When the list renders in English Then the avatar tooltip uses English punctuation", async () => {
    const r = makeSummary({
      id: "rev-en",
      title: "English row",
      reviewers: [SAMPLE_REVIEWER_AGENT],
    });
    renderWithI18n(
      <ReviewListPage
        ports={createMockPorts({ list: vi.fn().mockResolvedValue([r]) })}
        nav={createMockNav()}
      />,
      { lng: "en" },
    );
    const avatar = await screen.findByTestId("review-row-reviewer-avatar");
    expect(avatar.getAttribute("title")).toBe("Reviewer: Reviewer");
  });

  it("Given reviews exist When rendered in zh-CN and en Then groups by needs-me / other, shows counts on status tabs, and opens detail on click", async () => {
    const r1 = makeSummary({
      id: "rev-1",
      number: 11,
      title: "Fix token refresh",
      status: "pending",
      round: 2,
      needsMe: true,
      unreviewedChecklist: 3,
      unresolved: 2,
      updatedAt: 2000,
      reviewers: [{ kind: "me" }, SAMPLE_AGENT, SAMPLE_REVIEWER_AGENT],
      deliverable: {
        hasNote: true,
        fileCount: 1,
        imageCount: 1,
        totalAttachments: 2,
        checklistCount: 4,
      },
    });
    const r2 = makeSummary({
      id: "rev-2",
      number: undefined,
      title: "Web review without number",
      project: SAMPLE_PROJECT_2,
      status: "approved",
      needsMe: false,
      unresolved: 0,
      updatedAt: 1000,
      task: undefined,
      code: undefined,
      host: undefined,
      reviewers: [SAMPLE_AGENT],
    });
    const ports = createMockPorts({
      list: vi.fn().mockResolvedValue([r2, r1]),
    });
    const nav = createMockNav();

    const { unmount } = renderWithI18n(
      <ReviewListPage ports={ports} nav={nav} />,
      { lng: "zh-CN" },
    );

    await screen.findByText("Fix token refresh");
    // 不再展示旧版顶部计数副标题。
    expect(
      screen.queryByText("1 个待你处理 · 2 个进行中"),
    ).not.toBeInTheDocument();

    // 分两段：等你处理 · 1 / 其他 · 1
    const needsGroup = screen.getByTestId("review-group-needs-me");
    expect(within(needsGroup).getByText("等你处理 · 1")).toBeInTheDocument();
    expect(
      within(needsGroup).getByText("Fix token refresh"),
    ).toBeInTheDocument();
    expect(
      within(needsGroup).getByText(
        /agentre · Coder · 第 2 轮 · 3 条没看 \/ 2 条讨论/,
      ),
    ).toBeInTheDocument();

    const otherGroup = screen.getByTestId("review-group-other");
    expect(within(otherGroup).getByText("其他 · 1")).toBeInTheDocument();
    expect(
      within(otherGroup).getByText("Web review without number"),
    ).toBeInTheDocument();

    // 悬停提示包含编号、分支、宿主、关联任务、附件数。
    const row1 = within(needsGroup).getByTestId("review-row");
    expect(row1.getAttribute("title")).toContain("#11 Fix token refresh");
    expect(row1.getAttribute("title")).toContain("feat/review-ui → main");
    expect(row1.getAttribute("title")).toContain("2 个附件");

    // 审阅人头像：多位非「我」agent 审阅人都显示。
    expect(
      within(row1).getAllByTestId("review-row-reviewer-avatar"),
    ).toHaveLength(2);

    // 筛选状态
    fireEvent.click(screen.getByTestId("review-filter-approved"));
    expect(screen.queryByText("Fix token refresh")).not.toBeInTheDocument();
    expect(screen.getByText("Web review without number")).toBeInTheDocument();
    // 筛选后没有待我处理的审阅时，不分段。
    expect(screen.queryByTestId("review-group-needs-me")).toBeNull();
    expect(screen.queryByTestId("review-group-other")).toBeNull();

    fireEvent.click(screen.getByText("Web review without number"));
    expect(nav.toDetail).toHaveBeenCalledWith("rev-2");
    unmount();

    // 英文文案断言。
    renderWithI18n(<ReviewListPage ports={ports} nav={nav} />, { lng: "en" });
    await screen.findByText("Needs your review · 1");
    expect(screen.getByText("Other · 1")).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "New review" }),
    ).toBeInTheDocument();
  });

  it("Given a review whose agent is waiting via liveSessions When rendered Then promotes it to needs-me group and shows work text", async () => {
    const waitingReview = makeSummary({
      id: "rev-wait",
      title: "Waiting for answer",
      status: "changes",
      needsMe: false,
      origin: {
        kind: "session",
        sessionId: "sess-wait",
        conversation: "conv-wait",
        title: "Fix auth",
        agent: SAMPLE_AGENT,
      },
    });
    const fixingReview = makeSummary({
      id: "rev-fix",
      title: "Agent is fixing",
      status: "changes",
      needsMe: false,
      origin: {
        kind: "session",
        sessionId: "sess-fix",
        conversation: "conv-fix",
        title: "Refactor",
        agent: SAMPLE_REVIEWER_AGENT,
      },
    });
    const ports = createMockPorts({
      list: vi.fn().mockResolvedValue([waitingReview, fixingReview]),
      liveSessions: vi.fn().mockResolvedValue({
        "conv-wait": {
          state: "waiting",
          since: Date.now() - 60_000,
          ask: "Should we drop legacy tokens?",
          queuedIds: [],
        },
        "conv-fix": {
          state: "running",
          since: Date.now() - 30_000,
          step: "Running tests",
          queuedIds: [],
        },
      }),
    });

    renderWithI18n(<ReviewListPage ports={ports} nav={createMockNav()} />);

    const needsGroup = await screen.findByTestId("review-group-needs-me");
    expect(
      within(needsGroup).getByText("Waiting for answer"),
    ).toBeInTheDocument();
    expect(within(needsGroup).getByTestId("review-row-work")).toHaveAttribute(
      "data-state",
      "waiting",
    );
    expect(within(needsGroup).getByTestId("review-row-work")).toHaveTextContent(
      "Coder 在等你回答",
    );

    const otherGroup = screen.getByTestId("review-group-other");
    expect(within(otherGroup).getByText("Agent is fixing")).toBeInTheDocument();
    expect(within(otherGroup).getByTestId("review-row-work")).toHaveTextContent(
      "Reviewer 正在修改",
    );
  });

  it("Given no reviews exist When rendered Then shows empty state with create button in both locales", async () => {
    const ports = createMockPorts({ list: vi.fn().mockResolvedValue([]) });
    const nav = createMockNav();

    const { unmount } = renderWithI18n(
      <ReviewListPage ports={ports} nav={nav} />,
      { lng: "zh-CN" },
    );
    await screen.findByText("还没有审阅");
    unmount();

    renderWithI18n(<ReviewListPage ports={ports} nav={nav} />, { lng: "en" });
    await screen.findByText("No reviews yet");
  });

  it("Given filter matches nothing When clear filter is clicked Then restores all rows", async () => {
    const ports = createMockPorts({
      list: vi.fn().mockResolvedValue([makeSummary({ status: "pending" })]),
    });
    renderWithI18n(<ReviewListPage ports={ports} nav={createMockNav()} />);

    await screen.findByText("Add local branch review");
    fireEvent.click(screen.getByTestId("review-filter-merged"));
    expect(screen.getByText("没有符合条件的审阅")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "清除筛选" }));
    expect(screen.getByText("Add local branch review")).toBeInTheDocument();
  });

  it("Given ports.list rejects When rendered Then shows error in place and retries on click", async () => {
    const listMock = vi
      .fn()
      .mockRejectedValueOnce(new Error("network down"))
      .mockResolvedValueOnce([makeSummary()]);
    const ports = createMockPorts({ list: listMock });

    renderWithI18n(<ReviewListPage ports={ports} nav={createMockNav()} />);
    await screen.findByText("network down");

    fireEvent.click(screen.getByTestId("review-list-retry"));
    await waitFor(() => {
      expect(screen.getByText("Add local branch review")).toBeInTheDocument();
    });
    expect(listMock).toHaveBeenCalledTimes(2);
  });

  it("Given English locale When a review has 1 vs 2 unresolved comments Then uses singular and plural forms", async () => {
    const ports = createMockPorts({
      list: vi.fn().mockResolvedValue([
        makeSummary({
          id: "rev-one",
          title: "One comment review",
          unresolved: 1,
        }),
        makeSummary({
          id: "rev-two",
          title: "Two comments review",
          unresolved: 2,
        }),
      ]),
    });

    renderWithI18n(<ReviewListPage ports={ports} nav={createMockNav()} />, {
      lng: "en",
    });

    await screen.findByText("One comment review");
    expect(screen.getByText(/1 comment\b/)).toBeInTheDocument();
    expect(screen.queryByText(/1 comments/)).not.toBeInTheDocument();
    expect(screen.getByText(/2 comments/)).toBeInTheDocument();
  });

  it("Given 宿主保管筛选 When 列表卸载后再挂上 Then 状态与项目两样都还在，清除时一起清掉", async () => {
    const mine = makeSummary({
      id: "rev-1",
      title: "Mine",
      project: SAMPLE_PROJECT_2,
      status: "approved",
    });
    const other = makeSummary({
      id: "rev-2",
      title: "Other",
      status: "approved",
    });
    const ports = createMockPorts({
      list: vi.fn().mockResolvedValue([mine, other]),
    });
    let shown: ReviewListFilters | undefined;
    function Host() {
      const [on, setOn] = useState(true);
      const [filters, setFilters] = useState<ReviewListFilters>({
        status: "all",
        projectId: SAMPLE_PROJECT_2.id,
      });
      shown = filters;
      return (
        <>
          <button onClick={() => setOn((v) => !v)}>toggle</button>
          {on ? (
            <ReviewListPage
              ports={ports}
              nav={createMockNav()}
              filterState={[filters, setFilters]}
            />
          ) : null}
        </>
      );
    }
    renderWithI18n(<Host />, { lng: "en" });
    expect(await screen.findByText("Mine")).toBeInTheDocument();
    expect(screen.queryByText("Other")).toBeNull();
    fireEvent.click(screen.getByTestId("review-filter-merged"));
    expect(screen.queryByText("Mine")).toBeNull();

    fireEvent.click(screen.getByText("toggle"));
    fireEvent.click(screen.getByText("toggle"));
    await waitFor(() =>
      expect(shown).toEqual({
        status: "merged",
        projectId: SAMPLE_PROJECT_2.id,
      }),
    );
    fireEvent.click(
      await screen.findByRole("button", { name: "Clear filters" }),
    );
    expect(await screen.findByText("Other")).toBeInTheDocument();
    expect(shown).toEqual({ status: "all", projectId: null });
  });
});
