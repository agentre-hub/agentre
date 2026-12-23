import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { bill, cost, money, priceList } from "./__testing__/fixtures";
import type {
  BillPort,
  PricePort,
  UsageBill,
  UsageDataPort,
  UsageNotEnabled,
  UsageOverview,
  UsageRankRow,
  UsageTokens,
} from "./types";
import { UsagePage, type UsageAccount } from "./usage-page";

const NONE = { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 };
const input = (n: number): UsageTokens => ({ ...NONE, input: n });
const row = (
  key: string,
  n: number,
  over: Partial<UsageRankRow> = {},
): UsageRankRow => ({ key, kind: "", name: key, tokens: input(n), ...over });

function overview(
  total: number,
  over: Partial<UsageOverview> = {},
): UsageOverview {
  const days = [{ day: "2026-12-22", main: input(total), subagent: NONE }];
  return {
    empty: false,
    today: "2026-12-22",
    from: "2026-11-23",
    heatmap: days,
    days,
    agents: [row("Frontend", total)],
    projects: [row("Harbor", total)],
    models: [row("claude-opus-5-6", total)],
    ...over,
  };
}

const DEVICES = [
  row("laptop", 6000, {
    device: { online: true, reportedThrough: "2026-12-22" },
  }),
  row("desktop", 2000, {
    device: { online: false, reportedThrough: "2026-12-20" },
  }),
];
const NOT_ENABLED: UsageNotEnabled = { notEnabled: true };

/** 一个来源：每次取数都挂起，由用例决定何时落地。 */
function source<T>() {
  const calls: { resolve: (value: T) => void; reject: () => void }[] = [];
  const load = vi.fn(
    (_key: unknown) =>
      new Promise<T>((resolve, reject) => {
        calls.push({ resolve, reject: () => reject(new Error("offline")) });
      }),
  );
  const settle = (index: number, value: T | "fail") =>
    act(async () => {
      if (value === "fail") calls[index].reject();
      else calls[index].resolve(value);
    });
  return { load, settle };
}

const pricePort: PricePort = {
  loadPrices: async () => priceList(),
  previewSeries: async () => ({
    problem: "",
    applies: [],
    ownPriced: [],
    otherSeries: [],
  }),
  savePrice: async () => ({ ok: true }),
  clearPrice: async () => ({ ok: true }),
};

function setup() {
  const local = source<UsageOverview>();
  const remote = source<UsageOverview | UsageNotEnabled>();
  const localBill = source<UsageBill>();
  const remoteBill = source<UsageBill | UsageNotEnabled>();
  const port: UsageDataPort = { loadOverview: local.load };
  const billPort: BillPort = { loadBill: localBill.load };
  const account: UsageAccount = {
    port: { loadOverview: remote.load },
    billPort: { loadBill: remoteBill.load },
    onOpenSettings: vi.fn(),
  };
  const page = (signedIn: UsageAccount | undefined) => (
    <UsagePage
      port={port}
      billPort={billPort}
      pricePort={pricePort}
      account={signedIn}
    />
  );
  const view = render(page(account));
  return {
    user: userEvent.setup(),
    local,
    remote,
    localBill,
    remoteBill,
    account,
    signIn: (next: UsageAccount | undefined) => view.rerender(page(next)),
  };
}

const scope = (name: string) => screen.getByRole("tab", { name });
const total = (text: string) =>
  screen.queryByRole("radio", { name: `Total ${text}` });
const card = (name: string) => screen.getByRole("region", { name });

describe("本机 / 整个账号", () => {
  it("没登录时不出现；登录后默认本机，不去读账号", async () => {
    const s = setup();
    expect(scope("This device")).toHaveAttribute("aria-selected", "true");
    await s.local.settle(0, overview(1000));
    expect(total("1.0K")).toBeInTheDocument();
    expect(s.remote.load).not.toHaveBeenCalled();
    expect(screen.queryByRole("region", { name: "Devices" })).toBeNull();
    s.signIn(undefined);
    expect(screen.queryByRole("tab", { name: "This device" })).toBeNull();
    expect(total("1.0K")).toBeInTheDocument();
  });

  it("整个账号多一个设备排行，离线的注明上报到哪天；范围跟着走", async () => {
    const s = setup();
    await s.local.settle(0, overview(1000));
    await s.user.click(screen.getByRole("tab", { name: "Last 7 days" }));
    await s.user.click(scope("Whole account"));
    expect(s.remote.load).toHaveBeenCalledWith("7d");
    await s.remote.settle(0, overview(8000, { devices: DEVICES }));
    expect(total("8.0K")).toBeInTheDocument();
    const rows = within(card("Devices")).getAllByRole("listitem");
    expect(rows.map((r) => r.textContent)).toEqual([
      "laptop6.0K75%",
      "desktop2.0K25%Offline, reported through Dec 20, 2026",
    ]);
  });

  it("同名的设备像设备页那样标出是桌面端还是 agentred，账单也一样", async () => {
    const s = setup();
    const device = (kind: string) => ({
      kind,
      online: true,
      reportedThrough: "2026-12-22",
    });
    const same = [
      row("sha256:aa", 6000, { name: "coding", device: device("desktop") }),
      row("sha256:bb", 2000, { name: "coding", device: device("agentred") }),
      row("sha256:cc", 1000, { name: "laptop", device: device("desktop") }),
    ];
    const names = () =>
      within(card("Devices"))
        .getAllByRole("listitem")
        .map((r) => r.querySelector("[title]")?.textContent);
    const want = ["coding (Desktop)", "coding (agentred)", "laptop"];
    await s.user.click(scope("Whole account"));
    await s.remote.settle(0, overview(9000, { devices: same }));
    expect(names()).toEqual(want);
    await s.user.click(screen.getByRole("tab", { name: "Bill" }));
    await s.remoteBill.settle(
      0,
      bill({ devices: same.map((r) => ({ ...cost("x", "3"), ...r })) }),
    );
    expect(names()).toEqual(want);
  });

  it("换范围时不把一边的数字挂在另一边名下；晚到的旧答复不算", async () => {
    const s = setup();
    await s.local.settle(0, overview(1000));
    await s.user.click(scope("Whole account"));
    // 账号的还没到：占位，不是本机的数字；设备排行的位置先留好，到了不跳动。
    expect(total("1.0K")).toBeNull();
    expect(card("Devices")).toBeInTheDocument();
    expect(screen.getByTestId("token-usage")).toHaveAttribute(
      "aria-busy",
      "true",
    );
    await s.user.click(scope("This device"));
    await s.local.settle(1, overview(2000));
    await s.remote.settle(0, overview(8000));
    expect(total("2.0K")).toBeInTheDocument();
    expect(total("8.0K")).toBeNull();
  });

  it("读不到账号：说明并能重试，切回本机不受影响；再切过去不先闪上次的失败", async () => {
    const s = setup();
    await s.local.settle(0, overview(1000));
    await s.user.click(scope("Whole account"));
    await s.remote.settle(0, "fail");
    expect(screen.getByRole("alert")).toHaveTextContent("Couldn't load usage");

    await s.user.click(scope("This device"));
    await s.local.settle(1, overview(1000));
    expect(total("1.0K")).toBeInTheDocument();
    await s.user.click(scope("Whole account"));
    expect(screen.queryByRole("alert")).toBeNull();
    await s.remote.settle(1, "fail");
    await s.user.click(screen.getByRole("button", { name: "Retry" }));
    await s.remote.settle(2, overview(8000));
    expect(total("8.0K")).toBeInTheDocument();
  });

  it("没开启活跃统计：明说并带去开启，不显示零和时间控件；单价照常", async () => {
    const s = setup();
    await s.local.settle(0, overview(1000));
    await s.user.click(scope("Whole account"));
    await s.remote.settle(0, NOT_ENABLED);
    const message =
      "Turn on activity stats to see usage for the whole account.";
    expect(screen.getByText(message)).toBeInTheDocument();
    expect(screen.queryByRole("radio")).toBeNull();
    expect(screen.queryByRole("tab", { name: "Last 7 days" })).toBeNull();
    await s.user.click(
      screen.getByRole("button", { name: "Turn on in the console" }),
    );
    expect(s.account.onOpenSettings).toHaveBeenCalledTimes(1);

    await s.user.click(screen.getByRole("tab", { name: "Bill" }));
    await s.remoteBill.settle(0, NOT_ENABLED);
    expect(screen.getByText(message)).toBeInTheDocument();
    expect(screen.queryByText("$0.00")).toBeNull();
    expect(screen.queryByRole("button", { name: "Next month" })).toBeNull();

    await s.user.click(screen.getByRole("tab", { name: "Prices" }));
    expect(await screen.findByRole("region", { name: "Relay" })).toBeVisible();
    // 单价两边相同，切换只对 Token 与账单有效。
    expect(screen.queryByRole("tab", { name: "Whole account" })).toBeNull();
  });

  it("账号还没有用量：说还没有，不是没开启", async () => {
    const s = setup();
    await s.user.click(scope("Whole account"));
    await s.remote.settle(0, overview(0, { empty: true }));
    expect(screen.getByText("No usage yet")).toBeInTheDocument();
  });

  it("账单跟着范围走，多一个设备排行", async () => {
    const s = setup();
    await s.user.click(screen.getByRole("tab", { name: "Bill" }));
    await s.localBill.settle(0, bill({ total: money("5") }));
    expect(screen.queryByRole("region", { name: "Devices" })).toBeNull();
    await s.user.click(scope("Whole account"));
    expect(screen.getByTestId("bill-totals")).not.toHaveTextContent("$5.00");
    await s.remoteBill.settle(
      0,
      bill({
        total: money("9"),
        devices: [
          cost("laptop", "6"),
          {
            ...cost("desktop", "3"),
            device: { online: false, reportedThrough: "2026-12-20" },
          },
        ],
      }),
    );
    expect(screen.getByTestId("bill-totals")).toHaveTextContent("total$9.00");
    expect(
      within(card("Devices"))
        .getAllByRole("listitem")
        .map((r) => r.textContent),
    ).toEqual([
      "laptop$6.0067%",
      "desktop$3.0033%Offline, reported through Dec 20, 2026",
    ]);
  });

  it("看着整个账号时登出：回到本机，再登录仍从本机开始", async () => {
    const s = setup();
    await s.local.settle(0, overview(1000));
    await s.user.click(scope("Whole account"));
    await s.remote.settle(0, overview(8000));
    s.signIn(undefined);
    expect(total("8.0K")).toBeNull();
    await s.local.settle(1, overview(1000));
    expect(total("1.0K")).toBeInTheDocument();
    s.signIn(s.account);
    expect(scope("This device")).toHaveAttribute("aria-selected", "true");
    await waitFor(() => expect(s.remote.load).toHaveBeenCalledTimes(1));
  });
});
