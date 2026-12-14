import { describe, expect, it } from "vitest";

import {
  MAX_SNIPPET_BYTES,
  applyResolvedThread,
  computeLineMapping,
  extractSnippet,
  isAttachmentLineCommentable,
  resolveDeliverableThread,
  resolveThreadAnchor,
  threadMatchesFile,
} from "../outdated";
import type { DeliverableAttachment, ReviewThread } from "../types";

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

  it("Given deliverable anchor kinds When resolved via resolveDeliverableThread Then applies spec outdated/removed rules per kind", () => {
    const shaImgV1 = "1".repeat(64);
    const shaImgV2 = "2".repeat(64);
    const shaPdfV1 = "3".repeat(64);
    const shaPdfV2 = "4".repeat(64);
    const imgItem: DeliverableAttachment = {
      id: shaImgV2,
      sha256: shaImgV2,
      prevId: shaImgV1,
      name: "shot.png",
      kind: "image",
      mime: "image/png",
      size: 1024,
      status: "modified",
      url: "https://example.com/v2.png",
      prevUrl: "https://example.com/v1.png",
    };
    const oldPin: ReviewThread = {
      id: "th-pin-old",
      round: 1,
      anchor: {
        kind: "imagePin",
        attachmentId: shaImgV1,
        name: "shot.png",
        x: 40,
        y: 50,
        pin: 1,
      },
      messages: [{ id: "m1", author: { kind: "me" }, at: 1, body: "Fix pad" }],
      resolved: false,
    };
    expect(
      resolveDeliverableThread(oldPin, { item: imgItem, shownRound: 2 }),
    ).toMatchObject({ outdated: true, oldImageRound: 1, removed: false });

    const currPin: ReviewThread = {
      ...oldPin,
      id: "th-pin-curr",
      round: 2,
      anchor: {
        kind: "imagePin",
        attachmentId: shaImgV2,
        name: "shot.png",
        x: 40,
        y: 50,
        pin: 1,
      },
    };
    expect(
      resolveDeliverableThread(currPin, { item: imgItem, shownRound: 2 }),
    ).toMatchObject({ outdated: false, removed: false });

    // Unchanged image with prevUrl populated is NOT outdated.
    const unchangedImg: DeliverableAttachment = {
      ...imgItem,
      id: shaImgV1,
      sha256: shaImgV1,
      prevId: shaImgV1,
      status: "unchanged",
      url: "https://example.com/v1.png",
      prevUrl: "https://example.com/v1.png",
    };
    expect(
      resolveDeliverableThread(oldPin, { item: unchangedImg, shownRound: 2 }),
    ).toMatchObject({ outdated: false, removed: false });

    // Whole-file comment is never outdated, only marked removed when attachment deleted.
    const fileThread: ReviewThread = {
      id: "th-file",
      round: 1,
      anchor: {
        kind: "attachmentFile",
        attachmentId: shaPdfV1,
        name: "a.pdf",
      },
      messages: [{ id: "m2", author: { kind: "me" }, at: 1, body: "Nice" }],
      resolved: false,
    };
    const modFile: DeliverableAttachment = {
      id: shaPdfV2,
      sha256: shaPdfV2,
      prevId: shaPdfV1,
      name: "a.pdf",
      kind: "file",
      mime: "application/pdf",
      size: 2048,
      status: "modified",
    };
    expect(
      resolveDeliverableThread(fileThread, { item: modFile, shownRound: 2 }),
    ).toMatchObject({ outdated: false, removed: false });
    expect(
      resolveDeliverableThread(fileThread, {
        item: { ...modFile, status: "deleted" },
        shownRound: 2,
      }),
    ).toMatchObject({ outdated: false, removed: true });

    // Checklist item thread is never outdated.
    const ckThread: ReviewThread = {
      id: "th-ck",
      round: 1,
      anchor: { kind: "checklistItem", itemId: "ck-1", title: "Tests" },
      messages: [{ id: "m3", author: { kind: "me" }, at: 1, body: "Add" }],
      resolved: false,
    };
    expect(resolveDeliverableThread(ckThread, { shownRound: 2 })).toMatchObject(
      { outdated: false, removed: false },
    );
  });

  it("Given text/markdown attachments When checking isAttachmentLineCommentable Then rejects over 1 MiB, NUL, or invalid UTF-8", () => {
    const base: DeliverableAttachment = {
      id: "att-doc",
      name: "report.md",
      kind: "markdown",
      mime: "text/markdown",
      size: 100,
      status: "added",
      modified: "# Hello\nWorld\n",
    };
    expect(isAttachmentLineCommentable(base)).toBe(true);
    expect(
      isAttachmentLineCommentable({ ...base, size: 1024 * 1024 + 1 }),
    ).toBe(false);
    expect(
      isAttachmentLineCommentable({ ...base, modified: "abc\u0000def" }),
    ).toBe(false);
    expect(
      isAttachmentLineCommentable({ ...base, modified: "bad \uFFFD utf8" }),
    ).toBe(false);
    expect(
      isAttachmentLineCommentable({
        ...base,
        kind: "file",
      }),
    ).toBe(false);
  });

  it("Given text lines When extractSnippet runs Then joins range with newline and truncates at line boundary within MAX_SNIPPET_BYTES", () => {
    expect(extractSnippet("a\nb\nc\nd\n", 2, 3)).toBe("b\nc");
    expect(extractSnippet("", 1, 1)).toBeUndefined();
    const bigLine = "x".repeat(5000);
    const text = [bigLine, bigLine, bigLine, bigLine].join("\n");
    const out = extractSnippet(text, 1, 4);
    expect(out).toBeDefined();
    expect(new TextEncoder().encode(out!).length).toBeLessThanOrEqual(
      MAX_SNIPPET_BYTES,
    );
    expect(out!.split("\n")).toHaveLength(3);
  });
});
