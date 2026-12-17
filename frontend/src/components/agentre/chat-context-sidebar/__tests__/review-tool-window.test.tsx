import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import {
  ThemeProvider,
  type ParsedReviewMessage,
} from "@agentre-hub/agentre-ui";

import type { app as appModels } from "../../../../../wailsjs/go/models";

const {
  listReviewsMock,
  getReviewMock,
  reviewFilesMock,
  reviewPendingCommitsMock,
  reviewRequestReviewMock,
  reviewCanRunAgrctlMock,
  reviewLookupConversationsMock,
  reviewSourceOfSessionMock,
  reviewsOfConversationMock,
  workspaceGitChangesMock,
  workspaceGitStateMock,
  eventsHandlers,
} = vi.hoisted(() => ({
  listReviewsMock: vi.fn(),
  getReviewMock: vi.fn(),
  reviewFilesMock: vi.fn(),
  reviewPendingCommitsMock: vi.fn(),
  reviewRequestReviewMock: vi.fn(),
  reviewCanRunAgrctlMock: vi.fn(),
  reviewLookupConversationsMock: vi.fn(),
  reviewSourceOfSessionMock: vi.fn(),
  reviewsOfConversationMock: vi.fn(),
  workspaceGitChangesMock: vi.fn(),
  workspaceGitStateMock: vi.fn(),
  eventsHandlers: new Map<string, Set<(payload: unknown) => void>>(),
}));

vi.mock("@/../wailsjs/go/app/App", async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>();
  return {
    ...actual,
    ListReviews: listReviewsMock,
    GetReview: getReviewMock,
    ReviewFiles: reviewFilesMock,
    ReviewPendingCommits: reviewPendingCommitsMock,
    ReviewRequestReview: reviewRequestReviewMock,
    ReviewSessionCanRunAgrctl: reviewCanRunAgrctlMock,
    ReviewLookupConversations: reviewLookupConversationsMock,
    ReviewSourceOfSession: reviewSourceOfSessionMock,
    ReviewsOfConversation: reviewsOfConversationMock,
    ProjectListTree: vi.fn().mockResolvedValue([]),
    LoadOrg: vi.fn().mockResolvedValue({ agents: [] }),
    RemoteDeviceList: vi.fn().mockResolvedValue([]),
    IssueList: vi.fn().mockResolvedValue({ issues: [] }),
    WorkspaceFsGitChanges: workspaceGitChangesMock,
    WorkspaceFsGitState: workspaceGitStateMock,
    WorkspaceFsWorkRoots: vi.fn().mockResolvedValue([]),
    WorkspaceFsListDir: vi
      .fn()
      .mockResolvedValue({ entries: [], truncated: false }),
    GetAppSetting: vi.fn().mockResolvedValue(""),
    GetSessionRelations: vi.fn().mockResolvedValue({
      issue: null,
      parent: null,
      children: [],
      overlaps: [],
    }),
  };
});

vi.mock("../../../../../wailsjs/go/app/App", async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>();
  return {
    ...actual,
    ListReviews: listReviewsMock,
    GetReview: getReviewMock,
    ReviewFiles: reviewFilesMock,
    ReviewPendingCommits: reviewPendingCommitsMock,
    ReviewRequestReview: reviewRequestReviewMock,
    ReviewSessionCanRunAgrctl: reviewCanRunAgrctlMock,
    ReviewLookupConversations: reviewLookupConversationsMock,
    ReviewSourceOfSession: reviewSourceOfSessionMock,
    ReviewsOfConversation: reviewsOfConversationMock,
    ProjectListTree: vi.fn().mockResolvedValue([]),
    LoadOrg: vi.fn().mockResolvedValue({ agents: [] }),
    RemoteDeviceList: vi.fn().mockResolvedValue([]),
    IssueList: vi.fn().mockResolvedValue({ issues: [] }),
    WorkspaceFsGitChanges: workspaceGitChangesMock,
    WorkspaceFsGitState: workspaceGitStateMock,
    WorkspaceFsWorkRoots: vi.fn().mockResolvedValue([]),
    WorkspaceFsListDir: vi
      .fn()
      .mockResolvedValue({ entries: [], truncated: false }),
    GetAppSetting: vi.fn().mockResolvedValue(""),
    GetSessionRelations: vi.fn().mockResolvedValue({
      issue: null,
      parent: null,
      children: [],
      overlaps: [],
    }),
  };
});

vi.mock("@/../wailsjs/runtime/runtime", async (importOriginal) => {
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
  selectActivePreviewTab,
  useFilePreviewTabsStore,
} from "@/stores/file-preview-tabs-store";
import { useQueuedMessagesStore } from "@/stores/queued-messages-store";
import { useSessionStatusStore } from "@/stores/session-status-store";
import {
  DEFAULT_TOOL_WINDOW_MODES,
  DEFAULT_TOOL_WINDOW_SLOTS,
  TOOL_WINDOW_IDS,
  useToolWindowLayout,
} from "@/stores/tool-window-layout-store";

import { ChatContextToolWindows } from "../index";
import {
  mintReviewFocusNonce,
  resolveReviewMessageTarget,
} from "../review-tool-window";
import { __resetDesktopReviewPortsForTest } from "../../reviews/review-ports-desktop";

function makeSummaryDTO(
  overrides: Partial<Omit<appModels.ReviewSummaryDTO, "convertValues">> = {},
): Omit<appModels.ReviewSummaryDTO, "convertValues"> {
  return {
    id: 1,
    syncId: "rev-sync-00000001",
    shortId: "00000001",
    projectId: 3,
    title: "实现侧边审阅",
    sourceBranch: "feat/side-review",
    baseBranch: "main",
    hasCode: true,
    originKind: "session",
    originAgentId: 2,
    originAgentSyncId: "ag-2",
    originConversation: "conv-10",
    originTitle: "实现侧边审阅",
    originDeviceFingerprint: "",
    reviewers: [],
    humanVerdict: "",
    humanVerdictRound: 0,
    hostKind: "machine",
    hostDeviceFingerprint: "",
    hostPath: "/repo",
    hostIsLocal: true,
    issueId: 0,
    issueSyncId: "",
    status: "pending",
    round: 1,
    headSha: "abc1234",
    approvedHead: "",
    mergedSha: "",
    mergeMethod: "",
    upstreamState: "",
    upstreamError: "",
    needsMe: false,
    unresolvedCount: 0,
    draftCount: 0,
    unseenCount: 0,
    attachmentCount: 0,
    checklistCount: 0,
    createtime: 1700000000000,
    updatetime: 1700000001000,
    ...overrides,
  };
}

function makeDetailDTO(
  summaryOverrides: Partial<
    Omit<appModels.ReviewSummaryDTO, "convertValues">
  > = {},
  extra: Partial<Omit<appModels.ReviewDetailDTO, "convertValues">> = {},
): Omit<appModels.ReviewDetailDTO, "convertValues"> {
  const review = makeSummaryDTO(summaryOverrides);
  return {
    review: review as appModels.ReviewSummaryDTO,
    rounds: [
      {
        round: 1,
        note: "首轮交付",
        attachments: [],
        manifestDiff: [],
        checklist: [],
        headSha: "abc1234",
        baseSha: "base123",
        commits: [],
        at: 1700000000000,
      } as unknown as appModels.ReviewRoundDTO,
    ],
    checklist: [],
    reviewers: [],
    activities: [],
    plainComments: [],
    threads: [],
    needsMe: review.needsMe,
    ...extra,
  };
}

function resetLayout(shownRightTop: "changes" | "review" = "changes") {
  useToolWindowLayout.setState({
    slotOf: { ...DEFAULT_TOOL_WINDOW_SLOTS },
    shown: {
      rightTop: shownRightTop,
      rightBottom: "directory",
      bottomLeft: null,
      bottomRight: null,
    },
    mode: { ...DEFAULT_TOOL_WINDOW_MODES },
    floatRect: {},
    focusSnapshot: null,
    maximized: null,
  });
}

function renderSidebar(
  props: Partial<React.ComponentProps<typeof ChatContextToolWindows>> = {},
) {
  return render(
    <MemoryRouter>
      <ThemeProvider>
        <ChatContextToolWindows
          sessionId={10}
          conversation="conv-10"
          agentName="Coder"
          messages={[]}
          activeMessageId={null}
          onJumpToMessage={vi.fn()}
          cwd="/repo"
          projectId={3}
          {...props}
        >
          <div data-testid="editor-area" />
        </ChatContextToolWindows>
      </ThemeProvider>
    </MemoryRouter>,
  );
}

describe("对话侧边「审阅」工具窗", () => {
  beforeEach(() => {
    localStorage.clear();
    eventsHandlers.clear();
    __resetDesktopReviewPortsForTest();
    useFilePreviewTabsStore.setState({ previewTabsBySession: {} });
    useQueuedMessagesStore.getState().__reset();
    useSessionStatusStore.setState({ statuses: new Map() });
    resetLayout("changes");

    listReviewsMock.mockReset();
    getReviewMock.mockReset();
    reviewFilesMock.mockReset();
    reviewPendingCommitsMock.mockReset();
    reviewRequestReviewMock.mockReset();
    reviewCanRunAgrctlMock.mockReset();
    reviewLookupConversationsMock.mockReset();
    reviewSourceOfSessionMock.mockReset();
    reviewsOfConversationMock.mockReset();
    workspaceGitChangesMock.mockReset();
    workspaceGitStateMock.mockReset();

    listReviewsMock.mockResolvedValue({
      items: [],
      statusCounts: {},
      needsMeCount: 0,
    });
    reviewLookupConversationsMock.mockResolvedValue([]);
    reviewPendingCommitsMock.mockResolvedValue({ count: 0 });
    reviewFilesMock.mockResolvedValue({
      ok: true,
      mergeBase: "base123",
      head: "abc1234",
      baseSha: "base123",
      leftCommit: "base123",
      rightCommit: "abc1234",
      baseUpdated: false,
      files: [],
      commits: [],
      truncated: false,
    });
    reviewCanRunAgrctlMock.mockResolvedValue({
      canRun: true,
      arranging: false,
    });
    workspaceGitChangesMock.mockResolvedValue({
      notARepo: false,
      truncated: false,
      changes: [],
    });
    workspaceGitStateMock.mockResolvedValue({
      notARepo: false,
      branch: "feat/side-review",
      ahead: 0,
      behind: 0,
    });
  });

  it("registers the review tool window in TOOL_WINDOW_IDS and shows alert dot when a conversation review needs me", async () => {
    expect(TOOL_WINDOW_IDS).toContain("review");
    expect(DEFAULT_TOOL_WINDOW_SLOTS.review).toBe("rightTop");

    listReviewsMock.mockResolvedValue({
      items: [makeSummaryDTO({ needsMe: true })],
      statusCounts: { pending: 1 },
      needsMeCount: 1,
    });

    renderSidebar();

    await waitFor(() => {
      const stripBtn = document.querySelector<HTMLElement>(
        '[data-tool-window-button="review"]',
      );
      expect(stripBtn).not.toBeNull();
      expect(
        stripBtn!.querySelector('[data-testid="tool-window-alert-dot"]'),
      ).not.toBeNull();
    });
  });

  it("disables arrange button with reason when session cannot run agrctl", async () => {
    resetLayout("review");
    reviewCanRunAgrctlMock.mockResolvedValue({
      canRun: false,
      reasonCode: "codex_read_only",
      reason: "codex read-only sandbox cannot run agrctl",
    });

    renderSidebar();

    const btn = await screen.findByTestId("side-review-organize");
    await waitFor(() => expect(btn).toBeDisabled());
    expect(screen.getByTestId("side-review-arrange-reason")).toHaveTextContent(
      /Codex|agrctl/i,
    );
  });

  it("reads arranging state from Go on mount and clears on review change event without resetting prematurely on doneTick", async () => {
    resetLayout("review");
    let arrangingFromGo = false;
    reviewCanRunAgrctlMock.mockImplementation(async () => ({
      canRun: true,
      arranging: arrangingFromGo,
    }));
    reviewRequestReviewMock.mockImplementation(async () => {
      arrangingFromGo = true;
      return {
        role: "origin",
        conversation: "conv-10",
        sessionId: 10,
        state: "queued",
        queueId: "q-arrange-1",
        text: "请整理成审阅",
        err: "",
      };
    });

    renderSidebar();

    const btn = await screen.findByTestId("side-review-organize");
    expect(btn).not.toBeDisabled();

    fireEvent.click(btn);
    await waitFor(() =>
      expect(reviewRequestReviewMock).toHaveBeenCalledWith(10, true),
    );
    await waitFor(() =>
      expect(screen.getByTestId("side-review-organize")).toHaveAttribute(
        "data-organizing",
        "true",
      ),
    );
    // 排队中的整理请求也要写入 useQueuedMessagesStore
    expect(
      useQueuedMessagesStore.getState().queuedBySession.get(10)?.items,
    ).toEqual([
      {
        id: "q-arrange-1",
        text: "请整理成审阅",
        cancellable: true,
        pending: false,
      },
    ]);

    // 即使前一个 turn 的 doneTick 递增，只要 Go 侧仍报 arranging=true，就不应过早复原
    act(() => {
      useSessionStatusStore.getState().bumpDone(10, { kind: "done" });
    });
    expect(screen.getByTestId("side-review-organize")).toHaveAttribute(
      "data-organizing",
      "true",
    );

    // Go 侧清掉 pendingArrange 并发出 config:changed(["review"]) 后，按钮恢复可点
    arrangingFromGo = false;
    act(() => {
      for (const cb of [...(eventsHandlers.get("config:changed") ?? [])]) {
        cb(["review"]);
      }
    });
    await waitFor(() =>
      expect(screen.getByTestId("side-review-organize")).not.toHaveAttribute(
        "data-organizing",
        "true",
      ),
    );
  });

  it("shows delivery error inline where the user clicked when RequestReview delivery fails", async () => {
    resetLayout("review");
    reviewRequestReviewMock.mockResolvedValue({
      role: "origin",
      conversation: "conv-10",
      state: "failed",
      err: "daemon offline",
    });

    renderSidebar();

    const btn = await screen.findByTestId("side-review-organize");
    fireEvent.click(btn);

    const err = await screen.findByTestId("side-review-arrange-error");
    expect(err).toHaveTextContent("daemon offline");
    expect(screen.getByTestId("side-review-organize")).not.toHaveAttribute(
      "data-organizing",
      "true",
    );
  });

  it("opens a code file in the editor area as a review diff tab when clicked in the side panel", async () => {
    resetLayout("review");
    const summary = makeSummaryDTO();
    listReviewsMock.mockResolvedValue({
      items: [summary],
      statusCounts: { pending: 1 },
      needsMeCount: 0,
    });
    getReviewMock.mockResolvedValue(makeDetailDTO());
    reviewFilesMock.mockResolvedValue({
      ok: true,
      mergeBase: "base123",
      head: "abc1234",
      baseSha: "base123",
      leftCommit: "base123",
      rightCommit: "abc1234",
      baseUpdated: false,
      files: [
        {
          path: "src/review.ts",
          oldPath: "",
          status: "M",
          added: 12,
          deleted: 3,
          binary: false,
          oldSize: 100,
          newSize: 120,
        },
      ],
      commits: [],
      truncated: false,
    });

    renderSidebar();

    const fileBtn = await screen.findByTestId("side-review-code-file");
    fireEvent.click(fileBtn);

    const activeTab = selectActivePreviewTab(
      useFilePreviewTabsStore.getState(),
      10,
    );
    expect(activeTab).not.toBeNull();
    expect(activeTab?.sourceMode).toBe("review");
    expect(activeTab?.reviewId).toBe("rev-sync-00000001");
    expect(activeTab?.path).toBe("src/review.ts");
  });

  it("opens the side review window instead of navigating away when StartReviewButton finds an open review", async () => {
    resetLayout("changes");
    const onOpenReview = vi.fn();
    reviewSourceOfSessionMock.mockResolvedValue({
      sessionId: 10,
      conversation: "conv-10",
      projectId: 3,
      agentId: 2,
      agentSyncId: "ag-2",
      deviceFingerprint: "",
      cwd: "/repo",
      originTitle: "实现侧边审阅",
      issueId: 0,
      issueSyncId: "",
    });
    reviewsOfConversationMock.mockResolvedValue([
      makeSummaryDTO({ syncId: "rev-sync-open", status: "pending" }),
    ]);

    renderSidebar({ onOpenReview });

    const startBtn = await screen.findByTestId("changes-start-review");
    fireEvent.click(startBtn);

    await waitFor(() => {
      expect(useToolWindowLayout.getState().shown.rightTop).toBe("review");
    });
    expect(onOpenReview).not.toHaveBeenCalled();
  });

  it("resolves a review message click to the side window or editor diff tab at the target", async () => {
    getReviewMock.mockResolvedValue(
      makeDetailDTO(
        { syncId: "rev-sync-9REV0001", originConversation: "conv-10" },
        {
          threads: [
            {
              id: 1,
              syncId: "th-00000099",
              shortId: "00000099",
              round: 1,
              anchor: "code",
              path: "src/foo.ts",
              attachmentSha256: "",
              side: "source",
              startLine: 10,
              endLine: 10,
              x: 0,
              y: 0,
              itemId: "",
              snippet: "",
              authorKind: "user",
              authorAgentId: 0,
              authorAgentSyncId: "",
              draft: false,
              resolved: false,
              resolvedByKind: "",
              resolvedByAgentId: 0,
              resolvedByAgentSyncId: "",
              resolvedAt: 0,
              chatReplyConversation: "",
              chatReplyMessageId: "",
              chatReplyAt: 0,
              createtime: 1700000000000,
              comments: [],
            } as unknown as appModels.ReviewThreadDTO,
          ],
        },
      ),
    );

    const parsed: ParsedReviewMessage = {
      kind: "commentReply",
      reviewShortId: "9REV0001",
      title: "实现侧边审阅",
      threadShortId: "00000099",
      firstLine: "审阅 9REV0001（实现侧边审阅）对话串 [00000099] 有新回复：",
    };

    const resolved = await resolveReviewMessageTarget(parsed, "conv-10");
    expect(resolved).toEqual({
      ok: true,
      target: {
        reviewId: "rev-sync-9REV0001",
        inConversation: true,
        codeFilePath: "src/foo.ts",
        threadId: "th-00000099",
        itemId: undefined,
      },
    });
  });

  it("returns structured error from resolveReviewMessageTarget when GetReview rejects", async () => {
    getReviewMock.mockRejectedValueOnce(
      new Error("agentre-code:21318 审阅或目标条目不存在"),
    );
    const parsed: ParsedReviewMessage = {
      kind: "merged",
      reviewShortId: "DELETED1",
      title: "已删除审阅",
      firstLine: "审阅 DELETED1（已删除审阅）已合并。",
    };
    const res = await resolveReviewMessageTarget(parsed, "conv-10");
    expect(res).toEqual({
      ok: false,
      notFound: true,
      reason: "审阅或目标条目不存在",
    });
  });

  it("switches side review to the second open review when StartReviewButton is clicked after a chat review message focus", async () => {
    resetLayout("changes");
    const rev1 = makeSummaryDTO({
      id: 1,
      syncId: "rev-sync-1",
      title: "第一份审阅",
      sourceBranch: "feat/one",
      updatetime: 1700000002000,
    });
    const rev2 = makeSummaryDTO({
      id: 2,
      syncId: "rev-sync-2",
      title: "第二份审阅",
      sourceBranch: "feat/side-review",
      updatetime: 1700000001000,
    });
    listReviewsMock.mockResolvedValue({
      items: [rev1, rev2],
      statusCounts: { pending: 2 },
      needsMeCount: 0,
    });
    getReviewMock.mockImplementation(async (id: string) =>
      id === "rev-sync-2"
        ? makeDetailDTO({ id: 2, syncId: "rev-sync-2", title: "第二份审阅" })
        : makeDetailDTO({ id: 1, syncId: "rev-sync-1", title: "第一份审阅" }),
    );
    reviewSourceOfSessionMock.mockResolvedValue({
      sessionId: 10,
      conversation: "conv-10",
      projectId: 3,
      agentId: 2,
      agentSyncId: "ag-2",
      deviceFingerprint: "",
      cwd: "/repo",
      originTitle: "实现侧边审阅",
      issueId: 0,
      issueSyncId: "",
    });
    reviewsOfConversationMock.mockResolvedValue([rev1, rev2]);

    // 先经外部对话消息定位到 rev-sync-1（共享序列 nonce）
    const firstNonce = mintReviewFocusNonce();
    renderSidebar({
      reviewFocusTarget: { reviewId: "rev-sync-1", nonce: firstNonce },
    });

    // 再点变更栏「发起审阅」，命中 feat/side-review 上的 rev-sync-2
    const startBtn = await screen.findByTestId("changes-start-review");
    fireEvent.click(startBtn);

    await waitFor(() => {
      expect(screen.getByTestId("review-side-panel")).toHaveAttribute(
        "data-review-id",
        "rev-sync-2",
      );
    });
  });
});
