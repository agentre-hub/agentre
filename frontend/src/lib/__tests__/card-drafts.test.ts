import { beforeEach, describe, expect, it, vi } from "vitest";

import {
  CARD_DRAFT_STORAGE_PREFIX,
  MAX_CARD_DRAFTS,
  clearAllCardDrafts,
  loadCardDraft,
  loadScopedCardDraft,
  saveCardDraft,
  saveScopedCardDraft,
} from "../card-drafts";

describe("card-drafts (localStorage LRU store)", () => {
  beforeEach(() => {
    localStorage.clear();
    vi.restoreAllMocks();
  });

  it("Given no stored draft, When loadCardDraft is called, Then it returns undefined", () => {
    expect(loadCardDraft("card-draft:1:2:d:0")).toBeUndefined();
    expect(loadCardDraft("")).toBeUndefined();
  });

  it("Given a saved draft, When reloaded and cleared with null or empty object, Then it persists and deletes cleanly", () => {
    saveCardDraft("card-draft:1:2:d:0", { tb: 8, region: "us" });
    expect(loadCardDraft("card-draft:1:2:d:0")).toEqual({
      tb: 8,
      region: "us",
    });

    saveCardDraft("card-draft:1:2:d:0", null);
    expect(loadCardDraft("card-draft:1:2:d:0")).toBeUndefined();

    saveCardDraft("card-draft:1:2:d:0", { tb: 12 });
    saveCardDraft("card-draft:1:2:d:0", {});
    expect(loadCardDraft("card-draft:1:2:d:0")).toBeUndefined();
  });

  it("Given scoped drafts for two conversations with the same card key, When saved, Then they remain isolated", () => {
    saveScopedCardDraft("conv-a", "card-draft:-1:2:d:0", { tb: 4 });
    saveScopedCardDraft("conv-b", "card-draft:-1:2:d:0", { tb: 16 });

    expect(loadScopedCardDraft("conv-a", "card-draft:-1:2:d:0")).toEqual({
      tb: 4,
    });
    expect(loadScopedCardDraft("conv-b", "card-draft:-1:2:d:0")).toEqual({
      tb: 16,
    });
  });

  it("Given more drafts than MAX_CARD_DRAFTS, When saving new drafts, Then least-recently-used entries are evicted", () => {
    for (let i = 0; i < MAX_CARD_DRAFTS; i += 1) {
      saveCardDraft(`k-${i}`, { i });
    }
    // 访问 k-0 让它变成最新使用，k-1 成为最久未使用。
    expect(loadCardDraft("k-0")).toEqual({ i: 0 });

    saveCardDraft("k-overflow", { i: MAX_CARD_DRAFTS });

    expect(loadCardDraft("k-1")).toBeUndefined();
    expect(loadCardDraft("k-0")).toEqual({ i: 0 });
    expect(loadCardDraft("k-overflow")).toEqual({ i: MAX_CARD_DRAFTS });
  });

  it("Given corrupted JSON or storage failures, When reading or writing, Then it degrades silently without throwing", () => {
    localStorage.setItem(`${CARD_DRAFT_STORAGE_PREFIX}bad`, "{not-json");
    expect(loadCardDraft("bad")).toBeUndefined();

    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("QuotaExceededError");
    });
    expect(() => saveCardDraft("k-quota", { a: 1 })).not.toThrow();
  });

  it("Given unrelated localStorage keys alongside drafts, When clearAllCardDrafts runs, Then only card drafts are removed", () => {
    localStorage.setItem("agentre.theme", "dark");
    saveCardDraft("k-1", { a: 1 });
    saveScopedCardDraft("conv-1", "k-2", { b: 2 });

    clearAllCardDrafts();

    expect(loadCardDraft("k-1")).toBeUndefined();
    expect(loadScopedCardDraft("conv-1", "k-2")).toBeUndefined();
    expect(localStorage.getItem("agentre.theme")).toBe("dark");
  });
});
