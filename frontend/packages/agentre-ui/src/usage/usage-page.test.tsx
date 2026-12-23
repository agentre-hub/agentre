import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import type {
  BillPort,
  PriceSaveRequest,
  PricePort,
  UsageBill,
  UsageDataPort,
  UsageDay,
  UsageOverview,
  UsageRange,
  UsageRankRow,
  UsageTokens,
} from "./types";
import { USAGE_REFRESH_DELAY_MS } from "./use-live-query";
import { bill, money, priceList, priceRow } from "./__testing__/fixtures";
import { UsagePage as FullUsagePage } from "./usage-page";

afterEach(() => vi.useRealTimers());

/** Token 视图的用例用不到账单与单价：它们没打开就不取数，取了就挂着。 */
const UNUSED = {
  billPort: { loadBill: vi.fn(() => new Promise<never>(() => {})) },
  pricePort: {
    loadPrices: vi.fn(() => new Promise<never>(() => {})),
    previewSeries: () => new Promise<never>(() => {}),
    savePrice: () => new Promise<never>(() => {}),
    clearPrice: () => new Promise<never>(() => {}),
  },
} satisfies { billPort: BillPort; pricePort: PricePort };
const UsagePage = ({ port }: { port: UsageDataPort }) => (
  <FullUsagePage port={port} {...UNUSED} />
);

const tokens = (
  input: number,
  output: number,
  cacheRead: number,
  cacheWrite: number,
): UsageTokens => ({ input, output, cacheRead, cacheWrite });
const NONE = tokens(0, 0, 0, 0);

const row = (
  key: string,
  t: UsageTokens,
  kind: UsageRankRow["kind"] = "",
): UsageRankRow => ({ key, kind, name: kind ? "" : key, tokens: t });

const DAYS: UsageDay[] = [
  {
    day: "2026-12-20",
    main: tokens(1000, 2000, 30_000, 4000),
    subagent: tokens(500, 1000, 0, 0),
  },
  {
    day: "2026-12-22",
    main: tokens(500, 3000, 58_000, 0),
    subagent: NONE,
  },
];

/** 总量 100K：输入 2.0K、输出 6.0K、缓存读取 88.0K、缓存写入 4.0K。 */
function overview(over: Partial<UsageOverview> = {}): UsageOverview {
  return {
    empty: false,
    today: "2026-12-22",
    from: "2026-11-23",
    heatmap: [
      { day: "2026-10-05", main: tokens(1, 0, 0, 0), subagent: NONE },
      ...DAYS,
    ],
    days: DAYS,
    agents: [
      row("Frontend", tokens(500, 1000, 70_000, 4000)),
      row("Reviewer", tokens(1000, 4500, 18_000, 0)),
      row("deleted", tokens(500, 500, 0, 0), "deleted"),
    ],
    projects: [
      row("Harbor", tokens(1500, 5000, 80_000, 4000)),
      row("none", tokens(500, 500, 0, 0), "none"),
      row("deleted", tokens(0, 500, 8000, 0), "deleted"),
    ],
    models: [
      row("claude-opus-5-6", tokens(1000, 6000, 88_000, 4000)),
      row("none", tokens(1000, 0, 0, 0), "none"),
    ],
    ...over,
  };
}

type Pending = {
  range: UsageRange;
  resolve: (o: UsageOverview) => void;
  reject: () => void;
};

/** 每次取数都挂起，由用例决定何时、以什么结果落地。 */
function manualPort() {
  const calls: Pending[] = [];
  const listeners = new Set<() => void>();
  const port: UsageDataPort = {
    loadOverview: (range) =>
      new Promise((resolve, reject) => {
        calls.push({ range, resolve, reject: () => reject(new Error("db")) });
      }),
    subscribe: (onChange) => {
      listeners.add(onChange);
      return () => listeners.delete(onChange);
    },
  };
  const settle = async (index: number, result: UsageOverview | "fail") => {
    await act(async () => {
      if (result === "fail") calls[index].reject();
      else calls[index].resolve(result);
    });
  };
  const notify = () => act(() => listeners.forEach((l) => l()));
  return { port, calls, listeners, settle, notify };
}

async function renderReady(data = overview()) {
  const load = vi.fn(async (_range: UsageRange) => data);
  const view = render(<UsagePage port={{ loadOverview: load }} />);
  await screen.findByRole("radio", { name: "Total 100K" });
  return { ...view, load };
}

const card = (name: string) => screen.getByRole("region", { name });
/** 每行读屏听得到的文字：头像与条形是装饰，不算。 */
const rowsOf = (name: string) =>
  within(card(name))
    .getAllByRole("listitem")
    .map((li) => {
      const copy = li.cloneNode(true) as HTMLElement;
      copy.querySelectorAll('[aria-hidden="true"]').forEach((n) => n.remove());
      return copy.textContent;
    });

describe("Token 视图的数字", () => {
  it("默认看近 30 天的总量：五个数字、今天、图例合计与三个排行对得上", async () => {
    const { load } = await renderReady();
    expect(load).toHaveBeenCalledWith("30d");
    expect(
      within(screen.getByRole("radiogroup", { name: "Measure" }))
        .getAllByRole("radio")
        .map((r) => r.textContent),
    ).toEqual([
      "Total 100K",
      "Input 2.0K",
      "Output 6.0K",
      "Cache read 88.0K",
      "Cache write 4.0K",
    ]);
    expect(screen.getByRole("radio", { name: /Total/ })).toBeChecked();
    expect(card("Daily usage")).toHaveTextContent("Today 61.5K");
    expect(card("Total over time")).toHaveTextContent(
      "Main thread98.5KSubagents1.5K",
    );
    expect(rowsOf("Agents")).toEqual([
      "Frontend75.5K76%",
      "Reviewer23.5K24%",
      "Deleted agents1.0K1%",
    ]);
    expect(rowsOf("Projects")).toEqual([
      "Harbor90.5K91%",
      "Deleted projects8.5K9%",
      "No project1.0K1%",
    ]);
    expect(rowsOf("Models")).toEqual([
      "claude-opus-5-699.0K99%",
      "Unknown model1.0K1%",
    ]);
  });

  it("选一个数字，热力图、趋势与排行都换成这个口径，不用重新取数", async () => {
    const user = userEvent.setup();
    const { load } = await renderReady();
    await user.click(screen.getByRole("radio", { name: /Output/ }));

    expect(card("Daily usage")).toHaveTextContent("Today 3.0K");
    expect(card("Output over time")).toHaveTextContent(
      "Main thread5.0KSubagents1.0K",
    );
    expect(rowsOf("Agents")).toEqual([
      "Reviewer4.5K75%",
      "Frontend1.0K17%",
      "Deleted agents5008%",
    ]);
    // 只有输入的那几行在这个口径下是 0，不列。
    expect(rowsOf("Models")).toEqual(["claude-opus-5-66.0K100%"]);
    expect(document.querySelector('[data-day="2026-10-05"]')).toHaveAttribute(
      "data-level",
      "0",
    );
    expect(load).toHaveBeenCalledTimes(1);
  });

  it("方向键在五个数字之间切换", async () => {
    const user = userEvent.setup();
    await renderReady();
    await user.click(screen.getByRole("radio", { name: /Total/ }));
    for (const name of [/Input/, /Output/]) {
      await user.keyboard("{ArrowRight>}");
      await waitFor(() =>
        expect(screen.getByRole("radio", { name })).toBeChecked(),
      );
      await user.keyboard("{/ArrowRight}");
    }
    expect(screen.getByRole("radio", { name: /Output/ })).toHaveFocus();
    expect(card("Output over time")).toBeInTheDocument();
  });
});

describe("趋势", () => {
  it("近 30 天一天一根；悬停给出日期与两个数值", async () => {
    const user = userEvent.setup();
    await renderReady();
    const bars = screen.getAllByTestId("usage-bar");
    expect(bars).toHaveLength(30);
    const target = bars.find((b) => b.dataset.key === "2026-12-20")!;
    expect(target.querySelector('[data-segment="upper"]')).not.toBeNull();
    await user.hover(target.querySelector("rect")!);
    expect(screen.getByTestId("usage-bar-tooltip")).toHaveTextContent(
      "Dec 20, 2026Subagents1.5KMain thread37.0K",
    );
  });

  it("键盘移到一根，读屏软件听得到整句", async () => {
    const user = userEvent.setup();
    await renderReady();
    const chart = screen.getByRole("group", { name: "Total over time" });
    while (document.activeElement !== chart) await user.tab();
    expect(within(chart).getByRole("status")).toHaveTextContent(
      "Dec 22, 2026: main thread 61.5K, subagents 0",
    );
    await user.keyboard("{ArrowLeft}{ArrowLeft}");
    expect(within(chart).getByRole("status")).toHaveTextContent(
      "Dec 20, 2026: main thread 37.0K, subagents 1.5K",
    );
  });

  it("全部：一周一根", async () => {
    const user = userEvent.setup();
    const { load } = await renderReady(overview({ from: "2026-12-05" }));
    await user.click(screen.getByRole("tab", { name: "All time" }));
    expect(load).toHaveBeenLastCalledWith("all");
    await waitFor(() =>
      expect(
        screen.getAllByTestId("usage-bar").map((b) => b.dataset.key),
      ).toEqual(["2026-12-05", "2026-12-06", "2026-12-13", "2026-12-20"]),
    );
  });
});

it("排行先列前 6 项，展开看全部，再收起", async () => {
  const user = userEvent.setup();
  const models = Array.from({ length: 9 }, (_, i) =>
    row(`model-${i}`, tokens(9 - i, 0, 0, 0)),
  );
  await renderReady(overview({ models }));
  expect(rowsOf("Models")).toHaveLength(6);
  await user.click(
    within(card("Models")).getByRole("button", { name: "Show all 9" }),
  );
  expect(rowsOf("Models")).toHaveLength(9);
  await user.click(
    within(card("Models")).getByRole("button", { name: "Show less" }),
  );
  expect(rowsOf("Models")).toHaveLength(6);
  expect(within(card("Agents")).queryByRole("button")).toBeNull();
});

describe("各种状态", () => {
  it("加载中：占位条与空的热力图；口径与范围照常可选", async () => {
    const { port, settle } = manualPort();
    render(<UsagePage port={port} />);
    expect(screen.getByTestId("token-usage")).toHaveAttribute(
      "aria-busy",
      "true",
    );
    expect(screen.getAllByTestId("heat-week").length).toBeGreaterThan(1);
    expect(screen.queryByTestId("usage-bar")).toBeNull();
    expect(screen.getByRole("radio", { name: "Total" })).toBeInTheDocument();
    expect(screen.queryByText("Today")).toBeNull();
    await settle(0, overview());
    expect(screen.getByTestId("token-usage")).toHaveAttribute(
      "aria-busy",
      "false",
    );
  });

  it("从没记过用量：说明怎么会有，不显示时间范围", async () => {
    const { port, settle } = manualPort();
    render(<UsagePage port={port} />);
    await settle(
      0,
      overview({ empty: true, days: [], heatmap: [], agents: [], models: [] }),
    );
    expect(screen.getByText("No usage yet")).toBeInTheDocument();
    expect(
      screen.getByText(
        "Token usage shows up here after your first conversation turn.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByRole("tablist", { name: "Time range" })).toBeNull();
    expect(screen.queryByRole("radiogroup")).toBeNull();
  });

  it("范围内没有、更早有：数字为 0，热力图照常，趋势与排行各说明一句", async () => {
    const { port, settle } = manualPort();
    render(<UsagePage port={port} />);
    await settle(
      0,
      overview({ days: [], agents: [], projects: [], models: [] }),
    );
    expect(screen.getByRole("radio", { name: "Total 0" })).toBeInTheDocument();
    expect(document.querySelector('[data-day="2026-12-20"]')).toHaveAttribute(
      "data-level",
      "3",
    );
    expect(screen.getAllByText("No usage in this period")).toHaveLength(4);
    expect(
      screen.getByRole("tablist", { name: "Time range" }),
    ).toBeInTheDocument();
  });

  it("读取失败：说明并可重试", async () => {
    const user = userEvent.setup();
    const { port, calls, settle } = manualPort();
    render(<UsagePage port={port} />);
    await settle(0, "fail");
    expect(screen.getByRole("alert")).toHaveTextContent("Couldn't load usage");
    expect(screen.queryByRole("radiogroup")).toBeNull();

    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(screen.queryByRole("alert")).toBeNull();
    await settle(1, overview());
    expect(calls).toHaveLength(2);
    expect(screen.getByRole("radio", { name: "Total 100K" })).toBeVisible();
  });
});

describe("切换范围", () => {
  it("新数据到之前留着原来的画面；晚到的旧范围不会盖掉新范围", async () => {
    const user = userEvent.setup();
    const { port, calls, settle } = manualPort();
    render(<UsagePage port={port} />);
    await settle(0, overview());
    await user.click(screen.getByRole("tab", { name: "All time" }));
    await user.click(screen.getByRole("tab", { name: "Last 7 days" }));
    expect(calls.map((c) => c.range)).toEqual(["30d", "all", "7d"]);
    expect(screen.getByRole("radio", { name: "Total 100K" })).toBeVisible();
    expect(screen.getByTestId("token-usage")).toHaveAttribute(
      "aria-busy",
      "true",
    );
    // 原来的画面仍按它自己的范围画：一天一根，不因为选过「全部」变成一周一根。
    expect(screen.getAllByTestId("usage-bar")).toHaveLength(30);

    await settle(2, overview({ from: "2026-12-16", days: [DAYS[1]] }));
    await settle(1, overview({ from: "2020-01-01" }));
    expect(screen.getByRole("radio", { name: "Total 61.5K" })).toBeVisible();
    expect(screen.getAllByTestId("usage-bar")).toHaveLength(7);
  });

  it("新范围读取失败时说明，不把旧范围的数字当成它的", async () => {
    const user = userEvent.setup();
    const { port, settle } = manualPort();
    render(<UsagePage port={port} />);
    await settle(0, overview());
    await user.click(screen.getByRole("tab", { name: "Last 7 days" }));
    await settle(1, "fail");
    expect(screen.getByRole("alert")).toBeInTheDocument();
    // 切回去不先闪一下失败。
    await user.click(screen.getByRole("tab", { name: "Last 30 days" }));
    expect(screen.queryByRole("alert")).toBeNull();
  });
});

describe("自动更新", () => {
  async function open() {
    vi.useFakeTimers({ shouldAdvanceTime: false });
    const p = manualPort();
    const view = render(<UsagePage port={p.port} />);
    await p.settle(0, overview());
    const wait = (ms: number) =>
      act(async () => {
        await vi.advanceTimersByTimeAsync(ms);
      });
    return { ...p, ...view, wait };
  }
  const click = (el: HTMLElement) => act(() => el.click());

  it("一串通知合并成一次取数，保持当前口径与范围", async () => {
    const p = await open();
    click(screen.getByRole("radio", { name: /Output/ }));
    p.notify();
    p.notify();
    await p.wait(USAGE_REFRESH_DELAY_MS - 1);
    p.notify();
    expect(p.calls).toHaveLength(1);
    await p.wait(1);
    expect(p.calls.map((c) => c.range)).toEqual(["30d", "30d"]);
    // 更新期间不退回占位条，页面高度与滚动位置不变。
    expect(screen.getByTestId("token-usage")).toHaveAttribute(
      "aria-busy",
      "false",
    );
    await p.settle(
      1,
      overview({
        days: [
          ...DAYS,
          { day: "2026-12-21", main: tokens(0, 9000, 0, 0), subagent: NONE },
        ],
      }),
    );
    expect(screen.getByRole("radio", { name: "Output 15.0K" })).toBeChecked();
  });

  it("取数期间又有新用量：这次落地后再取一次，不漏掉最后一笔", async () => {
    const p = await open();
    p.notify();
    await p.wait(USAGE_REFRESH_DELAY_MS);
    p.notify();
    await p.wait(USAGE_REFRESH_DELAY_MS * 3);
    expect(p.calls).toHaveLength(2);
    await p.settle(1, overview());
    await p.wait(USAGE_REFRESH_DELAY_MS);
    expect(p.calls).toHaveLength(3);
  });

  it("后台更新失败：留着已有的数字，下一次有新用量时再试", async () => {
    const p = await open();
    p.notify();
    await p.wait(USAGE_REFRESH_DELAY_MS);
    await p.settle(1, "fail");
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByRole("radio", { name: "Total 100K" })).toBeVisible();
    p.notify();
    await p.wait(USAGE_REFRESH_DELAY_MS);
    expect(p.calls).toHaveLength(3);
  });

  it("离开页面后不再取数", async () => {
    const p = await open();
    p.notify();
    p.unmount();
    expect(p.listeners.size).toBe(0);
    await p.wait(USAGE_REFRESH_DELAY_MS);
    expect(p.calls).toHaveLength(1);
  });
});

describe("三个视图", () => {
  /** 单价改了账单就跟着变：和真的后端一样，两边读的是同一份单价。 */
  function linkedPorts() {
    let input: number | null = null;
    const loadBill = vi.fn(async (month: string | null): Promise<UsageBill> => {
      const total = money(String(input ?? 0));
      return bill({
        month: month ?? "2026-12",
        total,
        groups: [
          {
            provider: { key: "relay", kind: "", name: "Relay" },
            cost: total,
            rows: [
              {
                model: "example-preview",
                tokens: tokens(1_000_000, 0, 0, 0),
                cost: total,
                source: input === null ? "unpriced" : "custom",
                series: "",
              },
            ],
          },
        ],
      });
    });
    const pricePort: PricePort = {
      loadPrices: vi.fn(async () =>
        priceList(
          input === null
            ? {}
            : {
                "example-preview": priceRow("example-preview", {
                  source: "custom",
                  price: { input, output: 2 },
                  clearable: true,
                }),
              },
        ),
      ),
      previewSeries: async () => ({
        problem: "",
        applies: [],
        ownPriced: [],
        otherSeries: [],
      }),
      savePrice: vi.fn(async ({ price }: PriceSaveRequest) => {
        input = price.input;
        return { ok: true as const };
      }),
      clearPrice: async () => ({ ok: true }),
    };
    return { billPort: { loadBill }, pricePort };
  }

  it("默认 Token；账单与单价打开时才取数，右侧的控件跟着换", async () => {
    const user = userEvent.setup();
    const ports = linkedPorts();
    render(
      <FullUsagePage
        port={{ loadOverview: async () => overview() }}
        {...ports}
      />,
    );
    expect(screen.getByRole("tab", { name: "Tokens" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    await screen.findByRole("radio", { name: "Total 100K" });
    expect(ports.billPort.loadBill).not.toHaveBeenCalled();
    expect(ports.pricePort.loadPrices).not.toHaveBeenCalled();

    await user.click(screen.getByRole("tab", { name: "Bill" }));
    expect(await screen.findByText("December 2026")).toBeInTheDocument();
    expect(screen.queryByRole("tablist", { name: "Time range" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Previous month" }));
    expect(await screen.findByText("November 2026")).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "Prices" }));
    expect(await screen.findByRole("region", { name: "Relay" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "Previous month" })).toBeNull();
    // 切回来还在翻到的那个月。
    await user.click(screen.getByRole("tab", { name: "Bill" }));
    expect(screen.getByText("November 2026")).toBeInTheDocument();
  });

  it("点未定价直接展开那一行；存好之后切回账单就是新价算的", async () => {
    const user = userEvent.setup();
    const ports = linkedPorts();
    render(
      <FullUsagePage
        port={{ loadOverview: async () => overview() }}
        {...ports}
      />,
    );
    await user.click(screen.getByRole("tab", { name: "Bill" }));
    await user.click(
      await screen.findByRole("button", {
        name: "No price: set one for example-preview",
      }),
    );
    expect(screen.getByRole("tab", { name: "Prices" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(await screen.findByRole("textbox", { name: "Input" })).toHaveFocus();
    await user.type(screen.getByRole("textbox", { name: "Input" }), "7");
    await user.type(screen.getByRole("textbox", { name: "Output" }), "2");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());

    // 账单在保存那一刻就重算了，不等下一次变化通知。
    expect(ports.billPort.loadBill).toHaveBeenCalledTimes(2);
    await user.click(screen.getByRole("tab", { name: "Bill" }));
    expect(screen.getByTestId("bill-totals")).toHaveTextContent("total$7.00");
    // 再从页签进单价，不会又展开上次那一行。
    await user.click(screen.getByRole("tab", { name: "Prices" }));
    expect(screen.queryByRole("textbox")).toBeNull();
  });
});
