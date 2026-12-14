import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ReviewDetailPage, type ReviewFilesSlotProps } from "../review-detail";
import type { HostUnavailableReason } from "../types";
import {
  SAMPLE_AGENT,
  SAMPLE_REVIEWER_AGENT,
  createMockNav,
  createMockPorts,
  makeDetail,
  makeThread,
  renderWithI18n,
} from "../__testing__/test-helpers";

const stubRenderFiles = ({ files }: ReviewFilesSlotProps) => (
  <div data-testid="files-stub">files:{files.length}</div>
);

describe("ReviewDetailPage", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("Given pending review with agent reviewer When rendered Then shows reviewing mark, hides number when absent, and renders files stub", async () => {
    const detail = makeDetail({
      number: undefined,
      status: "pending",
      reviewer: SAMPLE_REVIEWER_AGENT,
    });
    const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });

    renderWithI18n(
      <ReviewDetailPage
        id={detail.id}
        ports={ports}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
      />,
    );

    await screen.findByTestId("files-stub");
    expect(screen.getByTestId("review-agent-busy")).toHaveTextContent("审阅中");
    expect(screen.queryByText("#42")).not.toBeInTheDocument();
    expect(screen.getByTestId("files-stub")).toHaveTextContent("files:1");
  });

  it("Given approved review with new commits When rendered Then shows stale approval banner with request-rereview button and disables merge", async () => {
    const detail = makeDetail({
      status: "approved",
      newCommitsCount: 3,
    });
    const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });

    const { unmount } = renderWithI18n(
      <ReviewDetailPage
        id={detail.id}
        ports={ports}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
      />,
      { lng: "zh-CN" },
    );

    await screen.findByTestId("review-stale-approval");
    expect(screen.getByTestId("review-stale-approval")).toHaveTextContent(
      "通过后又有 3 个新提交",
    );
    expect(screen.getByTestId("review-merge")).toBeDisabled();

    fireEvent.click(screen.getByTestId("review-request-rereview"));
    await waitFor(() => {
      expect(ports.ready).toHaveBeenCalledWith(detail.id);
    });
    unmount();

    renderWithI18n(
      <ReviewDetailPage
        id={detail.id}
        ports={ports}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
      />,
      { lng: "en" },
    );
    await screen.findByTestId("review-stale-approval");
    expect(screen.getByTestId("review-stale-approval")).toHaveTextContent(
      "3 new commits since approval",
    );
  });

  it("Given changes status with new commits When user clicks request re-review Then calls ports.ready without double-firing", async () => {
    let resolveReady!: () => void;
    const readyMock = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          resolveReady = resolve;
        }),
    );
    const detail = makeDetail({ status: "changes", newCommitsCount: 2 });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      ready: readyMock,
    });

    renderWithI18n(
      <ReviewDetailPage
        id={detail.id}
        ports={ports}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
      />,
    );

    const btn = await screen.findByTestId("review-request-rereview");
    fireEvent.click(btn);
    fireEvent.click(btn);
    expect(readyMock).toHaveBeenCalledTimes(1);
    resolveReady();
  });

  it.each<[HostUnavailableReason, string, string]>([
    ["offline", "离线，暂时看不到改动", "offline; changes are unavailable"],
    ["outdated", "需要升级", "Upgrade"],
    [
      "hosting",
      "托管仓库暂时无法访问",
      "Hosted repository is temporarily unavailable",
    ],
    ["missing", "找不到该分支或仓库", "Branch or repository not found"],
  ])(
    "Given files port returns hostUnavailable %s When rendered Then shows reason, retries on click, and keeps threads readable & repliable",
    async (reason, zhText, enText) => {
      const filesMock = vi
        .fn()
        .mockResolvedValueOnce({
          ok: false,
          reason,
          host: { kind: "agentred", deviceName: "dev-box", online: false },
        })
        .mockResolvedValueOnce({ ok: true, files: [] });
      const ports = createMockPorts({ files: filesMock });

      const { unmount } = renderWithI18n(
        <ReviewDetailPage
          id="rev-sync-1"
          ports={ports}
          nav={createMockNav()}
          renderFiles={stubRenderFiles}
        />,
        { lng: "zh-CN" },
      );

      const notice = await screen.findByTestId("review-host-unavailable");
      expect(notice).toHaveAttribute("data-reason", reason);
      expect(notice.textContent).toContain(zhText);

      // 宿主不可用时，已有对话串仍可读且可回复。
      expect(screen.getByText("Please handle empty list")).toBeInTheDocument();
      fireEvent.click(screen.getByTestId("thread-reply-open"));
      fireEvent.change(screen.getByTestId("thread-reply-input"), {
        target: { value: "Still repliable offline" },
      });
      fireEvent.click(screen.getByTestId("thread-reply-send"));
      await waitFor(() => {
        expect(ports.reply).toHaveBeenCalledWith(
          "rev-sync-1",
          "th-sync-1",
          "Still repliable offline",
        );
      });

      fireEvent.click(screen.getByTestId("review-host-retry"));
      await screen.findByTestId("files-stub");
      expect(filesMock).toHaveBeenCalledTimes(2);
      unmount();

      const enPorts = createMockPorts({
        files: vi.fn().mockResolvedValue({
          ok: false,
          reason,
          host: { kind: "agentred", deviceName: "dev-box", online: false },
        }),
      });
      renderWithI18n(
        <ReviewDetailPage
          id="rev-sync-1"
          ports={enPorts}
          nav={createMockNav()}
          renderFiles={stubRenderFiles}
        />,
        { lng: "en" },
      );
      const enNotice = await screen.findByTestId("review-host-unavailable");
      expect(enNotice.textContent).toContain(enText);
    },
  );

  it("Given submit popover is open When user types, presses Esc, switches tabs, and data refetches Then typed text survives; outside click does not close; port error preserves text", async () => {
    const submitMock = vi
      .fn()
      .mockRejectedValueOnce(new Error("submit failed"))
      .mockResolvedValueOnce(undefined);
    const detail = makeDetail({
      origin: { kind: "me" },
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      submit: submitMock,
    });

    renderWithI18n(
      <ReviewDetailPage
        id={detail.id}
        ports={ports}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
      />,
    );

    const trigger = await screen.findByTestId("review-submit-open");
    fireEvent.click(trigger);

    const textarea = await screen.findByTestId("review-summary");
    fireEvent.change(textarea, { target: { value: "Need error handling" } });

    // 没有来源会话/agent 时，未选修改人前「需修改」不可点。
    expect(screen.getByTestId("review-request-changes")).toBeDisabled();

    // 点击浮层外部不会关闭浮层。
    fireEvent.pointerDown(document.body);
    expect(screen.getByTestId("submit-form")).toBeInTheDocument();

    // 按 Esc 关闭浮层。
    fireEvent.keyDown(textarea, { key: "Escape" });
    await waitFor(() => {
      expect(screen.queryByTestId("submit-form")).not.toBeInTheDocument();
    });

    // 切到概览再触发订阅重取，再切回文件并打开浮层：内容还在。
    fireEvent.click(screen.getByTestId("review-tab-overview"));
    ports.emit();
    await screen.findByTestId("review-overview");
    fireEvent.click(screen.getByTestId("review-tab-files"));
    fireEvent.click(screen.getByTestId("review-submit-open"));

    expect(await screen.findByTestId("review-summary")).toHaveValue(
      "Need error handling",
    );

    // 点击「通过」触发端口错误：错误就地显示且不丢已输入的文字。
    fireEvent.click(screen.getByTestId("review-approve"));
    await screen.findByText("submit failed");
    expect(screen.getByTestId("review-summary")).toHaveValue(
      "Need error handling",
    );
  });

  it("Given origin session is gone When opening submit form Then requires picking a fixer agent before requesting changes", async () => {
    const detail = makeDetail({
      origin: {
        kind: "session",
        sessionId: "sess-deleted",
        title: "Old session",
        agent: SAMPLE_AGENT,
        gone: true,
      },
      threads: [makeThread({ draft: true })],
    });
    const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });

    renderWithI18n(
      <ReviewDetailPage
        id={detail.id}
        ports={ports}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
      />,
    );

    fireEvent.click(await screen.findByTestId("review-submit-open"));
    expect(await screen.findByTestId("submit-fixer")).toBeInTheDocument();
    expect(screen.getByTestId("review-request-changes")).toBeDisabled();
  });

  it("Given approved review When merge is double-clicked Then ports.merge fires once and conflict refusal shows files", async () => {
    let resolveMerge!: (res: {
      ok: false;
      reason: "conflict";
      detail: string;
      files: string[];
    }) => void;
    const mergeMock = vi.fn(
      () =>
        new Promise<{
          ok: false;
          reason: "conflict";
          detail: string;
          files: string[];
        }>((resolve) => {
          resolveMerge = resolve;
        }),
    );
    const detail = makeDetail({ status: "approved" });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      merge: mergeMock,
    });

    renderWithI18n(
      <ReviewDetailPage
        id={detail.id}
        ports={ports}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
      />,
    );

    const mergeBtn = await screen.findByTestId("review-merge");
    fireEvent.click(mergeBtn);
    fireEvent.click(mergeBtn);
    expect(mergeMock).toHaveBeenCalledTimes(1);

    resolveMerge({
      ok: false,
      reason: "conflict",
      detail: "src/a.ts",
      files: ["src/a.ts", "src/b.ts"],
    });

    const alert = await screen.findByTestId("merge-refused");
    expect(alert).toHaveTextContent("src/a.ts");
  });

  it("Given merged review with upstream failure When rendered Then shows outcome line and upstream retry button", async () => {
    const detail = makeDetail({
      status: "merged",
      timeline: [
        {
          id: "ev-m",
          at: Date.now() - 10_000,
          actor: { kind: "me" },
          kind: "merged",
          method: "squash",
          sha: "deadbeef",
        },
      ],
      upstream: {
        url: "https://example.com/repo.git",
        lastSync: {
          ok: false,
          at: Date.now() - 5_000,
          reason: "token expired",
        },
      },
    });
    const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });

    renderWithI18n(
      <ReviewDetailPage
        id={detail.id}
        ports={ports}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
      />,
    );

    await screen.findByTestId("review-outcome");
    expect(screen.queryByTestId("review-submit-open")).not.toBeInTheDocument();
    expect(screen.getByTestId("upstream-failed")).toHaveTextContent(
      "token expired",
    );

    fireEvent.click(screen.getByTestId("review-upstream-retry"));
    await waitFor(() => {
      expect(ports.retryUpstream).toHaveBeenCalledWith(detail.id);
    });
  });

  it("Given narrow viewport (< 640px) When rendered Then submit bar renders at the bottom", async () => {
    vi.spyOn(window, "matchMedia").mockImplementation((query: string) => ({
      matches: query === "(max-width: 639px)",
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    }));
    const ports = createMockPorts();

    renderWithI18n(
      <ReviewDetailPage
        id="rev-sync-1"
        ports={ports}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
      />,
    );

    const bar = await screen.findByTestId("review-action-bar");
    expect(bar).toHaveAttribute("data-variant", "bottom");
  });

  it("Given overview tab with summary event When reply fails Then shows error without losing typed reply", async () => {
    const detail = makeDetail({
      timeline: [
        {
          id: "ev-sub",
          at: Date.now() - 20_000,
          actor: { kind: "me" },
          kind: "submitted",
          round: 1,
          verdict: "changes",
          count: 1,
          summary: "Overall needs cleanup",
          replies: [],
        },
      ],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      replySummary: vi.fn().mockRejectedValue(new Error("send failed")),
    });

    renderWithI18n(
      <ReviewDetailPage
        id={detail.id}
        ports={ports}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
        initialTab="overview"
      />,
    );

    fireEvent.click(await screen.findByTestId("summary-reply-open"));
    const input = screen.getByTestId("summary-reply-input");
    fireEvent.change(input, { target: { value: "Will clean up" } });
    fireEvent.click(screen.getByTestId("summary-reply-send"));

    await screen.findByText("send failed");
    expect(screen.getByTestId("summary-reply-input")).toHaveValue(
      "Will clean up",
    );
  });

  it("Given closed review When rendered Then hides submit bar and shows closed outcome line", async () => {
    const detail = makeDetail({
      status: "closed",
      timeline: [
        {
          id: "ev-close",
          at: Date.now() - 10_000,
          actor: { kind: "me" },
          kind: "closed",
        },
      ],
    });
    const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });

    const { unmount } = renderWithI18n(
      <ReviewDetailPage
        id={detail.id}
        ports={ports}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
      />,
      { lng: "zh-CN" },
    );

    const outcome = await screen.findByTestId("review-outcome");
    expect(outcome).toHaveTextContent("由 我 关闭");
    expect(screen.queryByTestId("review-submit-open")).not.toBeInTheDocument();
    unmount();

    renderWithI18n(
      <ReviewDetailPage
        id={detail.id}
        ports={ports}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
      />,
      { lng: "en" },
    );
    expect(await screen.findByTestId("review-outcome")).toHaveTextContent(
      "Closed by Me",
    );
  });
});
