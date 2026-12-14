import { describe, expect, it } from "vitest";

import {
  MAX_SESSION_DISPLAY_TITLE_CHARS,
  clampSessionTitle,
} from "../session-title";

describe("clampSessionTitle", () => {
  it("Given a title within the limit, When clamped, Then returns it unchanged", () => {
    expect(clampSessionTitle("")).toBe("");
    expect(clampSessionTitle("普通会话标题")).toBe("普通会话标题");
    const exact = "a".repeat(MAX_SESSION_DISPLAY_TITLE_CHARS);
    expect(clampSessionTitle(exact)).toBe(exact);
  });

  it("Given a multi-kilobyte title, When clamped, Then truncates to maxChars plus ellipsis", () => {
    const huge = "x".repeat(4000);
    const out = clampSessionTitle(huge);
    expect(out.length).toBe(MAX_SESSION_DISPLAY_TITLE_CHARS + 1);
    expect(out.endsWith("…")).toBe(true);
    expect(out.slice(0, MAX_SESSION_DISPLAY_TITLE_CHARS)).toBe(
      "x".repeat(MAX_SESSION_DISPLAY_TITLE_CHARS),
    );
  });

  it("Given a surrogate-pair emoji straddling the cut boundary, When clamped, Then does not emit a lone high surrogate", () => {
    const prefix = "a".repeat(MAX_SESSION_DISPLAY_TITLE_CHARS - 1);
    const raw = `${prefix}🚀rest`;
    const out = clampSessionTitle(raw);
    expect(out).toBe(`${prefix}…`);
    // Ensure every code unit is valid (encodeURIComponent throws URIError on unpaired surrogates)
    expect(() => encodeURIComponent(out)).not.toThrow();
  });
});
