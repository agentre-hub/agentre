import { describe, expect, it } from "vitest";

import { classifyDeliverableKind, isImageAttachment } from "../attachments";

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

  it("HTML、SVG 等一律归为只能下载的 file，不当图片或纯文本内嵌显示", () => {
    expect(
      classifyDeliverableKind({ name: "logo.svg", mime: "image/svg+xml" }),
    ).toBe("file");
    expect(
      classifyDeliverableKind({
        name: "logo.svg",
        mime: "application/octet-stream",
      }),
    ).toBe("file");
    expect(
      classifyDeliverableKind({ name: "page.html", mime: "text/html" }),
    ).toBe("file");
    expect(
      classifyDeliverableKind({
        name: "page.htm",
        mime: "application/octet-stream",
      }),
    ).toBe("file");
    expect(
      classifyDeliverableKind({
        name: "page.xhtml",
        mime: "application/xhtml+xml",
      }),
    ).toBe("file");
    expect(
      classifyDeliverableKind({ name: "scan.bmp", mime: "image/bmp" }),
    ).toBe("file");
  });

  it("图片只认 png / jpg / webp / gif", () => {
    expect(isImageAttachment({ name: "a.gif", mime: "image/gif" })).toBe(true);
    expect(isImageAttachment({ name: "a.jpeg", mime: "image/jpeg" })).toBe(
      true,
    );
    expect(isImageAttachment({ name: "a.svg", mime: "image/svg+xml" })).toBe(
      false,
    );
    expect(isImageAttachment({ name: "a.heic", mime: "image/heic" })).toBe(
      false,
    );
  });
});
