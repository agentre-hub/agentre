import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it } from "vitest";

import { TabOverflowMenu } from "../tab-overflow-menu";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionStatusStore } from "@/stores/session-status-store";

// Radix DropdownMenu 在 jsdom 中需要关闭 pointerEvents 检查。
function setupUser() {
  return userEvent.setup({ pointerEventsCheck: 0 });
}

async function openMenu(user: ReturnType<typeof setupUser>) {
  await user.click(screen.getByLabelText("Open Tab menu"));
  await waitFor(() => {
    expect(screen.queryAllByRole("menuitem").length).toBeGreaterThan(0);
  });
}

describe("TabOverflowMenu", () => {
  beforeEach(() => {
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
  });

  it("列出全部 sortedTabs", async () => {
    const user = setupUser();
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    render(<TabOverflowMenu />);
    await openMenu(user);
    expect(screen.getAllByRole("menuitem")).toHaveLength(2);
  });

  it("分叉出来的对话那一行有分叉图标", async () => {
    const user = setupUser();
    useSessionMetaStore.getState().bulkUpsert([
      [71, { agentId: 1, title: "原标题", forked: false }],
      [72, { agentId: 1, title: "原标题 · 分支", forked: true }],
    ]);
    useChatTabsStore.getState().openSessionInNewTab(71);
    useChatTabsStore.getState().openSessionInNewTab(72);
    render(<TabOverflowMenu />);
    await openMenu(user);
    const [plain, forked] = screen.getAllByRole("menuitem");
    expect(
      within(plain).queryByRole("img", { name: "Forked chat" }),
    ).toBeNull();
    expect(
      within(forked).getByRole("img", { name: "Forked chat" }),
    ).toBeInTheDocument();
  });

  it("active tab 行高亮", async () => {
    const user = setupUser();
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    const second = useChatTabsStore.getState().tabs[1].id;
    useChatTabsStore.getState().setActive(second);
    render(<TabOverflowMenu />);
    await openMenu(user);
    const items = screen.getAllByRole("menuitem");
    expect(items[1]).toHaveAttribute("data-active", "true");
  });

  it("点行 setActive 并关闭菜单", async () => {
    const user = setupUser();
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    render(<TabOverflowMenu />);
    await openMenu(user);
    const items = screen.getAllByRole("menuitem");
    await user.click(items[0]);
    expect(useChatTabsStore.getState().activeTabId).toBe(
      useChatTabsStore.getState().tabs[0].id,
    );
    // Radix 自动关闭菜单
    await waitFor(() => {
      expect(screen.queryAllByRole("menuitem")).toHaveLength(0);
    });
  });

  it("菜单项标题单行 (truncate)", async () => {
    const user = setupUser();
    useChatTabsStore.getState().openSessionInNewTab(1);
    const { useSessionMetaStore } = await import("@/stores/session-meta-store");
    useSessionMetaStore.getState().__reset();
    useSessionMetaStore.getState().setMeta(1, {
      agentId: 1,
      agentName: "A",
      agentColor: "agent-1",
      projectId: 0,
      title:
        "一个非常非常非常非常非常非常非常非常非常非常非常非常长的会话标题用来测试 truncate",
    });
    render(<TabOverflowMenu />);
    await openMenu(user);
    const item = screen.getByRole("menuitem");
    const titleSpan = item.querySelector(".truncate");
    expect(titleSpan).not.toBeNull();
    expect(titleSpan?.className).toMatch(/whitespace-nowrap/);
  });

  it("项目会话行尾渲染项目色 chip; 非项目会话不渲染", async () => {
    const user = setupUser();
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    const { useSessionMetaStore } = await import("@/stores/session-meta-store");
    useSessionMetaStore.getState().__reset();
    useSessionMetaStore.getState().setMeta(1, {
      agentId: 1,
      agentName: "A",
      agentColor: "agent-1",
      projectId: 0,
      title: "t1",
    });
    render(<TabOverflowMenu />);
    await openMenu(user);
    expect(screen.queryAllByTestId("overflow-row-project-chip")).toHaveLength(
      0,
    );
  });

  it("前 9 行显示 ⌘1..⌘9 chip", async () => {
    const user = setupUser();
    for (let i = 1; i <= 11; i++)
      useChatTabsStore.getState().openSessionInNewTab(i);
    render(<TabOverflowMenu />);
    await openMenu(user);
    expect(screen.getByText("⌘1")).toBeInTheDocument();
    expect(screen.getByText("⌘9")).toBeInTheDocument();
    expect(screen.queryByText("⌘10")).not.toBeInTheDocument();
  });
});

// ─── 2026-08-23 对话页外壳收口 · 溢出菜单的状态点回归共享原语 ────────────────

describe("TabOverflowMenu · 状态点来自共享 statusConfig", () => {
  beforeEach(() => {
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
    useSessionStatusStore.getState().__reset();
  });

  it("Given 一条出错的会话, When 菜单展开, Then 那枚点用 bg-status-error —— 与其余状态记号同源，不再是菜单私有的 bg-destructive", async () => {
    const user = setupUser();
    useChatTabsStore.getState().openSessionInNewTab(505);
    useSessionStatusStore.getState().upsert(505, {
      agentStatus: "error",
      needsAttention: false,
    });
    render(<TabOverflowMenu />);
    await openMenu(user);

    expect(screen.getByTestId("overflow-row-status-dot")).toHaveClass(
      "bg-status-error",
    );
  });

  it("Given 一条闲置的会话, When 菜单展开, Then 那一格仍然是透明占位，不摆记号", async () => {
    const user = setupUser();
    useChatTabsStore.getState().openSessionInNewTab(506);
    render(<TabOverflowMenu />);
    await openMenu(user);

    expect(screen.getByTestId("overflow-row-status-dot")).toHaveClass(
      "bg-transparent",
    );
  });

  describe("attention count on the overflow button", () => {
    function seedAttention(sid: number) {
      useChatTabsStore.getState().openSessionInNewTab(sid);
      useSessionMetaStore.getState().setMeta(sid, {
        agentId: 1,
        agentName: "A",
        agentColor: "agent-1",
        projectId: 0,
        title: `s${sid}`,
        lastMessageAt: 100,
        lastReadAt: 0,
      });
      useSessionStatusStore.getState().upsert(sid, {
        agentStatus: "waiting",
        needsAttention: true,
      });
    }

    beforeEach(() => {
      useSessionMetaStore.getState().__reset();
      useSessionStatusStore.getState().__reset();
    });

    it("Given 两个需要关注的 tab 只有一个不可见, Then 计数为 1 并用 status-waiting 色", () => {
      seedAttention(1);
      seedAttention(2);
      seedAttention(3);
      const [, second] = useChatTabsStore.getState().tabs;
      const hidden = new Set([second.id]);
      render(<TabOverflowMenu hiddenTabIds={hidden} />);
      const badge = screen.getByTestId("tab-overflow-attention-count");
      expect(badge).toHaveTextContent("1");
      expect(badge.className).toContain("status-waiting");
    });

    it("Given 需要关注的 tab 都可见, Then 不显示计数", () => {
      seedAttention(1);
      render(<TabOverflowMenu hiddenTabIds={new Set()} />);
      expect(screen.queryByTestId("tab-overflow-attention-count")).toBeNull();
    });

    it("Given 不可见的 tab 不需要关注, Then 不显示计数", () => {
      useChatTabsStore.getState().openSessionInNewTab(3);
      const hidden = new Set([useChatTabsStore.getState().tabs[0].id]);
      render(<TabOverflowMenu hiddenTabIds={hidden} />);
      expect(screen.queryByTestId("tab-overflow-attention-count")).toBeNull();
    });

    function seed(
      sid: number,
      read: "unread" | "read",
      status: {
        agentStatus: "idle" | "waiting" | "error";
        needsAttention: boolean;
        bgRunning?: boolean;
      },
    ) {
      useChatTabsStore.getState().openSessionInNewTab(sid);
      useSessionMetaStore.getState().setMeta(sid, {
        agentId: 1,
        agentName: "A",
        agentColor: "agent-1",
        projectId: 0,
        title: `s${sid}`,
        lastMessageAt: 100,
        lastReadAt: read === "unread" ? 0 : 100,
      });
      useSessionStatusStore.getState().upsert(sid, status);
    }
    const idOf = (i: number) => useChatTabsStore.getState().tabs[i].id;

    it("Given 未读、审批的非活动 tab 被滚出可视区, Then 计数 2", () => {
      seed(11, "unread", { agentStatus: "idle", needsAttention: false });
      seed(12, "read", { agentStatus: "waiting", needsAttention: true });
      seed(13, "read", { agentStatus: "idle", needsAttention: false });
      render(<TabOverflowMenu hiddenTabIds={new Set([idOf(0), idOf(1)])} />);
      expect(
        screen.getByTestId("tab-overflow-attention-count"),
      ).toHaveTextContent("2");
    });

    it("Given 滚出去的只有活动 tab 和后台在跑的 tab, Then 不显示计数（正看着的、只是通报的都不算）", () => {
      seed(21, "read", {
        agentStatus: "idle",
        needsAttention: false,
        bgRunning: true,
      });
      seed(22, "unread", { agentStatus: "idle", needsAttention: false });
      // 22 是最后打开的，也就是活动 tab。
      render(<TabOverflowMenu hiddenTabIds={new Set([idOf(0), idOf(1)])} />);
      expect(screen.queryByTestId("tab-overflow-attention-count")).toBeNull();
    });

    it("Given 滚出去的里有出错, Then 计数用状态出错色", () => {
      seed(31, "unread", { agentStatus: "error", needsAttention: false });
      seed(32, "read", { agentStatus: "waiting", needsAttention: true });
      seed(33, "read", { agentStatus: "idle", needsAttention: false });
      render(<TabOverflowMenu hiddenTabIds={new Set([idOf(0), idOf(1)])} />);
      const badge = screen.getByTestId("tab-overflow-attention-count");
      expect(badge).toHaveTextContent("2");
      expect(badge).toHaveClass("bg-status-error");
    });
  });

  describe("Given 菜单展开, When 某行需要你, Then 行上说出为什么", () => {
    beforeEach(() => {
      useSessionMetaStore.getState().__reset();
      useSessionStatusStore.getState().__reset();
    });

    function seedUnread(sid: number) {
      useChatTabsStore.getState().openSessionInNewTab(sid);
      useSessionMetaStore.getState().setMeta(sid, {
        agentId: 1,
        agentName: "A",
        agentColor: "agent-1",
        projectId: 0,
        title: `s${sid}`,
        lastMessageAt: 100,
        lastReadAt: 0,
      });
      useSessionStatusStore.getState().upsert(sid, {
        agentStatus: "idle",
        needsAttention: false,
      });
    }

    it("未读的行：行尾挂「Unread」胶囊、圆点用状态等待色、标题加深", async () => {
      const user = setupUser();
      seedUnread(41);
      useChatTabsStore.getState().openSessionInNewTab(42);
      render(<TabOverflowMenu />);
      await openMenu(user);

      const row = screen.getAllByRole("menuitem")[0];
      expect(within(row).getByText("Unread")).toBeInTheDocument();
      expect(within(row).getByTestId("overflow-row-status-dot")).toHaveClass(
        "bg-status-waiting",
      );
      expect(within(row).getByText("s41")).toHaveClass("font-medium");
    });

    it("什么都不需要的行：没有胶囊，标题不加深", async () => {
      const user = setupUser();
      seedUnread(51);
      useChatTabsStore.getState().openSessionInNewTab(52);
      useSessionMetaStore.getState().setMeta(52, {
        agentId: 1,
        agentName: "A",
        agentColor: "agent-1",
        projectId: 0,
        title: "s52",
        lastMessageAt: 100,
        lastReadAt: 100,
      });
      render(<TabOverflowMenu />);
      await openMenu(user);

      const row = screen.getAllByRole("menuitem")[1];
      expect(within(row).queryByText("Unread")).toBeNull();
      expect(within(row).getByText("s52")).not.toHaveClass("font-medium");
    });

    it("Given 拖拽重排或置顶后顺序与 openedAt 不同, When 展开菜单, Then 顺序与 ⌘1..⌘9 紧跟 Tab 条且置顶行显示图钉", async () => {
      const user = setupUser();
      useChatTabsStore.getState().openSessionInNewTab(61);
      useChatTabsStore.getState().openSessionInNewTab(62);
      useSessionMetaStore.getState().setMeta(61, {
        agentId: 1,
        agentName: "A",
        agentColor: "agent-1",
        projectId: 0,
        title: "FirstOpened",
      });
      useSessionMetaStore.getState().setMeta(62, {
        agentId: 1,
        agentName: "A",
        agentColor: "agent-1",
        projectId: 0,
        title: "SecondPinned",
      });
      const secondId = useChatTabsStore.getState().tabs[1].id;
      useChatTabsStore.getState().togglePin(secondId);

      render(<TabOverflowMenu />);
      await openMenu(user);

      const rows = screen.getAllByRole("menuitem");
      expect(within(rows[0]).getByText("SecondPinned")).toBeInTheDocument();
      expect(within(rows[0]).getByText("⌘1")).toBeInTheDocument();
      expect(
        within(rows[0]).getByTestId("overflow-row-pin-icon"),
      ).toBeInTheDocument();
      expect(within(rows[1]).getByText("FirstOpened")).toBeInTheDocument();
      expect(within(rows[1]).getByText("⌘2")).toBeInTheDocument();
    });

    it("Given 出错与运行中的会话, When 展开菜单, Then 出错胶囊用红底红字，运行中显示绿色转圈", async () => {
      const user = setupUser();
      useChatTabsStore.getState().openSessionInNewTab(71);
      useChatTabsStore.getState().openSessionInNewTab(72);
      useSessionStatusStore.getState().upsert(71, {
        agentStatus: "error",
        needsAttention: false,
      });
      useSessionStatusStore.getState().upsert(72, {
        agentStatus: "running",
        needsAttention: false,
      });

      render(<TabOverflowMenu />);
      await openMenu(user);

      const rows = screen.getAllByRole("menuitem");
      const errorPill = within(rows[0]).getByText("Error");
      expect(errorPill).toHaveClass(
        "bg-destructive-soft",
        "text-destructive-text",
      );
      expect(errorPill).not.toHaveClass("bg-status-waiting-bg");

      const spinner = within(rows[1]).getByTestId(
        "overflow-row-running-spinner",
      );
      expect(spinner).toHaveClass("text-status-running");
    });

    it("Given 菜单展开, When 点某行尾部的关闭按钮, Then 关闭该 Tab 且不切过去", async () => {
      const user = setupUser();
      useChatTabsStore.getState().openSessionInNewTab(81);
      useChatTabsStore.getState().openSessionInNewTab(82);
      const [first, second] = useChatTabsStore.getState().tabs;
      useChatTabsStore.getState().setActive(second.id);

      render(<TabOverflowMenu />);
      await openMenu(user);

      const closeButtons = screen.getAllByLabelText("Close Tab");
      await user.click(closeButtons[0]);

      const state = useChatTabsStore.getState();
      expect(state.tabs.map((t) => t.id)).toEqual([second.id]);
      expect(state.activeTabId).toBe(second.id);
      expect(first.id).not.toBe(second.id);
    });
  });
});
