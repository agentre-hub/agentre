import { act, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const appMocks = vi.hoisted(() => ({
  ListChatSessionsByIDs: vi.fn(),
  ProjectListTree: vi.fn(),
}));
vi.mock("../../../../../wailsjs/go/app/App", () => appMocks);

import {
  __setNextIdFactoryForTesting,
  __setNowForTesting,
  useChatTabsStore,
} from "@/stores/chat-tabs-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";

import { ChatTabsShortcuts } from "../chat-tabs-scope";
import { ShortcutsProvider } from "../shortcuts-provider";

function LocationProbe() {
  const loc = useLocation();
  return <span data-testid="loc">{loc.pathname}</span>;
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
              {mounted ? <ChatTabsShortcuts /> : null}
            </ShortcutsProvider>
          }
        />
      </Routes>
    </MemoryRouter>,
  );
}

function pressShiftCmdT() {
  const event = new KeyboardEvent("keydown", {
    key: "T",
    metaKey: true,
    shiftKey: true,
    cancelable: true,
  });
  act(() => {
    window.dispatchEvent(event);
  });
  return event;
}

describe("ChatTabsShortcuts · ⇧⌘T 重新打开刚关闭的标签", () => {
  beforeEach(() => {
    localStorage.clear();
    appMocks.ListChatSessionsByIDs.mockReset();
    appMocks.ProjectListTree.mockReset();
    appMocks.ProjectListTree.mockResolvedValue([]);
    useSessionMetaStore.getState().__reset();
    useChatTabsStore.setState({
      tabs: [],
      activeTabId: null,
      closedTabs: [],
    });
    let nid = 1;
    __setNextIdFactoryForTesting(() => `t${nid++}`);
    __setNowForTesting(() => 4000);
  });

  afterEach(() => {
    localStorage.clear();
  });

  it("Given 对话页已关闭一个会话标签 When 按 ⇧⌘T Then 重新打开该标签并激活", async () => {
    useChatTabsStore.getState().openSessionInNewTab(42);
    const id = useChatTabsStore.getState().tabs[0].id;
    useChatTabsStore.getState().closeTab(id);

    appMocks.ListChatSessionsByIDs.mockResolvedValue({
      sessions: [{ id: 42 }],
    });

    renderHarness({ initialPath: "/chat" });
    const ev = pressShiftCmdT();
    expect(ev.defaultPrevented).toBe(true);

    await waitFor(() => {
      expect(useChatTabsStore.getState().tabs).toHaveLength(1);
    });
    expect(useChatTabsStore.getState().tabs[0].meta).toEqual({
      kind: "session",
      sessionId: 42,
    });
    expect(screen.getByTestId("loc").textContent).toBe("/chat");
  });

  it("Given 处于非对话页且存在已关闭标签 When 按 ⇧⌘T Then 恢复标签并跳转到 /chat", async () => {
    useChatTabsStore.getState().openSessionInNewTab(77);
    const id = useChatTabsStore.getState().tabs[0].id;
    useChatTabsStore.getState().closeTab(id);

    appMocks.ListChatSessionsByIDs.mockResolvedValue({
      sessions: [{ id: 77 }],
    });

    renderHarness({ initialPath: "/issues" });
    expect(screen.getByTestId("loc").textContent).toBe("/issues");

    pressShiftCmdT();

    await waitFor(() => {
      expect(screen.getByTestId("loc").textContent).toBe("/chat");
    });
    expect(useChatTabsStore.getState().tabs[0].meta).toEqual({
      kind: "session",
      sessionId: 77,
    });
  });

  it("Given 处于非对话页且关闭栈为空 When 按 ⇧⌘T Then 不做任何事且留在原页面", async () => {
    renderHarness({ initialPath: "/issues" });
    pressShiftCmdT();

    await act(async () => {
      await Promise.resolve();
    });

    expect(useChatTabsStore.getState().tabs).toHaveLength(0);
    expect(screen.getByTestId("loc").textContent).toBe("/issues");
  });

  it("Given ChatTabsShortcuts 卸载后 When 按 ⇧⌘T Then 不再触发恢复且不拦截按键", async () => {
    useChatTabsStore.getState().openSessionInNewTab(99);
    const id = useChatTabsStore.getState().tabs[0].id;
    useChatTabsStore.getState().closeTab(id);

    appMocks.ListChatSessionsByIDs.mockResolvedValue({
      sessions: [{ id: 99 }],
    });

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

    const ev = pressShiftCmdT();
    expect(ev.defaultPrevented).toBe(false);
    await act(async () => {
      await Promise.resolve();
    });
    expect(useChatTabsStore.getState().tabs).toHaveLength(0);
    expect(appMocks.ListChatSessionsByIDs).not.toHaveBeenCalled();
  });
});
