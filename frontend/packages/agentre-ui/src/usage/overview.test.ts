import { describe, expect, it } from "vitest";

import { formatShare, formatUsage } from "./format";
import { axisTicks, metricValue, rankRows, trendBars } from "./overview";
import type { UsageDay, UsageOverview, UsageTokens } from "./types";

const tokens = (over: Partial<UsageTokens> = {}): UsageTokens => ({
  input: 0,
  output: 0,
  cacheRead: 0,
  cacheWrite: 0,
  ...over,
});
const day = (d: string, main: number, subagent = 0): UsageDay => ({
  day: d,
  main: tokens({ input: main }),
  subagent: tokens({ input: subagent }),
});

describe("formatUsage", () => {
  it.each([
    [0, "0"],
    [999, "999"],
    [1000, "1.0K"],
    [99_949, "99.9K"],
    [99_960, "100K"],
    [999_499, "999K"],
    [999_500, "1.0M"],
    [40_400_000, "40.4M"],
    [999_600_000, "1.0B"],
    [9_600_000_000, "9.6B"],
    [1_234_000_000_000, "1234B"],
  ])("%i → %s", (n, text) => {
    expect(formatUsage(n)).toBe(text);
  });
});

it("formatShare：不到 1% 但不是 0 的写「<1%」", () => {
  expect(formatShare(0, 10)).toBe("0%");
  expect(formatShare(1, 1000)).toBe("<1%");
  expect(formatShare(5, 1000)).toBe("1%");
  expect(formatShare(1, 3)).toBe("33%");
  expect(formatShare(0, 0)).toBe("0%");
});

it("metricValue：总量是四格之和，其余取那一格", () => {
  const t = tokens({ input: 1, output: 2, cacheRead: 30, cacheWrite: 400 });
  expect(metricValue(t, "total")).toBe(433);
  expect(metricValue(t, "cacheRead")).toBe(30);
});

describe("trendBars", () => {
  const overview = (from: string, today: string, days: UsageDay[]) =>
    ({ from, today, days }) as UsageOverview;

  it("近 7 天 / 近 30 天一天一根，没有用量的日子也占位", () => {
    const bars = trendBars(
      overview("2026-11-28", "2026-12-04", [
        day("2026-11-28", 5, 2),
        day("2026-12-04", 7),
      ]),
      "7d",
      "total",
    );
    expect(bars).toHaveLength(7);
    expect(bars[0]).toEqual({
      from: "2026-11-28",
      to: "2026-11-28",
      main: 5,
      subagent: 2,
    });
    expect(bars[3].from).toBe("2026-12-01");
    expect(bars[3].main + bars[3].subagent).toBe(0);
    expect(bars[6].main).toBe(7);
  });

  it("全部时一周一根，与热力图的列对齐；首尾不越过第一天与今天；合计不变", () => {
    // 2026-12-09 周三 … 2026-12-22 周二。
    const days = [
      day("2026-12-09", 1),
      day("2026-12-12", 2, 10),
      day("2026-12-13", 4),
      day("2026-12-22", 8, 20),
    ];
    const bars = trendBars(
      overview("2026-12-09", "2026-12-22", days),
      "all",
      "input",
    );
    expect(bars).toEqual([
      { from: "2026-12-09", to: "2026-12-12", main: 3, subagent: 10 },
      { from: "2026-12-13", to: "2026-12-19", main: 4, subagent: 0 },
      { from: "2026-12-20", to: "2026-12-22", main: 8, subagent: 20 },
    ]);
  });
});

it("rankRows：按所选口径从高到低，这个口径下是 0 的不列", () => {
  const row = (key: string, t: Partial<UsageTokens>) => ({
    key,
    kind: "" as const,
    name: key,
    tokens: tokens(t),
  });
  const rows = [
    row("a", { cacheRead: 100, output: 1 }),
    row("b", { cacheRead: 5, output: 9 }),
    row("c", { cacheRead: 3 }),
  ];
  expect(rankRows(rows, "total").map((r) => [r.row.key, r.value])).toEqual([
    ["a", 101],
    ["b", 14],
    ["c", 3],
  ]);
  expect(rankRows(rows, "output").map((r) => r.row.key)).toEqual(["b", "a"]);
});

it("axisTicks：刻度取整、盖住最大值；token 数没有小数刻度", () => {
  expect(axisTicks(820e6)).toEqual([0, 250e6, 500e6, 750e6, 1e9]);
  expect(axisTicks(1000)).toEqual([0, 250, 500, 750, 1000]);
  expect(axisTicks(452_000)).toEqual([0, 150e3, 300e3, 450e3, 600e3]);
  expect(axisTicks(3)).toEqual([0, 1, 2, 3, 4]);
  expect(axisTicks(0)).toEqual([0, 1, 2, 3, 4]);
});
