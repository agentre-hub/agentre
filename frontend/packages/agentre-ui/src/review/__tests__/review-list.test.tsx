import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { ReviewListPage } from "../review-list";
import {
  SAMPLE_PROJECT_2,
  createMockNav,
  createMockPorts,
  makeSummary,
  renderWithI18n,
} from "../__testing__/test-helpers";

describe("ReviewListPage", () => {
  it("Given reviews exist When rendered in zh-CN and en Then shows summary counts, status filters, and opens detail on click", async () => {
    const r1 = makeSummary({
      id: "rev-1",
      number: 11,
      status: "pending",
      needsMe: true,
    });
    const r2 = makeSummary({
      id: "rev-2",
      number: undefined,
      title: "Web review without number",
      project: SAMPLE_PROJECT_2,
      status: "approved",
      needsMe: false,
      task: undefined,
    });
    const ports = createMockPorts({
      list: vi.fn().mockResolvedValue([r1, r2]),
    });
    const nav = createMockNav();

    const { unmount } = renderWithI18n(
      <ReviewListPage ports={ports} nav={nav} />,
      { lng: "zh-CN" },
    );

    await screen.findByText("Add local branch review");
    expect(screen.getByText("1 个待你处理 · 2 个进行中")).toBeInTheDocument();
    expect(screen.getByText("#11")).toBeInTheDocument();
    // 网页端没有本机编号时不显示 #N。
    expect(screen.queryByText("#rev-2")).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId("review-filter-approved"));
    expect(
      screen.queryByText("Add local branch review"),
    ).not.toBeInTheDocument();
    expect(screen.getByText("Web review without number")).toBeInTheDocument();

    fireEvent.click(screen.getByText("Web review without number"));
    expect(nav.toDetail).toHaveBeenCalledWith("rev-2");
    unmount();

    // 英文文案断言。
    renderWithI18n(<ReviewListPage ports={ports} nav={nav} />, { lng: "en" });
    await screen.findByText("1 need you · 2 open");
    expect(
      screen.getByRole("button", { name: "New review" }),
    ).toBeInTheDocument();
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
});
