import { beforeEach, describe, expect, it, vi } from "vitest";

const appMocks = vi.hoisted(() => ({
  ListChatSessionsByIDs: vi.fn(),
}));
vi.mock("../../../wailsjs/go/app/App", () => appMocks);

import {
  __setNextIdFactoryForTesting,
  __setNowForTesting,
  selectHasClosedTabs,
  useChatTabsStore,
} from "../chat-tabs-store";
import { reopenClosedTab } from "../reopen-closed-tab";

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

describe("reopenClosedTab", () => {
  beforeEach(() => {
    localStorage.clear();
    appMocks.ListChatSessionsByIDs.mockReset();
    useChatTabsStore.setState({
      tabs: [],
      activeTabId: null,
      closedTabs: [],
    });
    let nid = 1;
    __setNextIdFactoryForTesting(() => `t${nid++}`);
    __setNowForTesting(() => 3000);
  });

  it("Given 栈为空 When reopenClosedTab Then 返回 null 且不查后端", async () => {
    const reopened = await reopenClosedTab();
    expect(reopened).toBeNull();
    expect(appMocks.ListChatSessionsByIDs).not.toHaveBeenCalled();
  });

  it("Given 栈顶会话存在 When reopenClosedTab Then 校验后插回原位为普通标签并激活、移出栈", async () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    useChatTabsStore.getState().openSessionInNewTab(3);
    const secondId = useChatTabsStore.getState().tabs[1].id;
    useChatTabsStore.getState().closeTab(secondId);

    appMocks.ListChatSessionsByIDs.mockResolvedValueOnce({
      sessions: [{ id: 2 }],
    });

    const reopened = await reopenClosedTab();
    expect(appMocks.ListChatSessionsByIDs).toHaveBeenCalledWith({ ids: [2] });
    expect(reopened).not.toBeNull();
    expect(reopened?.meta).toEqual({ kind: "session", sessionId: 2 });
    expect(reopened?.isPreview).toBe(false);
    expect(reopened?.isPinned).toBe(false);
    expect(
      useChatTabsStore
        .getState()
        .tabs.map((t) => (t.meta as { sessionId: number }).sessionId),
    ).toEqual([1, 2, 3]);
    expect(useChatTabsStore.getState().activeTabId).toBe(reopened?.id);
    expect(selectHasClosedTabs(useChatTabsStore.getState())).toBe(false);
  });

  it("Given 栈顶是远端 peer 标签 When reopenClosedTab Then 直接恢复且不调用 ListChatSessionsByIDs", async () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openPeerTab({
      fingerprint: "fp-remote",
      conversationId: "conv-remote",
      deviceName: "Workstation",
      title: "远端会话",
    });
    const peerId = useChatTabsStore.getState().tabs[1].id;
    useChatTabsStore.getState().closeTab(peerId);

    const reopened = await reopenClosedTab();
    expect(appMocks.ListChatSessionsByIDs).not.toHaveBeenCalled();
    expect(reopened?.meta).toEqual({
      kind: "peer",
      fingerprint: "fp-remote",
      conversationId: "conv-remote",
      deviceName: "Workstation",
    });
    expect(reopened?.title).toBe("远端会话");
    expect(useChatTabsStore.getState().activeTabId).toBe(reopened?.id);
    expect(selectHasClosedTabs(useChatTabsStore.getState())).toBe(false);
  });

  it("Given 栈顶会话已被删除 When reopenClosedTab Then 跳过它并继续找回下一条存在的会话", async () => {
    useChatTabsStore.getState().openSessionInNewTab(10);
    useChatTabsStore.getState().openSessionInNewTab(20);
    const [t10, t20] = useChatTabsStore.getState().tabs;
    useChatTabsStore.getState().closeTab(t10.id);
    useChatTabsStore.getState().closeTab(t20.id);

    appMocks.ListChatSessionsByIDs.mockResolvedValueOnce({
      sessions: [],
    }).mockResolvedValueOnce({ sessions: [{ id: 10 }] });

    const reopened = await reopenClosedTab();
    expect(appMocks.ListChatSessionsByIDs).toHaveBeenNthCalledWith(1, {
      ids: [20],
    });
    expect(appMocks.ListChatSessionsByIDs).toHaveBeenNthCalledWith(2, {
      ids: [10],
    });
    expect(reopened?.meta).toEqual({ kind: "session", sessionId: 10 });
    expect(useChatTabsStore.getState().tabs).toHaveLength(1);
    expect(selectHasClosedTabs(useChatTabsStore.getState())).toBe(false);
  });

  it("Given 栈中会话全部已删除 When reopenClosedTab Then 清空栈并返回 null", async () => {
    useChatTabsStore.getState().openSessionInNewTab(10);
    useChatTabsStore.getState().openSessionInNewTab(20);
    const [t10, t20] = useChatTabsStore.getState().tabs;
    useChatTabsStore.getState().closeTab(t10.id);
    useChatTabsStore.getState().closeTab(t20.id);

    appMocks.ListChatSessionsByIDs.mockResolvedValue({ sessions: [] });

    const reopened = await reopenClosedTab();
    expect(reopened).toBeNull();
    expect(useChatTabsStore.getState().tabs).toHaveLength(0);
    expect(selectHasClosedTabs(useChatTabsStore.getState())).toBe(false);
  });

  it("Given ListChatSessionsByIDs 查询报错 When reopenClosedTab Then 仍然恢复该标签", async () => {
    useChatTabsStore.getState().openSessionInNewTab(42);
    const id = useChatTabsStore.getState().tabs[0].id;
    useChatTabsStore.getState().closeTab(id);

    appMocks.ListChatSessionsByIDs.mockRejectedValueOnce(new Error("db busy"));

    const reopened = await reopenClosedTab();
    expect(reopened?.meta).toEqual({ kind: "session", sessionId: 42 });
    expect(useChatTabsStore.getState().tabs).toHaveLength(1);
    expect(useChatTabsStore.getState().activeTabId).toBe(reopened?.id);
  });

  it("Given 栈顶会话已经处于打开状态 When reopenClosedTab Then 只激活已有标签、不重复打开且移除该栈项", async () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    const t1Id = useChatTabsStore.getState().tabs[0].id;
    useChatTabsStore.getState().closeTab(t1Id);
    // 又从别处打开了 session 1，然后切回 session 2
    useChatTabsStore.getState().openSessionInNewTab(1);
    const reopenedViaSidebar = useChatTabsStore
      .getState()
      .tabs.find((t) => t.meta.kind === "session" && t.meta.sessionId === 1)!;
    const t2 = useChatTabsStore
      .getState()
      .tabs.find((t) => t.meta.kind === "session" && t.meta.sessionId === 2)!;
    useChatTabsStore.getState().setActive(t2.id);

    const reopened = await reopenClosedTab();
    expect(appMocks.ListChatSessionsByIDs).not.toHaveBeenCalled();
    expect(reopened?.id).toBe(reopenedViaSidebar.id);
    expect(useChatTabsStore.getState().tabs).toHaveLength(2);
    expect(useChatTabsStore.getState().activeTabId).toBe(reopenedViaSidebar.id);
    expect(selectHasClosedTabs(useChatTabsStore.getState())).toBe(false);
  });

  it("Given 两条已关闭会话且查询较慢 When 快速连按两次 reopenClosedTab Then 按序各找回一条，既不重复也不丢失", async () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    const [t1, t2] = useChatTabsStore.getState().tabs;
    useChatTabsStore.getState().closeTab(t1.id);
    useChatTabsStore.getState().closeTab(t2.id);

    const firstLookup = deferred<{ sessions: Array<{ id: number }> }>();
    const secondLookup = deferred<{ sessions: Array<{ id: number }> }>();
    appMocks.ListChatSessionsByIDs.mockReturnValueOnce(
      firstLookup.promise,
    ).mockReturnValueOnce(secondLookup.promise);

    const p1 = reopenClosedTab();
    const p2 = reopenClosedTab();

    // 第一次查询尚未返回前，不会发出第二次重复查同一条
    expect(appMocks.ListChatSessionsByIDs).toHaveBeenCalledTimes(1);
    expect(appMocks.ListChatSessionsByIDs).toHaveBeenCalledWith({ ids: [2] });

    firstLookup.resolve({ sessions: [{ id: 2 }] });
    const r1 = await p1;
    expect(r1?.meta).toEqual({ kind: "session", sessionId: 2 });

    secondLookup.resolve({ sessions: [{ id: 1 }] });
    const r2 = await p2;
    expect(r2?.meta).toEqual({ kind: "session", sessionId: 1 });

    expect(
      useChatTabsStore
        .getState()
        .tabs.map((t) => (t.meta as { sessionId: number }).sessionId),
    ).toEqual([1, 2]);
    expect(useChatTabsStore.getState().activeTabId).toBe(r2?.id);
    expect(selectHasClosedTabs(useChatTabsStore.getState())).toBe(false);
  });

  it("Given 仅有一条已关闭会话且查询较慢 When 快速连按两次 reopenClosedTab Then 只恢复一次且第二次返回 null", async () => {
    useChatTabsStore.getState().openSessionInNewTab(7);
    const id = useChatTabsStore.getState().tabs[0].id;
    useChatTabsStore.getState().closeTab(id);

    const lookup = deferred<{ sessions: Array<{ id: number }> }>();
    appMocks.ListChatSessionsByIDs.mockReturnValueOnce(lookup.promise);

    const p1 = reopenClosedTab();
    const p2 = reopenClosedTab();

    lookup.resolve({ sessions: [{ id: 7 }] });
    const [r1, r2] = await Promise.all([p1, p2]);

    expect(r1?.meta).toEqual({ kind: "session", sessionId: 7 });
    expect(r2).toBeNull();
    expect(appMocks.ListChatSessionsByIDs).toHaveBeenCalledTimes(1);
    expect(useChatTabsStore.getState().tabs).toHaveLength(1);
  });

  it("Given closeTabsToRight 关闭右侧多条会话 When 连续调用 reopenClosedTab Then 从左往右逐个找回", async () => {
    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    useChatTabsStore.getState().openSessionInNewTab(3);
    const firstId = useChatTabsStore.getState().tabs[0].id;
    useChatTabsStore.getState().closeTabsToRight(firstId);

    appMocks.ListChatSessionsByIDs.mockImplementation(
      async (req: { ids: number[] }) => ({
        sessions: req.ids.map((id) => ({ id })),
      }),
    );

    const first = await reopenClosedTab();
    expect(first?.meta).toEqual({ kind: "session", sessionId: 2 });
    expect(
      useChatTabsStore
        .getState()
        .tabs.map((t) => (t.meta as { sessionId: number }).sessionId),
    ).toEqual([1, 2]);

    const second = await reopenClosedTab();
    expect(second?.meta).toEqual({ kind: "session", sessionId: 3 });
    expect(
      useChatTabsStore
        .getState()
        .tabs.map((t) => (t.meta as { sessionId: number }).sessionId),
    ).toEqual([1, 2, 3]);
  });
});
