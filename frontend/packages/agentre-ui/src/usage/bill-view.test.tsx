import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { TouchProvider } from "../ui/touch";
import { BillMonthPicker, BillView } from "./bill-view";
import { bill, cost, money, providerRow } from "./__testing__/fixtures";
import type { BillPort, PriceFocus, UsageBill } from "./types";
import { useBill } from "./use-bill";

function Bill({
  port,
  onUnpriced = () => {},
}: {
  port: BillPort;
  onUnpriced?: (target: PriceFocus) => void;
}) {
  const state = useBill(port);
  return (
    <>
      <BillMonthPicker bill={state} />
      <BillView bill={state} onUnpriced={onUnpriced} />
    </>
  );
}

async function renderBill(
  data: UsageBill = bill(),
  onUnpriced?: (target: PriceFocus) => void,
) {
  const load = vi.fn(async (_month: string | null) => data);
  render(<Bill port={{ loadBill: load }} onUnpriced={onUnpriced} />);
  await screen.findByText("Estimated total");
  await act(async () => {});
  return load;
}

const card = (name: string) => screen.getByRole("region", { name });
const cellsOf = (row: HTMLElement) =>
  Array.from(row.querySelectorAll("th,td")).map((c) => c.textContent);

describe("账单的数字与明细", () => {
  it("三个数字取自数据来源算好的金额；不足 1 分写成 <$0.01", async () => {
    await renderBill(bill({ unbound: money("0.004") }));
    const totals = screen.getByTestId("bill-totals");
    expect(totals).toHaveTextContent(
      "Estimated total$1,028.30Provider charges$28.30No linked provider<$0.01",
    );
  });

  it("按供应商分组：小计、来源标注、按官方价折算，已删除的有自己的叫法", async () => {
    await renderBill();
    const rows = within(card("Breakdown")).getAllByRole("row");
    expect(rows.map(cellsOf)).toEqual([
      [
        "Model",
        "Input",
        "Output",
        "Cache read",
        "Cache write",
        "Tokens",
        "Cost",
      ],
      ["Relay", "", "", "$21.00"],
      [
        "claude-opus-5-6Custom price",
        "2.0M",
        "1.0M",
        "–",
        "–",
        "3.0M",
        "$21.00",
      ],
      ["example-preview", "9.0M", "–", "–", "–", "9.0M", "No price"],
      ["Deleted provider", "", "", "$7.30"],
      [
        "ds-liteCustom priceSeries ds-*",
        "1.0M",
        "–",
        "–",
        "–",
        "1.0M",
        "$7.30",
      ],
      ["No linked providerValued at list prices", "", "", "$1,000.00"],
      [
        "claude-sonnet-5-6Series claude-sonnet*",
        "1.0M",
        "–",
        "5.0M",
        "2.0M",
        "8.0M",
        "$1,000.00",
      ],
      ["Unknown model", "1.0M", "–", "–", "–", "1.0M", "No price"],
    ]);
  });

  it("点未定价，交出是哪家的哪个模型；没有模型名的没法定价，不是按钮", async () => {
    const user = userEvent.setup();
    const onUnpriced = vi.fn();
    await renderBill(bill(), onUnpriced);
    const buttons = within(card("Breakdown")).getAllByRole("button");
    expect(buttons).toHaveLength(1);
    await user.click(
      screen.getByRole("button", {
        name: "No price: set one for example-preview",
      }),
    );
    expect(onUnpriced).toHaveBeenCalledWith({
      providerKey: "relay",
      name: "example-preview",
      provider: { key: "relay", kind: "", name: "Relay" },
    });
  });

  it("每日费用里未绑定供应商用自己的颜色，图与图例一致", async () => {
    await renderBill();
    const daily = card("Daily cost");
    expect(daily.querySelector(".fill-usage-unbound")).not.toBeNull();
    expect(daily.querySelector(".bg-usage-unbound")).not.toBeNull();
    expect(daily.innerHTML).not.toContain("usage-subagent");
  });

  it("排行按费用：占比按合计，没有费用的不列", async () => {
    await renderBill();
    const agents = within(card("Agents")).getAllByRole("listitem");
    expect(agents.map((li) => li.textContent)).toEqual([
      expect.stringContaining("Frontend$1,021.0099%"),
      expect.stringContaining("Deleted agents$7.301%"),
    ]);
    expect(card("Projects")).toHaveTextContent("No project$1,028.30100%");
  });
});

describe("每日费用", () => {
  it("一天一根，从 1 号到今天；悬停给出日期与两类费用", async () => {
    const user = userEvent.setup();
    await renderBill();
    const bars = screen.getAllByTestId("usage-bar");
    expect(bars).toHaveLength(22);
    expect(bars[0].dataset.key).toBe("2026-12-01");
    await user.hover(bars[2].querySelector("rect")!);
    expect(screen.getByTestId("usage-bar-tooltip")).toHaveTextContent(
      "Dec 3, 2026No linked provider$1,000.00Provider charges$7.30",
    );
    // 整月的金额都很小时，纵轴写得出小数，不会全是 $0。
    expect(card("Daily cost").querySelector("svg")).toHaveTextContent("$1,200");
  });

  it("金额都不到一美元时纵轴写到分", async () => {
    await renderBill(
      bill({
        days: [
          { day: "2026-12-01", providers: money("0.11"), unbound: money("0") },
        ],
      }),
    );
    expect(card("Daily cost").querySelector("svg")).toHaveTextContent(
      "$0$0.03$0.06$0.09$0.12",
    );
  });
});

describe("没有用量与没有费用", () => {
  it("这个月没有用量：数字是 $0.00，其余各处说明一句", async () => {
    await renderBill(
      bill({
        total: money("0"),
        providers: money("0"),
        unbound: money("0"),
        days: [],
        groups: [],
        agents: [],
        projects: [],
      }),
    );
    expect(screen.getByTestId("bill-totals")).toHaveTextContent(
      "Estimated total$0.00Provider charges$0.00No linked provider$0.00",
    );
    expect(screen.getAllByText("No usage this month")).toHaveLength(4);
  });

  it("有用量但都没定价：明细照列，图与排行说没有费用，不说没有用量", async () => {
    await renderBill(
      bill({
        total: money("0"),
        days: [
          { day: "2026-12-01", providers: money("0"), unbound: money("0") },
        ],
        groups: [
          {
            provider: { key: "", kind: "none", name: "" },
            cost: money("0"),
            rows: [providerRow("example-preview", { source: "unpriced" })],
          },
        ],
        agents: [cost("Frontend", "0")],
        projects: [cost("Harbor", "0")],
      }),
    );
    expect(screen.queryByText("No usage this month")).toBeNull();
    expect(screen.getAllByText("No cost this month")).toHaveLength(3);
    expect(card("Breakdown")).toHaveTextContent("example-preview");
  });
});

describe("翻月", () => {
  function manual() {
    const calls: {
      month: string | null;
      settle: (b: UsageBill | "fail") => Promise<void>;
    }[] = [];
    const port: BillPort = {
      loadBill: (month) =>
        new Promise((resolve, reject) => {
          calls.push({
            month,
            settle: (b) =>
              act(async () => {
                if (b === "fail") reject(new Error("db"));
                else resolve(b);
              }),
          });
        }),
    };
    return { calls, port };
  }
  const prev = () => screen.getByRole("button", { name: "Previous month" });
  const next = () => screen.getByRole("button", { name: "Next month" });

  it("默认本月，不能翻到将来，也不能翻到最早有用量的月份之前", async () => {
    const user = userEvent.setup();
    const { calls, port } = manual();
    render(<Bill port={port} />);
    expect(calls.map((c) => c.month)).toEqual([null]);
    expect(screen.getByTestId("usage-bill")).toHaveAttribute(
      "aria-busy",
      "true",
    );
    await calls[0].settle(bill());
    expect(screen.getByText("December 2026")).toBeInTheDocument();
    expect(next()).toBeDisabled();

    await user.click(prev());
    // 新数据到之前就看得出翻到了哪个月，也能接着翻。
    expect(screen.getByText("November 2026")).toBeInTheDocument();
    await user.click(prev());
    expect(calls.map((c) => c.month)).toEqual([null, "2026-11", "2026-10"]);
    expect(prev()).toBeDisabled();
    await calls[2].settle(bill({ month: "2026-10", total: money("3") }));
    await calls[1].settle(bill({ month: "2026-11", total: money("4") }));
    expect(screen.getByTestId("bill-totals")).toHaveTextContent("total$3.00");

    await user.click(next());
    await user.click(next());
    // 回到本月就又跟着「今天」走，不钉死在这个月份上。
    expect(calls.at(-1)!.month).toBeNull();
  });

  it("读取失败可以重试；月份照样能翻", async () => {
    const user = userEvent.setup();
    const { calls, port } = manual();
    render(<Bill port={port} />);
    await calls[0].settle(bill());
    await user.click(prev());
    await calls[1].settle("fail");
    expect(screen.getByRole("alert")).toHaveTextContent("Couldn't load usage");
    expect(screen.queryByTestId("bill-totals")).toBeNull();
    await user.click(screen.getByRole("button", { name: "Retry" }));
    await calls[2].settle(bill({ month: "2026-11" }));
    expect(screen.queryByRole("alert")).toBeNull();
    expect(next()).toBeEnabled();
  });
});

it("触屏上翻月与未定价的点按区不小于 44px", async () => {
  render(
    <TouchProvider>
      <Bill port={{ loadBill: async () => bill() }} />
    </TouchProvider>,
  );
  await screen.findByText("Estimated total");
  expect(screen.getByRole("button", { name: "Next month" })).toHaveClass(
    "size-11",
  );
  expect(
    screen.getByRole("button", { name: /set one for example-preview/ }),
  ).toHaveClass("min-h-11");
});
