import { describe, expect, it } from "vitest";

import {
  applyResolvedThread,
  computeLineMapping,
  resolveThreadAnchor,
  threadMatchesFile,
} from "../outdated";
import type { ReviewThread } from "../types";

function makeBaseThread(
  overrides: Partial<ReviewThread> & {
    path?: string;
    side?: "original";
    startLine?: number;
    endLine?: number;
  } = {},
): ReviewThread {
  const { path, side, startLine, endLine, ...rest } = overrides;
  return {
    id: "th-1",
    round: 1,
    anchor: {
      kind: "codeLine",
      path: path ?? "src/app.ts",
      ...(side ? { side } : {}),
      startLine: startLine ?? 3,
      endLine: endLine ?? 4,
    },
    messages: [
      {
        id: "m-1",
        author: { kind: "me" },
        at: 1_000,
        body: "check this logic",
      },
    ],
    resolved: false,
    ...rest,
  };
}

describe("outdated thread line mapping", () => {
  it("Given lines inserted above an anchored range in a later round When resolved Then maps to shifted lines and is not outdated", () => {
    const oldText = ["a", "b", "const x = 1;", "const y = 2;", "e"].join("\n");
    const newText = [
      "header1",
      "header2",
      "a",
      "b",
      "const x = 1;",
      "const y = 2;",
      "e",
    ].join("\n");

    const res = resolveThreadAnchor(
      makeBaseThread({ startLine: 3, endLine: 4 }),
      {
        shownRound: 2,
        filePath: "src/app.ts",
        fileStatus: "modified",
        threadFileContent: oldText,
        targetFileContent: newText,
      },
    );

    expect(res.outdated).toBe(false);
    expect(res.placement).toBe("line");
    expect(res.anchor).toEqual({ side: undefined, startLine: 5, endLine: 6 });
  });

  it("Given an anchored line was modified in a later round When resolved Then marks outdated, keeps snippet, and places at nearest mapped line", () => {
    const oldText = [
      "line1",
      "line2",
      "const x = 1;",
      "const y = 2;",
      "line5",
    ].join("\n");
    const newText = [
      "line1",
      "line2",
      "const x = 42;",
      "const y = 2;",
      "line5",
    ].join("\n");

    const res = resolveThreadAnchor(
      makeBaseThread({ startLine: 3, endLine: 4 }),
      {
        shownRound: 2,
        filePath: "src/app.ts",
        fileStatus: "modified",
        threadFileContent: oldText,
        targetFileContent: newText,
      },
    );

    expect(res.outdated).toBe(true);
    expect(res.placement).toBe("line");
    expect(res.anchor).toEqual({ side: undefined, startLine: 4, endLine: 4 });
    expect(res.snippet).toEqual({
      startLine: 3,
      lines: ["const x = 1;", "const y = 2;"],
    });
  });

  it("Given all anchored lines were deleted in a later round When resolved Then marks outdated and places at nearest surviving line", () => {
    const oldText = ["line1", "line2", "del1", "del2", "line5"].join("\n");
    const newText = ["line1", "line2", "line5"].join("\n");

    const res = resolveThreadAnchor(
      makeBaseThread({ startLine: 3, endLine: 4 }),
      {
        shownRound: 2,
        filePath: "src/app.ts",
        fileStatus: "modified",
        threadFileContent: oldText,
        targetFileContent: newText,
      },
    );

    expect(res.outdated).toBe(true);
    expect(res.placement).toBe("line");
    expect(res.anchor?.startLine).toBeGreaterThanOrEqual(2);
    expect(res.anchor?.startLine).toBeLessThanOrEqual(3);
    expect(res.snippet).toEqual({ startLine: 3, lines: ["del1", "del2"] });
  });

  it("Given the file was deleted in a later round When resolved Then marks outdated and places under file header", () => {
    const oldText = ["line1", "line2", "line3"].join("\n");
    const th = makeBaseThread({ startLine: 2, endLine: 2 });

    const res = resolveThreadAnchor(th, {
      shownRound: 2,
      filePath: "src/app.ts",
      fileStatus: "deleted",
      threadFileContent: oldText,
      targetFileContent: "",
    });

    expect(res.outdated).toBe(true);
    expect(res.placement).toBe("header");
    expect(res.snippet).toEqual({ startLine: 2, lines: ["line2"] });
  });

  it("Given a renamed file When matching and resolving a thread from the old path Then follows the rename", () => {
    expect(
      threadMatchesFile("src/old.ts", {
        path: "src/new.ts",
        oldPath: "src/old.ts",
      }),
    ).toBe(true);
    expect(
      threadMatchesFile("src/other.ts", {
        path: "src/new.ts",
        oldPath: "src/old.ts",
      }),
    ).toBe(false);

    const text = ["a", "b", "c"].join("\n");
    const res = resolveThreadAnchor(
      makeBaseThread({ path: "src/old.ts", startLine: 2, endLine: 2 }),
      {
        shownRound: 2,
        filePath: "src/new.ts",
        oldPath: "src/old.ts",
        fileStatus: "renamed",
        threadFileContent: text,
        targetFileContent: text,
      },
    );

    expect(res.outdated).toBe(false);
    expect(res.placement).toBe("line");
    expect(res.anchor).toEqual({ side: undefined, startLine: 2, endLine: 2 });
  });

  it("Given a base-side thread (side=original) When base file changed between rounds Then compares base versions and preserves side", () => {
    const oldBase = ["b1", "b2", "b3"].join("\n");
    const newBase = ["inserted", "b1", "b2", "b3"].join("\n");

    const res = resolveThreadAnchor(
      makeBaseThread({ side: "original", startLine: 2, endLine: 2 }),
      {
        shownRound: 2,
        filePath: "src/app.ts",
        fileStatus: "modified",
        threadFileContent: oldBase,
        targetFileContent: newBase,
      },
    );

    expect(res.outdated).toBe(false);
    expect(res.placement).toBe("line");
    expect(res.anchor).toEqual({ side: "original", startLine: 3, endLine: 3 });
  });

  it("Given historical file content cannot be resolved When resolving an earlier-round thread Then places under file header and preserves stored snippet", () => {
    const stored = { startLine: 3, lines: ["stored line"] };
    const th = makeBaseThread({ outdated: stored });

    const res = resolveThreadAnchor(th, {
      shownRound: 3,
      filePath: "src/app.ts",
      fileStatus: "modified",
      threadFileContent: null,
      targetFileContent: "something else\n",
    });

    expect(res.outdated).toBe(true);
    expect(res.placement).toBe("header");
    expect(res.snippet).toEqual(stored);

    const applied = applyResolvedThread(th, res);
    expect(applied.outdated).toEqual(stored);
  });

  it("Given computeLineMapping on identical text Then maps every line 1-to-1", () => {
    const mapping = computeLineMapping("a\nb\nc", "a\nb\nc");
    expect(mapping.oldToNew(1)).toBe(1);
    expect(mapping.oldToNew(2)).toBe(2);
    expect(mapping.oldToNew(3)).toBe(3);
  });

  it("Given thread carries snippet string and historical content is unavailable When resolved Then uses thread.snippet instead of empty lines", () => {
    const th = makeBaseThread({
      round: 1,
      startLine: 10,
      endLine: 11,
      snippet: "const a = 1;\nconst b = 2;\n",
    } as Partial<ReviewThread>);

    const res = resolveThreadAnchor(th, {
      shownRound: 2,
      filePath: "src/app.ts",
      fileStatus: "modified",
      threadFileContent: null,
      targetFileContent: "const c = 3;\n",
    });

    expect(res.outdated).toBe(true);
    expect(res.placement).toBe("header");
    expect(res.snippet).toEqual({
      startLine: 10,
      lines: ["const a = 1;", "const b = 2;"],
    });
    const applied = applyResolvedThread(th, res);
    expect(applied.outdated).toEqual({
      startLine: 10,
      lines: ["const a = 1;", "const b = 2;"],
    });
  });
});
