import { beforeEach, describe, expect, it, vi } from "vitest";

import {
  useActiveChatActionsStore,
  type ActiveChatActionsEntry,
} from "../active-chat-actions-store";

function makeEntry(
  overrides: Partial<ActiveChatActionsEntry> = {},
): ActiveChatActionsEntry {
  return {
    canGenerateTitle: true,
    titleRegenerating: false,
    canCopyLaunchCommand: true,
    rename: vi.fn(),
    regenerateTitle: vi.fn(),
    copyLaunchCommand: vi.fn(),
    ...overrides,
  };
}

describe("active-chat-actions-store", () => {
  beforeEach(() => {
    useActiveChatActionsStore.getState().__reset();
  });

  it("Given two ChatPanels registered for different sessions, When one unmounts, Then the other entry stays intact", () => {
    const ownerA = {};
    const ownerB = {};
    const entryA = makeEntry();
    const entryB = makeEntry({ canGenerateTitle: false });

    const store = useActiveChatActionsStore.getState();
    store.register(10, entryA, ownerA);
    store.register(20, entryB, ownerB);

    expect(useActiveChatActionsStore.getState().entries.get(10)).toBe(entryA);
    expect(useActiveChatActionsStore.getState().entries.get(20)).toBe(entryB);

    store.unregister(20, ownerB);

    expect(useActiveChatActionsStore.getState().entries.get(10)).toBe(entryA);
    expect(
      useActiveChatActionsStore.getState().entries.get(20),
    ).toBeUndefined();
  });

  it("Given a newer panel replaces the same sessionId registration, When the stale panel unregisters, Then it does not remove the newer registration", () => {
    const staleOwner = {};
    const freshOwner = {};
    const staleEntry = makeEntry();
    const freshEntry = makeEntry();

    const store = useActiveChatActionsStore.getState();
    store.register(42, staleEntry, staleOwner);
    store.register(42, freshEntry, freshOwner);

    store.unregister(42, staleOwner);

    expect(useActiveChatActionsStore.getState().entries.get(42)).toBe(
      freshEntry,
    );

    store.unregister(42, freshOwner);
    expect(
      useActiveChatActionsStore.getState().entries.get(42),
    ).toBeUndefined();
  });

  it("Given an identical registration from the same owner, When registered again, Then subscribers are not notified", () => {
    const owner = {};
    const entry = makeEntry();
    const listener = vi.fn();

    useActiveChatActionsStore.getState().register(7, entry, owner);
    const unsub = useActiveChatActionsStore.subscribe(listener);

    // 相同字段值的重注册不应产生新状态引用，避免渲染循环或流式期间波及命令面板。
    useActiveChatActionsStore.getState().register(7, { ...entry }, owner);

    expect(listener).not.toHaveBeenCalled();

    useActiveChatActionsStore
      .getState()
      .register(7, { ...entry, titleRegenerating: true }, owner);

    expect(listener).toHaveBeenCalledTimes(1);
    unsub();
  });
});
