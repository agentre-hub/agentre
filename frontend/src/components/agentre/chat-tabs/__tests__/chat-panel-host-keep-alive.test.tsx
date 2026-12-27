import { act, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, expect, it, vi } from "vitest";

import { KeepAlive } from "@agentre-hub/agentre-ui";
import { useChatTabsStore } from "@/stores/chat-tabs-store";

import { ChatPanelHost } from "../chat-panel-host";

vi.mock("../../../../../wailsjs/runtime/runtime", async (importOriginal) => ({
  ...(await importOriginal<
    typeof import("../../../../../wailsjs/runtime/runtime")
  >()),
  EventsOn: vi.fn(() => () => {}),
}));

// 每条对话都放着同一台设备上的同一个应用。
vi.mock("../../chat-panel", () => ({
  ChatPanel: ({ sessionId }: { sessionId: number }) => (
    <section aria-label={`session ${sessionId}`}>
      <KeepAlive id="app@mac" idleMs={5 * 60 * 1000}>
        <button type="button">app</button>
      </KeepAlive>
    </section>
  ),
}));

beforeEach(() => {
  useChatTabsStore.setState({ tabs: [], activeTabId: null });
});

it("Given 两条对话用同一台设备的同一个应用, When 打开第二条并关掉第一条的标签页, Then 应用还是原来那一份", () => {
  act(() => useChatTabsStore.getState().openSessionInNewTab(901));
  render(
    <MemoryRouter>
      <ChatPanelHost />
    </MemoryRouter>,
  );
  const app = screen.getByText("app");
  const first = useChatTabsStore.getState().activeTabId!;

  act(() => useChatTabsStore.getState().openSessionInNewTab(902));
  act(() => useChatTabsStore.getState().closeTab(first));

  expect(document.querySelector('[aria-label="session 901"]')).toBeNull();
  expect(screen.getByText("app")).toBe(app);
});
