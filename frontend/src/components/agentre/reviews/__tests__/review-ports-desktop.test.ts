import { beforeEach, describe, expect, it, vi } from "vitest";
import { isQueued, type ThreadMessage } from "@agentre-hub/agentre-ui";

import type { app as appModels } from "../../../../../wailsjs/go/models";

const {
  listReviewsMock,
  getReviewMock,
  reviewFilesMock,
  reviewOpenThreadMock,
  reviewReplyMock,
  reviewCommentMock,
  reviewWithdrawCommentMock,
  reviewLookupConversationsMock,
  reviewAttachmentURLMock,
  reviewAttachmentTextMock,
  reviewAddReviewerMock,
  reviewRemoveReviewerMock,
  reviewResumeWorkMock,
  eventHandlers,
} = vi.hoisted(() => ({
  listReviewsMock: vi.fn(),
  getReviewMock: vi.fn(),
  reviewFilesMock: vi.fn(),
  reviewOpenThreadMock: vi.fn(),
  reviewReplyMock: vi.fn(),
  reviewCommentMock: vi.fn(),
  reviewWithdrawCommentMock: vi.fn(),
  reviewLookupConversationsMock: vi.fn(),
  reviewAttachmentURLMock: vi.fn(),
  reviewAttachmentTextMock: vi.fn(),
  reviewAddReviewerMock: vi.fn(),
  reviewRemoveReviewerMock: vi.fn(),
  reviewResumeWorkMock: vi.fn(),
  eventHandlers: new Map<string, Set<(payload: unknown) => void>>(),
}));

vi.mock("../../../../../wailsjs/runtime/runtime", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  EventsOn: (name: string, cb: (payload: unknown) => void) => {
    const set = eventHandlers.get(name) ?? new Set();
    set.add(cb);
    eventHandlers.set(name, set);
    return () => set.delete(cb);
  },
}));

vi.mock("../../../../../wailsjs/go/app/App", async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>();
  return {
    ...actual,
    ListReviews: listReviewsMock,
    GetReview: getReviewMock,
    ReviewFiles: reviewFilesMock,
    ReviewOpenThread: reviewOpenThreadMock,
    ReviewReply: reviewReplyMock,
    ReviewComment: reviewCommentMock,
    ReviewWithdrawComment: reviewWithdrawCommentMock,
    ReviewLookupConversations: reviewLookupConversationsMock,
    ReviewAttachmentURL: reviewAttachmentURLMock,
    ReviewAttachmentText: reviewAttachmentTextMock,
    ReviewAddReviewer: reviewAddReviewerMock,
    ReviewRemoveReviewer: reviewRemoveReviewerMock,
    ReviewResumeWork: reviewResumeWorkMock,
    ReviewPendingCommits: vi.fn().mockResolvedValue({ count: 0 }),
    ProjectListTree: vi.fn().mockResolvedValue([]),
    LoadOrg: vi.fn().mockResolvedValue({ agents: [] }),
    RemoteDeviceList: vi
      .fn()
      .mockResolvedValue([
        { daemonFingerprint: "sha256:box", name: "build-box", online: true },
      ]),
    IssueList: vi.fn().mockResolvedValue({ issues: [] }),
  };
});

import { useChatStreamsStore } from "@/stores/chat-streams-store";
import { useQueuedMessagesStore } from "@/stores/queued-messages-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionStatusStore } from "@/stores/session-status-store";

import {
  __resetDesktopReviewPortsForTest,
  createDesktopReviewPorts,
  getDesktopReviewPorts,
  isReviewEventRelevant,
  mapDetail,
  mapMergeResult,
  mapSummary,
  readLiveSessions,
  uploadAttachmentChunked,
  type ReviewDetailLike,
  type ReviewMappingContext,
} from "../review-ports-desktop";

function emptyCtx(): ReviewMappingContext {
  return {
    projectsById: new Map([
      [1, { id: "1", name: "Agentre", color: "#3b82f6", icon: "folder" }],
    ]),
    agentsBySyncId: new Map([
      ["ag-1", { kind: "agent", id: "ag-1", name: "Claude", color: "#22c55e" }],
    ]),
    agentsById: new Map([
      [10, { kind: "agent", id: "ag-1", name: "Claude", color: "#22c55e" }],
    ]),
    devicesByFp: new Map([["sha256:box", { name: "build-box", online: true }]]),
    issuesById: new Map([
      [5, { id: "5", number: 5, title: "实现审阅页", stage: "review" }],
    ]),
    conversations: {
      "conv-1": {
        sessionId: 42,
        exists: true,
        agentStatus: "running",
        updatedAt: 1700000000000,
      },
      "conv-gone": {
        sessionId: 0,
        exists: false,
        agentStatus: "",
        updatedAt: 0,
      },
    },
  };
}

describe("review-ports-desktop", () => {
  beforeEach(() => {
    useSessionStatusStore.getState().__reset();
    useChatStreamsStore.setState({ streams: new Map() });
    useQueuedMessagesStore.getState().__reset();
    useSessionMetaStore.getState().__reset();
    getReviewMock.mockReset();
    reviewFilesMock.mockReset();
    reviewOpenThreadMock.mockReset();
    reviewLookupConversationsMock.mockReset();
    reviewAttachmentURLMock.mockReset();
    reviewAttachmentTextMock.mockReset();
  });

  it("Given originConversation is non-empty even when originKind is agent, When mapSummary runs, Then origin.kind is session", () => {
    const s = mapSummary(
      {
        id: 12,
        syncId: "rev-sync-12",
        shortId: "rev-sync-12",
        projectId: 1,
        title: "分支审阅",
        sourceBranch: "feat/x",
        baseBranch: "main",
        hasCode: true,
        originKind: "agent",
        originAgentId: 10,
        originAgentSyncId: "ag-1",
        originConversation: "conv-1",
        originTitle: "实现审阅",
        originDeviceFingerprint: "",
        reviewers: [
          {
            kind: "user",
            agentId: 0,
            agentSyncId: "",
            agentName: "",
            conversation: "",
            deviceFingerprint: "",
            verdict: "",
            verdictRound: 0,
          },
          {
            kind: "agent",
            agentId: 10,
            agentSyncId: "ag-1",
            agentName: "Claude",
            conversation: "conv-rev",
            deviceFingerprint: "",
            verdict: "approve",
            verdictRound: 1,
          },
        ],
        humanVerdict: "",
        humanVerdictRound: 0,
        hostKind: "machine",
        hostDeviceFingerprint: "sha256:box",
        hostPath: "/srv/repo",
        hostIsLocal: false,
        issueId: 5,
        issueSyncId: "iss-5",
        status: "pending",
        round: 1,
        headSha: "abc1234",
        approvedHead: "",
        mergedSha: "",
        mergeMethod: "",
        upstreamState: "",
        upstreamError: "",
        createtime: 1000,
        updatetime: 2000,
        needsMe: true,
        unresolvedCount: 2,
        draftCount: 0,
        unseenCount: 1,
        attachmentCount: 0,
        checklistCount: 0,
      },
      emptyCtx(),
    );

    expect(s.id).toBe("rev-sync-12");
    expect(s.number).toBe(12);
    expect(s.origin.kind).toBe("session");
    if (s.origin.kind === "session") {
      expect(s.origin.sessionId).toBe("42");
      expect(s.origin.conversation).toBe("conv-1");
      expect(s.origin.gone).toBe(false);
    }
    expect(s.host).toEqual({
      kind: "agentred",
      deviceName: "build-box",
      online: true,
    });
    expect(s.reviewerConversations).toEqual({ "ag-1": "conv-rev" });
    expect(s.reviewerVerdicts).toEqual({
      "ag-1": { verdict: "approve", round: 1 },
    });
    expect(s.task).toEqual({
      id: "5",
      number: 5,
      title: "实现审阅页",
      stage: "review",
    });
  });

  it("Given upstream_error uses code: detail, When mapDetail and mapMergeResult run, Then parseUpstreamReason splits code and reason", () => {
    const detail = mapDetail(
      {
        review: {
          id: 1,
          syncId: "rev-1",
          shortId: "rev-1",
          projectId: 1,
          title: "T",
          sourceBranch: "feat/a",
          baseBranch: "main",
          hasCode: true,
          originKind: "session",
          originAgentId: 10,
          originAgentSyncId: "ag-1",
          originConversation: "conv-gone",
          originTitle: "Old",
          originDeviceFingerprint: "",
          reviewers: [],
          humanVerdict: "",
          humanVerdictRound: 0,
          hostKind: "server",
          hostDeviceFingerprint: "",
          hostPath: "",
          hostIsLocal: false,
          issueId: 0,
          issueSyncId: "",
          status: "merged",
          round: 1,
          headSha: "111",
          approvedHead: "111",
          mergedSha: "222",
          mergeMethod: "squash",
          upstreamState: "failed",
          upstreamError: "diverged: remote main has new commits",
          createtime: 1000,
          updatetime: 3000,
          needsMe: false,
          unresolvedCount: 0,
          draftCount: 0,
          unseenCount: 0,
          attachmentCount: 0,
          checklistCount: 0,
        },
        rounds: [
          {
            round: 1,
            at: 1000,
            actorKind: "agent",
            actorAgentId: 10,
            actorAgentSyncId: "ag-1",
            note: "交付说明",
            attachments: [],
            manifestDiff: [],
            checklist: [],
            headSha: "111",
            baseSha: "000",
            commits: [{ sha: "111", subject: "feat: init" }],
          },
        ],
        checklist: [],
        reviewers: [],
        activities: [
          {
            id: 2,
            syncId: "act-2",
            kind: "upstream",
            actorKind: "user",
            actorAgentId: 0,
            actorAgentSyncId: "",
            at: 3000,
            round: 1,
            note: "",
            attachments: [],
            headSha: "",
            baseSha: "",
            commits: [],
            verdict: "",
            commentCount: 0,
            threadSyncIds: [],
            summary: "",
            fixAgentId: 0,
            fixAgentSyncId: "",
            toAgentId: 0,
            toAgentSyncId: "",
            mergeMethod: "",
            mergedSha: "",
            ok: false,
            reason: "auth_failed: token expired",
          },
        ],
        plainComments: [],
        threads: [],
        needsMe: false,
      },
      emptyCtx(),
    );

    expect(detail.origin.kind).toBe("session");
    if (detail.origin.kind === "session") {
      expect(detail.origin.gone).toBe(true);
    }
    expect(detail.upstream?.lastSync).toEqual({
      ok: false,
      at: 3000,
      code: "diverged",
      reason: "remote main has new commits",
    });
    const upEvent = detail.timeline.find((e) => e.kind === "upstream");
    expect(upEvent).toMatchObject({
      kind: "upstream",
      ok: false,
      code: "authFailed",
      reason: "token expired",
    });

    const merged = mapMergeResult({
      ok: true,
      merged: true,
      pushed: true,
      upstreamState: "failed",
      upstreamError: "network: connection reset",
    });
    expect(merged).toEqual({
      ok: true,
      upstream: {
        ok: false,
        code: "network",
        reason: "connection reset",
      },
      delivery: undefined,
    });
  });

  // 规格「对方版本过旧时显示「需要升级 agentred / 桌面端」」：合并被拒的原因要保留「版本过旧」
  it("Given merge refused by an outdated peer, When mapMergeResult runs, Then reason is hostOutdated", () => {
    expect(
      mapMergeResult({
        ok: false,
        errorCode: "host_outdated",
        detail: "agentred protocol outdated",
      }),
    ).toMatchObject({
      ok: false,
      reason: "hostOutdated",
      detail: "agentred protocol outdated",
    });
  });

  it("Given session stores hold running, waiting, queued, and unknown sessions, When readLiveSessions runs, Then it extracts step, ask, and queuedIds without streaming subscriptions", () => {
    useSessionStatusStore.getState().upsert(42, {
      agentStatus: "running",
      needsAttention: false,
    });
    useChatStreamsStore.setState({
      streams: new Map([
        [
          42,
          new Map([
            [
              100,
              {
                name: "stream-42",
                sessionId: 42,
                assistantMessageId: 100,
                streamStartedAt: 1000,
                liveDelta: "",
                liveThinking: "",
                liveBlocks: [
                  {
                    type: "tool_use",
                    toolName: "Bash",
                    toolUseId: "tu-1",
                    toolInput: JSON.stringify({ command: "go test ./..." }),
                  },
                ],
                liveRetry: null,
                liveUsage: null,
                liveContextWindow: 0,
                firstTokenAt: null,
                visibleTokens: 0,
                activeMs: 0,
                clockSuspendedAt: null,
              } as never,
            ],
          ]),
        ],
        [
          43,
          new Map([
            [
              101,
              {
                name: "stream-43",
                sessionId: 43,
                assistantMessageId: 101,
                streamStartedAt: 2000,
                liveDelta: "",
                liveThinking: "",
                liveBlocks: [
                  {
                    type: "tool_approval",
                    toolApproval: {
                      requestId: "req-1",
                      toolKey: "review.merge",
                      toolName: "合并到 main",
                      status: "pending",
                    },
                  },
                ],
                liveRetry: null,
                liveUsage: null,
                liveContextWindow: 0,
                firstTokenAt: null,
                visibleTokens: 0,
                activeMs: 0,
                clockSuspendedAt: null,
              } as never,
            ],
          ]),
        ],
      ]),
    });

    useSessionStatusStore.getState().upsert(43, {
      agentStatus: "running",
      needsAttention: true,
    });

    useSessionStatusStore.getState().upsert(44, {
      agentStatus: "idle",
      needsAttention: false,
    });
    useQueuedMessagesStore.getState().append(44, {
      id: "q-9",
      text: "补充说明",
      cancellable: true,
    });

    const live = readLiveSessions(
      ["conv-run", "conv-wait", "conv-q", "conv-missing"],
      {
        "conv-run": {
          sessionId: 42,
          exists: true,
          agentStatus: "running",
          updatedAt: 1000,
        },
        "conv-wait": {
          sessionId: 43,
          exists: true,
          agentStatus: "running",
          updatedAt: 2000,
        },
        "conv-q": {
          sessionId: 44,
          exists: true,
          agentStatus: "idle",
          updatedAt: 3000,
        },
      },
    );

    expect(live["conv-run"].state).toBe("running");
    expect(live["conv-run"].step).toContain("Bash");
    expect(live["conv-wait"].state).toBe("waiting");
    expect(live["conv-wait"].ask).toContain("合并到 main");
    expect(live["conv-q"].state).toBe("queued");
    expect(live["conv-q"].queuedIds).toEqual(["q-9"]);
    expect(live["conv-missing"].state).toBe("unknown");
  });

  // 「在等你回答」/「正在修改」的「开始了多久」按当前活动算：会话可能是十几小时前建的，
  // 这一轮 / 这次等待却是刚开始的，活动行不能写会话的创建 / 更新时间。
  it("Given a session created hours ago whose current turn or wait just started, When readLiveSessions runs, Then since follows the backend activity start and falls back to the session time only when it is missing", () => {
    const now = Date.UTC(2026, 0, 1, 12, 0, 0);
    const longAgo = now - 13 * 60 * 60 * 1000;

    const live = readLiveSessions(["conv-wait", "conv-run", "conv-stale"], {
      "conv-wait": {
        sessionId: 71,
        exists: true,
        agentStatus: "waiting",
        updatedAt: longAgo,
        pendingAsk: "Which helper name should I use: alpha or beta?",
        activitySince: now - 4000,
      },
      "conv-run": {
        sessionId: 72,
        exists: true,
        agentStatus: "running",
        updatedAt: longAgo,
        latestStep: "Read: README.md",
        activitySince: now - 2000,
      },
      "conv-stale": {
        sessionId: 73,
        exists: true,
        agentStatus: "waiting",
        updatedAt: longAgo,
        pendingAsk: "Approve?",
      },
    });

    expect(live["conv-wait"].state).toBe("waiting");
    expect(live["conv-wait"].since).toBe(now - 4000);
    expect(live["conv-run"].state).toBe("running");
    expect(live["conv-run"].since).toBe(now - 2000);
    // 拿不到活动起点时退回旧口径，界面至少还有可显示的时间。
    expect(live["conv-stale"].since).toBe(longAgo);
  });

  it("Given config:changed or sync:applied kinds, When isReviewEventRelevant checks them, Then unrelated events do not trigger reloads", () => {
    expect(isReviewEventRelevant(["review"])).toBe(true);
    expect(isReviewEventRelevant(["review_comment"])).toBe(true);
    expect(isReviewEventRelevant(["review_mark"])).toBe(true);
    expect(isReviewEventRelevant(["issue"])).toBe(true);
    expect(isReviewEventRelevant(["project"])).toBe(false);
    expect(isReviewEventRelevant(["memory", "agent"])).toBe(false);
    expect(isReviewEventRelevant([])).toBe(false);
  });

  it("Given a file larger than one chunk, When uploadAttachmentChunked runs, Then it streams chunks and aborts on failure", async () => {
    const begin = vi.fn().mockResolvedValue("up-1");
    const append = vi.fn().mockResolvedValue(undefined);
    const finish = vi.fn().mockResolvedValue({
      id: "aaaaaaaaaaaa",
      sha256: "a".repeat(64),
      name: "doc.txt",
      mime: "text/plain",
      size: 10,
      uploaded: true,
      url: "http://127.0.0.1:9999/tok/" + "a".repeat(64),
    });
    const abort = vi.fn().mockResolvedValue(undefined);
    const onProgress = vi.fn();

    const file = new File([new Uint8Array(10)], "doc.txt", {
      type: "text/plain",
    });
    const res = await uploadAttachmentChunked(
      file,
      onProgress,
      { begin, append, finish, abort },
      4,
    );

    expect(begin).toHaveBeenCalledWith("doc.txt", "text/plain");
    expect(append).toHaveBeenCalledTimes(3); // 4 + 4 + 2 bytes
    expect(finish).toHaveBeenCalledWith("up-1");
    expect(abort).not.toHaveBeenCalled();
    expect(onProgress).toHaveBeenLastCalledWith(100);
    expect(res.sha256).toBe("a".repeat(64));

    // 失败时必须调用 abort 清理临时文件。
    append.mockRejectedValueOnce(new Error("too large"));
    await expect(
      uploadAttachmentChunked(
        file,
        undefined,
        { begin, append, finish, abort },
        4,
      ),
    ).rejects.toThrow("too large");
    expect(abort).toHaveBeenCalledWith("up-1");
  });

  // ── Item 1: side mapping original ↔ "base", modified ↔ "source" ──────────
  it("maps thread side between original/undefined and shared base/source in both directions", async () => {
    const detailDto: ReviewDetailLike = {
      review: {
        id: 1,
        syncId: "rev-1",
        shortId: "rev-1",
        projectId: 1,
        title: "T",
        sourceBranch: "feat/a",
        baseBranch: "main",
        hasCode: true,
        originKind: "user",
        originAgentId: 0,
        originAgentSyncId: "",
        originConversation: "",
        originTitle: "",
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
        headSha: "111",
        approvedHead: "",
        mergedSha: "",
        mergeMethod: "",
        upstreamState: "",
        upstreamError: "",
        createtime: 1000,
        updatetime: 1000,
        needsMe: true,
        unresolvedCount: 0,
        draftCount: 0,
        unseenCount: 0,
        attachmentCount: 0,
        checklistCount: 0,
      },
      rounds: [],
      checklist: [],
      reviewers: [],
      activities: [],
      plainComments: [],
      threads: [
        {
          id: 1,
          syncId: "th-base",
          reviewId: 1,
          round: 1,
          anchor: "code",
          path: "a.go",
          attachmentSha256: "",
          side: "base",
          startLine: 5,
          endLine: 6,
          x: 0,
          y: 0,
          itemId: "",
          snippet: "",
          resolved: false,
          draft: false,
          chatReplyConversation: "",
          chatReplyMessage: "",
          chatReplyAgentId: 0,
          chatReplyAgentSyncId: "",
          chatReplyAt: 0,
          createtime: 1000,
          updatetime: 1000,
          comments: [],
        },
        {
          id: 2,
          syncId: "th-src",
          reviewId: 1,
          round: 1,
          anchor: "file_line",
          path: "doc.md",
          attachmentSha256: "a".repeat(64),
          side: "source",
          startLine: 2,
          endLine: 3,
          x: 0,
          y: 0,
          itemId: "",
          snippet: "",
          resolved: false,
          draft: false,
          chatReplyConversation: "",
          chatReplyMessage: "",
          chatReplyAgentId: 0,
          chatReplyAgentSyncId: "",
          chatReplyAt: 0,
          createtime: 1000,
          updatetime: 1000,
          comments: [],
        },
      ],
      needsMe: true,
    };

    const mapped = mapDetail(detailDto, emptyCtx());
    expect(mapped.threads[0].anchor).toMatchObject({
      kind: "codeLine",
      side: "original",
    });
    expect(mapped.threads[1].anchor).toMatchObject({
      kind: "attachmentLine",
      side: undefined,
    });

    reviewOpenThreadMock.mockResolvedValue({});
    const ports = createDesktopReviewPorts();
    await ports.addThread("rev-1", {
      anchor: {
        kind: "codeLine",
        path: "a.go",
        side: "original",
        startLine: 1,
        endLine: 2,
      },
      body: "base comment",
    });
    await ports.addThread("rev-1", {
      anchor: { kind: "codeLine", path: "a.go", startLine: 3, endLine: 4 },
      body: "source comment",
    });
    await ports.addThread("rev-1", {
      anchor: {
        kind: "attachmentLine",
        attachmentId: "__note__",
        name: "__note__",
        side: "original",
        startLine: 1,
        endLine: 1,
      },
      body: "note base",
    });
    expect(reviewOpenThreadMock).toHaveBeenNthCalledWith(
      1,
      expect.objectContaining({ anchor: "code", side: "base" }),
    );
    expect(reviewOpenThreadMock).toHaveBeenNthCalledWith(
      2,
      expect.objectContaining({ anchor: "code", side: "source" }),
    );
    expect(reviewOpenThreadMock).toHaveBeenNthCalledWith(
      3,
      expect.objectContaining({ anchor: "note_line", side: "base" }),
    );
  });

  // ── Item 2 & Item 8: shared in-flight GetReview, no stale cache, parallel loads
  it("shares in-flight GetReview across concurrent get/deliverables/files, refreshes after settle, and loads attachment URLs/texts in parallel", async () => {
    const makeRoundDto = (round: number, note: string): ReviewDetailLike => ({
      review: {
        id: 5,
        syncId: "rev-5",
        shortId: "rev-5",
        projectId: 1,
        title: "T",
        sourceBranch: "feat/x",
        baseBranch: "main",
        hasCode: true,
        originKind: "user",
        originAgentId: 0,
        originAgentSyncId: "",
        originConversation: "",
        originTitle: "",
        originDeviceFingerprint: "",
        reviewers: [],
        humanVerdict: "",
        humanVerdictRound: 0,
        hostKind: "machine",
        hostDeviceFingerprint: "sha256:box",
        hostPath: "/srv/repo",
        hostIsLocal: false,
        issueId: 0,
        issueSyncId: "",
        status: "pending",
        round,
        headSha: "111",
        approvedHead: "",
        mergedSha: "",
        mergeMethod: "",
        upstreamState: "",
        upstreamError: "",
        createtime: 1000,
        updatetime: 1000 * round,
        needsMe: true,
        unresolvedCount: 0,
        draftCount: 0,
        unseenCount: 0,
        attachmentCount: 2,
        checklistCount: 0,
      },
      rounds: [
        {
          round,
          at: 1000 * round,
          actorKind: "user",
          actorAgentId: 0,
          actorAgentSyncId: "",
          note,
          attachments: [
            {
              id: "img1",
              sha256: "1".repeat(64),
              name: "a.png",
              mime: "image/png",
              size: 100,
              uploaded: true,
            },
            {
              id: "doc1",
              sha256: "2".repeat(64),
              name: "b.md",
              mime: "text/markdown",
              size: 50,
              uploaded: true,
            },
          ],
          manifestDiff: [],
          checklist: [],
          headSha: "111",
          baseSha: "000",
          commits: [],
        },
      ],
      checklist: [],
      reviewers: [],
      activities: [],
      plainComments: [],
      threads: [],
      needsMe: true,
    });

    // 延迟两个附件加载以验证并行发起。
    let resolveUrl!: (v: string) => void;
    let resolveText!: (v: string) => void;
    reviewAttachmentURLMock.mockImplementation(
      () => new Promise<string>((r) => (resolveUrl = r)),
    );
    reviewAttachmentTextMock.mockImplementation(
      () => new Promise<string>((r) => (resolveText = r)),
    );

    getReviewMock.mockResolvedValueOnce(makeRoundDto(1, "round 1"));
    reviewFilesMock.mockResolvedValueOnce({
      ok: false,
      files: [],
      commits: [],
      unavailableReason: "offline",
      unavailableDetail: "box offline",
    });

    const ports = createDesktopReviewPorts();
    const pGet = ports.get("rev-5");
    const pDeliv = ports.deliverables!("rev-5", { kind: "all" });
    const pFiles = ports.files("rev-5", { kind: "all" });

    // 等两个附件请求都发出（并行而非串行）。
    await vi.waitFor(() => {
      expect(reviewAttachmentURLMock).toHaveBeenCalledTimes(1);
      expect(reviewAttachmentTextMock).toHaveBeenCalledTimes(1);
    });
    resolveUrl("http://127.0.0.1/a.png");
    resolveText("# Round 1");

    const [, deliv1, filesRes] = await Promise.all([pGet, pDeliv, pFiles]);
    expect(getReviewMock).toHaveBeenCalledTimes(1);
    expect(deliv1.note).toBe("round 1");
    // files() 失败态拿到的 host 来自共享的 detail（build-box），而不是编造的 local。
    expect(filesRes.ok).toBe(false);
    if (!filesRes.ok) {
      expect(filesRes.host).toEqual({
        kind: "agentred",
        deviceName: "build-box",
        online: true,
      });
    }

    // 第一轮 settle 之后再调 deliverables() 必须重新 GetReview，拿到 round 2 新数据。
    reviewAttachmentURLMock.mockResolvedValue("http://127.0.0.1/a2.png");
    reviewAttachmentTextMock.mockResolvedValue("# Round 2");
    getReviewMock.mockResolvedValueOnce(makeRoundDto(2, "round 2"));
    const deliv2 = await ports.deliverables!("rev-5", { kind: "all" });
    expect(getReviewMock).toHaveBeenCalledTimes(2);
    expect(deliv2.note).toBe("round 2");
  });

  // ── Item 3: subscribeLive ignores token deltas and convCache doesn't freeze missing
  it("subscribeLive notifies only on projected state changes (not liveDelta) and retries missing conversations", async () => {
    reviewLookupConversationsMock
      .mockResolvedValueOnce([
        {
          conversation: "conv-new",
          sessionId: 0,
          exists: false,
          agentStatus: "",
          updatedAt: 0,
        },
      ])
      .mockResolvedValueOnce([
        {
          conversation: "conv-new",
          sessionId: 77,
          exists: true,
          agentStatus: "running",
          updatedAt: 5000,
        },
      ]);

    const ports = createDesktopReviewPorts();
    const first = await ports.liveSessions!(["conv-new"]);
    expect(first["conv-new"].state).toBe("unknown");

    // 之前不存在的会话不能被 convCache 冻死：再次查询必须重新查找。
    const second = await ports.liveSessions!(["conv-new"]);
    expect(reviewLookupConversationsMock).toHaveBeenCalledTimes(2);
    expect(second["conv-new"].sessionId).toBe("77");

    // subscribeLive：token delta 不触发回调，状态变化（running → waiting → idle）才触发。
    const cb = vi.fn();
    useSessionStatusStore
      .getState()
      .upsert(77, { agentStatus: "running", needsAttention: false });
    const unsub = ports.subscribeLive!(["conv-new"], cb);

    useChatStreamsStore.setState({
      streams: new Map([
        [
          77,
          new Map([
            [
              1,
              {
                name: "s",
                sessionId: 77,
                assistantMessageId: 1,
                streamStartedAt: 5000,
                liveDelta: "tok1",
                liveThinking: "",
                liveBlocks: [],
                liveRetry: null,
                liveUsage: null,
                liveContextWindow: 0,
                firstTokenAt: null,
                visibleTokens: 0,
                activeMs: 0,
                clockSuspendedAt: null,
              } as never,
            ],
          ]),
        ],
      ]),
    });
    // 只有 liveDelta 变化，投影未变 → 不回调。
    expect(cb).not.toHaveBeenCalled();

    useSessionStatusStore
      .getState()
      .upsert(77, { agentStatus: "running", needsAttention: true });
    expect(cb).toHaveBeenCalledTimes(1);

    useSessionStatusStore
      .getState()
      .upsert(77, { agentStatus: "idle", needsAttention: false });
    expect(cb).toHaveBeenCalledTimes(2);

    unsub();
  });

  // ── Item 6: mapMergeResult unknown code throws Error(detail) ─────────────
  it("maps not_approved to notApproved and throws Error with detail for unknown merge codes", () => {
    expect(
      mapMergeResult({
        ok: false,
        errorCode: "not_approved",
        detail: "must be approved",
      }),
    ).toEqual({
      ok: false,
      reason: "notApproved",
      detail: "must be approved",
      files: undefined,
    });

    expect(() =>
      mapMergeResult({
        ok: false,
        errorCode: "ref_not_found",
        detail: "ref main not found",
      }),
    ).toThrow("ref main not found");

    expect(() =>
      mapMergeResult({
        ok: false,
        errorCode: "upstream_failed",
        detail: "remote rejected",
      }),
    ).toThrow("remote rejected");
  });

  it("Given unsent review text was saved, When a new ports instance is created after a restart, Then it reads the same text back, and null removes it", () => {
    window.localStorage.clear();
    createDesktopReviewPorts().saveInputDraft?.("review:rev-1:submit", {
      form: { text: "写到一半", attachments: [] },
    });
    const reopened = createDesktopReviewPorts();
    expect(reopened.loadInputDraft?.("review:rev-1:submit")).toEqual({
      form: { text: "写到一半", attachments: [] },
    });
    reopened.saveInputDraft?.("review:rev-1:submit", null);
    expect(reopened.loadInputDraft?.("review:rev-1:submit")).toBeUndefined();
  });

  it("Given the agent could not be reached, When a reviewer is invited, Then the reviewer stays added and the failed delivery is returned; When work is resumed, Then the port rejects", async () => {
    const ports = createDesktopReviewPorts();
    reviewAddReviewerMock.mockResolvedValue({
      delivery: { state: "failed", err: "device offline" },
    });
    reviewResumeWorkMock.mockResolvedValue({
      state: "failed",
      err: "session gone",
    });
    await expect(ports.setReviewer("rev-1", "ag-1", true)).resolves.toEqual({
      delivery: { state: "failed", error: "device offline" },
    });
    await expect(ports.resumeWork("rev-1", "ag-1")).rejects.toThrow(
      "session gone",
    );

    reviewAddReviewerMock.mockResolvedValue({ delivery: { state: "queued" } });
    await expect(
      ports.setReviewer("rev-1", "ag-1", true),
    ).resolves.toMatchObject({ delivery: { state: "queued" } });
  });

  it("Given removing the last pending reviewer approves the review, When the approval message to the origin is queued or fails, Then the port tracks it like any other delivery", async () => {
    // 移开最后一个待审者让审阅变为通过时，后端会把「审阅已通过」投递给来源会话（与网页端同一处理）：
    // 排队的要能撤回，失败要让用户知道。
    const ports = createDesktopReviewPorts();
    reviewRemoveReviewerMock.mockResolvedValue({
      delivery: { state: "failed", err: "origin offline" },
    });
    await expect(ports.setReviewer("rev-1", "ag-1", false)).resolves.toEqual({
      delivery: { state: "failed", error: "origin offline" },
    });

    reviewRemoveReviewerMock.mockResolvedValue({
      delivery: {
        state: "queued",
        sessionId: 77,
        queueId: "q-approved",
        text: "审阅已通过",
      },
    });
    await expect(
      ports.setReviewer("rev-1", "ag-1", false),
    ).resolves.toMatchObject({ delivery: { state: "queued" } });
    const queued = useQueuedMessagesStore.getState().queuedBySession.get(77);
    expect(queued?.items.map((it) => it.id)).toContain("q-approved");
  });

  it("Given a Wails binding rejects with a coded string, When a port action fails, Then the port rejects with an Error carrying only the localized message", async () => {
    const ports = createDesktopReviewPorts();
    reviewAddReviewerMock.mockRejectedValue(
      "agentre-code:21003 审阅已关闭，不能再邀请",
    );
    const err = await ports.setReviewer("rev-1", "ag-1", true).then(
      () => null,
      (e: unknown) => e,
    );
    expect(err).toBeInstanceOf(Error);
    expect((err as Error).message).toBe("审阅已关闭，不能再邀请");
    // 业务码那句本身就是事实，接在「什么没成」后面说。
    expect(ports.describeFailure!(err, "没能请它来审阅")?.message).toMatch(
      /^没能请它来审阅(：|: )审阅已关闭，不能再邀请$/,
    );

    reviewAddReviewerMock.mockRejectedValue("plain failure");
    await expect(ports.setReviewer("rev-1", "ag-1", true)).rejects.toThrow(
      "plain failure",
    );
    // 不带码的是机器原话：交回共享包，只说「什么没成」、原文进详情。
    expect(
      ports.describeFailure!(new Error("plain failure"), "没能请它来审阅"),
    ).toBeUndefined();
  });

  it("Given 界面声明把草稿一起发，When 发评论，Then 带给后端；没声明时为 false", async () => {
    const ports = createDesktopReviewPorts();
    reviewCommentMock.mockResolvedValue({});
    expect(ports.commentPublishesDrafts).toBe(true);
    await ports.comment("rev-1", { body: "", publishDrafts: true });
    await ports.comment("rev-1", { body: "只说一句" });
    expect(
      reviewCommentMock.mock.calls.map(
        ([req]) => (req as { publishDrafts: boolean }).publishDrafts,
      ),
    ).toEqual([true, false]);
  });

  it("Given 后端说得出合并会推到哪，When 读详情，Then 带给界面；查不到时不当成「不会推送」", () => {
    const dto = {
      review: { syncId: "r1", hasCode: true, status: "approved" },
    } as unknown as ReviewDetailLike;
    expect(
      mapDetail(dto, { ...emptyCtx(), mergePushTarget: "origin" })
        .mergePushTarget,
    ).toBe("origin");
    expect(mapDetail(dto, emptyCtx()).mergePushTarget).toBeUndefined();
  });

  it("Given a detail request is still in flight, When a review change arrives, Then both subscribers share one new request instead of the outdated one", async () => {
    getReviewMock.mockImplementation(() => new Promise(() => {}));
    const ports = createDesktopReviewPorts();
    void ports.get("rev-5");
    expect(getReviewMock).toHaveBeenCalledTimes(1);

    const offA = ports.subscribe(() => void ports.get("rev-5"));
    const offB = ports.subscribe(
      () => void ports.deliverables!("rev-5", { kind: "all" }),
    );
    for (const cb of [...(eventHandlers.get("config:changed") ?? [])]) {
      cb(["review"]);
    }
    expect(getReviewMock).toHaveBeenCalledTimes(2);
    offA();
    offB();
    expect(eventHandlers.get("config:changed")?.size).toBe(0);
  });

  it("Given the status store does not know the session yet, When live state is read, Then the looked-up status decides and is looked up again next time", async () => {
    const row = (agentStatus: string) => [
      {
        conversation: "conv-cold",
        sessionId: 88,
        exists: true,
        agentStatus,
        updatedAt: 5000,
      },
    ];
    reviewLookupConversationsMock
      .mockResolvedValueOnce(row("running"))
      .mockResolvedValueOnce(row("idle"));
    const ports = createDesktopReviewPorts();
    expect((await ports.liveSessions!(["conv-cold"]))["conv-cold"].state).toBe(
      "running",
    );
    expect((await ports.liveSessions!(["conv-cold"]))["conv-cold"].state).toBe(
      "idle",
    );
  });

  it("Given queued deliveries from reply across multiple sessions, When recorded and then consumed or withdrawn, Then liveSessions and shared isQueued reflect the full lifecycle", async () => {
    useQueuedMessagesStore.getState().__reset();
    reviewLookupConversationsMock.mockResolvedValue([
      {
        conversation: "conv-10",
        sessionId: 10,
        exists: true,
        agentStatus: "running",
        updatedAt: 5000,
      },
      {
        conversation: "conv-20",
        sessionId: 20,
        exists: true,
        agentStatus: "running",
        updatedAt: 5000,
      },
    ]);

    const deliveryA: Omit<appModels.ReviewDeliveryDTO, "convertValues"> = {
      role: "origin",
      state: "queued",
      conversation: "conv-10",
      sessionId: 10,
      agentId: 2,
      agentSyncId: "ag-2",
      deviceFingerprint: "",
      title: "Origin",
      queueId: "q-origin-1",
      text: "审阅 00000001（标题）对话串 [th-1] 有新回复：\n请改这里",
      err: "",
    };
    const deliveryB: Omit<appModels.ReviewDeliveryDTO, "convertValues"> = {
      role: "reviewer",
      state: "queued",
      conversation: "conv-20",
      sessionId: 20,
      agentId: 3,
      agentSyncId: "ag-3",
      deviceFingerprint: "",
      title: "Reviewer",
      queueId: "q-rev-2",
      text: "我 在审阅 00000001（标题）中提到了你",
      err: "",
    };
    reviewReplyMock.mockResolvedValue({
      commentId: 55,
      commentSyncId: "cmt-55",
      delivery: deliveryA,
      deliveries: [deliveryA, deliveryB],
    });

    const ports = createDesktopReviewPorts();
    await ports.reply("rev-1", "th-1", {
      body: "请改这里",
      toAgentIds: ["ag-3"],
    });

    const q10 =
      useQueuedMessagesStore.getState().queuedBySession.get(10)?.items ?? [];
    const q20 =
      useQueuedMessagesStore.getState().queuedBySession.get(20)?.items ?? [];
    expect(q10).toEqual([
      {
        id: "q-origin-1",
        text: deliveryA.text,
        cancellable: true,
        pending: false,
      },
    ]);
    expect(q20).toEqual([
      {
        id: "q-rev-2",
        text: deliveryB.text,
        cancellable: true,
        pending: false,
      },
    ]);

    const live1 = await ports.liveSessions!(["conv-10", "conv-20"]);
    expect(live1["conv-10"].queuedIds).toContain("q-origin-1");
    expect(live1["conv-20"].queuedIds).toContain("q-rev-2");

    const msg: ThreadMessage = {
      id: "cmt-55",
      author: { kind: "me" },
      body: "请改这里",
      at: 5000,
      deliveredConversation: "conv-10",
      deliveredQueueId: "q-origin-1",
    };
    expect(isQueued(msg, live1)).toBe(true);

    // 模拟 steer_consumed 移除 q-origin-1 → isQueued 变 false
    useQueuedMessagesStore.getState().consume(10, ["q-origin-1"]);
    const live2 = await ports.liveSessions!(["conv-10", "conv-20"]);
    expect(isQueued(msg, live2)).toBe(false);

    // withdraw 成功后把对应 queueId 从 store 移除
    getReviewMock.mockResolvedValue({
      review: {
        id: 1,
        syncId: "rev-1",
        shortId: "00000001",
        projectId: 1,
        title: "标题",
        sourceBranch: "feat/a",
        baseBranch: "main",
        hasCode: true,
        originKind: "session",
        originAgentId: 2,
        originAgentSyncId: "ag-2",
        originConversation: "conv-10",
        originTitle: "标题",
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
        headSha: "abc",
        approvedHead: "",
        mergedSha: "",
        mergeMethod: "",
        upstreamState: "",
        upstreamError: "",
        createtime: 1000,
        updatetime: 1000,
        needsMe: false,
        unresolvedCount: 0,
        draftCount: 0,
        unseenCount: 0,
        attachmentCount: 0,
        checklistCount: 0,
      },
      rounds: [],
      checklist: [],
      reviewers: [],
      activities: [],
      plainComments: [
        {
          id: 56,
          syncId: "cmt-56",
          reviewId: 1,
          threadId: 0,
          threadSyncId: "",
          actorKind: "user",
          actorAgentId: 0,
          actorAgentSyncId: "",
          body: "撤回测试",
          attachments: [],
          toAgentSyncIds: [],
          deliveredConversation: "conv-20",
          deliveredQueueId: "q-rev-2",
          createtime: 5000,
        },
      ],
      threads: [],
      needsMe: false,
    });
    reviewWithdrawCommentMock.mockResolvedValue(undefined);
    await ports.get("rev-1");
    await ports.withdraw("rev-1", "cmt-56");
    expect(
      useQueuedMessagesStore.getState().queuedBySession.get(20)?.items ?? [],
    ).toEqual([]);
  });

  it("Given three subscribers on one shared ports instance, When a review change event arrives, Then ListReviews is called only once", async () => {
    __resetDesktopReviewPortsForTest();
    listReviewsMock.mockClear();
    listReviewsMock.mockImplementation(
      () =>
        new Promise((resolve) =>
          setTimeout(
            () => resolve({ items: [], statusCounts: {}, needsMeCount: 0 }),
            10,
          ),
        ),
    );

    const a = getDesktopReviewPorts();
    const b = getDesktopReviewPorts();
    expect(a).toBe(b);

    const off1 = a.subscribe(() => void a.list());
    const off2 = a.subscribe(() => void a.list());
    const off3 = a.subscribe(() => void a.list());

    for (const cb of [...(eventHandlers.get("config:changed") ?? [])]) {
      cb(["review"]);
    }
    expect(listReviewsMock).toHaveBeenCalledTimes(1);

    off1();
    off2();
    off3();
    expect(eventHandlers.get("config:changed")?.size).toBe(0);
  });

  it("preserves thread anchor name when two attachments share the same sha256, numbers pins per file, and exposes prevId in deliverables()", async () => {
    const shaSame = "7".repeat(64);
    const shaV1 = "1".repeat(64);
    const shaV2 = "2".repeat(64);
    const dto = {
      review: {
        id: 21,
        syncId: "rev-21",
        projectId: 1,
        projectSyncId: "proj-1",
        title: "Deliverable versions",
        hasCode: false,
        sourceBranch: "",
        baseBranch: "",
        originKind: "user",
        originAgentId: 0,
        originAgentSyncId: "",
        originConversation: "",
        originTitle: "",
        originDeviceFingerprint: "",
        hostKind: "",
        hostDeviceFingerprint: "",
        hostPath: "",
        issueId: 0,
        issueSyncId: "",
        status: "pending",
        round: 2,
        headSha: "",
        approvedHead: "",
        mergedSha: "",
        mergeMethod: "",
        upstreamState: "",
        upstreamError: "",
        createtime: 1000,
        updatetime: 2000,
        needsMe: true,
        unresolvedCount: 2,
        draftCount: 0,
        unseenCount: 0,
        attachmentCount: 3,
        checklistCount: 0,
      },
      rounds: [
        {
          round: 1,
          at: 1000,
          note: "r1",
          attachments: [
            {
              id: shaSame,
              sha256: shaSame,
              name: "alpha.png",
              mime: "image/png",
              size: 100,
              uploaded: true,
            },
            {
              id: shaSame,
              sha256: shaSame,
              name: "beta.png",
              mime: "image/png",
              size: 100,
              uploaded: true,
            },
            {
              id: shaV1,
              sha256: shaV1,
              name: "shot.png",
              mime: "image/png",
              size: 200,
              uploaded: true,
            },
          ],
          manifestDiff: [],
          checklist: [],
          headSha: "",
          baseSha: "",
          commits: [],
        },
        {
          round: 2,
          at: 2000,
          note: "r2",
          attachments: [
            {
              id: shaSame,
              sha256: shaSame,
              name: "alpha.png",
              mime: "image/png",
              size: 100,
              uploaded: true,
            },
            {
              id: shaSame,
              sha256: shaSame,
              name: "beta.png",
              mime: "image/png",
              size: 100,
              uploaded: true,
            },
            {
              id: shaV2,
              sha256: shaV2,
              name: "shot.png",
              mime: "image/png",
              size: 300,
              uploaded: true,
            },
          ],
          manifestDiff: [
            {
              attachment: {
                id: shaSame,
                sha256: shaSame,
                name: "alpha.png",
                mime: "image/png",
                size: 100,
                uploaded: true,
              },
              prev: {
                id: shaSame,
                sha256: shaSame,
                name: "alpha.png",
                mime: "image/png",
                size: 100,
                uploaded: true,
              },
              change: "unchanged",
            },
            {
              attachment: {
                id: shaV2,
                sha256: shaV2,
                name: "shot.png",
                mime: "image/png",
                size: 300,
                uploaded: true,
              },
              prev: {
                id: shaV1,
                sha256: shaV1,
                name: "shot.png",
                mime: "image/png",
                size: 200,
                uploaded: true,
              },
              change: "modified",
            },
          ],
          checklist: [],
          headSha: "",
          baseSha: "",
          commits: [],
        },
      ],
      checklist: [],
      reviewers: [],
      activities: [],
      plainComments: [],
      threads: [
        {
          id: 1,
          syncId: "th-alpha",
          reviewId: 21,
          round: 1,
          anchor: "image",
          path: "alpha.png",
          attachmentSha256: shaSame,
          side: "",
          startLine: 0,
          endLine: 0,
          x: 20,
          y: 30,
          itemId: "",
          snippet: "",
          resolved: false,
          draft: false,
          chatReplyConversation: "",
          chatReplyMessage: "",
          chatReplyAgentId: 0,
          chatReplyAgentSyncId: "",
          chatReplyAt: 0,
          createtime: 1100,
          updatetime: 1100,
          comments: [],
        },
        {
          id: 2,
          syncId: "th-beta",
          reviewId: 21,
          round: 1,
          anchor: "image",
          path: "beta.png",
          attachmentSha256: shaSame,
          side: "",
          startLine: 0,
          endLine: 0,
          x: 50,
          y: 60,
          itemId: "",
          snippet: "",
          resolved: false,
          draft: false,
          chatReplyConversation: "",
          chatReplyMessage: "",
          chatReplyAgentId: 0,
          chatReplyAgentSyncId: "",
          chatReplyAt: 0,
          createtime: 1200,
          updatetime: 1200,
          comments: [],
        },
      ],
      needsMe: true,
    };

    getReviewMock.mockResolvedValueOnce(dto);
    reviewAttachmentURLMock.mockImplementation(
      async (sha: string, name: string) => `http://127.0.0.1/${sha}/${name}`,
    );

    const ports = createDesktopReviewPorts();
    const [detail, deliv] = await Promise.all([
      ports.get("rev-21"),
      ports.deliverables!("rev-21", { kind: "all" }),
    ]);

    const thAlpha = detail.threads.find((t) => t.id === "th-alpha")!;
    const thBeta = detail.threads.find((t) => t.id === "th-beta")!;
    expect(thAlpha.anchor).toMatchObject({
      kind: "imagePin",
      attachmentId: shaSame,
      name: "alpha.png",
      pin: 1,
    });
    expect(thBeta.anchor).toMatchObject({
      kind: "imagePin",
      attachmentId: shaSame,
      name: "beta.png",
      pin: 1,
    });

    const shotItem = deliv.items.find((i) => i.name === "shot.png")!;
    expect(shotItem.id).toBe(shaV2);
    expect(shotItem.prevId).toBe(shaV1);
    expect(shotItem.prevUrl).toBe(`http://127.0.0.1/${shaV1}/shot.png`);

    // 交付说明没有自己的附件：本轮附件只作为各自的卡片出现，不再塞进说明里重复一遍
    // （否则只有附件没有说明时「文件」里也会多出一张空的交付说明卡，概览最新交付卡也会列出没改动的附件）。
    expect(deliv.noteAttachments).toEqual([]);
    expect(detail.descriptionAttachments).toBeUndefined();
  });

  it("forwards snippet in addThread to ReviewOpenThread binding", async () => {
    reviewOpenThreadMock.mockClear();
    reviewOpenThreadMock.mockResolvedValueOnce({ id: 99 });
    const ports = createDesktopReviewPorts();
    await ports.addThread("rev-1", {
      anchor: {
        kind: "codeLine",
        path: "main.go",
        startLine: 10,
        endLine: 12,
      },
      snippet: "line 10\nline 11\nline 12",
      body: "check this",
    });
    expect(reviewOpenThreadMock).toHaveBeenCalledWith(
      expect.objectContaining({
        reviewRef: "rev-1",
        anchor: "code",
        path: "main.go",
        startLine: 10,
        endLine: 12,
        snippet: "line 10\nline 11\nline 12",
        body: "check this",
      }),
    );
  });

  it("Given a review session without an active LiveStream, When the dedicated review:live event arrives, Then subscribeLive fires without review reload and liveSessions reflects waiting and recovery to running", async () => {
    eventHandlers.clear();
    useSessionStatusStore.getState().__reset();
    useChatStreamsStore.setState({ streams: new Map() });
    reviewLookupConversationsMock.mockReset();

    // 初始状态：后端与 session-status-store 都显示 running（模拟后台审阅会话未在 ChatPanel 打开，但 ListChatAgents 曾写入过旧快照）。
    reviewLookupConversationsMock.mockResolvedValue([
      {
        conversation: "conv-rev-live",
        sessionId: 77,
        exists: true,
        agentStatus: "running",
        updatedAt: 5000,
      },
    ]);
    useSessionStatusStore.getState().upsert(77, {
      agentStatus: "running",
      needsAttention: false,
    });

    const ports = createDesktopReviewPorts();
    const initial = await ports.liveSessions!(["conv-rev-live"]);
    expect(initial["conv-rev-live"].state).toBe("running");

    const onReviewChange = vi.fn();
    const onLiveChange = vi.fn();
    const unsubReview = ports.subscribe(onReviewChange);
    const unsubLive = ports.subscribeLive!(["conv-rev-live"], onLiveChange);

    // 后端推 review_live：会话已进入 waiting，应只唤醒 subscribeLive（不触发 subscribe 重拉详情/diff）。
    reviewLookupConversationsMock.mockResolvedValue([
      {
        conversation: "conv-rev-live",
        sessionId: 77,
        exists: true,
        agentStatus: "waiting",
        updatedAt: 6000,
      },
    ]);
    for (const cb of eventHandlers.get("review:live") ?? []) {
      cb(undefined);
    }
    expect(onLiveChange).toHaveBeenCalledTimes(1);
    expect(onReviewChange).not.toHaveBeenCalled();

    const waiting = await ports.liveSessions!(["conv-rev-live"]);
    expect(waiting["conv-rev-live"].state).toBe("waiting");

    // 用户回答后恢复 running，再次推 review_live → 回到 running。
    reviewLookupConversationsMock.mockResolvedValue([
      {
        conversation: "conv-rev-live",
        sessionId: 77,
        exists: true,
        agentStatus: "running",
        updatedAt: 7000,
      },
    ]);
    for (const cb of eventHandlers.get("review:live") ?? []) {
      cb(undefined);
    }
    expect(onLiveChange).toHaveBeenCalledTimes(2);
    expect(onReviewChange).not.toHaveBeenCalled();

    const resumed = await ports.liveSessions!(["conv-rev-live"]);
    expect(resumed["conv-rev-live"].state).toBe("running");

    unsubLive();
    unsubReview();
  });

  it("Given no open LiveStream, When lookup carries pendingAsk or latestStep, Then adapter maps them into ask/step and keeps LiveStream values when a stream is open", async () => {
    eventHandlers.clear();
    useSessionStatusStore.getState().__reset();
    useChatStreamsStore.setState({ streams: new Map() });
    reviewLookupConversationsMock.mockReset();

    // 无 LiveStream 时：waiting 映射 pendingAsk，running 映射 latestStep，idle 两者皆空。
    reviewLookupConversationsMock.mockResolvedValue([
      {
        conversation: "conv-bg-ask",
        sessionId: 81,
        exists: true,
        agentStatus: "waiting",
        updatedAt: 5000,
        pendingAsk: "Pick a color?",
      },
      {
        conversation: "conv-bg-step",
        sessionId: 82,
        exists: true,
        agentStatus: "running",
        updatedAt: 5100,
        latestStep: "Bash: go test ./...",
      },
      {
        conversation: "conv-bg-idle",
        sessionId: 83,
        exists: true,
        agentStatus: "idle",
        updatedAt: 5200,
      },
    ]);

    const ports = createDesktopReviewPorts();
    const bg = await ports.liveSessions!([
      "conv-bg-ask",
      "conv-bg-step",
      "conv-bg-idle",
    ]);
    expect(bg["conv-bg-ask"]).toMatchObject({
      state: "waiting",
      ask: "Pick a color?",
      step: undefined,
    });
    expect(bg["conv-bg-step"]).toMatchObject({
      state: "running",
      step: "Bash: go test ./...",
      ask: undefined,
    });
    expect(bg["conv-bg-idle"]).toMatchObject({
      state: "idle",
      step: undefined,
      ask: undefined,
    });

    // 当该会话有活跃 LiveStream 时，优先保留 LiveStream 推导的 ask / step。
    useChatStreamsStore.setState({
      streams: new Map([
        [
          81,
          new Map([
            [
              1,
              {
                name: "s-81",
                sessionId: 81,
                assistantMessageId: 1,
                streamStartedAt: 6000,
                liveBlocks: [
                  {
                    type: "ask_user_question",
                    askUserQuestion: {
                      requestId: "r-live",
                      answered: false,
                      questions: [{ question: "Live stream question?" }],
                    },
                  },
                ],
                liveDelta: "",
                liveThinking: "",
                liveRetry: null,
                liveUsage: null,
                liveContextWindow: 0,
                firstTokenAt: null,
                visibleTokens: 0,
                activeMs: 0,
                clockSuspendedAt: null,
              } as never,
            ],
          ]),
        ],
        [
          82,
          new Map([
            [
              2,
              {
                name: "s-82",
                sessionId: 82,
                assistantMessageId: 2,
                streamStartedAt: 6100,
                liveBlocks: [{ type: "tool_use", toolName: "Edit" }],
                liveDelta: "",
                liveThinking: "",
                liveRetry: null,
                liveUsage: null,
                liveContextWindow: 0,
                firstTokenAt: null,
                visibleTokens: 0,
                activeMs: 0,
                clockSuspendedAt: null,
              } as never,
            ],
          ]),
        ],
      ]),
    });

    const withStream = await ports.liveSessions!([
      "conv-bg-ask",
      "conv-bg-step",
    ]);
    expect(withStream["conv-bg-ask"].ask).toBe("Live stream question?");
    expect(withStream["conv-bg-step"].step).toBe("Edit");
  });

  it("Given cached running/waiting sessions without open LiveStream, When liveSessions is called again with no review:live signal and no status change, Then ReviewLookupConversations is not called again", async () => {
    eventHandlers.clear();
    useSessionStatusStore.getState().__reset();
    useChatStreamsStore.setState({ streams: new Map() });
    reviewLookupConversationsMock.mockReset();

    reviewLookupConversationsMock.mockResolvedValue([
      {
        conversation: "conv-cached-run",
        sessionId: 91,
        exists: true,
        agentStatus: "running",
        updatedAt: 5000,
        latestStep: "Bash: go test",
      },
      {
        conversation: "conv-cached-wait",
        sessionId: 92,
        exists: true,
        agentStatus: "waiting",
        updatedAt: 5100,
        pendingAsk: "Approve?",
      },
    ]);
    useSessionStatusStore.getState().upsert(91, {
      agentStatus: "running",
      needsAttention: false,
    });
    useSessionStatusStore.getState().upsert(92, {
      agentStatus: "waiting",
      needsAttention: true,
    });

    const ports = createDesktopReviewPorts();
    await ports.liveSessions!(["conv-cached-run", "conv-cached-wait"]);
    expect(reviewLookupConversationsMock).toHaveBeenCalledTimes(1);

    // 无新 review:live 信号且 status 未变 → 不得重复查后端。
    const second = await ports.liveSessions!([
      "conv-cached-run",
      "conv-cached-wait",
    ]);
    expect(reviewLookupConversationsMock).toHaveBeenCalledTimes(1);
    expect(second["conv-cached-run"].step).toBe("Bash: go test");
    expect(second["conv-cached-wait"].ask).toBe("Approve?");

    // status store 真的变化（running → waiting）→ 允许重查一次。
    useSessionStatusStore.getState().upsert(91, {
      agentStatus: "waiting",
      needsAttention: true,
    });
    reviewLookupConversationsMock.mockResolvedValue([
      {
        conversation: "conv-cached-run",
        sessionId: 91,
        exists: true,
        agentStatus: "waiting",
        updatedAt: 5200,
        pendingAsk: "Confirm push?",
      },
    ]);
    const third = await ports.liveSessions!([
      "conv-cached-run",
      "conv-cached-wait",
    ]);
    expect(reviewLookupConversationsMock).toHaveBeenCalledTimes(2);
    expect(third["conv-cached-run"].ask).toBe("Confirm push?");
  });

  it("Given ReviewLookupConversations carries activitySince for a session created hours ago, When liveSessions runs without an open LiveStream, Then since is the current wait start rather than the session time", async () => {
    eventHandlers.clear();
    useSessionStatusStore.getState().__reset();
    useChatStreamsStore.setState({ streams: new Map() });
    reviewLookupConversationsMock.mockReset();

    const now = Date.UTC(2026, 0, 1, 12, 0, 0);
    const longAgo = now - 13 * 60 * 60 * 1000;
    reviewLookupConversationsMock.mockResolvedValue([
      {
        conversation: "conv-activity-since",
        sessionId: 93,
        exists: true,
        agentStatus: "waiting",
        updatedAt: longAgo,
        pendingAsk: "Which helper name should I use: alpha or beta?",
        activitySince: now - 5000,
      },
    ]);

    const ports = createDesktopReviewPorts();
    const live = await ports.liveSessions!(["conv-activity-since"]);

    expect(live["conv-activity-since"].state).toBe("waiting");
    expect(live["conv-activity-since"].since).toBe(now - 5000);
  });

  it("Given an active LiveStream whose AskUserQuestion was skipped or expired and agentStatus is running, When readLiveSessions runs, Then it stays running with no pending ask", () => {
    useSessionStatusStore.getState().__reset();
    useSessionStatusStore.getState().upsert(81, {
      agentStatus: "running",
      needsAttention: false,
      permissionMode: "default",
    });
    useSessionStatusStore.getState().upsert(82, {
      agentStatus: "running",
      needsAttention: false,
      permissionMode: "default",
    });
    useChatStreamsStore.setState({
      streams: new Map([
        [
          81,
          new Map([
            [
              1,
              {
                sessionId: 81,
                messageId: 1,
                streamStartedAt: 2000,
                liveBlocks: [
                  {
                    type: "ask_user_question",
                    askUserQuestion: {
                      requestId: "ask-skip",
                      questions: [{ question: "Skipped question?" }],
                      answered: false,
                      skipped: true,
                    },
                  },
                  { type: "tool_use", toolName: "Read" },
                ],
              } as never,
            ],
          ]),
        ],
        [
          82,
          new Map([
            [
              2,
              {
                sessionId: 82,
                messageId: 2,
                streamStartedAt: 2100,
                liveBlocks: [
                  {
                    type: "ask_user_question",
                    askUserQuestion: {
                      requestId: "ask-exp",
                      questions: [{ question: "Expired question?" }],
                      answered: false,
                      expired: true,
                    },
                  },
                  { type: "tool_use", toolName: "Bash" },
                ],
              } as never,
            ],
          ]),
        ],
      ]),
    });

    const live = readLiveSessions(["conv-skip", "conv-exp"], {
      "conv-skip": {
        sessionId: 81,
        exists: true,
        agentStatus: "running",
        updatedAt: 1000,
      },
      "conv-exp": {
        sessionId: 82,
        exists: true,
        agentStatus: "running",
        updatedAt: 1000,
      },
    });

    expect(live["conv-skip"].state).toBe("running");
    expect(live["conv-skip"].ask).toBeUndefined();
    expect(live["conv-skip"].step).toBe("Read");

    expect(live["conv-exp"].state).toBe("running");
    expect(live["conv-exp"].ask).toBeUndefined();
    expect(live["conv-exp"].step).toBe("Bash");
  });

  it("Given a cached activitySince from an earlier turn and a newer active LiveStream, When readLiveSessions runs, Then since uses the fresher active stream start", () => {
    const now = Date.UTC(2026, 0, 1, 12, 0, 0);
    useSessionStatusStore.getState().__reset();
    useSessionStatusStore.getState().upsert(83, {
      agentStatus: "running",
      needsAttention: false,
      permissionMode: "default",
    });
    useChatStreamsStore.setState({
      streams: new Map([
        [
          83,
          new Map([
            [
              3,
              {
                sessionId: 83,
                messageId: 3,
                streamStartedAt: now - 2000,
                liveBlocks: [{ type: "tool_use", toolName: "Edit" }],
              } as never,
            ],
          ]),
        ],
      ]),
    });

    const live = readLiveSessions(["conv-newer-turn"], {
      "conv-newer-turn": {
        sessionId: 83,
        exists: true,
        agentStatus: "running",
        updatedAt: now - 600_000,
        activitySince: now - 600_000,
      },
    });

    expect(live["conv-newer-turn"].state).toBe("running");
    expect(live["conv-newer-turn"].since).toBe(now - 2000);
  });
});
