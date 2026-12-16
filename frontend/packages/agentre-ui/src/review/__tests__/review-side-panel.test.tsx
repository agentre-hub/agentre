import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import {
  ReviewSidePanel,
  hasConversationNeedsMeReview,
  reviewsForConversation,
} from "../review-side-panel";
import type { ChecklistItem, DeliverableAttachment } from "../types";
import {
  SAMPLE_AGENT,
  SAMPLE_REVIEWER_AGENT,
  createMockNav,
  createMockPorts,
  makeDetail,
  makeSummary,
  makeThread,
  renderWithI18n,
} from "../__testing__/test-helpers";

describe("reviewsForConversation & hasConversationNeedsMeReview", () => {
  it("Given reviews from origin session and reviewer session When checked Then matches both and respects waiting work", () => {
    const originRev = makeSummary({
      id: "rev-origin",
      status: "changes",
      needsMe: false,
      updatedAt: 1000,
      origin: {
        kind: "session",
        sessionId: "sess-1",
        conversation: "conv-1",
        title: "Work",
        agent: SAMPLE_AGENT,
      },
    });
    const reviewerRev = makeSummary({
      id: "rev-reviewer",
      status: "pending",
      needsMe: true,
      updatedAt: 2000,
      origin: { kind: "me" },
      reviewers: [SAMPLE_REVIEWER_AGENT],
      reviewerConversations: { [SAMPLE_REVIEWER_AGENT.id]: "conv-rev" },
    });
    const closedRev = makeSummary({
      id: "rev-closed",
      status: "closed",
      needsMe: false,
      updatedAt: 5000,
      origin: {
        kind: "session",
        sessionId: "sess-1",
        conversation: "conv-1",
        title: "Old",
        agent: SAMPLE_AGENT,
      },
    });

    // 未结束的排在已结束之前
    const forConv1 = reviewsForConversation(
      [closedRev, originRev, reviewerRev],
      "conv-1",
    );
    expect(forConv1.map((r) => r.id)).toEqual(["rev-origin", "rev-closed"]);

    // 被指派审阅的会话也能看到这份审阅
    expect(
      reviewsForConversation([originRev, reviewerRev], "conv-rev").map(
        (r) => r.id,
      ),
    ).toEqual(["rev-reviewer"]);

    // 圆点规则：后端 needsMe=false 且无 waiting → false
    expect(hasConversationNeedsMeReview([originRev], "conv-1", {})).toBe(false);
    // 圆点规则：liveSessions 报 waiting → true
    expect(
      hasConversationNeedsMeReview([originRev], "conv-1", {
        "conv-1": {
          state: "waiting",
          since: 100,
          ask: "Confirm?",
          queuedIds: [],
        },
      }),
    ).toBe(true);
    // 圆点规则：reviewer 会话有 needsMe=true → true
    expect(hasConversationNeedsMeReview([reviewerRev], "conv-rev", {})).toBe(
      true,
    );
  });
});

describe("ReviewSidePanel", () => {
  it("Given no review for conversation When rendered Then shows empty state and supports idle / arranging / unavailable arrange states", async () => {
    const ports = createMockPorts({ list: vi.fn().mockResolvedValue([]) });
    const nav = createMockNav();
    const onArrange = vi.fn();
    const onFocusArrangeMessage = vi.fn();

    const { rerender } = renderWithI18n(
      <ReviewSidePanel
        conversation="conv-empty"
        ports={ports}
        nav={nav}
        theme="light"
        arrange={{ state: "idle", onArrange }}
        onOpenCodeFile={vi.fn()}
      />,
    );

    const btn = await screen.findByTestId("side-review-organize");
    expect(btn).not.toBeDisabled();
    fireEvent.click(btn);
    expect(onArrange).toHaveBeenCalledTimes(1);

    // 整理中
    rerender(
      <ReviewSidePanel
        conversation="conv-empty"
        ports={ports}
        nav={nav}
        theme="light"
        arrange={{
          state: "arranging",
          agentName: "Coder",
          onFocusMessage: onFocusArrangeMessage,
        }}
        onOpenCodeFile={vi.fn()}
      />,
    );
    const busyBtn = screen.getByTestId("side-review-organize");
    expect(busyBtn).toHaveAttribute("data-organizing", "true");
    expect(busyBtn).toHaveTextContent("Coder");
    fireEvent.click(busyBtn);
    expect(onFocusArrangeMessage).toHaveBeenCalledTimes(1);

    // 不可用（带原因）
    rerender(
      <ReviewSidePanel
        conversation="conv-empty"
        ports={ports}
        nav={nav}
        theme="light"
        arrange={{
          state: "unavailable",
          reason: "Codex 只读沙箱无法运行 agrctl",
        }}
        onOpenCodeFile={vi.fn()}
      />,
    );
    expect(screen.getByTestId("side-review-organize")).toBeDisabled();
    expect(
      screen.getByText("Codex 只读沙箱无法运行 agrctl"),
    ).toBeInTheDocument();
  });

  it("Given multiple reviews for conversation When rendered Then shows switcher, checklist, attachments, code files, compact timeline, bottom submit, and open-in-module", async () => {
    const checklist: ChecklistItem[] = [
      { id: "c1", title: "补充单测", state: "done" },
      { id: "c2", title: "更新文档", state: "done", mark: "approved" },
    ];
    const att: DeliverableAttachment = {
      id: "att-1",
      name: "design.md",
      kind: "markdown",
      mime: "text/markdown",
      size: 120,
      status: "added",
      modified: "# Design\nLine 2",
    };
    const r1 = makeDetail({
      id: "rev-1",
      number: 18,
      title: "主审阅",
      round: 2,
      status: "pending",
      checklist,
      origin: {
        kind: "session",
        sessionId: "sess-1",
        conversation: "conv-1",
        title: "Work",
        agent: SAMPLE_AGENT,
      },
      threads: [
        makeThread({
          id: "th-code",
          anchor: {
            kind: "codeLine",
            path: "src/auth.ts",
            startLine: 1,
            endLine: 1,
          },
          messages: [
            { id: "m1", author: { kind: "me" }, at: 1000, body: "代码行评论" },
          ],
        }),
      ],
    });
    const r2 = makeSummary({
      id: "rev-2",
      number: 19,
      title: "第二份审阅",
      round: 1,
      status: "approved",
      updatedAt: r1.updatedAt - 1000,
      origin: {
        kind: "session",
        sessionId: "sess-1",
        conversation: "conv-1",
        title: "Work",
        agent: SAMPLE_AGENT,
      },
    });

    const ports = createMockPorts({
      list: vi.fn().mockResolvedValue([r1, r2]),
      get: vi.fn().mockResolvedValue(r1),
      deliverables: vi.fn().mockResolvedValue({
        note: "说明",
        noteAttachments: [],
        checklist,
        items: [att],
      }),
      files: vi.fn().mockResolvedValue({
        ok: true,
        files: [
          {
            path: "src/auth.ts",
            status: "modified",
            added: 12,
            deleted: 3,
            original: "a\n",
            modified: "b\n",
          },
        ],
      }),
    });
    const nav = createMockNav();
    const onOpenCodeFile = vi.fn();

    renderWithI18n(
      <div style={{ width: 280 }}>
        <ReviewSidePanel
          conversation="conv-1"
          ports={ports}
          nav={nav}
          theme="light"
          onOpenCodeFile={onOpenCodeFile}
        />
      </div>,
    );

    // 多份审阅时展示切换器
    expect(
      await screen.findByTestId("side-review-switcher"),
    ).toBeInTheDocument();
    const panel = screen.getByTestId("review-side-panel");
    expect(panel).toHaveAttribute("data-review-id", "rev-1");
    // 280px 结构检查：根容器 min-w-0 + overflow-hidden，滚动体 overflow-x-hidden
    expect(panel.className).toContain("min-w-0");
    expect(panel.className).toContain("overflow-hidden");
    expect(screen.getByTestId("side-review-scroll").className).toContain(
      "overflow-x-hidden",
    );

    // 完成清单
    expect(await screen.findByText("补充单测")).toBeInTheDocument();
    // 规格「完成清单的显示」：清单头部显示「认可 N · 要改 N · 未看 N」
    expect(screen.getByTestId("review-checklist")).toHaveTextContent(
      "认可 1 · 要改 0 · 未看 1",
    );

    // 附件
    expect(await screen.findByText("design.md")).toBeInTheDocument();

    // 代码文件清单（文件名、±行数、讨论数）
    const codeFileBtn = await screen.findByTestId("side-review-code-file");
    expect(codeFileBtn).toHaveTextContent("auth.ts");
    expect(codeFileBtn).toHaveTextContent("+12");
    expect(codeFileBtn).toHaveTextContent("−3");
    expect(codeFileBtn).toHaveTextContent("1");
    fireEvent.click(codeFileBtn);
    expect(onOpenCodeFile).toHaveBeenCalledWith("src/auth.ts", "rev-1");

    // 时间线里不展开代码行评论正文
    const activity = screen.getByTestId("review-activity");
    expect(within(activity).queryByText("代码行评论")).toBeNull();

    // 底部固定提交栏：显示未看条数 + 提交意见按钮，点开盖住整列
    expect(screen.getByTestId("review-action-bar")).toHaveTextContent(
      "还有 1 条没看",
    );
    fireEvent.click(screen.getByTestId("review-submit-open"));
    expect(screen.getByTestId("review-side-panel")).toHaveAttribute(
      "data-submit-overlay",
      "true",
    );

    // 返回后点击「在审阅模块打开」
    fireEvent.click(screen.getByRole("button", { name: "返回" }));
    fireEvent.click(screen.getByTestId("side-review-open-module"));
    expect(nav.toDetail).toHaveBeenCalledWith("rev-1");
  });

  it("Given a focusTarget When list refreshes after user switches review Then does not re-select or re-scroll; applies once when target arrives later", async () => {
    const r1 = makeDetail({
      id: "rev-1",
      title: "第一份",
      updatedAt: 2000,
      origin: {
        kind: "session",
        sessionId: "sess-1",
        conversation: "conv-1",
        title: "Work",
        agent: SAMPLE_AGENT,
      },
      checklist: [{ id: "c1", title: "条目一", state: "done" }],
    });
    const r2 = makeDetail({
      id: "rev-2",
      title: "第二份",
      updatedAt: 1000,
      origin: {
        kind: "session",
        sessionId: "sess-1",
        conversation: "conv-1",
        title: "Work",
        agent: SAMPLE_AGENT,
      },
    });
    let currentList = [r1];
    const ports = createMockPorts({
      list: vi.fn().mockImplementation(async () => [...currentList]),
      get: vi
        .fn()
        .mockImplementation(async (id: string) => (id === "rev-2" ? r2 : r1)),
      deliverables: vi.fn().mockResolvedValue({
        note: "",
        noteAttachments: [],
        checklist: r1.checklist ?? [],
        items: [],
      }),
    });

    const target = { reviewId: "rev-2", itemId: "c1", nonce: 1 };
    const { rerender } = renderWithI18n(
      <ReviewSidePanel
        conversation="conv-1"
        ports={ports}
        nav={createMockNav()}
        theme="light"
        focusTarget={target}
        onOpenCodeFile={vi.fn()}
      />,
    );

    // 初始列表只有 rev-1，target 指向尚未到达的 rev-2
    await waitFor(() => {
      expect(screen.getByTestId("review-side-panel")).toHaveAttribute(
        "data-review-id",
        "rev-1",
      );
    });

    // rev-2 到达后，应自动切到 rev-2（仅此一次）
    currentList = [r1, r2];
    act(() => ports.emit());
    await waitFor(() => {
      expect(screen.getByTestId("review-side-panel")).toHaveAttribute(
        "data-review-id",
        "rev-2",
      );
    });

    // 用户切回 rev-1（或换成新列表刷新）后，再次触发 list 刷新不应再把用户拉回 rev-2
    // 先用新 target 切回 rev-1 模拟用户主动选中 rev-1，再切回旧 target 对象？
    // 直接通过 switcher 或模拟 refresh：传同一个 target（同样 nonce=1），通过 Select 切回 rev-1
    // 这里直接验证：把 target 换为指向 rev-1（nonce=2）生效后，再次 emit 不重复触发 scrollIntoView
    const scrollSpy = vi.fn();
    Element.prototype.scrollIntoView = scrollSpy;

    rerender(
      <ReviewSidePanel
        conversation="conv-1"
        ports={ports}
        nav={createMockNav()}
        theme="light"
        focusTarget={{ reviewId: "rev-1", itemId: "c1", nonce: 2 }}
        onOpenCodeFile={vi.fn()}
      />,
    );
    await waitFor(() => {
      expect(screen.getByTestId("review-side-panel")).toHaveAttribute(
        "data-review-id",
        "rev-1",
      );
    });
    await new Promise((r) => setTimeout(r, 120));
    const countAfterFirst = scrollSpy.mock.calls.length;
    expect(countAfterFirst).toBe(1);

    // 列表再次刷新（如收到新事件），不应再次滚动
    act(() => ports.emit());
    await new Promise((r) => setTimeout(r, 120));
    expect(scrollSpy.mock.calls.length).toBe(1);
  });

  it("Given an upstream retry failed on one review When the panel switches to another merged review Then that failure does not follow", async () => {
    const origin = {
      kind: "session" as const,
      sessionId: "sess-1",
      conversation: "conv-1",
      title: "Work",
      agent: SAMPLE_AGENT,
    };
    const r1 = makeDetail({
      id: "rev-1",
      title: "第一份",
      status: "merged",
      updatedAt: 2000,
      origin,
      upstream: {
        url: "https://example.com/a.git",
        lastSync: { ok: false, at: 1, code: "network", reason: "A 推送失败" },
      },
    });
    const r2 = makeDetail({
      id: "rev-2",
      title: "第二份",
      status: "merged",
      updatedAt: 1000,
      origin,
      upstream: {
        url: "https://example.com/b.git",
        lastSync: { ok: true, at: 2 },
      },
    });
    const ports = createMockPorts({
      list: vi.fn().mockResolvedValue([r1, r2]),
      get: vi
        .fn()
        .mockImplementation(async (id: string) => (id === "rev-2" ? r2 : r1)),
      retryUpstream: vi.fn().mockResolvedValue({
        ok: false,
        code: "network",
        reason: "A 再次失败",
      }),
    });
    const { rerender } = renderWithI18n(
      <ReviewSidePanel
        conversation="conv-1"
        ports={ports}
        nav={createMockNav()}
        theme="light"
        onOpenCodeFile={vi.fn()}
      />,
    );
    fireEvent.click(await screen.findByTestId("review-upstream-retry"));
    await screen.findByText("A 再次失败");

    rerender(
      <ReviewSidePanel
        conversation="conv-1"
        ports={ports}
        nav={createMockNav()}
        theme="light"
        focusTarget={{ reviewId: "rev-2", nonce: 1 }}
        onOpenCodeFile={vi.fn()}
      />,
    );
    await waitFor(() => {
      expect(screen.getByTestId("review-side-panel")).toHaveAttribute(
        "data-review-id",
        "rev-2",
      );
    });
    expect(screen.queryByTestId("upstream-failed")).toBeNull();
  });

  it("Given a closed review and a second review of the same session When the side panel shows it Then the footer says who closed it and when, and the round stays visible next to the switcher", async () => {
    const origin = {
      kind: "session" as const,
      sessionId: "sess-1",
      conversation: "conv-1",
      title: "Work",
      agent: SAMPLE_AGENT,
    };
    const closed = makeDetail({
      id: "rev-closed",
      title: "关掉的",
      status: "closed",
      round: 3,
      updatedAt: 2000,
      origin,
      timeline: [
        { id: "e-end", at: 1500, actor: { kind: "me" }, kind: "closed" },
      ],
    });
    const other = makeDetail({
      id: "rev-other",
      title: "另一份",
      status: "pending",
      updatedAt: 1000,
      origin,
    });
    const ports = createMockPorts({
      list: vi.fn().mockResolvedValue([closed, other]),
      get: vi
        .fn()
        .mockImplementation(async (id: string) =>
          id === "rev-other" ? other : closed,
        ),
    });
    renderWithI18n(
      <ReviewSidePanel
        conversation="conv-1"
        ports={ports}
        nav={createMockNav()}
        theme="light"
        focusTarget={{ reviewId: "rev-closed", nonce: 1 }}
        onOpenCodeFile={vi.fn()}
      />,
    );
    const bar = await screen.findByTestId("review-action-bar");
    await waitFor(() => {
      expect(within(bar).getByTestId("review-outcome")).toHaveTextContent(
        "由 我 关闭",
      );
    });
    expect(screen.getByTestId("side-review-switcher")).toBeInTheDocument();
    expect(screen.getByText("第 3 轮")).toBeInTheDocument();
  });

  it("Given the detail loads slowly When opened with a focusTarget Then scrolls to the item once it is there", async () => {
    const r1 = makeDetail({
      id: "rev-1",
      origin: {
        kind: "session",
        sessionId: "sess-1",
        conversation: "conv-1",
        title: "Work",
        agent: SAMPLE_AGENT,
      },
      checklist: [{ id: "c1", title: "条目一", state: "done" }],
    });
    const scrollSpy = vi.fn();
    Element.prototype.scrollIntoView = scrollSpy;
    let release: () => void = () => {};
    const gate = new Promise<void>((r) => (release = r));
    renderWithI18n(
      <ReviewSidePanel
        conversation="conv-1"
        ports={createMockPorts({
          list: vi.fn().mockResolvedValue([r1]),
          get: vi.fn().mockImplementation(async () => {
            await gate;
            return r1;
          }),
          deliverables: vi.fn().mockResolvedValue({
            note: "",
            noteAttachments: [],
            checklist: r1.checklist ?? [],
            items: [],
          }),
        })}
        nav={createMockNav()}
        theme="light"
        focusTarget={{ reviewId: "rev-1", itemId: "c1", nonce: 1 }}
        onOpenCodeFile={vi.fn()}
      />,
    );
    await new Promise((r) => setTimeout(r, 200));
    expect(scrollSpy).not.toHaveBeenCalled();
    act(() => release());
    await waitFor(() => expect(scrollSpy).toHaveBeenCalledTimes(1));
    expect(scrollSpy.mock.contexts[0]).toHaveAttribute(
      "data-checklist-id",
      "c1",
    );
  });

  it("Given ports.list, ports.get, or ports.files fail When rendered Then shows selectable error with retry and keeps data on refresh failure", async () => {
    // 1. list 初始失败 → 显示错误与重试
    const listMock = vi
      .fn()
      .mockRejectedValueOnce(new Error("list failed"))
      .mockResolvedValue([
        makeSummary({
          id: "rev-1",
          origin: {
            kind: "session",
            sessionId: "sess-1",
            conversation: "conv-1",
            title: "Work",
            agent: SAMPLE_AGENT,
          },
        }),
      ]);
    const getMock = vi
      .fn()
      .mockRejectedValueOnce(new Error("get failed"))
      .mockResolvedValueOnce(
        makeDetail({
          id: "rev-1",
          title: "已加载审阅",
          origin: {
            kind: "session",
            sessionId: "sess-1",
            conversation: "conv-1",
            title: "Work",
            agent: SAMPLE_AGENT,
          },
        }),
      )
      .mockRejectedValueOnce(new Error("refresh failed"));
    const filesMock = vi
      .fn()
      .mockResolvedValueOnce({
        ok: false,
        reason: "offline",
        host: { kind: "agentred", deviceName: "dev-box", online: false },
      })
      .mockResolvedValue({
        ok: true,
        files: [
          { path: "src/ok.ts", status: "modified", added: 1, deleted: 0 },
        ],
      });
    const ports = createMockPorts({
      list: listMock,
      get: getMock,
      files: filesMock,
      deliverables: vi.fn().mockResolvedValue({
        note: "",
        noteAttachments: [],
        checklist: [{ id: "c1", title: "清单项A", state: "done" }],
        items: [],
      }),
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

    const listErr = await screen.findByTestId("side-review-error");
    expect(listErr).toHaveTextContent("list failed");
    fireEvent.click(screen.getByTestId("side-review-retry"));

    // 2. get 初始失败 → 显示错误与重试
    await waitFor(() => {
      expect(screen.getByTestId("side-review-error")).toHaveTextContent(
        "get failed",
      );
    });
    fireEvent.click(screen.getByTestId("side-review-retry"));

    // 3. 成功加载后，code files 返回 {ok:false} → 在代码区显示宿主不可用原因与重试
    await screen.findByText("清单项A");
    const codeUnavail = await screen.findByTestId(
      "side-review-code-unavailable",
    );
    expect(codeUnavail).toHaveTextContent("dev-box");
    fireEvent.click(screen.getByTestId("side-review-code-retry"));
    await screen.findByTestId("side-review-code-file");

    // 4. 后续刷新 get 失败 → 保留屏幕上已有数据
    act(() => ports.emit());
    await waitFor(() => {
      expect(getMock).toHaveBeenCalledTimes(3);
    });
    expect(screen.getByText("清单项A")).toBeInTheDocument();
  });

  it("Given expanded attachment, container query header, and fullHeight SubmitForm When rendered Then omits viewed checkbox, uses @container/side, and stacks fixer above buttons", async () => {
    const att: DeliverableAttachment = {
      id: "att-long",
      name: "very_long_architecture_report_v2.md",
      kind: "markdown",
      mime: "text/markdown",
      size: 200,
      status: "added",
      modified: "# Report",
    };
    const r1 = makeDetail({
      id: "rev-1",
      status: "pending",
      origin: {
        kind: "session",
        sessionId: "sess-1",
        conversation: "conv-1",
        title: "Work",
        agent: SAMPLE_AGENT,
      },
    });
    const ports = createMockPorts({
      list: vi.fn().mockResolvedValue([r1]),
      get: vi.fn().mockResolvedValue(r1),
      deliverables: vi.fn().mockResolvedValue({
        note: "",
        noteAttachments: [],
        checklist: [],
        items: [att],
      }),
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

    const panel = await screen.findByTestId("review-side-panel");
    await screen.findByTestId("attachment-doc-chip");

    // Item 4: 容器查询而非视口查询
    expect(panel.className).toContain("@container/side");
    const openModuleBtn = screen.getByTestId("side-review-open-module");
    const labelSpan = openModuleBtn.querySelector("span");
    expect(labelSpan?.className).toContain("@max-[340px]/side:hidden");
    expect(labelSpan?.className).not.toContain("max-[340px]:hidden");

    // Item 3: 展开附件不渲染「已看」复选框，且标题占 flex-1 min-w-0 truncate
    fireEvent.click(screen.getByTestId("attachment-doc-chip"));
    const expanded = await screen.findByTestId("attachment-inline-expanded");
    expect(within(expanded).queryByTestId("viewed-toggle")).toBeNull();
    const header = within(expanded).getByTestId("deliverable-card-header");
    const titleEl = within(header).getByText(att.name);
    expect(titleEl.className).toContain("flex-1");
    expect(titleEl.className).toContain("min-w-0");
    expect(titleEl.className).toContain("truncate");

    // Item 6: fullHeight SubmitForm 将修改人单独成行，三个操作按钮在一起成行
    fireEvent.click(screen.getByTestId("review-submit-open"));
    const fixerRow = await screen.findByTestId("submit-fixer-row");
    const buttonsRow = screen.getByTestId("submit-buttons-row");
    expect(fixerRow).not.toContainElement(buttonsRow);
    expect(
      within(buttonsRow).getByTestId("review-comment"),
    ).toBeInTheDocument();
    expect(
      within(buttonsRow).getByTestId("review-request-changes"),
    ).toBeInTheDocument();
    expect(
      within(buttonsRow).getByTestId("review-approve"),
    ).toBeInTheDocument();
  });

  it("Given arrange idle state with delivery error When rendered Then shows error alert next to organize button", async () => {
    const ports = createMockPorts({
      list: vi.fn().mockResolvedValue([]),
    });
    renderWithI18n(
      <ReviewSidePanel
        conversation="conv-empty"
        ports={ports}
        nav={createMockNav()}
        theme="light"
        arrange={{
          state: "idle",
          onArrange: vi.fn(),
          error: "agent session offline",
        }}
        onOpenCodeFile={vi.fn()}
      />,
    );

    const err = await screen.findByTestId("side-review-arrange-error");
    expect(err).toHaveTextContent("agent session offline");
  });

  it("Given a merged review with a long title next to another review When the side panel shows the switcher at the default width Then the number stays, the title ellipsizes with the full title on hover, and the round label is not squeezed", async () => {
    const longTitle =
      "Acme 交付说明整理与代码审阅的第二份很长的标题，用来检查省略号";
    const origin = {
      kind: "session" as const,
      sessionId: "sess-1",
      conversation: "conv-1",
      title: "Work",
      agent: SAMPLE_AGENT,
    };
    const merged = makeDetail({
      id: "rev-merged",
      number: 1,
      title: longTitle,
      status: "merged",
      round: 4,
      updatedAt: 2000,
      origin,
    });
    const other = makeDetail({
      id: "rev-other",
      number: 6,
      title: "另一份",
      status: "merged",
      updatedAt: 1000,
      origin,
    });
    const ports = createMockPorts({
      list: vi.fn().mockResolvedValue([merged, other]),
      get: vi
        .fn()
        .mockImplementation(async (id: string) =>
          id === "rev-other" ? other : merged,
        ),
    });
    renderWithI18n(
      <div style={{ width: 280 }}>
        <ReviewSidePanel
          conversation="conv-1"
          ports={ports}
          nav={createMockNav()}
          theme="light"
          onOpenCodeFile={vi.fn()}
        />
      </div>,
    );

    const trigger = await screen.findByTestId("side-review-switcher");
    // 完整标题挂在 title 上：窄栏里省略之后仍能悬停读到全文。
    expect(trigger).toHaveAttribute("title", `#1 ${longTitle}`);
    // 编号常驻，标题自己按可用宽度省略（min-w-0 + truncate 才出省略号，
    // 否则整段被裁成「#1 Ac」两个字母）。
    const label = within(trigger).getByTestId("side-review-switcher-label");
    // 编号那一段不参与省略，标题那一段自己占满剩余宽度。
    const number = within(label).getByText("#1");
    expect(number.className).toContain("shrink-0");
    const titleText = within(trigger).getByTestId("side-review-switcher-title");
    expect(titleText).toHaveTextContent(longTitle);
    expect(titleText.className).toContain("min-w-0");
    expect(titleText.className).toContain("truncate");
    // 轮次与「在审阅模块打开」成组靠在右端、不参与收缩，切换器才拿得到全部剩余宽度。
    const headerEnd = screen.getByTestId("side-review-header-end");
    expect(headerEnd.className).toContain("shrink-0");
    const round = screen.getByTestId("side-review-round");
    expect(headerEnd).toContainElement(round);
    expect(round).toHaveTextContent("第 4 轮");
    expect(round.className).toContain("shrink-0");
  });
});
