import { beforeEach, describe, expect, it } from "vitest";

import type { SurfaceIdentity } from "./identity";
import {
  createLocalDraftStore,
  type LocalDraftStore,
} from "./local-draft-store";
import { MAX_SURFACE_VALUES_BYTES } from "./protocol";
import {
  clearSurfaceDraftsByScope,
  createSurfaceDraftsPort,
  formatSurfaceDraftKey,
  surfaceDraftScopePrefix,
} from "./surface-drafts";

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

const ID_A: SurfaceIdentity = {
  message: 10,
  surface: "tag:poll",
  index: 0,
  digest: "aaaaaaaaaaaaaa",
};

const ID_B: SurfaceIdentity = {
  message: 10,
  surface: "tag:poll",
  index: 0,
  digest: "bbbbbbbbbbbbbb",
};

describe("createSurfaceDraftsPort", () => {
  let store: LocalDraftStore;

  beforeEach(() => {
    const storage = createMemoryStorage();
    store = createLocalDraftStore({ getStorage: () => storage });
  });

  it("Given a session-based scope function, When saving and loading, Then sessions and digests stay isolated", () => {
    const port = createSurfaceDraftsPort({
      store,
      scope: (sessionId) => `s:${sessionId}`,
    });

    port.save(1, ID_A, { choice: "tea" });
    port.save(2, ID_A, { choice: "coffee" });

    expect(port.load(1, ID_A)).toEqual({ choice: "tea" });
    expect(port.load(2, ID_A)).toEqual({ choice: "coffee" });
    expect(port.load(1, ID_B)).toBeUndefined();
  });

  it("Given fixed string scopes, When two ports share the same placeholder sessionId, Then drafts stay isolated", () => {
    const scopeA = createSurfaceDraftsPort({ store, scope: "conv-a" });
    const scopeB = createSurfaceDraftsPort({ store, scope: "conv-b" });

    scopeA.save(1, ID_A, { v: "a" });
    scopeB.save(1, ID_A, { v: "b" });

    expect(scopeA.load(1, ID_A)).toEqual({ v: "a" });
    expect(scopeB.load(1, ID_A)).toEqual({ v: "b" });
  });

  it("Given an empty scope, When loading, saving, or clearing, Then operations are silent no-ops", () => {
    const emptyPort = createSurfaceDraftsPort({ store, scope: "" });
    const otherPort = createSurfaceDraftsPort({ store, scope: "conv-1" });
    otherPort.save(1, ID_A, { keep: true });

    emptyPort.save(1, ID_A, { ignored: true });
    expect(emptyPort.load(1, ID_A)).toBeUndefined();
    expect(surfaceDraftScopePrefix("")).toBe("");
    expect(formatSurfaceDraftKey("", ID_A)).toBe("");

    clearSurfaceDraftsByScope(store, "");
    expect(otherPort.load(1, ID_A)).toEqual({ keep: true });
  });

  it("Given drafts across scopes, When clearSurfaceDraftsByScope runs, Then only matching scope drafts are removed", () => {
    const port = createSurfaceDraftsPort({
      store,
      scope: (sessionId) => `s:${sessionId}`,
    });
    port.save(1, ID_A, { a: 1 });
    port.save(1, ID_B, { b: 2 });
    port.save(10, ID_A, { c: 3 });
    store.save("memory:owner-1", { add: "keep" });

    clearSurfaceDraftsByScope(store, "s:1");

    expect(port.load(1, ID_A)).toBeUndefined();
    expect(port.load(1, ID_B)).toBeUndefined();
    expect(port.load(10, ID_A)).toEqual({ c: 3 });
    expect(store.load("memory:owner-1")).toEqual({ add: "keep" });
  });

  it("Given values larger than MAX_SURFACE_VALUES_BYTES, When saved through the port, Then it is rejected silently", () => {
    const port = createSurfaceDraftsPort({ store, scope: "conv-1" });
    port.save(1, ID_A, { huge: "x".repeat(MAX_SURFACE_VALUES_BYTES) });
    expect(port.load(1, ID_A)).toBeUndefined();
  });
});
