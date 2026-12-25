import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  MAX_SURFACE_VALUES_BYTES,
  type SurfaceIdentity,
} from "@agentre-hub/agentre-ui";

import {
  LOCAL_DRAFT_STORAGE_PREFIX,
  MAX_LOCAL_DRAFTS,
  loadLocalDraft,
  saveLocalDraft,
} from "../local-drafts";
import {
  clearSessionSurfaceDrafts,
  createDesktopSurfaceDraftsPort,
  desktopSurfaceDrafts,
  surfaceDraftKey,
} from "../surface-drafts";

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

describe("surface-drafts (desktop local store)", () => {
  beforeEach(() => {
    localStorage.clear();
    vi.restoreAllMocks();
  });

  it("Given a session and surface identity, When saved and reloaded, Then different digests and different sessions stay isolated", () => {
    desktopSurfaceDrafts.save(1, ID_A, { choice: "tea" });
    desktopSurfaceDrafts.save(2, ID_A, { choice: "coffee" });

    expect(desktopSurfaceDrafts.load(1, ID_A)).toEqual({ choice: "tea" });
    expect(desktopSurfaceDrafts.load(2, ID_A)).toEqual({ choice: "coffee" });
    expect(desktopSurfaceDrafts.load(1, ID_B)).toBeUndefined();
  });

  it("Given scoped ports for two peer sessions sharing sessionId -1, When saved, Then they remain isolated", () => {
    const peerA = createDesktopSurfaceDraftsPort("peer:fp1:conv1");
    const peerB = createDesktopSurfaceDraftsPort("peer:fp1:conv2");

    peerA.save(-1, ID_A, { v: "a" });
    peerB.save(-1, ID_A, { v: "b" });

    expect(peerA.load(-1, ID_A)).toEqual({ v: "a" });
    expect(peerB.load(-1, ID_A)).toEqual({ v: "b" });
  });

  it("Given a session is deleted, When clearSessionSurfaceDrafts runs, Then only that session's drafts are dropped (not session 10 or memory drafts)", () => {
    desktopSurfaceDrafts.save(1, ID_A, { a: 1 });
    desktopSurfaceDrafts.save(1, ID_B, { b: 2 });
    desktopSurfaceDrafts.save(10, ID_A, { c: 3 });
    saveLocalDraft("memory:owner-1", { add: "keep me" });

    clearSessionSurfaceDrafts(1);

    expect(desktopSurfaceDrafts.load(1, ID_A)).toBeUndefined();
    expect(desktopSurfaceDrafts.load(1, ID_B)).toBeUndefined();
    expect(desktopSurfaceDrafts.load(10, ID_A)).toEqual({ c: 3 });
    expect(loadLocalDraft("memory:owner-1")).toEqual({ add: "keep me" });
  });

  it("Given a draft larger than MAX_SURFACE_VALUES_BYTES, When saved, Then it is rejected without throwing", () => {
    desktopSurfaceDrafts.save(1, ID_A, {
      huge: "x".repeat(MAX_SURFACE_VALUES_BYTES),
    });
    expect(desktopSurfaceDrafts.load(1, ID_A)).toBeUndefined();
  });

  it("Given two tabs on the same device writing to the same surface, When both write, Then last write wins without crashing", () => {
    const tab1 = createDesktopSurfaceDraftsPort();
    const tab2 = createDesktopSurfaceDraftsPort();

    tab1.save(5, ID_A, { choice: "first" });
    tab2.save(5, ID_A, { choice: "second" });

    expect(tab1.load(5, ID_A)).toEqual({ choice: "second" });
    expect(tab2.load(5, ID_A)).toEqual({ choice: "second" });
  });

  it("Given a corrupt entry or quota error, When reading or writing, Then it degrades silently and evicts oldest on quota pressure", () => {
    const rawKey = `${LOCAL_DRAFT_STORAGE_PREFIX}${surfaceDraftKey(1, ID_A)}`;
    localStorage.setItem(rawKey, "{broken");
    expect(desktopSurfaceDrafts.load(1, ID_A)).toBeUndefined();

    // Seed an older entry, then simulate quota error on first setItem only.
    desktopSurfaceDrafts.save(1, ID_A, { old: 1 });
    const origSetItem = localStorage.setItem.bind(localStorage);
    let failedOnce = false;
    vi.spyOn(localStorage, "setItem").mockImplementation(
      (k: string, v: string) => {
        if (!failedOnce && k.includes(ID_B.digest)) {
          failedOnce = true;
          throw new Error("QuotaExceededError");
        }
        return origSetItem(k, v);
      },
    );

    expect(() =>
      desktopSurfaceDrafts.save(1, ID_B, { fresh: 2 }),
    ).not.toThrow();
    expect(failedOnce).toBe(true);
    expect(desktopSurfaceDrafts.load(1, ID_B)).toEqual({ fresh: 2 });
    expect(desktopSurfaceDrafts.load(1, ID_A)).toBeUndefined();
  });

  it("Given more than MAX_LOCAL_DRAFTS surface drafts, When saved, Then oldest entries are dropped", () => {
    for (let i = 0; i <= MAX_LOCAL_DRAFTS; i += 1) {
      desktopSurfaceDrafts.save(1, { ...ID_A, index: i }, { i });
    }
    expect(desktopSurfaceDrafts.load(1, { ...ID_A, index: 0 })).toBeUndefined();
    expect(
      desktopSurfaceDrafts.load(1, { ...ID_A, index: MAX_LOCAL_DRAFTS }),
    ).toEqual({
      i: MAX_LOCAL_DRAFTS,
    });
  });
});
