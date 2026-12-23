import { DAY_MS, formatDay, parseDay, type HeatDay } from "./heat-grid";
import type {
  UsageDay,
  UsageMetric,
  UsageOverview,
  UsageRange,
  UsageRankIdentity,
  UsageRankRow,
  UsageTokens,
} from "./types";

/** 从汇总数据到各图所需数字的纯计算；切换口径不用重新取数。 */

export function metricValue(tokens: UsageTokens, metric: UsageMetric): number {
  return metric === "total"
    ? tokens.input + tokens.output + tokens.cacheRead + tokens.cacheWrite
    : tokens[metric];
}

/** 若干天在某个口径下的合计，主线与子代理分开。 */
export function sumDays(days: UsageDay[], metric: UsageMetric) {
  let main = 0;
  let subagent = 0;
  for (const d of days) {
    main += metricValue(d.main, metric);
    subagent += metricValue(d.subagent, metric);
  }
  return { main, subagent, total: main + subagent };
}

export function heatDays(days: UsageDay[], metric: UsageMetric): HeatDay[] {
  return days.map((d) => ({ day: d.day, count: sumDays([d], metric).total }));
}

export interface TrendBar {
  /** 这一根包含的第一天与最后一天。 */
  from: string;
  to: string;
  main: number;
  subagent: number;
}

/** 近 7 天、近 30 天一天一根；全部时一周一根，周日起，与热力图的列对齐。 */
export function trendBars(
  { from, today, days }: Pick<UsageOverview, "from" | "today" | "days">,
  range: UsageRange,
  metric: UsageMetric,
): TrendBar[] {
  const byDay = new Map(days.map((d) => [d.day, d]));
  const end = parseDay(today);
  const bars: TrendBar[] = [];
  for (let ts = parseDay(from); ts <= end; ts += DAY_MS) {
    const day = formatDay(ts);
    const startsBar =
      range !== "all" || bars.length === 0 || new Date(ts).getUTCDay() === 0;
    if (startsBar) bars.push({ from: day, to: day, main: 0, subagent: 0 });
    const bar = bars[bars.length - 1];
    bar.to = day;
    const spent = byDay.get(day);
    if (!spent) continue;
    bar.main += metricValue(spent.main, metric);
    bar.subagent += metricValue(spent.subagent, metric);
  }
  return bars;
}

export interface RankedRow<R extends UsageRankIdentity = UsageRankIdentity> {
  row: R;
  value: number;
}

/** 某个口径下的排行，从高到低；这个口径下是 0 的不列，合计不受影响。 */
export function rankRows(
  rows: UsageRankRow[],
  metric: UsageMetric,
): RankedRow<UsageRankRow>[] {
  return rows
    .map((row) => ({ row, value: metricValue(row.tokens, metric) }))
    .filter((r) => r.value > 0)
    .sort((a, b) => b.value - a.value);
}

/**
 * 纵轴的五条刻度，从 0 起、间隔是整齐的数，最上面一条不低于 `max`。`minStep` 是最小的间隔：
 * token 数没有小数，金额可以小到零头。
 */
export function axisTicks(max: number, minStep = 1): number[] {
  const rough = Math.max(minStep, max / 4);
  const magnitude = 10 ** Math.floor(Math.log10(rough));
  const step =
    [1, 1.5, 2, 2.5, 3, 4, 5, 10]
      .map((k) => k * magnitude)
      .find((s) => s >= rough && (minStep < 1 || Number.isInteger(s))) ?? rough;
  return [0, 1, 2, 3, 4].map((i) => i * step);
}
