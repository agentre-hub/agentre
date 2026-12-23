import * as React from "react";
import { act, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { toast } from "sonner";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useChatAgentsStore, type AgentSlim } from "@/stores/chat-agents-store";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { useSessionLocateStore } from "@/stores/session-locate-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionReadStore } from "@/stores/session-read-store";
import { useSessionStatusStore } from "@/stores/session-status-store";

import { ShortcutsProvider } from "../../shortcuts/shortcuts-provider";
import {
  SessionNextPendingShortcuts,
  jumpToNextPendingSession,
} from "../session-next-pending-shortcuts";

vi.mock("sonner", () => ({
  toast: {
    info: vi.fn(),
  },
}));

function LocationProbe() {
  const loc = useLocation();
  return <span data-testid="loc">{loc.pathname}</span>;
}

function seedAgents(
  sessions: Array<{
    id: number;
    title?: string;
    status?: string;
    needsAttention?: boolean;
    bgRunning?: boolean;
    lastMessageAt?: number;
    lastReadAt?: number;
  }>,
) {
  useChatAgentsStore.setState({
    agents: [
      {
        id: 1,
        name: "Coder",
        avatarColor: "agent-1",
        sessions,
        attentionSessions: [],
        sessionIds: sessions.map((s) => s.id),
      } as unknown as AgentSlim,
    ],
    loading: false,
    error: null,
  });
}

function renderHarness(opts: { initialPath?: string; mounted?: boolean } = {}) {
  const mounted = opts.mounted ?? true;
  return render(
    <MemoryRouter initialEntries={[opts.initialPath ?? "/chat"]}>
      <Routes>
        <Route
          path="*"
          element={
            <ShortcutsProvider platform="darwin">
              <LocationProbe />
              {mounted ? <SessionNextPendingShortcuts /> : null}
            </ShortcutsProvider>
          }
        />
      </Routes>
    </MemoryRouter>,
  );
}

function pressShiftCmdA() {
  const event = new KeyboardEvent("keydown", {
    key: "A",
    metaKey: true,
    shiftKey: true,
    cancelable: true,
  });
  act(() => {
    window.dispatchEvent(event);
  });
  return event;
}

function activeSessionId(): number | null {
  const { tabs, activeTabId } = useChatTabsStore.getState();
  const active = tabs.find((t) => t.id === activeTabId);
  return active?.meta.kind === "session" ? active.meta.sessionId : null;
}

describe("SessionNextPendingShortcuts · ⇧⌘A 下一个待处理的对话", () => {
  beforeEach(() => {
    localStorage.clear();
    vi.mocked(toast.info).mockClear();
    useChatAgentsStore.getState().__reset();
    useSessionStatusStore.getState().__reset();
    useSessionMetaStore.getState().__reset();
    useSessionReadStore.setState({ overrides: new Map() });
    useSessionLocateStore.getState().__reset();
    useChatTabsStore.setState({ tabs: [], activeTabId: null, closedTabs: [] });
  });

  afterEach(() => {
    localStorage.clear();
  });

  it("Given 待审批、出错、未读与运行中对话并存 When 连续按 ⇧⌘A Then 按审批>出错>未读顺序轮换且循环、发出被动定位且不改动审批状态", () => {
    seedAgents([
      { id: 1, status: "running", lastMessageAt: 999, lastReadAt: 0 },
      {
        id: 2,
        status: "idle",
        bgRunning: true,
        lastMessageAt: 998,
        lastReadAt: 0,
      },
      { id: 10, status: "waiting", needsAttention: true, lastMessageAt: 100 },
      { id: 20, status: "error", lastMessageAt: 300, lastReadAt: 100 },
      { id: 30, status: "idle", lastMessageAt: 500, lastReadAt: 100 },
    ]);
    useSessionStatusStore.getState().upsert(10, {
      agentStatus: "waiting",
      needsAttention: true,
    });
    renderHarness({ initialPath: "/chat" });

    // 无激活标签 -> 跳到第一个（审批 10）
    const ev = pressShiftCmdA();
    expect(ev.defaultPrevented).toBe(true);
    expect(activeSessionId()).toBe(10);
    expect(useSessionLocateStore.getState().request).toEqual({
      id: expect.any(Number),
      sessionId: 10,
      clearFilters: false,
    });
    // 不触碰审批状态
    expect(useSessionStatusStore.getState().statuses.get(10)).toMatchObject({
      agentStatus: "waiting",
      needsAttention: true,
    });

    // 再按 -> 跳到出错 20
    pressShiftCmdA();
    expect(activeSessionId()).toBe(20);
    expect(useSessionLocateStore.getState().request).toMatchObject({
      sessionId: 20,
      clearFilters: false,
    });

    // 再按 -> 跳到未读 30
    pressShiftCmdA();
    expect(activeSessionId()).toBe(30);
    expect(useSessionLocateStore.getState().request).toMatchObject({
      sessionId: 30,
      clearFilters: false,
    });

    // 再按 -> 末尾折回审批 10
    pressShiftCmdA();
    expect(activeSessionId()).toBe(10);
    expect(toast.info).not.toHaveBeenCalled();
  });

  it("Given 跳到的出错 / 未读对话打开后变为已读并退出列表 When 继续按 ⇧⌘A Then 从原位置往后走，走完才回到审批", () => {
    seedAgents([
      { id: 10, status: "waiting", needsAttention: true, lastMessageAt: 100 },
      { id: 21, status: "error", lastMessageAt: 400, lastReadAt: 0 },
      { id: 22, status: "error", lastMessageAt: 300, lastReadAt: 0 },
      { id: 31, status: "idle", lastMessageAt: 500, lastReadAt: 0 },
    ]);
    renderHarness({ initialPath: "/chat" });
    // 打开即已读：每次跳转后把目标的已读时间推到最后一条消息
    const jump = () => {
      pressShiftCmdA();
      const id = activeSessionId();
      if (id !== null) {
        act(() => {
          useSessionReadStore.setState((state) => ({
            overrides: new Map(state.overrides).set(id, 1_000),
          }));
        });
      }
      return id;
    };

    expect([jump(), jump(), jump(), jump(), jump()]).toEqual([
      10, 21, 22, 31, 10,
    ]);
  });

  it("Given 跳转后用户自己切到别的已读对话 When 按 ⇧⌘A Then 从第一个待处理开始", () => {
    seedAgents([
      { id: 10, status: "waiting", needsAttention: true, lastMessageAt: 100 },
      { id: 21, status: "error", lastMessageAt: 400, lastReadAt: 0 },
      { id: 40, status: "idle", lastMessageAt: 50, lastReadAt: 50 },
    ]);
    renderHarness({ initialPath: "/chat" });
    pressShiftCmdA();
    expect(activeSessionId()).toBe(10);

    act(() => useChatTabsStore.getState().openSession(40));
    pressShiftCmdA();
    expect(activeSessionId()).toBe(10);
  });

  it("Given 没有其它待处理的对话（列表空或仅当前对话待处理） When 按 ⇧⌘A Then 留在原处且弹出提示", () => {
    seedAgents([
      { id: 10, status: "waiting", needsAttention: true, lastMessageAt: 100 },
    ]);
    useChatTabsStore.getState().openSession(10);
    renderHarness({ initialPath: "/chat" });

    pressShiftCmdA();
    expect(activeSessionId()).toBe(10);
    expect(useSessionLocateStore.getState().request).toBeNull();
    expect(toast.info).toHaveBeenCalledWith("No other chats need attention");

    // 无任何待处理对话时同样停留并提示
    vi.mocked(toast.info).mockClear();
    seedAgents([
      { id: 10, status: "idle", lastMessageAt: 100, lastReadAt: 100 },
    ]);
    pressShiftCmdA();
    expect(activeSessionId()).toBe(10);
    expect(useSessionLocateStore.getState().request).toBeNull();
    expect(toast.info).toHaveBeenCalledWith("No other chats need attention");
  });

  it("Given 处于非对话页 When 按 ⇧⌘A Then 有待处理对话时切回 /chat 并打开，没有时留在原页并提示", () => {
    seedAgents([
      { id: 10, status: "waiting", needsAttention: true, lastMessageAt: 100 },
    ]);
    // 即使后台激活标签恰好是 10，在 /issues 上用户并没看着它，仍应切回 /chat 展示 10
    useChatTabsStore.getState().openSession(10);
    renderHarness({ initialPath: "/issues" });

    pressShiftCmdA();
    expect(screen.getByTestId("loc").textContent).toBe("/chat");
    expect(activeSessionId()).toBe(10);
    expect(useSessionLocateStore.getState().request).toMatchObject({
      sessionId: 10,
      clearFilters: false,
    });
    expect(toast.info).not.toHaveBeenCalled();
  });

  it("Given 处于非对话页且无待处理对话 When 按 ⇧⌘A Then 留在原页并弹出提示", () => {
    seedAgents([
      { id: 10, status: "idle", lastMessageAt: 100, lastReadAt: 100 },
    ]);
    renderHarness({ initialPath: "/issues" });

    pressShiftCmdA();
    expect(screen.getByTestId("loc").textContent).toBe("/issues");
    expect(useSessionLocateStore.getState().request).toBeNull();
    expect(toast.info).toHaveBeenCalledWith("No other chats need attention");
  });

  it("Given SessionNextPendingShortcuts 已挂载 When 各类会话 store 更新 Then 不触发组件重渲染（仅按键时读 store）", () => {
    const onRender = vi.fn();

    render(
      <MemoryRouter initialEntries={["/chat"]}>
        <Routes>
          <Route
            path="*"
            element={
              <ShortcutsProvider platform="darwin">
                <React.Profiler id="next-pending" onRender={onRender}>
                  <SessionNextPendingShortcuts />
                </React.Profiler>
              </ShortcutsProvider>
            }
          />
        </Routes>
      </MemoryRouter>,
    );

    const before = onRender.mock.calls.length;
    act(() => {
      seedAgents([
        { id: 10, status: "idle", lastMessageAt: 200, lastReadAt: 100 },
      ]);
      useSessionStatusStore.getState().upsert(10, {
        agentStatus: "waiting",
        needsAttention: true,
      });
      useSessionMetaStore.getState().bulkUpsert([[10, { lastMessageAt: 300 }]]);
      useSessionReadStore.getState().markRead(10, 150);
      useChatTabsStore.getState().openSession(99);
    });

    expect(onRender).toHaveBeenCalledTimes(before);
  });

  it("Given SessionNextPendingShortcuts 卸载后 When 按 ⇧⌘A Then 不再触发跳转且不拦截按键", () => {
    seedAgents([
      { id: 10, status: "waiting", needsAttention: true, lastMessageAt: 100 },
    ]);
    const { rerender } = renderHarness({ initialPath: "/chat", mounted: true });
    rerender(
      <MemoryRouter initialEntries={["/chat"]}>
        <Routes>
          <Route
            path="*"
            element={
              <ShortcutsProvider platform="darwin">
                <LocationProbe />
              </ShortcutsProvider>
            }
          />
        </Routes>
      </MemoryRouter>,
    );

    const ev = pressShiftCmdA();
    expect(ev.defaultPrevented).toBe(false);
    expect(activeSessionId()).toBeNull();
  });

  it("Given ⌘K 等外部调用 jumpToNextPendingSession When 存在待处理对话 Then 打开并可选导航且返回会话 id，否则提示并返回 null", () => {
    const navigate = vi.fn();
    expect(
      jumpToNextPendingSession({ pathname: "/issues", navigate }),
    ).toBeNull();
    expect(navigate).not.toHaveBeenCalled();
    expect(toast.info).toHaveBeenCalledTimes(1);

    vi.mocked(toast.info).mockClear();
    seedAgents([
      { id: 55, status: "error", lastMessageAt: 500, lastReadAt: 100 },
    ]);
    expect(jumpToNextPendingSession({ pathname: "/issues", navigate })).toBe(
      55,
    );
    expect(navigate).toHaveBeenCalledWith("/chat");
    expect(activeSessionId()).toBe(55);
    expect(useSessionLocateStore.getState().request).toMatchObject({
      sessionId: 55,
      clearFilters: false,
    });
    expect(toast.info).not.toHaveBeenCalled();
  });
});
