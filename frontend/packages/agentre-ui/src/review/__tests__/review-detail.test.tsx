import { fireEvent, screen, waitFor } from "@testing-library/react";
import { toast } from "sonner";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ReviewDetailPage, type ReviewFilesSlotProps } from "../review-detail";
import { ThreadCard } from "../thread";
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

  it("Given pending review with running agent reviewer When rendered Then shows work chip, hides number when absent, and renders files stub", async () => {
    const detail = makeDetail({
      number: undefined,
      status: "pending",
      reviewers: [SAMPLE_REVIEWER_AGENT],
      work: [
        {
          agent: SAMPLE_REVIEWER_AGENT,
          role: "review",
          state: "running",
          since: Date.now() - 5_000,
        },
      ],
    });
    const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });

    renderWithI18n(
      <ReviewDetailPage
        id={detail.id}
        ports={ports}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
        initialTab="files"
      />,
    );

    await screen.findByTestId("files-stub");
    expect(screen.getByTestId("review-work-chip")).toHaveTextContent(
      "正在审阅",
    );
    expect(screen.queryByText("#42")).not.toBeInTheDocument();
    expect(screen.getByTestId("files-stub")).toHaveTextContent("files:1");
  });

  it("Given a jump is still looking for its target When another jump starts or the page unmounts Then the earlier lookup stops", async () => {
    const detail = makeDetail({
      reviewers: [SAMPLE_REVIEWER_AGENT],
      work: [
        {
          agent: SAMPLE_REVIEWER_AGENT,
          role: "review",
          state: "running",
          since: Date.now() - 5_000,
        },
      ],
    });
    const { unmount } = renderWithI18n(
      <ReviewDetailPage
        id={detail.id}
        ports={createMockPorts({
          get: vi.fn().mockResolvedValue(detail),
          deliverables: vi.fn().mockResolvedValue({
            note: "",
            noteAttachments: [],
            checklist: [{ id: "ck-jump", title: "Jump", state: "done" }],
            items: [],
          }),
        })}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
      />,
    );
    const row = await screen.findByTestId("conversation-checklist-row");

    vi.useFakeTimers();
    const query = vi.spyOn(document, "querySelector");
    const lookups = () =>
      query.mock.calls.flatMap(
        ([selector]) => /ck-jump|agent-work/.exec(selector) ?? [],
      );
    try {
      fireEvent.click(row);
      vi.advanceTimersByTime(500);
      expect(new Set(lookups())).toEqual(new Set(["ck-jump"]));

      query.mockClear();
      fireEvent.click(screen.getByTestId("review-work-chip"));
      vi.advanceTimersByTime(500);
      expect(new Set(lookups())).toEqual(new Set(["agent-work"]));

      fireEvent.click(screen.getByTestId("review-work-chip"));
      unmount();
      query.mockClear();
      vi.advanceTimersByTime(5_000);
      expect(lookups()).toEqual([]);
    } finally {
      vi.useRealTimers();
    }
  });

  it("Given the files tab is open When a review event arrives and re-reading the review fails Then the files still refresh instead of leaving an unhandled rejection", async () => {
    const detail = makeDetail({ status: "pending" });
    const get = vi.fn().mockResolvedValue(detail);
    const ports = createMockPorts({ get });
    renderWithI18n(
      <ReviewDetailPage
        id={detail.id}
        ports={ports}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
        initialTab="files"
      />,
    );
    await screen.findByTestId("files-stub");
    const filesCalls = vi.mocked(ports.files).mock.calls.length;

    get.mockRejectedValue(new Error("host offline"));
    ports.emit();
    await waitFor(() => {
      expect(vi.mocked(ports.files).mock.calls.length).toBeGreaterThan(
        filesCalls,
      );
    });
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
        initialTab="files"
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
        initialTab="files"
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
        initialTab="files"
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
    [
      "otherDesktop" as HostUnavailableReason,
      "另一台桌面端",
      "another desktop",
    ],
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
          initialTab="files"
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
        expect(ports.reply).toHaveBeenCalledWith("rev-sync-1", "th-sync-1", {
          body: "Still repliable offline",
        });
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
          initialTab="files"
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
        initialTab="files"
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
        initialTab="files"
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
    const detail = makeDetail({ status: "approved", threads: [] });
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
        initialTab="files"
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

  // 规格「对方版本过旧时显示「需要升级 agentred / 桌面端」」：合并被拒同样写明要升级哪台
  it("Given approved review on an outdated machine When merge is refused Then says which host needs upgrading", async () => {
    const detail = makeDetail({
      status: "approved",
      threads: [],
      host: { kind: "agentred", deviceName: "dev-box", online: true },
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      merge: vi.fn().mockResolvedValue({
        ok: false,
        reason: "hostOutdated",
        detail: "agentred protocol outdated",
      }),
    });

    renderWithI18n(
      <ReviewDetailPage
        id={detail.id}
        ports={ports}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
        initialTab="files"
      />,
    );

    fireEvent.click(await screen.findByTestId("review-merge"));
    const alert = await screen.findByTestId("merge-refused");
    expect(alert).toHaveTextContent("需要升级 dev-box 才能合并");
    expect(alert).not.toHaveTextContent("宿主当前不可用");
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
        initialTab="files"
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
        initialTab="files"
      />,
    );

    const bar = await screen.findByTestId("review-action-bar");
    expect(bar).toHaveAttribute("data-variant", "bottom");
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
        initialTab="files"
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
        initialTab="files"
      />,
      { lng: "en" },
    );
    expect(await screen.findByTestId("review-outcome")).toHaveTextContent(
      "Closed by Me",
    );
  });

  it("Given 40-char commit hashes When rendered in range selector, pushed commits, and merged commit Then displays first 8 chars with full hash in title", async () => {
    const round1Head = "0123456789abcdef0123456789abcdef01234567";
    const pushedSha = "abcdef0123456789abcdef0123456789abcdef01";
    const mergedSha = "fedcba9876543210fedcba9876543210fedcba98";
    const detail = makeDetail({
      status: "merged",
      round: 2,
      rounds: [
        {
          n: 1,
          head: round1Head,
          at: Date.now() - 200_000,
          commits: [{ sha: pushedSha, subject: "feat: first" }],
        },
        {
          n: 2,
          head: "1111222233334444555566667777888899990000",
          at: Date.now() - 100_000,
          commits: [],
        },
      ],
      timeline: [
        {
          id: "ev-push",
          at: Date.now() - 200_000,
          actor: SAMPLE_AGENT,
          kind: "pushed",
          round: 1,
          commits: [{ sha: pushedSha, subject: "feat: first" }],
        },
        {
          id: "ev-merge",
          at: Date.now() - 50_000,
          actor: { kind: "me" },
          kind: "merged",
          method: "squash",
          sha: mergedSha,
        },
      ],
    });
    const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });

    renderWithI18n(
      <ReviewDetailPage
        id={detail.id}
        ports={ports}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
        initialTab="files"
      />,
    );

    // 打开范围选择器，检查第 1 轮 hash 截断为 8 位且 title 保留完整 40 位。
    fireEvent.click(await screen.findByTestId("review-range"));
    const roundHash = await screen.findByTitle(round1Head);
    expect(roundHash).toHaveTextContent("01234567");
    expect(roundHash.textContent?.trim()).toBe("01234567");

    // 切到概览，检查 pushed 提交和 merged 提交的 hash。
    fireEvent.click(screen.getByTestId("review-tab-overview"));
    const pushedEl = await screen.findByTitle(pushedSha);
    expect(pushedEl.textContent?.trim()).toBe("abcdef01");
    const mergedEl = screen.getByTitle(mergedSha);
    expect(mergedEl.textContent?.trim()).toBe("fedcba98");
  });

  it("Given user has typed summary, fixer, reply text, and selected range When id prop changes to another review Then resets per-review state", async () => {
    const rev1 = makeDetail({
      id: "rev-1",
      title: "First review",
      round: 2,
      origin: { kind: "me" },
      threads: [makeThread({ id: "th-shared" })],
    });
    const rev2 = makeDetail({
      id: "rev-2",
      title: "Second review",
      round: 2,
      origin: { kind: "me" },
      threads: [makeThread({ id: "th-shared" })],
    });
    const ports = createMockPorts({
      get: vi.fn((id: string) => Promise.resolve(id === "rev-1" ? rev1 : rev2)),
    });
    const renderWithThread = ({
      review,
      threadUi,
      ports: p,
    }: ReviewFilesSlotProps) => (
      <div>
        {review.threads.map((th) => (
          <ThreadCard
            key={th.id}
            thread={th}
            ui={threadUi}
            onReply={(input) => p.reply(review.id, th.id, input)}
            onResolve={(res) => p.resolveThread(review.id, th.id, res)}
          />
        ))}
      </div>
    );

    const { rerender } = renderWithI18n(
      <ReviewDetailPage
        id="rev-1"
        ports={ports}
        nav={createMockNav()}
        renderFiles={renderWithThread}
        initialTab="files"
      />,
    );

    await screen.findByText("First review");
    // 输入回复草稿
    fireEvent.click(await screen.findByTestId("thread-reply-open"));
    fireEvent.change(screen.getByTestId("thread-reply-input"), {
      target: { value: "Reply only for rev-1" },
    });
    // 输入整体意见
    fireEvent.click(screen.getByTestId("review-submit-open"));
    fireEvent.change(await screen.findByTestId("review-summary"), {
      target: { value: "Summary only for rev-1" },
    });
    // 切换范围到 incremental
    fireEvent.click(screen.getByTestId("review-range"));
    fireEvent.click(await screen.findByText(/自上一轮以来/));

    // 切换到另一条审阅
    rerender(
      <ReviewDetailPage
        id="rev-2"
        ports={ports}
        nav={createMockNav()}
        renderFiles={renderWithThread}
        initialTab="files"
      />,
    );

    await screen.findByText("Second review");
    // 回复输入框应回到收起态（无 rev-1 的回复草稿）
    expect(screen.queryByTestId("thread-reply-input")).not.toBeInTheDocument();
    // 范围应回到全部改动
    expect(screen.getByTestId("review-range")).toHaveTextContent("全部改动");
    // 浮层应关闭，重新打开后整体意见为空
    expect(screen.queryByTestId("review-summary")).not.toBeInTheDocument();
    fireEvent.click(screen.getByTestId("review-submit-open"));
    expect(await screen.findByTestId("review-summary")).toHaveValue("");
  });

  it.each<[string, string]>([
    ["pushRejected", "non-fast-forward"],
    ["authFailed", "401 Unauthorized"],
    ["network", "connection reset"],
    ["notApproved", "still pending"],
  ])(
    "Given merge fails with refusal reason %s When merged Then shows refusal message with detail",
    async (reason, detailText) => {
      const detail = makeDetail({ status: "approved", threads: [] });
      const ports = createMockPorts({
        get: vi.fn().mockResolvedValue(detail),
        merge: vi.fn().mockResolvedValue({
          ok: false,
          reason,
          detail: detailText,
        } as never),
      });

      renderWithI18n(
        <ReviewDetailPage
          id={detail.id}
          ports={ports}
          nav={createMockNav()}
          renderFiles={stubRenderFiles}
          initialTab="files"
        />,
      );

      fireEvent.click(await screen.findByTestId("review-merge"));
      const alert = await screen.findByTestId("merge-refused");
      expect(alert).toHaveTextContent(detailText);
      expect(alert.textContent).not.toContain(`review.merge.${reason}`);
    },
  );

  it.each<[string, string | null, string]>([
    ["diverged", "上游已前进，需要手动处理", "non-fast-forward on main"],
    ["authFailed", "令牌失效", "HTTP 403"],
    ["network", "网络错误", "dial tcp timeout"],
    ["rejected", "被上游拒绝", "pre-receive hook declined"],
    ["someUnknownCode", null, "raw server failure"],
  ])(
    "Given merged review with upstream lastSync code %s When rendered Then shows mapped copy with raw reason below or falls back to raw reason",
    async (code, mappedCopy, rawReason) => {
      const detail = makeDetail({
        status: "merged",
        upstream: {
          url: "https://example.com/repo.git",
          lastSync: {
            ok: false,
            at: Date.now() - 5_000,
            code,
            reason: rawReason,
          } as never,
        },
      });
      const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });

      renderWithI18n(
        <ReviewDetailPage
          id={detail.id}
          ports={ports}
          nav={createMockNav()}
          renderFiles={stubRenderFiles}
          initialTab="files"
        />,
      );

      const alert = await screen.findByTestId("upstream-failed");
      expect(alert).toHaveTextContent(rawReason);
      if (mappedCopy) {
        expect(alert).toHaveTextContent(mappedCopy);
      } else {
        expect(alert.textContent).not.toContain("someUnknownCode");
      }
    },
  );

  it("Given submit, ready, and merge return delivery states When invoked Then shows sent, queued, or failed toasts", async () => {
    const successSpy = vi.spyOn(toast, "success").mockImplementation(() => "");
    const infoSpy = vi.spyOn(toast, "info").mockImplementation(() => "");
    const errorSpy = vi.spyOn(toast, "error").mockImplementation(() => "");

    // 1. submit queued & failed
    const submitMock = vi
      .fn()
      .mockResolvedValueOnce({ delivery: { state: "queued" } })
      .mockResolvedValueOnce({
        delivery: { state: "failed", error: "session gone" },
      });
    const pendingDetail = makeDetail({
      status: "pending",
      threads: [makeThread({ draft: true })],
    });
    const ports1 = createMockPorts({
      get: vi.fn().mockResolvedValue(pendingDetail),
      submit: submitMock as never,
    });
    const { unmount } = renderWithI18n(
      <ReviewDetailPage
        id={pendingDetail.id}
        ports={ports1}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
        initialTab="files"
      />,
    );

    fireEvent.click(await screen.findByTestId("review-submit-open"));
    fireEvent.click(await screen.findByTestId("review-request-changes"));
    await waitFor(() => {
      expect(infoSpy).toHaveBeenCalledWith("会话忙，已排队");
    });
    expect(successSpy).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId("review-submit-open"));
    fireEvent.click(await screen.findByTestId("review-request-changes"));
    await waitFor(() => {
      expect(errorSpy).toHaveBeenCalledWith("已保存，但消息没有发到会话", {
        description: expect.objectContaining({
          props: { detail: "session gone" },
        }),
      });
    });
    unmount();

    // 2. ready queued
    infoSpy.mockClear();
    const changesDetail = makeDetail({
      status: "changes",
      newCommitsCount: 1,
    });
    const ports2 = createMockPorts({
      get: vi.fn().mockResolvedValue(changesDetail),
      ready: vi
        .fn()
        .mockResolvedValue({ delivery: { state: "queued" } }) as never,
    });
    const { unmount: unmount2 } = renderWithI18n(
      <ReviewDetailPage
        id={changesDetail.id}
        ports={ports2}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
        initialTab="files"
      />,
    );
    fireEvent.click(await screen.findByTestId("review-request-rereview"));
    await waitFor(() => {
      expect(infoSpy).toHaveBeenCalledWith("会话忙，已排队");
    });
    unmount2();

    // 3. merge failed delivery
    errorSpy.mockClear();
    const approvedDetail = makeDetail({
      status: "approved",
      threads: [],
    });
    const ports3 = createMockPorts({
      get: vi.fn().mockResolvedValue(approvedDetail),
      merge: vi.fn().mockResolvedValue({
        ok: true,
        delivery: { state: "failed", error: "relay timeout" },
      }) as never,
    });
    renderWithI18n(
      <ReviewDetailPage
        id={approvedDetail.id}
        ports={ports3}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
        initialTab="files"
      />,
    );
    fireEvent.click(await screen.findByTestId("review-merge"));
    await waitFor(() => {
      expect(errorSpy).toHaveBeenCalledWith("已保存，但消息没有发到会话", {
        description: expect.objectContaining({
          props: { detail: "relay timeout" },
        }),
      });
    });
  });

  it("Given header close action When review has no drafts and is pending Then closes directly; When it has drafts or is approved Then asks for confirmation first", async () => {
    // Case A: pending, no drafts → closes directly
    const setClosedDirect = vi.fn().mockResolvedValue(undefined);
    const pendingClean = makeDetail({
      status: "pending",
      threads: [makeThread({ draft: false })],
    });
    const { unmount: u1 } = renderWithI18n(
      <ReviewDetailPage
        id={pendingClean.id}
        ports={createMockPorts({
          get: vi.fn().mockResolvedValue(pendingClean),
          setClosed: setClosedDirect,
        })}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
        initialTab="files"
      />,
    );

    const moreBtn1 = await screen.findByRole("button", { name: "更多操作" });
    fireEvent.pointerDown(moreBtn1);
    fireEvent.click(moreBtn1);
    fireEvent.click(await screen.findByTestId("review-close"));
    await waitFor(() => {
      expect(setClosedDirect).toHaveBeenCalledWith(pendingClean.id, true);
    });
    expect(
      screen.queryByTestId("review-close-confirm"),
    ).not.toBeInTheDocument();
    u1();

    // Case B: pending WITH unsent draft → asks for confirmation
    const setClosedDraft = vi.fn().mockResolvedValue(undefined);
    const pendingWithDraft = makeDetail({
      status: "pending",
      threads: [makeThread({ draft: true })],
    });
    const { unmount: u2 } = renderWithI18n(
      <ReviewDetailPage
        id={pendingWithDraft.id}
        ports={createMockPorts({
          get: vi.fn().mockResolvedValue(pendingWithDraft),
          setClosed: setClosedDraft,
        })}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
        initialTab="files"
      />,
    );

    const moreBtn2 = await screen.findByRole("button", { name: "更多操作" });
    fireEvent.pointerDown(moreBtn2);
    fireEvent.click(moreBtn2);
    fireEvent.click(await screen.findByTestId("review-close"));
    expect(setClosedDraft).not.toHaveBeenCalled();
    const confirmBtn2 = await screen.findByTestId("review-close-confirm");
    fireEvent.click(confirmBtn2);
    await waitFor(() => {
      expect(setClosedDraft).toHaveBeenCalledWith(pendingWithDraft.id, true);
    });
    u2();

    // Case C: approved with no drafts → asks for confirmation
    const setClosedApproved = vi.fn().mockResolvedValue(undefined);
    const approvedClean = makeDetail({
      status: "approved",
      threads: [],
    });
    renderWithI18n(
      <ReviewDetailPage
        id={approvedClean.id}
        ports={createMockPorts({
          get: vi.fn().mockResolvedValue(approvedClean),
          setClosed: setClosedApproved,
        })}
        nav={createMockNav()}
        renderFiles={stubRenderFiles}
        initialTab="files"
      />,
    );

    const moreBtn3 = await screen.findByRole("button", { name: "更多操作" });
    fireEvent.pointerDown(moreBtn3);
    fireEvent.click(moreBtn3);
    fireEvent.click(await screen.findByTestId("review-close"));
    expect(setClosedApproved).not.toHaveBeenCalled();
    const confirmBtn3 = await screen.findByTestId("review-close-confirm");
    fireEvent.click(confirmBtn3);
    await waitFor(() => {
      expect(setClosedApproved).toHaveBeenCalledWith(approvedClean.id, true);
    });
  });
});
