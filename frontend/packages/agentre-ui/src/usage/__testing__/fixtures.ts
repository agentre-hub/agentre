import type {
  BillRow,
  CostRankRow,
  PriceList,
  PriceRow,
  UsageBill,
  UsageMoney,
} from "../types";

/** 账单与单价用例共用的假数据。金额的分与「不足 1 分」平时由 Go 算，这里照着写。 */

export function money(usd: string): UsageMoney {
  const value = Number(usd);
  return {
    usd,
    cents: Math.round(value * 100),
    underOneCent: value > 0 && value < 0.01,
  };
}

const M = 1_000_000;

export function providerRow(
  model: string,
  over: Partial<BillRow> = {},
): BillRow {
  return {
    model,
    tokens: { input: M, output: 0, cacheRead: 0, cacheWrite: 0 },
    cost: money("0"),
    source: "official",
    series: "",
    ...over,
  };
}

export const cost = (
  key: string,
  usd: string,
  kind: CostRankRow["kind"] = "",
): CostRankRow => ({ key, kind, name: kind ? "" : key, cost: money(usd) });

export function bill(over: Partial<UsageBill> = {}): UsageBill {
  return {
    month: "2026-12",
    thisMonth: "2026-12",
    firstMonth: "2026-10",
    from: "2026-12-01",
    to: "2026-12-22",
    total: money("1028.3"),
    providers: money("28.3"),
    unbound: money("1000"),
    days: [
      { day: "2026-12-01", providers: money("21"), unbound: money("0") },
      { day: "2026-12-03", providers: money("7.3"), unbound: money("1000") },
    ],
    groups: [
      {
        provider: { key: "relay", kind: "", name: "Relay" },
        cost: money("21"),
        rows: [
          providerRow("claude-opus-5-6", {
            tokens: { input: 2 * M, output: M, cacheRead: 0, cacheWrite: 0 },
            cost: money("21"),
            source: "custom",
          }),
          providerRow("example-preview", {
            tokens: { input: 9 * M, output: 0, cacheRead: 0, cacheWrite: 0 },
            source: "unpriced",
          }),
        ],
      },
      {
        provider: { key: "gone", kind: "deleted", name: "" },
        cost: money("7.3"),
        rows: [
          providerRow("ds-lite", {
            cost: money("7.3"),
            source: "custom",
            series: "ds-*",
          }),
        ],
      },
      {
        provider: { key: "", kind: "none", name: "" },
        cost: money("1000"),
        rows: [
          providerRow("claude-sonnet-5-6", {
            tokens: {
              input: M,
              output: 0,
              cacheRead: 5 * M,
              cacheWrite: 2 * M,
            },
            cost: money("1000"),
            series: "claude-sonnet*",
          }),
          providerRow("", { source: "unpriced" }),
        ],
      },
    ],
    agents: [
      cost("Frontend", "1021"),
      cost("deleted", "7.3", "deleted"),
      cost("Idle", "0"),
    ],
    projects: [cost("none", "1028.3", "none")],
    ...over,
  };
}

export function priceRow(name: string, over: Partial<PriceRow> = {}): PriceRow {
  return {
    name,
    series: false,
    covers: 0,
    source: "unpriced",
    pricedBy: "",
    price: null,
    clearable: false,
    afterClear: "",
    ...over,
  };
}

/** `replace` 按名字换掉 Relay 组里的一行。 */
export function priceList(replace: Record<string, PriceRow> = {}): PriceList {
  const relay = [
    priceRow("claude-*", {
      series: true,
      covers: 2,
      source: "custom",
      price: { input: 1, output: 2 },
      clearable: true,
    }),
    priceRow("claude-haiku-5-5", {
      source: "custom",
      pricedBy: "claude-*",
      price: { input: 1, output: 2 },
    }),
    priceRow("claude-opus-5-6", {
      source: "custom",
      price: {
        input: 3,
        output: 15,
        cacheRead: 0.3,
        cacheWrite5m: 3.75,
        cacheWrite1h: 0,
      },
      clearable: true,
      afterClear: "official",
    }),
    priceRow("example-preview"),
  ];
  return {
    groups: [
      {
        provider: { key: "relay", kind: "", name: "Relay" },
        rows: relay.map((r) => replace[r.name] ?? r),
      },
      {
        provider: { key: "gone", kind: "deleted", name: "" },
        rows: [
          priceRow("glm-5.4", {
            source: "official",
            pricedBy: "glm-*",
            price: { input: 1, output: 2 },
          }),
        ],
      },
      {
        provider: { key: "", kind: "none", name: "" },
        rows: [
          priceRow("claude-opus-5-6", {
            source: "official",
            price: { input: 5, output: 25 },
          }),
        ],
      },
    ],
  };
}
