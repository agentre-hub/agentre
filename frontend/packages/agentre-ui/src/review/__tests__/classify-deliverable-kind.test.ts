import { describe, expect, it } from "vitest";

import { classifyDeliverableKind } from "../attachments";

describe("classifyDeliverableKind", () => {
  it("按 MIME 与扩展名准确归类 image / markdown / text / file", () => {
    expect(
      classifyDeliverableKind({ name: "shot.png", mime: "image/png" }),
    ).toBe("image");
    expect(
      classifyDeliverableKind({
        name: "photo.webp",
        mime: "application/octet-stream",
      }),
    ).toBe("image");
    expect(
      classifyDeliverableKind({
        name: "doc.md",
        mime: "application/octet-stream",
      }),
    ).toBe("markdown");
    expect(
      classifyDeliverableKind({
        name: "guide.mdx",
        mime: "application/octet-stream",
      }),
    ).toBe("markdown");
    expect(
      classifyDeliverableKind({ name: "notes", mime: "text/markdown" }),
    ).toBe("markdown");
    for (const ext of [
      "txt",
      "log",
      "json",
      "yaml",
      "yml",
      "toml",
      "csv",
      "xml",
      "ts",
      "tsx",
      "js",
      "go",
      "py",
      "sh",
    ]) {
      expect(
        classifyDeliverableKind({
          name: `sample.${ext}`,
          mime: "application/octet-stream",
        }),
      ).toBe("text");
    }
    expect(
      classifyDeliverableKind({ name: "archive.zip", mime: "application/zip" }),
    ).toBe("file");
    expect(
      classifyDeliverableKind({ name: "report.pdf", mime: "application/pdf" }),
    ).toBe("file");
  });
});
