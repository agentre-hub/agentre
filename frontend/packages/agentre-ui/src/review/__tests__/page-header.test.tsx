import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { PageHeaderSlotProvider } from "../../ui/page-header-slot";
import { ReviewDetailPage } from "../review-detail";
import { ReviewListPage } from "../review-list";
import type { ReviewDetail, ReviewPorts } from "../types";
import {
  createMockNav,
  createMockPorts,
  makeDetail,
  renderWithI18n,
} from "../__testing__/test-helpers";

/** 手机宿主的页头替身：有返回就是返回键，没有就是菜单键。 */
function Phone({ children }: { children: React.ReactNode }) {
  return (
    <PageHeaderSlotProvider
      render={({ title, onBack, actions }) => (
        <header data-testid="host-header">
          <button type="button" onClick={onBack}>
            {onBack ? "host-back" : "host-menu"}
          </button>
          <h1>{title}</h1>
          {actions}
        </header>
      )}
    >
      {children}
    </PageHeaderSlotProvider>
  );
}

function showDetail(overrides: Partial<ReviewPorts>, nav = createMockNav()) {
  renderWithI18n(
    <Phone>
      <ReviewDetailPage
        id="rev-1"
        ports={createMockPorts(overrides)}
        nav={nav}
      />
    </Phone>,
  );
  return nav;
}

const withDetail = (detail: ReviewDetail) => ({
  get: vi.fn().mockResolvedValue(detail),
});

describe("审阅的页头由宿主画", () => {
  it("Given 手机页头 When 看列表 Then 标题只有页头那一份，左边是菜单，新建在页头里", async () => {
    renderWithI18n(
      <Phone>
        <ReviewListPage ports={createMockPorts()} nav={createMockNav()} />
      </Phone>,
    );
    await screen.findByTestId("review-row");
    expect(screen.getAllByRole("heading", { level: 1 })).toHaveLength(1);
    const header = screen.getByTestId("host-header");
    expect(within(header).getByText("host-menu")).toBeInTheDocument();
    fireEvent.click(within(header).getByRole("button", { name: "新建审阅" }));
    expect(await screen.findByTestId("new-review-create")).toBeInTheDocument();
  });

  it("Given 手机页头 When 看详情 Then 页头写「审阅 #42」，长标题留在正文，返回与更多只有页头那一份", async () => {
    const nav = showDetail(
      withDetail(makeDetail({ number: 42, title: "A very long title" })),
    );
    await screen.findByTestId("review-meta");
    const header = screen.getByTestId("host-header");
    expect(
      screen.getAllByRole("heading", { level: 1 }).map((h) => h.textContent),
    ).toEqual(["审阅 #42"]);
    expect(
      screen.getByRole("heading", { level: 2, name: /A very long title/ }),
    ).toBeInTheDocument();
    expect(screen.queryByTestId("review-back")).toBeNull();
    expect(within(header).getByTestId("review-more")).toBeInTheDocument();
    expect(screen.getAllByTestId("review-more")).toHaveLength(1);
    fireEvent.click(within(header).getByText("host-back"));
    expect(nav.toList).toHaveBeenCalledTimes(1);
  });

  it("Given 网页端没有编号 When 看详情 Then 页头只写「审阅」", async () => {
    showDetail(withDetail(makeDetail({ number: undefined })));
    await screen.findByTestId("review-meta");
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(
      /^审阅$/,
    );
  });

  it("Given 手机页头 When 看详情 Then 页头不在滚动区里", async () => {
    showDetail(withDetail(makeDetail()));
    await screen.findByTestId("review-overview");
    expect(screen.getByTestId("review-overview")).toHaveClass(
      "overflow-y-auto",
    );
    expect(
      screen.getByTestId("host-header").closest('[class*="overflow-"]'),
    ).toBeNull();
  });

  it.each<[string, Partial<ReviewPorts>, boolean]>([
    ["还在加载", { get: () => new Promise<ReviewDetail>(() => {}) }, false],
    ["没取回来", { get: () => Promise.reject(new Error("offline")) }, true],
    [
      "找不到",
      { get: () => Promise.resolve(null as unknown as ReviewDetail) },
      false,
    ],
  ])(
    "Given 详情%s When 停在这一页 Then 仍有名字和返回",
    async (_name, ports, alert) => {
      const nav = showDetail(ports);
      if (alert) await screen.findByRole("alert");
      await waitFor(() =>
        expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(
          /^审阅$/,
        ),
      );
      fireEvent.click(screen.getByText("host-back"));
      expect(nav.toList).toHaveBeenCalledTimes(1);
    },
  );

  it("Given 没有插槽 When 看详情与列表 Then 正文照旧画标题、返回与更多", async () => {
    const { unmount } = renderWithI18n(
      <ReviewDetailPage
        id="rev-1"
        ports={createMockPorts()}
        nav={createMockNav()}
      />,
    );
    expect(await screen.findByTestId("review-back")).toBeInTheDocument();
    expect(screen.getByTestId("review-more")).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(
      "Add local branch review #42",
    );
    unmount();
    renderWithI18n(
      <ReviewListPage ports={createMockPorts()} nav={createMockNav()} />,
    );
    await screen.findByTestId("review-row");
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("审阅");
  });
});
