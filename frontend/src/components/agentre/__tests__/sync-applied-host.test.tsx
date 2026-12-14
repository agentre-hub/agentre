// 另一台设备同步过来的东西要自己出现在左栏。
//
// 项目树没有任何推送通道，此前全靠已删除的项目页那条 1 秒轮询兜着；轮询随单一
// 会话索引一起删掉之后，同步下来的项目会一直不出现，直到用户碰巧做了点别的事。
// e2e 的 sync-client 冒烟就是这么红的。
import { render } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const handlers = new Map<string, (payload: unknown) => void>();
// unsubscribed：本组件自己那条订阅被退掉；offAll：EventsOff(name) 把这个事件名下
// **所有**组件的订阅一并清掉（组织页、设置面板也订阅了这两条事件）。
const unsubscribed: string[] = [];
const offAll: string[] = [];

vi.mock("../../../../wailsjs/runtime/runtime", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  EventsOn: (name: string, handler: (payload: unknown) => void) => {
    handlers.set(name, handler);
    return () => unsubscribed.push(name);
  },
  EventsOff: (name: string) => {
    offAll.push(name);
  },
}));

const reloadSidebarSources = vi.fn();
vi.mock("@/stores/sidebar-reload", () => ({
  reloadSidebarSources: () => reloadSidebarSources(),
}));

const listAutomationRuns = vi.fn();
vi.mock("../../../../wailsjs/go/app/App", () => ({
  ListAutomationRuns: (...args: unknown[]) => listAutomationRuns(...args),
}));

const chatAgentsState = {
  agents: [] as Array<{ sessionIds: number[] }>,
};
vi.mock("@/stores/chat-agents-store", () => ({
  useChatAgentsStore: {
    getState: () => chatAgentsState,
  },
}));

import { SyncAppliedHost } from "../sync-applied-host";

describe("SyncAppliedHost", () => {
  beforeEach(() => {
    handlers.clear();
    unsubscribed.length = 0;
    offAll.length = 0;
    reloadSidebarSources.mockClear();
    listAutomationRuns.mockReset();
    listAutomationRuns.mockResolvedValue([]);
    chatAgentsState.agents = [];
  });

  it("Given the host is mounted, When a sync round reports it landed something, Then the sidebar sources reload without waiting for the user to do anything", () => {
    render(<SyncAppliedHost />);

    handlers.get("sync:applied")?.(["project"]);

    expect(reloadSidebarSources).toHaveBeenCalledTimes(1);
  });

  it("Given the host unmounts, When it goes away, Then it takes only its own subscription with it", () => {
    const view = render(<SyncAppliedHost />);

    view.unmount();

    expect(unsubscribed).toContain("sync:applied");
    expect(offAll).toEqual([]);
  });

  it("Given the host is mounted, When a local write reports config:changed, Then the sidebar sources reload too", () => {
    render(<SyncAppliedHost />);

    handlers.get("config:changed")?.(["project"]);

    expect(reloadSidebarSources).toHaveBeenCalledTimes(1);
  });

  // 别的设备（浏览器控制台）把新对话派到这台桌面端上跑：会话行是本机新建的，但本机
  // 界面没有参与，sync:applied / config:changed 都不会发生。不接这一条，那条对话要等
  // 用户碰巧做点别的才出现在「随手对话」里（2026-11-19 线上）。
  it("Given the host is mounted, When a peer creates a session on this desktop, Then the sidebar sources reload", () => {
    render(<SyncAppliedHost />);

    handlers.get("chat:sessions-changed")?.(2);

    expect(reloadSidebarSources).toHaveBeenCalledTimes(1);
  });

  it("Given the host unmounts, When it goes away, Then it takes the config:changed subscription with it too", () => {
    const view = render(<SyncAppliedHost />);

    view.unmount();

    expect(unsubscribed).toContain("config:changed");
    expect(offAll).toEqual([]);
  });

  it("Given an automation run starts a new local session, When automation:changed fires repeatedly for that run, Then reloadSidebarSources is coalesced and called once per new session", async () => {
    vi.useFakeTimers();
    try {
      listAutomationRuns.mockResolvedValue([
        { id: 10, status: "running", session: { id: 42 } },
      ]);
      render(<SyncAppliedHost />);

      // Rapid burst from startRun (session update + source state update)
      handlers.get("automation:changed")?.({ automationId: 7 });
      handlers.get("automation:changed")?.({ automationId: 7 });
      await vi.runAllTimersAsync();

      expect(listAutomationRuns).toHaveBeenCalledTimes(1);
      expect(listAutomationRuns).toHaveBeenCalledWith(7, 1);
      expect(reloadSidebarSources).toHaveBeenCalledTimes(1);

      // Later phase transitions (waiting / completed) for the SAME session do NOT reload again
      listAutomationRuns.mockResolvedValue([
        { id: 10, status: "completed", session: { id: 42 } },
      ]);
      handlers.get("automation:changed")?.({ automationId: 7 });
      await vi.runAllTimersAsync();

      expect(reloadSidebarSources).toHaveBeenCalledTimes(1);
    } finally {
      vi.useRealTimers();
    }
  });

  it("Given automation:changed fires for CRUD, a remote run (session.id === 0), or a session already in chat-agents-store, Then reloadSidebarSources is NOT called", async () => {
    vi.useFakeTimers();
    try {
      chatAgentsState.agents = [{ sessionIds: [55] }];
      render(<SyncAppliedHost />);

      // CRUD with no runs
      listAutomationRuns.mockResolvedValueOnce([]);
      handlers.get("automation:changed")?.({ automationId: 1 });
      await vi.runAllTimersAsync();

      // Remote run (no local session id)
      listAutomationRuns.mockResolvedValueOnce([
        { id: 0, status: "running", session: { id: 0, conversationId: "c1" } },
      ]);
      handlers.get("automation:changed")?.({ automationId: 2 });
      await vi.runAllTimersAsync();

      // Session already present in sidebar store
      listAutomationRuns.mockResolvedValueOnce([
        { id: 11, status: "completed", session: { id: 55 } },
      ]);
      handlers.get("automation:changed")?.({ automationId: 3 });
      await vi.runAllTimersAsync();

      expect(reloadSidebarSources).not.toHaveBeenCalled();
    } finally {
      vi.useRealTimers();
    }
  });
  it("Given automation:changed carries only an automationId today, When a payload with a stray sessionId arrives, Then it is ignored instead of reloading the sidebar", async () => {
    vi.useFakeTimers();
    try {
      render(<SyncAppliedHost />);

      // 发布方只发 {automationId}：载荷里的 sessionId 不是契约的一部分，不能被当成
      // 「本机新开了会话」的捷径。
      handlers.get("automation:changed")?.({ sessionId: 42 });
      await vi.runAllTimersAsync();

      expect(listAutomationRuns).not.toHaveBeenCalled();
      expect(reloadSidebarSources).not.toHaveBeenCalled();
    } finally {
      vi.useRealTimers();
    }
  });

  it("Given one automation has already opened two sessions, When an older session shows up again as its latest run, Then the host only remembers the latest session per automation and reloads again", async () => {
    vi.useFakeTimers();
    try {
      render(<SyncAppliedHost />);

      listAutomationRuns.mockResolvedValueOnce([
        { id: 10, status: "running", session: { id: 42 } },
      ]);
      handlers.get("automation:changed")?.({ automationId: 7 });
      await vi.runAllTimersAsync();
      expect(reloadSidebarSources).toHaveBeenCalledTimes(1);

      listAutomationRuns.mockResolvedValueOnce([
        { id: 11, status: "running", session: { id: 43 } },
      ]);
      handlers.get("automation:changed")?.({ automationId: 7 });
      await vi.runAllTimersAsync();
      expect(reloadSidebarSources).toHaveBeenCalledTimes(2);

      // 只记每条自动化最近一次看到的会话（今天 42，上面刚变成 43），所以再次看到 42 时
      // 不能把它当成「已经处理过」而悄悄跳过刷新。
      listAutomationRuns.mockResolvedValueOnce([
        { id: 12, status: "running", session: { id: 42 } },
      ]);
      handlers.get("automation:changed")?.({ automationId: 7 });
      await vi.runAllTimersAsync();
      expect(reloadSidebarSources).toHaveBeenCalledTimes(3);
    } finally {
      vi.useRealTimers();
    }
  });
});
