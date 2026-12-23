import { act, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { useSessionLocateStore } from "@/stores/session-locate-store";

import { ShortcutsProvider } from "../../shortcuts/shortcuts-provider";
import {
  SessionLocateShortcuts,
  locateActiveSession,
} from "../session-locate-shortcuts";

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
              {mounted ? <SessionLocateShortcuts /> : null}
            </ShortcutsProvider>
          }
        />
      </Routes>
    </MemoryRouter>,
  );
}

function pressShiftCmdE() {
  const event = new KeyboardEvent("keydown", {
    key: "E",
    metaKey: true,
    shiftKey: true,
    cancelable: true,
  });
  act(() => {
    window.dispatchEvent(event);
  });
  return event;
}

describe("SessionLocateShortcuts · ⇧⌘E 在列表中定位", () => {
  beforeEach(() => {
    localStorage.clear();
    useSessionLocateStore.getState().__reset();
    useChatTabsStore.setState({ tabs: [], activeTabId: null, closedTabs: [] });
  });

  afterEach(() => {
    localStorage.clear();
  });

  it("Given 对话页激活的是本机已保存对话 When 按 ⇧⌘E Then 发出 clearFilters=true 的定位请求且停留在 /chat", () => {
    useChatTabsStore.getState().openSessionInNewTab(42);
    renderHarness({ initialPath: "/chat" });

    const ev = pressShiftCmdE();
    expect(ev.defaultPrevented).toBe(true);
    expect(useSessionLocateStore.getState().request).toEqual({
      id: expect.any(Number),
      sessionId: 42,
      clearFilters: true,
    });
    expect(screen.getByTestId("loc").textContent).toBe("/chat");
  });

  it("Given 处于非对话页且激活的是本机已保存对话 When 按 ⇧⌘E Then 先跳回 /chat 并发出定位请求", () => {
    useChatTabsStore.getState().openSessionInNewTab(77);
    renderHarness({ initialPath: "/issues" });

    pressShiftCmdE();
    expect(screen.getByTestId("loc").textContent).toBe("/chat");
    expect(useSessionLocateStore.getState().request).toEqual({
      id: expect.any(Number),
      sessionId: 77,
      clearFilters: true,
    });
  });

  it("Given 当前标签不是本机已保存对话（无标签 / 新建未发送 / 终端 / 远端 peer） When 按 ⇧⌘E Then 不做任何事也不跳转", () => {
    renderHarness({ initialPath: "/issues" });

    // 无标签
    pressShiftCmdE();
    expect(useSessionLocateStore.getState().request).toBeNull();
    expect(screen.getByTestId("loc").textContent).toBe("/issues");

    // 新建未发送标签
    act(() => useChatTabsStore.getState().openNewSession(1, 2, ""));
    pressShiftCmdE();
    expect(useSessionLocateStore.getState().request).toBeNull();
    expect(screen.getByTestId("loc").textContent).toBe("/issues");

    // 终端标签
    act(() => useChatTabsStore.getState().openTerminal(1, "", ""));
    pressShiftCmdE();
    expect(useSessionLocateStore.getState().request).toBeNull();
    expect(screen.getByTestId("loc").textContent).toBe("/issues");

    // 远端 peer 标签
    act(() =>
      useChatTabsStore.getState().openPeerTab({
        fingerprint: "fp-1",
        conversationId: "conv-1",
        deviceName: "Box",
      }),
    );
    pressShiftCmdE();
    expect(useSessionLocateStore.getState().request).toBeNull();
    expect(screen.getByTestId("loc").textContent).toBe("/issues");
  });

  it("Given SessionLocateShortcuts 卸载后 When 按 ⇧⌘E Then 不再触发定位且不拦截按键", () => {
    useChatTabsStore.getState().openSessionInNewTab(42);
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

    const ev = pressShiftCmdE();
    expect(ev.defaultPrevented).toBe(false);
    expect(useSessionLocateStore.getState().request).toBeNull();
  });

  it("Given ⌘K 等外部调用 locateActiveSession When 激活本机会话 Then 可选导航并返回 true，否则返回 false", () => {
    const navigate = vi.fn();
    expect(locateActiveSession({ pathname: "/issues", navigate })).toBe(false);
    expect(navigate).not.toHaveBeenCalled();

    useChatTabsStore.getState().openSessionInNewTab(55);
    expect(locateActiveSession({ pathname: "/issues", navigate })).toBe(true);
    expect(navigate).toHaveBeenCalledWith("/chat");
    expect(useSessionLocateStore.getState().request).toMatchObject({
      sessionId: 55,
      clearFilters: true,
    });
  });
});
