import { beforeEach, describe, expect, it } from "vitest";

import {
  computeFileVersion,
  loadViewedMap,
  setFileViewed,
  isFileViewed,
} from "../viewed-store";

describe("viewed-store", () => {
  beforeEach(() => {
    window.localStorage.clear();
  });

  it("Given a file marked viewed When checked with same review, path and content version Then returns true", () => {
    const v1 = computeFileVersion({
      status: "modified",
      modified: "b\n",
    });

    setFileViewed("rev-1", "src/a.ts", v1, true);

    expect(isFileViewed(loadViewedMap("rev-1")["src/a.ts"], v1)).toBe(true);
    expect(isFileViewed(loadViewedMap("rev-2")["src/a.ts"], v1)).toBe(false);
    expect(isFileViewed(loadViewedMap("rev-1")["src/b.ts"], v1)).toBe(false);
  });

  it("Given a file marked viewed in round 1 When file content changes in round 2 Then viewed state is dropped", () => {
    const v1 = computeFileVersion({
      status: "modified",
      modified: "b\n",
    });
    const v2 = computeFileVersion({
      status: "modified",
      modified: "c\n",
    });

    setFileViewed("rev-1", "src/a.ts", v1, true);
    expect(isFileViewed(loadViewedMap("rev-1")["src/a.ts"], v2)).toBe(false);
  });

  it("Given a viewed file When unmarked Then removes entry from storage", () => {
    const v1 = computeFileVersion({
      status: "added",
      modified: "hello\n",
    });

    setFileViewed("rev-1", "src/new.ts", v1, true);
    setFileViewed("rev-1", "src/new.ts", v1, false);

    expect(isFileViewed(loadViewedMap("rev-1")["src/new.ts"], v1)).toBe(false);
    expect(loadViewedMap("rev-1")).toEqual({});
  });

  it("Given a file loaded and marked viewed When checked before content reloads with same commits Then stays viewed without deleting record", () => {
    const file = {
      status: "modified" as const,
    };
    const commits = "head-1";
    const loadedVer = computeFileVersion(file, { modified: "b\n" }, commits);
    setFileViewed("rev-1", "src/lazy.ts", loadedVer, true);

    // Reloaded page: content not fetched yet, same commits.
    const unloadedSameVer = computeFileVersion(file, null, commits);
    expect(
      isFileViewed(loadViewedMap("rev-1")["src/lazy.ts"], unloadedSameVer),
    ).toBe(true);
    expect(loadViewedMap("rev-1")["src/lazy.ts"]).toBeDefined();
  });

  it("Given a file marked viewed in round 1 When round 2 has new commits Then keeps record while unloaded, re-matches if content unchanged, drops if content changed", () => {
    const file = {
      status: "modified" as const,
    };
    const r1Loaded = computeFileVersion(file, { modified: "b\n" }, "head-1");
    setFileViewed("rev-1", "src/lazy.ts", r1Loaded, true);

    // Round 2 before content loads: commits differ, the record is kept.
    const r2Unloaded = computeFileVersion(file, null, "head-2");
    expect(
      isFileViewed(loadViewedMap("rev-1")["src/lazy.ts"], r2Unloaded),
    ).toBe(false);
    expect(loadViewedMap("rev-1")["src/lazy.ts"]).toBeDefined();

    // Round 2 content loads and is identical → viewed again!
    const r2SameContent = computeFileVersion(
      file,
      { modified: "b\n" },
      "head-2",
    );
    expect(
      isFileViewed(loadViewedMap("rev-1")["src/lazy.ts"], r2SameContent),
    ).toBe(true);

    // Round 3 content loads and actually changed → not viewed.
    const r3Changed = computeFileVersion(file, { modified: "c\n" }, "head-3");
    expect(isFileViewed(loadViewedMap("rev-1")["src/lazy.ts"], r3Changed)).toBe(
      false,
    );
  });

  it("Given a file viewed in the full range When the incremental range shows the same head content Then it is viewed there too", () => {
    const full = computeFileVersion(
      { status: "added" },
      { modified: "a\nb\n" },
      "head-2",
    );
    setFileViewed("rev-1", "src/a.ts", full, true);

    const incremental = { status: "modified" as const };
    const commits = "head-2";
    expect(
      isFileViewed(
        loadViewedMap("rev-1")["src/a.ts"],
        computeFileVersion(incremental, null, commits),
      ),
    ).toBe(true);
    expect(
      isFileViewed(
        loadViewedMap("rev-1")["src/a.ts"],
        computeFileVersion(incremental, { modified: "a\nb\n" }, commits),
      ),
    ).toBe(true);
  });

  it("Given a file viewed at the latest round When an older round with other content is opened and left Then it is still viewed at the latest round", () => {
    const file = { status: "modified" as const };
    const latest = computeFileVersion(file, { modified: "c\n" }, "head-2");
    setFileViewed("rev-1", "src/a.ts", latest, true);

    const older = computeFileVersion(file, { modified: "b\n" }, "head-1");
    expect(isFileViewed(loadViewedMap("rev-1")["src/a.ts"], older)).toBe(false);
    expect(isFileViewed(loadViewedMap("rev-1")["src/a.ts"], latest)).toBe(true);
  });

  it("Given a deleted file viewed When the file exists again Then it is not viewed", () => {
    const gone = computeFileVersion({
      status: "deleted",
      modified: "",
    });
    setFileViewed("rev-1", "src/a.ts", gone, true);
    const empty = computeFileVersion({
      status: "modified",
      modified: "",
    });
    expect(isFileViewed(loadViewedMap("rev-1")["src/a.ts"], empty)).toBe(false);
  });
});
