import { beforeEach, describe, expect, it, vi } from "vitest";

import {
  LOCAL_DRAFT_STORAGE_PREFIX,
  MAX_LOCAL_DRAFTS,
  listLocalDraftKeys,
  loadLocalDraft,
  removeLocalDraftsByPrefix,
  saveLocalDraft,
} from "../local-drafts";

describe("local-drafts (localStorage LRU store)", () => {
  beforeEach(() => {
    localStorage.clear();
    vi.restoreAllMocks();
  });

  it("Given no stored draft, When loadLocalDraft is called, Then it returns undefined", () => {
    expect(loadLocalDraft("draft:1:2:d:0")).toBeUndefined();
    expect(loadLocalDraft("")).toBeUndefined();
  });

  it("Given a saved draft, When reloaded and cleared with null or empty object, Then it persists and deletes cleanly", () => {
    saveLocalDraft("draft:1:2:d:0", { tb: 8, region: "us" });
    expect(loadLocalDraft("draft:1:2:d:0")).toEqual({
      tb: 8,
      region: "us",
    });

    saveLocalDraft("draft:1:2:d:0", null);
    expect(loadLocalDraft("draft:1:2:d:0")).toBeUndefined();

    saveLocalDraft("draft:1:2:d:0", { tb: 12 });
    saveLocalDraft("draft:1:2:d:0", {});
    expect(loadLocalDraft("draft:1:2:d:0")).toBeUndefined();
  });

  it("Given drafts under different prefixes, When listing or removing by prefix, Then only matching entries are affected", () => {
    localStorage.setItem("agentre.theme", "dark");
    saveLocalDraft("memory:a", { add: "x" });
    saveLocalDraft("memory:b", { add: "y" });
    saveLocalDraft("surface:s:1:k", { v: 1 });

    expect(listLocalDraftKeys("memory:").sort()).toEqual([
      "memory:a",
      "memory:b",
    ]);

    removeLocalDraftsByPrefix("surface:s:1:");
    expect(loadLocalDraft("surface:s:1:k")).toBeUndefined();
    expect(loadLocalDraft("memory:a")).toEqual({ add: "x" });
    expect(localStorage.getItem("agentre.theme")).toBe("dark");
  });

  it("Given more drafts than MAX_LOCAL_DRAFTS, When saving new drafts, Then least-recently-used entries are evicted", () => {
    for (let i = 0; i < MAX_LOCAL_DRAFTS; i += 1) {
      saveLocalDraft(`k-${i}`, { i });
    }
    // 访问 k-0 让它变成最新使用，k-1 成为最久未使用。
    expect(loadLocalDraft("k-0")).toEqual({ i: 0 });

    saveLocalDraft("k-overflow", { i: MAX_LOCAL_DRAFTS });

    expect(loadLocalDraft("k-1")).toBeUndefined();
    expect(loadLocalDraft("k-0")).toEqual({ i: 0 });
    expect(loadLocalDraft("k-overflow")).toEqual({ i: MAX_LOCAL_DRAFTS });
  });

  it("Given corrupted JSON or storage failures, When reading or writing, Then it degrades silently without throwing", () => {
    localStorage.setItem(`${LOCAL_DRAFT_STORAGE_PREFIX}bad`, "{not-json");
    expect(loadLocalDraft("bad")).toBeUndefined();

    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("QuotaExceededError");
    });
    expect(() => saveLocalDraft("k-quota", { a: 1 })).not.toThrow();
  });
});
