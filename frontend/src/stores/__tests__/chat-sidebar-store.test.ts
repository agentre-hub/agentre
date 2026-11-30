import { beforeEach, describe, expect, it } from "vitest";

import { useChatSidebarStore } from "../chat-sidebar-store";

describe("chat-sidebar-store", () => {
  beforeEach(() => {
    localStorage.clear();
    useChatSidebarStore.setState({ showIgnored: false });
  });

  it("defaults showIgnored to false and persists a toggle", () => {
    expect(useChatSidebarStore.getState().showIgnored).toBe(false);
    useChatSidebarStore.getState().setShowIgnored(true);
    expect(useChatSidebarStore.getState().showIgnored).toBe(true);
    expect(localStorage.getItem("chat-sidebar-state")).toContain(
      '"showIgnored":true',
    );
  });

  it("keeps the preference and ignores unknown persisted fields, without writing them back", async () => {
    localStorage.setItem(
      "chat-sidebar-state",
      JSON.stringify({
        state: { somethingElse: "x", showIgnored: true },
        version: 0,
      }),
    );
    await useChatSidebarStore.persist.rehydrate();

    const state = useChatSidebarStore.getState() as Record<string, unknown>;
    expect(state.somethingElse).toBeUndefined();
    expect(useChatSidebarStore.getState().showIgnored).toBe(true);
    useChatSidebarStore.getState().setShowIgnored(false);
    expect(localStorage.getItem("chat-sidebar-state")).not.toContain(
      "somethingElse",
    );
  });

  it("falls back to hiding ignored entries when the persisted state has no flag", async () => {
    localStorage.setItem(
      "chat-sidebar-state",
      JSON.stringify({
        state: {},
        version: 0,
      }),
    );
    await useChatSidebarStore.persist.rehydrate();
    expect(useChatSidebarStore.getState().showIgnored).toBe(false);
  });

  it("falls back to hiding ignored entries when the persisted flag is not a boolean", async () => {
    localStorage.setItem(
      "chat-sidebar-state",
      JSON.stringify({
        state: { showIgnored: "yes" },
        version: 0,
      }),
    );
    await useChatSidebarStore.persist.rehydrate();
    expect(useChatSidebarStore.getState().showIgnored).toBe(false);
  });
});
