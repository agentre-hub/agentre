import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ReviewDetailPage } from "../review-detail";
import type { LiveSessionsMap, ReviewAgent, ReviewDetail } from "../types";
import {
  SAMPLE_AGENT,
  SAMPLE_HOST,
  SAMPLE_PROJECT,
  SAMPLE_REVIEWER_AGENT,
  createMockNav,
  createMockPorts,
  makeDetail,
  makeThread,
  renderWithI18n,
} from "../__testing__/test-helpers";

const AGENT_THIRD: ReviewAgent = {
  kind: "agent",
  id: "agent-sync-3",
  name: "SecAudit",
  color: "agent-4",
};

describe("ReviewOverview (mockup reviews 18/16/12/13/14, work rows, reviewers, news pill, read-only)", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("Review 18: renders latest delivery with checklist, submissions with anchored threads, status box, sidebar, and composer", async () => {
    const detail = makeDetail({
      id: "rev-18",
      number: 18,
      title: "任务：整理 token 刷新并补测试",
      status: "pending",
      round: 1,
      reviewers: [{ kind: "me" }],
      checklist: [
        {
          id: "ck-1",
          title: "用 singleflight 合并并发刷新",
          state: "done",
          draftMark: "approved",
        },
        {
          id: "ck-2",
          title: "补充 32 并发单测",
          state: "partial",
          reason: "差一条超时用例",
        },
      ],
      threads: [
        makeThread({
          id: "th-ck",
          anchor: {
            kind: "checklistItem",
            itemId: "ck-2",
            title: "补充 32 并发单测",
          },
          messages: [
            {
              id: "m-1",
              author: { kind: "me" },
              at: 2000,
              body: "请补超时分支",
            },
          ],
          resolved: false,
        }),
        makeThread({
          id: "th-resolved",
          anchor: {
            kind: "codeLine",
            path: "auth.go",
            startLine: 10,
            endLine: 10,
          },
          messages: [
            { id: "m-2", author: { kind: "me" }, at: 2050, body: "已修复" },
          ],
          resolved: true,
        }),
      ],
      timeline: [
        { id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" },
        {
          id: "e-2",
          at: 2100,
          actor: { kind: "me" },
          kind: "submitted",
          round: 1,
          verdict: "changes",
          count: 2,
          summary: "请补齐单测",
          threadIds: ["th-ck", "th-code"],
        },
      ],
    });

    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      agents: vi
        .fn()
        .mockResolvedValue([SAMPLE_AGENT, SAMPLE_REVIEWER_AGENT, AGENT_THIRD]),
    });

    renderWithI18n(
      <ReviewDetailPage id="rev-18" ports={ports} nav={createMockNav()} />,
    );

    await screen.findByTestId("review-overview");
    expect(screen.getByTestId("conversation-checklist")).toHaveTextContent(
      "完成 1 / 2",
    );
    expect(screen.getByTestId("conversation-checklist")).toHaveTextContent(
      "差一条超时用例",
    );
    expect(screen.getByTestId("opinion-body")).toHaveTextContent("请补齐单测");

    // 已解决的对话串默认折叠，点开后可展开
    const resolvedCard = document.querySelector(
      '[data-testid="conversation-thread"][data-thread-id="th-resolved"]',
    )!;
    const toggle = within(resolvedCard as HTMLElement).getByTestId(
      "conversation-thread-toggle",
    );
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");

    // 状态框显示未解决讨论与完成清单计数
    const box = screen.getByTestId("review-status-box");
    expect(box).toHaveTextContent("1 条讨论未解决");
    expect(box).toHaveTextContent("认可 1 · 要改 0 · 未看 1");

    // 底部输入框常驻
    expect(screen.getByTestId("review-composer")).toBeInTheDocument();
  });

  it("Review 16: no-code deliverable review hides branch/host/merge and shows image pin excerpt", async () => {
    const detail = makeDetail({
      id: "rev-16",
      number: 16,
      title: "重写安装文档",
      code: undefined,
      host: undefined,
      status: "approved",
      round: 1,
      rounds: [
        {
          n: 1,
          at: 1000,
          commits: [],
          updatedFiles: ["install.md", "hero.png"],
        },
      ],
      threads: [
        makeThread({
          id: "th-pin",
          anchor: {
            kind: "imagePin",
            attachmentId: "img-1",
            name: "hero.png",
            x: 40,
            y: 60,
            pin: 1,
          },
          messages: [
            { id: "m-pin", author: { kind: "me" }, at: 2000, body: "字太小" },
          ],
          resolved: false,
        }),
      ],
      timeline: [{ id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" }],
    });

    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: vi.fn().mockResolvedValue({
        note: "安装文档",
        noteAttachments: [],
        checklist: [],
        items: [
          {
            id: "img-1",
            name: "hero.png",
            kind: "image",
            mime: "image/png",
            size: 2048,
            status: "added",
            url: "data:image/png;base64,AAA",
          },
        ],
      }),
    });

    renderWithI18n(
      <ReviewDetailPage id="rev-16" ports={ports} nav={createMockNav()} />,
    );

    await screen.findByTestId("review-overview");
    expect(screen.queryByTestId("review-host")).not.toBeInTheDocument();
    expect(screen.queryByTestId("review-merge")).not.toBeInTheDocument();
    expect(screen.getByTestId("review-meta")).toHaveTextContent(
      "交付了第 1 轮",
    );
    expect(screen.getByTestId("review-status-box")).toHaveTextContent("已通过");
    await waitFor(() => {
      expect(screen.getByTestId("conversation-image-pin")).toHaveTextContent(
        "1",
      );
    });
  });

  // 规格「没有代码时写「交付了第 N 轮」与时间」：时间是这一轮交付的时间，不是审阅最近一次更新
  it("no-code header shows when the latest round was delivered, not the last update", async () => {
    const now = Date.now();
    const detail = makeDetail({
      id: "rev-delivered-at",
      code: undefined,
      host: undefined,
      status: "pending",
      round: 2,
      updatedAt: now,
      rounds: [
        { n: 1, at: now - 5 * 86_400_000, commits: [] },
        { n: 2, at: now - 3 * 86_400_000, commits: [] },
      ],
      timeline: [],
    });
    const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-delivered-at"
        ports={ports}
        nav={createMockNav()}
      />,
    );

    const meta = await screen.findByTestId("review-meta");
    expect(meta).toHaveTextContent("交付了第 2 轮");
    expect(meta).toHaveTextContent("3 天前");
    expect(meta).not.toHaveTextContent("刚刚");
  });

  it("Review 12 / 13 / 14: multi-round, agent reviewer, changes with upstream, and session/task navigation", async () => {
    const nav = createMockNav();
    const detail = makeDetail({
      id: "rev-13",
      number: 13,
      title: "token 过期后自动刷新",
      status: "changes",
      round: 2,
      description: "第 2 轮已修复竞态",
      reviewers: [SAMPLE_REVIEWER_AGENT],
      rounds: [
        {
          n: 1,
          head: "aaa1111",
          at: 1000,
          commits: [{ sha: "aaa1111", subject: "r1" }],
          note: "第 1 轮说明",
        },
        {
          n: 2,
          head: "bbb2222",
          at: 4000,
          commits: [{ sha: "bbb2222", subject: "r2 fix" }],
        },
      ],
      threads: [],
      timeline: [
        { id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" },
        {
          id: "e-2",
          at: 2000,
          actor: SAMPLE_REVIEWER_AGENT,
          kind: "submitted",
          round: 1,
          verdict: "changes",
          count: 1,
          summary: "有竞态",
        },
        {
          id: "e-3",
          at: 4000,
          actor: SAMPLE_AGENT,
          kind: "pushed",
          round: 2,
          commits: [{ sha: "bbb2222", subject: "r2 fix" }],
        },
      ],
    });

    const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });
    renderWithI18n(<ReviewDetailPage id="rev-13" ports={ports} nav={nav} />);

    await screen.findByTestId("review-overview");
    const deliveries = screen.getAllByTestId("conversation-delivery");
    expect(deliveries).toHaveLength(2);
    expect(deliveries[0]).toHaveTextContent("第 1 轮说明");
    expect(deliveries[1]).toHaveTextContent("第 2 轮已修复竞态");
    expect(deliveries[1]).toHaveTextContent("最新一轮");

    fireEvent.click(screen.getByTestId("review-origin-session"));
    expect(nav.openSession).toHaveBeenCalledWith("sess-sync-1", detail.origin);
    fireEvent.click(screen.getByTestId("review-task-chip"));
    expect(nav.openTask).toHaveBeenCalledWith("task-sync-1");
  });

  it("来源会话链接把 origin（含宿主标记的设备）交给宿主导航", async () => {
    const nav = createMockNav();
    const origin = {
      kind: "session" as const,
      sessionId: "sess-remote-1",
      conversation: "conv-remote-1",
      title: "远端会话",
      agent: SAMPLE_AGENT,
      device: "11",
    };
    const detail = makeDetail({ id: "rev-origin-device", origin });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
    });
    renderWithI18n(
      <ReviewDetailPage id="rev-origin-device" ports={ports} nav={nav} />,
    );
    await screen.findByTestId("review-overview");
    fireEvent.click(screen.getByTestId("review-origin-session"));
    expect(nav.openSession).toHaveBeenCalledWith("sess-remote-1", origin);
  });

  it("Activity row states (running / waiting / stopped / queued) trigger stop, resume, answer, and openSession", async () => {
    const nav = createMockNav();
    const detail = makeDetail({
      id: "rev-work",
      status: "changes",
      reviewers: [SAMPLE_REVIEWER_AGENT, AGENT_THIRD],
      reviewerConversations: {
        [SAMPLE_REVIEWER_AGENT.id]: "conv-rev-wait",
      },
      origin: {
        kind: "session",
        sessionId: "sess-fix",
        conversation: "conv-fix",
        title: "Fixing",
        agent: SAMPLE_AGENT,
      },
    });

    const live: LiveSessionsMap = {
      "conv-fix": {
        state: "running",
        since: Date.now() - 10_000,
        step: "go test ./...",
        sessionId: "sess-fix",
        queuedIds: [],
      },
      "conv-rev-wait": {
        state: "waiting",
        since: Date.now() - 5_000,
        ask: "是否允许清空预发 Redis？",
        sessionId: "sess-wait",
        queuedIds: [],
      },
    };

    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      liveSessions: vi.fn().mockResolvedValue(live),
    });

    const { unmount } = renderWithI18n(
      <ReviewDetailPage id="rev-work" ports={ports} nav={nav} />,
    );

    const rows = await screen.findAllByTestId("agent-work");
    expect(rows).toHaveLength(2);

    // running -> stop & openSession
    fireEvent.click(screen.getByTestId("agent-work-stop"));
    expect(ports.stopWork).toHaveBeenCalledWith("rev-work", SAMPLE_AGENT.id);

    // waiting -> ask text & answer opens session
    expect(screen.getByText("是否允许清空预发 Redis？")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("agent-work-answer"));
    expect(nav.openSession).toHaveBeenCalledWith("sess-wait");

    // openSession button on running row
    const sessionBtns = screen.getAllByTestId("agent-work-session");
    fireEvent.click(sessionBtns[0]);
    expect(nav.openSession).toHaveBeenCalledWith("sess-fix");
    unmount();

    // pending + idle reviewer -> stopped -> resume
    const pendingDetail = makeDetail({
      id: "rev-work-pending",
      status: "pending",
      round: 2,
      reviewers: [AGENT_THIRD],
      reviewerConversations: { [AGENT_THIRD.id]: "conv-rev-stop" },
    });
    const pendingPorts = createMockPorts({
      get: vi.fn().mockResolvedValue(pendingDetail),
      liveSessions: vi.fn().mockResolvedValue({
        "conv-rev-stop": {
          state: "idle",
          since: Date.now() - 2_000,
          sessionId: "sess-stop",
          queuedIds: [],
        },
      }),
    });
    renderWithI18n(
      <ReviewDetailPage id="rev-work-pending" ports={pendingPorts} nav={nav} />,
    );
    const resumeBtn = await screen.findByTestId("agent-work-resume");
    fireEvent.click(resumeBtn);
    expect(pendingPorts.resumeWork).toHaveBeenCalledWith(
      "rev-work-pending",
      AGENT_THIRD.id,
    );
  });

  it("Reviewer sidebar: remove pending agent reviewer when > 1 reviewers, and do not show remove when verdict given or only 1 reviewer", async () => {
    const detail = makeDetail({
      id: "rev-rv",
      status: "pending",
      round: 1,
      reviewers: [{ kind: "me" }, SAMPLE_REVIEWER_AGENT, AGENT_THIRD],
      timeline: [
        { id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" },
        {
          id: "e-2",
          at: 2000,
          actor: AGENT_THIRD,
          kind: "submitted",
          round: 1,
          verdict: "approve",
          count: 0,
        },
      ],
    });

    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      agents: vi
        .fn()
        .mockResolvedValue([SAMPLE_AGENT, SAMPLE_REVIEWER_AGENT, AGENT_THIRD]),
    });

    renderWithI18n(
      <ReviewDetailPage id="rev-rv" ports={ports} nav={createMockNav()} />,
    );

    await screen.findByTestId("review-reviewers");
    // SAMPLE_REVIEWER_AGENT has no verdict yet -> removable
    const removeBtn = screen.getByTestId(
      `reviewer-remove-${SAMPLE_REVIEWER_AGENT.id}`,
    );
    fireEvent.click(removeBtn);
    expect(ports.setReviewer).toHaveBeenCalledWith(
      "rev-rv",
      SAMPLE_REVIEWER_AGENT.id,
      false,
    );
    // AGENT_THIRD already gave a verdict -> not removable
    expect(
      screen.queryByTestId(`reviewer-remove-${AGENT_THIRD.id}`),
    ).not.toBeInTheDocument();
  });

  it("News pill appears when scrolled up and incoming update arrives, does not move scroll, and clears on click", async () => {
    let current: ReviewDetail = makeDetail({
      id: "rev-news",
      timeline: [{ id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" }],
      threads: [],
    });

    const ports = createMockPorts({
      get: vi.fn(() => Promise.resolve(current)),
    });

    renderWithI18n(
      <ReviewDetailPage id="rev-news" ports={ports} nav={createMockNav()} />,
    );

    const scroller = await screen.findByTestId("review-overview");
    const statusBox = screen.getByTestId("review-status-box");

    // 模拟用户滚在上方：statusBox 在可视区下方
    vi.spyOn(scroller, "getBoundingClientRect").mockReturnValue({
      top: 0,
      bottom: 400,
      left: 0,
      right: 800,
      width: 800,
      height: 400,
      x: 0,
      y: 0,
      toJSON: () => {},
    });
    vi.spyOn(statusBox, "getBoundingClientRect").mockReturnValue({
      top: 900,
      bottom: 1000,
      left: 0,
      right: 800,
      width: 800,
      height: 100,
      x: 0,
      y: 900,
      toJSON: () => {},
    });
    const scrollIntoViewMock = vi.fn();
    statusBox.scrollIntoView = scrollIntoViewMock;

    // 自己发了一条评论 -> 不弹新动态提示
    current = {
      ...current,
      timeline: [
        ...current.timeline,
        {
          id: "e-me",
          at: 1500,
          actor: { kind: "me" },
          kind: "commented",
          body: "我的评论",
        },
      ],
    };
    ports.emit();
    await screen.findByText("我的评论");
    expect(screen.queryByTestId("review-news")).not.toBeInTheDocument();

    // 对方发了两条动态 -> 弹出「2 条新动态」，不移动滚动
    current = {
      ...current,
      timeline: [
        ...current.timeline,
        {
          id: "e-a1",
          at: 2000,
          actor: SAMPLE_AGENT,
          kind: "commented",
          body: "已补测试",
        },
        {
          id: "e-a2",
          at: 2100,
          actor: SAMPLE_AGENT,
          kind: "commented",
          body: "可以再看下",
        },
      ],
    };
    ports.emit();

    const pill = await screen.findByTestId("review-news");
    expect(pill).toHaveTextContent("2 条新动态");
    expect(scrollIntoViewMock).not.toHaveBeenCalled();

    // 点击提示跳到底部并清除
    fireEvent.click(pill);
    expect(scrollIntoViewMock).toHaveBeenCalled();
    expect(screen.queryByTestId("review-news")).not.toBeInTheDocument();
  });

  it("Withdrawing a queued comment restores both text and attachments back to the overview composer", async () => {
    const att = {
      id: "att-1",
      name: "trace.log",
      size: 512,
      mime: "text/plain",
    };
    const detail = makeDetail({
      id: "rev-q",
      status: "changes",
      threads: [],
      timeline: [
        { id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" },
        {
          id: "c-queued",
          at: 2000,
          actor: { kind: "me" },
          kind: "commented",
          body: "顺便补日志",
          attachments: [att],
          queued: true,
        },
      ],
    });

    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      withdraw: vi.fn().mockResolvedValue({
        body: "顺便补日志",
        attachments: [att],
      }),
    });

    renderWithI18n(
      <ReviewDetailPage id="rev-q" ports={ports} nav={createMockNav()} />,
    );

    await screen.findByTestId("queued-badge");
    fireEvent.click(screen.getByTestId("queued-withdraw"));

    await waitFor(() => {
      expect(ports.withdraw).toHaveBeenCalledWith("rev-q", "c-queued");
    });
    const composer = screen.getByTestId("review-composer");
    expect(within(composer).getByTestId("review-summary")).toHaveValue(
      "顺便补日志",
    );
    expect(within(composer).getByTestId("attachment-chip")).toHaveTextContent(
      "trace.log",
    );
  });

  it("Merged and closed reviews are read-only: no composer, no reviewer actions, threads cannot reply or resolve", async () => {
    for (const status of ["merged", "closed"] as const) {
      const detail = makeDetail({
        id: `rev-${status}`,
        status,
        reviewers: [{ kind: "me" }, SAMPLE_REVIEWER_AGENT],
        host: SAMPLE_HOST,
        project: SAMPLE_PROJECT,
        threads: [
          makeThread({
            id: "th-ro",
            messages: [
              { id: "m-1", author: { kind: "me" }, at: 1500, body: "旧讨论" },
            ],
          }),
        ],
        timeline: [
          { id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" },
          status === "merged"
            ? {
                id: "e-end",
                at: 2000,
                actor: { kind: "me" },
                kind: "merged",
                method: "squash",
                sha: "deadbeef",
              }
            : { id: "e-end", at: 2000, actor: { kind: "me" }, kind: "closed" },
        ],
      });

      const ports = createMockPorts({
        get: vi.fn().mockResolvedValue(detail),
        agents: vi
          .fn()
          .mockResolvedValue([
            SAMPLE_AGENT,
            SAMPLE_REVIEWER_AGENT,
            AGENT_THIRD,
          ]),
      });

      const { unmount } = renderWithI18n(
        <ReviewDetailPage id={detail.id} ports={ports} nav={createMockNav()} />,
      );

      await screen.findByTestId("review-overview");
      expect(screen.queryByTestId("review-composer")).not.toBeInTheDocument();
      // 规格「已合并 / 已关闭」：同一位置（状态框）显示由谁、什么时候合并或关闭。
      const box = screen.getByTestId("review-status-box");
      expect(within(box).getByTestId("review-outcome")).toBeInTheDocument();
      expect(screen.queryByTestId("reviewer-add")).not.toBeInTheDocument();
      expect(
        screen.queryByTestId(`reviewer-remove-${SAMPLE_REVIEWER_AGENT.id}`),
      ).not.toBeInTheDocument();
      expect(screen.queryByTestId("thread-reply-open")).not.toBeInTheDocument();
      expect(screen.queryByTestId("thread-resolve")).not.toBeInTheDocument();
      unmount();
    }
  });

  it("StatusBox pending names everyone without a verdict in this round (zh-CN and en)", async () => {
    const baseTimeline = [
      { id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" as const },
    ];

    // 1) me + Reviewer without verdict
    const detailMeAndAgent = makeDetail({
      id: "rev-wait-1",
      status: "pending",
      round: 1,
      reviewers: [{ kind: "me" }, SAMPLE_REVIEWER_AGENT, AGENT_THIRD],
      reviewerVerdicts: {
        [AGENT_THIRD.id]: { verdict: "approve", round: 1 },
      },
      timeline: baseTimeline,
    });
    const ports1 = createMockPorts({
      get: vi.fn().mockResolvedValue(detailMeAndAgent),
    });
    const r1 = renderWithI18n(
      <ReviewDetailPage id="rev-wait-1" ports={ports1} nav={createMockNav()} />,
      { lng: "zh-CN" },
    );
    expect(await screen.findByTestId("review-status-box")).toHaveTextContent(
      "等你和 Reviewer 审阅",
    );
    r1.unmount();

    const r1En = renderWithI18n(
      <ReviewDetailPage id="rev-wait-1" ports={ports1} nav={createMockNav()} />,
      { lng: "en" },
    );
    expect(await screen.findByTestId("review-status-box")).toHaveTextContent(
      "Waiting for you and Reviewer",
    );
    r1En.unmount();

    // 2) two agents without verdict (me already submitted or not a reviewer)
    const detailTwoAgents = makeDetail({
      id: "rev-wait-2",
      status: "pending",
      round: 1,
      reviewers: [SAMPLE_REVIEWER_AGENT, AGENT_THIRD],
      timeline: baseTimeline,
    });
    const ports2 = createMockPorts({
      get: vi.fn().mockResolvedValue(detailTwoAgents),
    });
    const r2 = renderWithI18n(
      <ReviewDetailPage id="rev-wait-2" ports={ports2} nav={createMockNav()} />,
      { lng: "zh-CN" },
    );
    expect(await screen.findByTestId("review-status-box")).toHaveTextContent(
      "等 Reviewer、SecAudit 审阅",
    );
    r2.unmount();

    const r2En = renderWithI18n(
      <ReviewDetailPage id="rev-wait-2" ports={ports2} nav={createMockNav()} />,
      { lng: "en" },
    );
    expect(await screen.findByTestId("review-status-box")).toHaveTextContent(
      "Waiting for Reviewer and SecAudit",
    );
    r2En.unmount();
  });

  it("setReviewer, stopWork, resumeWork, and withdraw failures show error, prevent double click, and keep row usable", async () => {
    let rejectRemove!: (e: Error) => void;
    let rejectStop!: (e: Error) => void;
    let rejectWithdraw!: (e: Error) => void;

    const detail = makeDetail({
      id: "rev-err",
      status: "changes",
      round: 1,
      reviewers: [{ kind: "me" }, SAMPLE_REVIEWER_AGENT],
      origin: {
        kind: "session",
        sessionId: "sess-fix",
        conversation: "conv-fix",
        title: "Fix",
        agent: SAMPLE_AGENT,
      },
      timeline: [
        { id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" },
        {
          id: "c-q",
          at: 2000,
          actor: { kind: "me" },
          kind: "commented",
          body: "Queued note",
          queued: true,
        },
      ],
    });
    const live: LiveSessionsMap = {
      "conv-fix": {
        state: "running",
        since: Date.now() - 5000,
        step: "testing",
        sessionId: "sess-fix",
        queuedIds: [],
      },
    };

    const setReviewer = vi.fn(
      () =>
        new Promise<void>((_res, rej) => {
          rejectRemove = rej;
        }),
    );
    const stopWork = vi.fn(
      () =>
        new Promise<void>((_res, rej) => {
          rejectStop = rej;
        }),
    );
    const withdraw = vi.fn(
      () =>
        new Promise<string>((_res, rej) => {
          rejectWithdraw = rej;
        }),
    );

    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      liveSessions: vi.fn().mockResolvedValue(live),
      setReviewer,
      stopWork,
      withdraw,
    });

    renderWithI18n(
      <ReviewDetailPage id="rev-err" ports={ports} nav={createMockNav()} />,
    );

    const removeBtn = await screen.findByTestId(
      `reviewer-remove-${SAMPLE_REVIEWER_AGENT.id}`,
    );
    fireEvent.click(removeBtn);
    fireEvent.click(removeBtn); // double click ignored while pending
    expect(setReviewer).toHaveBeenCalledTimes(1);
    expect(removeBtn).toBeDisabled();
    rejectRemove(new Error("remove reviewer failed"));
    expect(
      await screen.findByText("remove reviewer failed"),
    ).toBeInTheDocument();
    expect(removeBtn).not.toBeDisabled();

    const stopBtn = screen.getByTestId("agent-work-stop");
    fireEvent.click(stopBtn);
    fireEvent.click(stopBtn);
    expect(stopWork).toHaveBeenCalledTimes(1);
    expect(stopBtn).toBeDisabled();
    rejectStop(new Error("stop failed"));
    expect(await screen.findByText("stop failed")).toBeInTheDocument();
    expect(stopBtn).not.toBeDisabled();

    const withdrawBtn = screen.getByTestId("queued-withdraw");
    fireEvent.click(withdrawBtn);
    fireEvent.click(withdrawBtn);
    expect(withdraw).toHaveBeenCalledTimes(1);
    expect(withdrawBtn).toBeDisabled();
    rejectWithdraw(new Error("withdraw failed"));
    expect(await screen.findByText("withdraw failed")).toBeInTheDocument();
    expect(withdrawBtn).not.toBeDisabled();
  });

  it("submit and comment send single object with extracted toAgentIds and viewedRound", async () => {
    const detail = makeDetail({
      id: "rev-obj",
      status: "pending",
      round: 2,
      reviewers: [{ kind: "me" }],
      timeline: [{ id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" }],
    });
    const comment = vi.fn().mockResolvedValue(undefined);
    const submit = vi.fn().mockResolvedValue(undefined);
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      agents: vi
        .fn()
        .mockResolvedValue([SAMPLE_AGENT, SAMPLE_REVIEWER_AGENT, AGENT_THIRD]),
      comment,
      submit,
    });

    renderWithI18n(
      <ReviewDetailPage id="rev-obj" ports={ports} nav={createMockNav()} />,
    );

    const composer = await screen.findByTestId("review-composer");
    const textarea = within(composer).getByTestId("review-summary");
    fireEvent.change(textarea, {
      target: { value: "请 @Reviewer 看看，别匹配 foo@SecAudit.com" },
    });
    fireEvent.click(within(composer).getByTestId("review-comment"));

    await waitFor(() => {
      expect(comment).toHaveBeenCalledWith("rev-obj", {
        body: "请 @Reviewer 看看，别匹配 foo@SecAudit.com",
        toAgentIds: [SAMPLE_REVIEWER_AGENT.id],
      });
    });

    fireEvent.change(textarea, { target: { value: "整体不错 @SecAudit" } });
    fireEvent.click(within(composer).getByTestId("review-approve"));

    await waitFor(() => {
      expect(submit).toHaveBeenCalledWith("rev-obj", {
        verdict: "approve",
        summary: "整体不错 @SecAudit",
        toAgentIds: [AGENT_THIRD.id],
        viewedRound: 2,
      });
    });
  });

  it("Given multi-round review with cumulative commits per round When rendered Then header shows latest round commit count and timeline shows only newly pushed commits", async () => {
    const c1 = { sha: "aaaa1111", subject: "add count" };
    const c2 = { sha: "bbbb2222", subject: "doc count" };
    const c3 = { sha: "cccc3333", subject: "fix edge case" };
    const detail = makeDetail({
      id: "rev-commits",
      round: 3,
      rounds: [
        { n: 1, head: c2.sha, at: 1000, commits: [c1, c2], note: "r1" },
        { n: 2, head: c3.sha, at: 2000, commits: [c1, c2, c3], note: "r2" },
        { n: 3, head: c3.sha, at: 3000, commits: [c1, c2, c3], note: "r3" },
      ],
      timeline: [
        { id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" },
        {
          id: "e-2",
          at: 2000,
          actor: SAMPLE_AGENT,
          kind: "pushed",
          round: 2,
          commits: [c1, c2, c3],
        },
        {
          id: "e-3",
          at: 3000,
          actor: SAMPLE_AGENT,
          kind: "pushed",
          round: 3,
          commits: [c1, c2, c3],
        },
      ],
    });
    const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });

    renderWithI18n(
      <ReviewDetailPage id="rev-commits" ports={ports} nav={createMockNav()} />,
    );

    const meta = await screen.findByTestId("review-meta");
    expect(meta).toHaveTextContent("3 个提交");
    expect(meta).not.toHaveTextContent("8 个提交");

    const conv = screen.getByTestId("review-conversation");
    const commitItems = within(conv)
      .getAllByTestId("timeline-item")
      .filter((el) => el.dataset.kind === "commits");
    expect(commitItems).toHaveLength(2);
    expect(commitItems[0]).toHaveTextContent("推送了 2 个提交");
    expect(commitItems[1]).toHaveTextContent("推送了 1 个提交");
    expect(commitItems[1]).toHaveTextContent("fix edge case");
    expect(commitItems[1]).not.toHaveTextContent("add count");
  });

  it("Given a running agent work row When minutes pass Then elapsed time advances from just now using activity start time", async () => {
    vi.useFakeTimers();
    try {
      const startMs = new Date("2026-12-15T10:00:00Z").getTime();
      vi.setSystemTime(startMs);
      const detail = makeDetail({
        id: "rev-tick",
        work: [
          {
            agent: SAMPLE_REVIEWER_AGENT,
            role: "review",
            state: "running",
            since: startMs,
          },
        ],
      });
      const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });

      renderWithI18n(
        <ReviewDetailPage id="rev-tick" ports={ports} nav={createMockNav()} />,
      );

      // Flush initial async port resolution under fake timers.
      await vi.waitFor(() => {
        expect(screen.getByTestId("agent-work")).toBeInTheDocument();
      });
      const row = screen.getByTestId("agent-work");
      expect(row).toHaveTextContent("刚刚");

      await vi.advanceTimersByTimeAsync(120_000);
      expect(row).toHaveTextContent("2 分钟前");
    } finally {
      vi.useRealTimers();
    }
  });

  it("Given round-1 delivery where host provides both descriptionAttachments and updatedFiles When rendered Then lists each attachment only once after checklist", async () => {
    const detail = makeDetail({
      id: "rev-att-once",
      round: 1,
      description: "Initial delivery",
      descriptionAttachments: [
        {
          id: "att-md",
          name: "design-notes.md",
          size: 378,
          mime: "text/markdown",
        },
        { id: "att-csv", name: "sample.csv", size: 66, mime: "text/csv" },
      ],
      checklist: [{ id: "ck-1", title: "Add command", state: "done" }],
      rounds: [
        {
          n: 1,
          head: "aaa1111",
          at: 1000,
          commits: [],
          updatedFiles: ["design-notes.md", "sample.csv"],
        },
      ],
      timeline: [{ id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" }],
    });
    const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-att-once"
        ports={ports}
        nav={createMockNav()}
      />,
    );

    const card = await screen.findByTestId("conversation-delivery");
    expect(within(card).getAllByText("design-notes.md")).toHaveLength(1);
    expect(within(card).getAllByText("sample.csv")).toHaveLength(1);
    expect(
      within(card).queryByTestId("attachment-list"),
    ).not.toBeInTheDocument();
    expect(within(card).getByTestId("conversation-files")).toBeInTheDocument();
  });

  it("Given a code-line thread whose file content is lazy-loaded (metadata only) When overview renders Then the excerpt falls back to the stored snippet, including for @ paths", async () => {
    const detail = makeDetail({
      id: "rev-excerpt-snippet",
      threads: [
        makeThread({
          id: "th-at-path",
          anchor: {
            kind: "codeLine",
            path: "packages/@scope/x.ts",
            startLine: 1,
            endLine: 1,
          },
          snippet: "export const x = 1;",
          messages: [
            { id: "m-at", author: { kind: "me" }, at: 1500, body: "Check" },
          ],
        }),
      ],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      files: vi.fn().mockResolvedValue({
        ok: true,
        files: [{ path: "packages/@scope/x.ts", status: "modified" }],
      }),
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-excerpt-snippet"
        ports={ports}
        nav={createMockNav()}
      />,
    );

    const excerpt = await screen.findByTestId("conversation-excerpt");
    expect(excerpt).toHaveTextContent("export const x = 1;");
  });

  it("Given a thread on lines of the deliverable note When overview renders Then its header names the note, not the internal key", async () => {
    const detail = makeDetail({
      id: "rev-note-thread",
      threads: [
        makeThread({
          id: "th-note",
          anchor: {
            kind: "attachmentLine",
            attachmentId: "__note__",
            name: "__note__",
            startLine: 2,
            endLine: 2,
          },
          snippet: "第二行说明",
          messages: [
            {
              id: "m-note",
              author: SAMPLE_AGENT,
              at: 1500,
              body: "这一行说错了",
            },
          ],
        }),
      ],
      timeline: [
        { id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" },
        {
          id: "e-2",
          at: 2100,
          actor: SAMPLE_REVIEWER_AGENT,
          kind: "submitted",
          round: 1,
          verdict: "changes",
          count: 1,
          summary: "说明要改",
          threadIds: ["th-note"],
        },
      ],
    });
    const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-note-thread"
        ports={ports}
        nav={createMockNav()}
      />,
    );

    const open = await screen.findByTestId("conversation-thread-open");
    expect(open).toHaveTextContent("交付说明");
    expect(screen.queryByText("__note__")).toBeNull();
  });

  it("Given a checklist When the status box renders in English Then its checklist row uses English punctuation", async () => {
    const detail = makeDetail({
      id: "rev-en-box",
      checklist: [{ id: "ck-1", title: "Add command", state: "done" }],
    });
    renderWithI18n(
      <ReviewDetailPage
        id="rev-en-box"
        ports={createMockPorts({ get: vi.fn().mockResolvedValue(detail) })}
        nav={createMockNav()}
      />,
      { lng: "en" },
    );
    expect(
      await screen.findByText(
        /Checklist: 0 approved · 0 changes · 1 unreviewed/,
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText(/Checklist：/)).toBeNull();
  });

  it("Given stale approval with new commits since approval When rendered Then status box does not claim ready to merge", async () => {
    const detail = makeDetail({
      id: "rev-stale",
      status: "approved",
      newCommitsCount: 2,
    });
    const ports = createMockPorts({ get: vi.fn().mockResolvedValue(detail) });

    renderWithI18n(
      <ReviewDetailPage id="rev-stale" ports={ports} nav={createMockNav()} />,
    );

    const box = await screen.findByTestId("review-status-box");
    expect(box).toHaveTextContent("已通过");
    expect(box).not.toHaveTextContent("可以合并");
    expect(within(box).getByTestId("review-stale-approval")).toHaveTextContent(
      "通过后又有 2 个新提交",
    );
  });
});
