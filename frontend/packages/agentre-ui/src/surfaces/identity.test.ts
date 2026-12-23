import { describe, expect, it } from "vitest";

import {
  countSurfaces,
  identifySurfaces,
  surfaceContentId,
  surfaceDigest,
} from "./identity";
import { SurfaceRegistry } from "./registry";

const registry = SurfaceRegistry.fromPlugins([
  {
    pluginKey: "acme.poll",
    version: "1.0.0",
    entryHash: "poll-v1",
    claims: [
      { placement: "tag", name: "poll" },
      { placement: "fence", name: "plot" },
    ],
  },
]);

const POLL = "<poll>a</poll>";
const PLOT = "```plot\nx\n```";

function identities(text: string, before: readonly string[] = []) {
  return identifySurfaces(7, text, registry, {
    before: countSurfaces(before, registry),
  }).flatMap((s) => (s.kind === "surface" ? [s.identity] : []));
}

describe("identifySurfaces", () => {
  it("Given two placements in one text, When identified, Then each placement and name counts on its own", () => {
    expect(identities(`${POLL}\n\n${PLOT}\n\n${POLL}`)).toEqual([
      {
        message: 7,
        surface: "tag:poll",
        index: 0,
        digest: surfaceDigest(POLL),
      },
      {
        message: 7,
        surface: "fence:plot",
        index: 0,
        digest: surfaceDigest(PLOT),
      },
      {
        message: 7,
        surface: "tag:poll",
        index: 1,
        digest: surfaceDigest(POLL),
      },
    ]);
  });

  it("Given earlier texts of the same message, When a later text is identified, Then its index continues from them", () => {
    const [poll, plot] = identities(`${POLL}\n\n${PLOT}`, [
      POLL,
      "no surface here",
      `${POLL}\n\ntext`,
    ]);

    expect(poll?.index).toBe(2);
    expect(plot?.index).toBe(0);
  });

  it("Given the source changes by one character, When digested, Then the digest differs and repeats for equal input", () => {
    expect(surfaceDigest("<poll>a</poll>")).toBe(
      surfaceDigest("<poll>a</poll>"),
    );
    expect(surfaceDigest("<poll>a</poll>")).not.toBe(
      surfaceDigest("<poll>b</poll>"),
    );
    expect(surfaceDigest("一二")).not.toBe(surfaceDigest("二一"));
    expect(surfaceDigest("")).toMatch(/^[0-9a-f]{14}$/);
  });

  it("Given a surface identity, When building contentId, Then identical identities match and different content or position differ", () => {
    const base = {
      message: 7,
      surface: "tag:poll",
      index: 0,
      digest: surfaceDigest("<poll>a</poll>"),
    };
    expect(surfaceContentId(base)).toBe(surfaceContentId({ ...base }));
    expect(surfaceContentId(base)).not.toBe(
      surfaceContentId({ ...base, digest: surfaceDigest("<poll>b</poll>") }),
    );
    expect(surfaceContentId(base)).not.toBe(
      surfaceContentId({ ...base, index: 1 }),
    );
    expect(surfaceContentId(base)).not.toBe(
      surfaceContentId({ ...base, message: 8 }),
    );
    expect(surfaceContentId(base)).not.toBe(
      surfaceContentId({ ...base, surface: "fence:plot" }),
    );
  });
});
