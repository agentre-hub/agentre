import { describe, expect, it, vi } from "vitest";

import { loadRecentCombos, recordRecentCombo } from "./recents";

const KEY = "agentre.newConversation.recents";

describe("recent combos storage", () => {
  it("Given empty storage, When loaded, Then it returns no combos", () => {
    expect(loadRecentCombos()).toEqual([]);
  });

  it("Given recorded combos, When loaded, Then the newest is first and the same pair is deduped", () => {
    recordRecentCombo({ agentId: "a", projectId: "p1" });
    recordRecentCombo({ agentId: "b", projectId: "p1" });
    recordRecentCombo({ agentId: "a", projectId: "p1" });

    expect(loadRecentCombos()).toEqual([
      { agentId: "a", projectId: "p1" },
      { agentId: "b", projectId: "p1" },
    ]);
    expect(JSON.parse(localStorage.getItem(KEY) ?? "[]")).toEqual([
      { agentId: "a", projectId: "p1" },
      { agentId: "b", projectId: "p1" },
    ]);
  });

  it("keeps at most 12 combos and treats the same agent with a different project as a distinct pair", () => {
    for (let i = 0; i < 13; i += 1) {
      recordRecentCombo({
        agentId: `a${i}`,
        projectId: i % 2 === 0 ? "" : "p",
      });
    }

    const loaded = loadRecentCombos();
    expect(loaded).toHaveLength(12);
    expect(loaded[0]).toEqual({ agentId: "a12", projectId: "" });
    expect(loaded[11]).toEqual({ agentId: "a1", projectId: "p" });
    expect(loaded.some((c) => c.agentId === "a0")).toBe(false);
  });

  it("Given malformed JSON, non-array data or invalid entries, When loaded, Then it ignores the bad data", () => {
    localStorage.setItem(KEY, "{not json");
    expect(loadRecentCombos()).toEqual([]);

    localStorage.setItem(KEY, JSON.stringify({ agentId: "a", projectId: "" }));
    expect(loadRecentCombos()).toEqual([]);

    localStorage.setItem(
      KEY,
      JSON.stringify([
        { agentId: "a", projectId: "" },
        { agentId: 134, projectId: "" },
        { agentId: "b" },
        null,
        { agentId: "", projectId: "p" },
        { agentId: "a", projectId: "" },
        { agentId: "c", projectId: "p" },
      ]),
    );
    expect(loadRecentCombos()).toEqual([
      { agentId: "a", projectId: "" },
      { agentId: "c", projectId: "p" },
    ]);
  });

  it("Given a corrupt oversized stored list, When loaded, Then it keeps the first 12 valid deduped entries", () => {
    const many = Array.from({ length: 20 }, (_, i) => ({
      agentId: `a${i}`,
      projectId: "",
    }));
    localStorage.setItem(KEY, JSON.stringify(many));

    const loaded = loadRecentCombos();
    expect(loaded).toHaveLength(12);
    expect(loaded[0].agentId).toBe("a0");
    expect(loaded[11].agentId).toBe("a11");
  });

  it("Given storage reads or writes throw, When loading or recording, Then the error is swallowed", () => {
    const getSpy = vi
      .spyOn(globalThis.localStorage, "getItem")
      .mockImplementation(() => {
        throw new Error("blocked");
      });
    expect(loadRecentCombos()).toEqual([]);
    expect(() =>
      recordRecentCombo({ agentId: "a", projectId: "" }),
    ).not.toThrow();
    getSpy.mockRestore();

    const setSpy = vi
      .spyOn(globalThis.localStorage, "setItem")
      .mockImplementation(() => {
        throw new Error("quota");
      });
    expect(() =>
      recordRecentCombo({ agentId: "a", projectId: "" }),
    ).not.toThrow();
    setSpy.mockRestore();
  });
});
