import { describe, expect, it } from "vitest";

import { clipPathFor, type Box } from "./geometry";

const box: Box = { left: 100, top: 100, right: 300, bottom: 200 };

/** 按 evenodd 判断内容坐标 (x, y) 是否可见。 */
function visible(path: string, x: number, y: number): boolean {
  if (path === "") return true;
  const points = [...path.matchAll(/(-?[\d.]+)px (-?[\d.]+)px/g)].map((m) => [
    Number(m[1]),
    Number(m[2]),
  ]);
  let inside = false;
  for (let i = 0, j = points.length - 1; i < points.length; j = i++) {
    const [xi, yi] = points[i];
    const [xj, yj] = points[j];
    if (yi > y !== yj > y && x < ((xj - xi) * (y - yi)) / (yj - yi) + xi) {
      inside = !inside;
    }
  }
  return inside;
}

describe("clipPathFor", () => {
  it("Given nothing in the way, Then there is no clip", () => {
    const beside = { left: 0, top: 0, right: 50, bottom: 50 };
    expect(clipPathFor(box, null, [])).toBe("");
    expect(
      clipPathFor(box, { left: 0, top: 0, right: 900, bottom: 900 }, [beside]),
    ).toBe("");
  });

  it("Given an ancestor that clips it, Then only the part inside stays", () => {
    const path = clipPathFor(
      box,
      { left: 150, top: 0, right: 900, bottom: 900 },
      [],
    );
    expect(visible(path, 25, 50)).toBe(false);
    expect(visible(path, 75, 50)).toBe(true);
  });

  it("Given it is entirely outside the clipping ancestor, Then nothing shows", () => {
    const path = clipPathFor(
      box,
      { left: 400, top: 0, right: 900, bottom: 900 },
      [],
    );
    expect(path).toBe("inset(100%)");
  });

  it("Given two overlapping covers, Then their overlap stays cut away too", () => {
    const path = clipPathFor(box, null, [
      { left: 120, top: 120, right: 200, bottom: 160 },
      { left: 160, top: 140, right: 260, bottom: 300 },
    ]);
    expect(visible(path, 30, 30)).toBe(false);
    expect(visible(path, 75, 50)).toBe(false);
    expect(visible(path, 120, 90)).toBe(false);
    expect(visible(path, 10, 10)).toBe(true);
    expect(visible(path, 190, 90)).toBe(true);
  });
});
