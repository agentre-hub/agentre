import { beforeEach, describe, expect, it } from "vitest";

import { useChatSidebarStore } from "../chat-sidebar-store";

describe("chat-sidebar-store", () => {
  beforeEach(() => {
    localStorage.clear();
    useChatSidebarStore.setState({ showIgnored: false, changesView: "tree" });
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

  it("Given 从没选过, When 读「变更」的显示方式, Then 是树；选了列表就记住", async () => {
    localStorage.setItem(
      "chat-sidebar-state",
      JSON.stringify({ state: { showIgnored: true }, version: 0 }),
    );
    await useChatSidebarStore.persist.rehydrate();
    expect(useChatSidebarStore.getState().changesView).toBe("tree");

    useChatSidebarStore.getState().setChangesView("list");
    await useChatSidebarStore.persist.rehydrate();
    expect(useChatSidebarStore.getState().changesView).toBe("list");
  });

  it("falls back to the tree when the persisted changes view is not a known one", async () => {
    localStorage.setItem(
      "chat-sidebar-state",
      JSON.stringify({ state: { changesView: "grid" }, version: 0 }),
    );
    await useChatSidebarStore.persist.rehydrate();
    expect(useChatSidebarStore.getState().changesView).toBe("tree");
  });
});
