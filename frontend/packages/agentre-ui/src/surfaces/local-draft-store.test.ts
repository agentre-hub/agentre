import { beforeEach, describe, expect, it, vi } from "vitest";

import {
  LOCAL_DRAFT_STORAGE_PREFIX,
  MAX_LOCAL_DRAFTS,
  createLocalDraftStore,
} from "./local-draft-store";

function createMemoryStorage(): Storage {
  const data = new Map<string, string>();
  return {
    get length() {
      return data.size;
    },
    clear() {
      data.clear();
    },
    getItem(key: string) {
      return data.has(key) ? data.get(key)! : null;
    },
    key(index: number) {
      return Array.from(data.keys())[index] ?? null;
    },
    removeItem(key: string) {
      data.delete(key);
    },
    setItem(key: string, value: string) {
      data.set(key, String(value));
    },
  };
}

describe("createLocalDraftStore", () => {
  let storage: Storage;

  beforeEach(() => {
    storage = createMemoryStorage();
    vi.restoreAllMocks();
  });

  it("Given no stored draft or empty key, When load is called, Then it returns undefined", () => {
    const store = createLocalDraftStore({ getStorage: () => storage });
    expect(store.load("draft:1:2:d:0")).toBeUndefined();
    expect(store.load("")).toBeUndefined();
  });

  it("Given a saved draft, When reloaded and cleared with null or empty object, Then it persists and deletes cleanly", () => {
    const store = createLocalDraftStore({ getStorage: () => storage });

    store.save("draft:1:2:d:0", { tb: 8, region: "us" });
    expect(store.load("draft:1:2:d:0")).toEqual({ tb: 8, region: "us" });

    store.save("draft:1:2:d:0", null);
    expect(store.load("draft:1:2:d:0")).toBeUndefined();

    store.save("draft:1:2:d:0", { tb: 12 });
    store.save("draft:1:2:d:0", {});
    expect(store.load("draft:1:2:d:0")).toBeUndefined();
  });

  it("Given maxBytes option, When serialized UTF-8 exceeds maxBytes, Then save rejects silently without overwriting", () => {
    const store = createLocalDraftStore({ getStorage: () => storage });

    store.save("k1", { v: "ok" }, { maxBytes: 16 });
    expect(store.load("k1")).toEqual({ v: "ok" });

    // Multi-byte UTF-8 characters exceed maxBytes even if string length is small.
    store.save("k1", { v: "你好世界你好世界" }, { maxBytes: 20 });
    expect(store.load("k1")).toEqual({ v: "ok" });

    store.save("k2", { v: "x".repeat(32) }, { maxBytes: 16 });
    expect(store.load("k2")).toBeUndefined();
  });

  it("Given drafts under different prefixes, When listing, removing by prefix, or clearing all, Then unrelated storage keys remain intact", () => {
    const store = createLocalDraftStore({ getStorage: () => storage });

    storage.setItem("agentre.theme", "dark");
    store.save("memory:a", { add: "x" });
    store.save("memory:b", { add: "y" });
    store.save("surface:s:1:k", { v: 1 });

    expect(store.listKeys("memory:").sort()).toEqual(["memory:a", "memory:b"]);

    store.removeByPrefix("surface:s:1:");
    expect(store.load("surface:s:1:k")).toBeUndefined();
    expect(store.load("memory:a")).toEqual({ add: "x" });
    expect(storage.getItem("agentre.theme")).toBe("dark");

    store.clearAll();
    expect(store.load("memory:a")).toBeUndefined();
    expect(store.load("memory:b")).toBeUndefined();
    expect(store.listKeys("")).toEqual([]);
    expect(storage.getItem("agentre.theme")).toBe("dark");
  });

  it("Given more drafts than MAX_LOCAL_DRAFTS, When saving new drafts, Then least-recently-used entries are evicted", () => {
    const store = createLocalDraftStore({ getStorage: () => storage });

    for (let i = 0; i < MAX_LOCAL_DRAFTS; i += 1) {
      store.save(`k-${i}`, { i });
    }
    // Reading k-0 refreshes its recency, so k-1 becomes the oldest.
    expect(store.load("k-0")).toEqual({ i: 0 });

    store.save("k-overflow", { i: MAX_LOCAL_DRAFTS });

    expect(store.load("k-1")).toBeUndefined();
    expect(store.load("k-0")).toEqual({ i: 0 });
    expect(store.load("k-overflow")).toEqual({ i: MAX_LOCAL_DRAFTS });
  });

  it("Given quota errors on write, When older drafts exist, Then oldest entries are evicted until the write succeeds", () => {
    const store = createLocalDraftStore({ getStorage: () => storage });
    store.save("old-key", { old: 1 });

    const origSetItem = storage.setItem.bind(storage);
    let failedOnce = false;
    vi.spyOn(storage, "setItem").mockImplementation((k: string, v: string) => {
      if (!failedOnce && k.includes("fresh-key")) {
        failedOnce = true;
        throw new Error("QuotaExceededError");
      }
      return origSetItem(k, v);
    });

    expect(() => store.save("fresh-key", { fresh: 2 })).not.toThrow();
    expect(failedOnce).toBe(true);
    expect(store.load("fresh-key")).toEqual({ fresh: 2 });
    expect(store.load("old-key")).toBeUndefined();
  });

  it("Given unavailable storage, corrupted JSON, or non-object values, When reading or writing, Then it degrades silently without throwing", () => {
    const nullStore = createLocalDraftStore({ getStorage: () => null });
    expect(nullStore.load("k")).toBeUndefined();
    expect(() => nullStore.save("k", { a: 1 })).not.toThrow();
    expect(nullStore.listKeys("")).toEqual([]);
    expect(() => nullStore.removeByPrefix("k")).not.toThrow();
    expect(() => nullStore.clearAll()).not.toThrow();

    const throwingStore = createLocalDraftStore({
      getStorage: () => {
        throw new Error("SecurityError");
      },
    });
    expect(throwingStore.load("k")).toBeUndefined();
    expect(() => throwingStore.save("k", { a: 1 })).not.toThrow();

    const store = createLocalDraftStore({ getStorage: () => storage });
    storage.setItem(`${LOCAL_DRAFT_STORAGE_PREFIX}bad`, "{not-json");
    storage.setItem(`${LOCAL_DRAFT_STORAGE_PREFIX}arr`, "[1,2]");
    expect(store.load("bad")).toBeUndefined();
    expect(store.load("arr")).toBeUndefined();

    vi.spyOn(storage, "setItem").mockImplementation(() => {
      throw new Error("QuotaExceededError");
    });
    expect(() => store.save("k-quota", { a: 1 })).not.toThrow();
  });
});
