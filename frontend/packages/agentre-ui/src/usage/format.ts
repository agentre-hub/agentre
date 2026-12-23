import * as React from "react";

import { useUiTranslation } from "../i18n";
import type { UsageMoney } from "./types";

const UNITS = [
  ["K", 1e3],
  ["M", 1e6],
  ["B", 1e9],
] as const;

/**
 * token 数的缩写：K / M / B，不足 100 保留一位小数，否则取整。四舍五入凑满 1000 时进到下一个
 * 单位，所以不会出现「1000K」；B 是最大的单位。
 *
 * 与转录里的 `formatTokens`（k / M）不是同一种写法：那一份显示单次回复，到不了 B。
 */
export function formatUsage(n: number): string {
  if (n < 1000) return String(n);
  for (const [unit, size] of UNITS) {
    const value = n / size;
    const text = value < 99.95 ? value.toFixed(1) : String(Math.round(value));
    if (Number(text) < 1000 || unit === "B") return text + unit;
  }
  return String(n);
}

/** 占比；不到 1% 但不是 0 的写「<1%」。 */
export function formatShare(part: number, total: number): string {
  if (total <= 0 || part <= 0) return "0%";
  const percent = Math.round((part / total) * 100);
  return percent < 1 ? "<1%" : `${percent}%`;
}

const dollars = new Intl.NumberFormat("en-US", {
  style: "currency",
  currency: "USD",
});

/** 金额，写到分；大于 0 但不足 1 分的写「<$0.01」。单价只有美元，各语言写法相同。 */
export function formatMoney(money: UsageMoney): string {
  return money.underOneCent ? "<$0.01" : dollars.format(money.cents / 100);
}

/** 纵轴上的金额：整数不带小数，一万以上缩写，小于一分的写全。 */
export function formatDollarTick(value: number): string {
  if (value === 0) return "$0";
  return new Intl.NumberFormat("en-US", {
    style: "currency",
    currency: "USD",
    notation: value >= 10_000 ? "compact" : "standard",
    minimumFractionDigits: value >= 10_000 || Number.isInteger(value) ? 0 : 2,
    maximumFractionDigits: value >= 10_000 ? 1 : value < 0.1 ? 6 : 2,
  }).format(value);
}

const at = (day: string) => new Date(`${day}T00:00:00Z`);

/**
 * `YYYY-MM-DD` 的几种显示。日子已经由数据来源按时区分好，所以全程按 UTC 格式化，不再换算。
 */
export function useDayFormat() {
  const { i18n } = useUiTranslation();
  const language = i18n.resolvedLanguage ?? "en";
  return React.useMemo(() => {
    const format = (options: Intl.DateTimeFormatOptions) =>
      new Intl.DateTimeFormat(language, { ...options, timeZone: "UTC" });
    const medium = format({ dateStyle: "medium" });
    const short = format({ month: "numeric", day: "numeric" });
    const weekday = format({ weekday: "short" });
    const month = format({ month: "short" });
    const yearMonth = format({ year: "numeric", month: "long" });
    return {
      medium: (day: string) => medium.format(at(day)),
      /** 首尾同一天时就是那一天。 */
      range: (from: string, to: string) => medium.formatRange(at(from), at(to)),
      short: (day: string) => short.format(at(day)),
      weekday: (day: string) => weekday.format(at(day)),
      /** `month` 是 `YYYY-MM`。 */
      yearMonth: (month: string) => yearMonth.format(at(`${month}-01`)),
      /** `index` 从 0 起。 */
      month: (year: number, index: number) =>
        month.format(new Date(Date.UTC(year, index, 1))),
    };
  }, [language]);
}
