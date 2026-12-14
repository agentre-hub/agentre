import { parseDiffFromFile } from "@pierre/diffs";
import { describe, expect, it } from "vitest";

import { expandHunksForAnchors, toLineAnchor } from "../pierre-diff";

describe("pierre-diff helpers", () => {
  it("Given a diff with a collapsed unchanged region between two hunks When an anchor lies inside that collapsed region Then expands that collapsed region while leaving other collapsed regions intact", () => {
    // 60 lines: change line 2 and line 58, leaving a large collapsed middle region (lines ~6..54).
    const baseLines = Array.from(
      { length: 60 },
      (_, i) => `const line_${i + 1} = ${i + 1};`,
    );
    const nextLines = [...baseLines];
    nextLines[1] = "const line_2 = 200;";
    nextLines[57] = "const line_58 = 5800;";

    const raw = parseDiffFromFile(
      { name: "src/sample.ts", contents: baseLines.join("\n") + "\n" },
      { name: "src/sample.ts", contents: nextLines.join("\n") + "\n" },
    );

    // Sanity check: there are 2 hunks with a collapsed gap before hunk 1.
    expect(raw.hunks.length).toBe(2);
    expect(raw.hunks[1].collapsedBefore).toBeGreaterThan(20);

    // Thread anchored on line 30 (inside the collapsed region before hunk 1).
    const expanded = expandHunksForAnchors(raw, [
      { startLine: 30, endLine: 31 },
    ]);

    expect(expanded.hunks[1].collapsedBefore).toBe(0);
    // Line 30 is now inside hunk 1's addition range.
    const h1 = expanded.hunks[1];
    expect(h1.additionStart).toBeLessThanOrEqual(30);
    expect(h1.additionStart + h1.additionCount - 1).toBeGreaterThanOrEqual(31);
  });

  it("Given a diff with collapsed trailing lines after the last hunk When an anchor lies in the trailing collapsed region Then appends context lines so the anchored line is visible", () => {
    const baseLines = Array.from({ length: 40 }, (_, i) => `row_${i + 1}`);
    const nextLines = [...baseLines];
    nextLines[0] = "row_1_changed";

    const raw = parseDiffFromFile(
      { name: "src/tail.ts", contents: baseLines.join("\n") + "\n" },
      { name: "src/tail.ts", contents: nextLines.join("\n") + "\n" },
    );

    expect(raw.hunks.length).toBe(1);
    expect(
      raw.hunks[0].additionStart + raw.hunks[0].additionCount - 1,
    ).toBeLessThan(35);

    const expanded = expandHunksForAnchors(raw, [
      { startLine: 35, endLine: 36 },
    ]);
    const last = expanded.hunks[expanded.hunks.length - 1];
    expect(last.additionStart + last.additionCount - 1).toBeGreaterThanOrEqual(
      36,
    );
  });

  it("Given a reverse drag or cross-side selection When converted via toLineAnchor Then normalizes start/end or collapses cross-side to end line", () => {
    expect(
      toLineAnchor({
        start: 10,
        end: 6,
        side: "additions",
        endSide: "additions",
      }),
    ).toEqual({
      startLine: 6,
      endLine: 10,
    });
    expect(
      toLineAnchor({
        start: 4,
        end: 8,
        side: "deletions",
        endSide: "deletions",
      }),
    ).toEqual({
      side: "original",
      startLine: 4,
      endLine: 8,
    });
    expect(
      toLineAnchor({
        start: 4,
        end: 8,
        side: "deletions",
        endSide: "additions",
      }),
    ).toEqual({
      startLine: 8,
      endLine: 8,
    });
  });
});
