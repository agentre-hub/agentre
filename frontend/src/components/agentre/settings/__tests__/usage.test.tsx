import "@testing-library/jest-dom/vitest";

import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const runtime = vi.hoisted(() => ({
  handlers: new Map<string, Set<(payload?: unknown) => void>>(),
  open: vi.fn(),
}));
vi.mock("../../../../../wailsjs/runtime/runtime", async (importActual) => ({
  ...(await importActual<object>()),
  BrowserOpenURL: runtime.open,
  EventsOn: (name: string, handler: (payload?: unknown) => void) => {
    const listeners = runtime.handlers.get(name) ?? new Set();
    runtime.handlers.set(name, listeners.add(handler));
    return () => listeners.delete(handler);
  },
}));
vi.mock("@/hooks/use-chat-agents", () => ({
  useChatAgents: () => ({ agents: [] }),
}));
vi.mock("../../sync", () => ({
  SyncPanel: () => null,
  useSyncStatus: () => ({ loading: false, status: null }),
}));

import i18n from "@/i18n";
import {
  AccountUsageBill,
  AccountUsageOverview,
  ClearModelPrice,
  PreviewPriceSeries,
  RefreshModelCatalog,
  ServerGetState,
  SetModelPrice,
  SyncNow,
  UsageBill,
  UsageOverview,
  UsagePrices,
} from "../../../../../wailsjs/go/app/App";
import { SettingsPage } from "../page";
import { USAGE_POLL_MS } from "@agentre-hub/agentre-ui";
import { useSettingsDialogStore } from "@/stores/settings-dialog-store";

const load = vi.mocked(UsageOverview);
const loadBill = vi.mocked(UsageBill);
const loadPrices = vi.mocked(UsagePrices);
const preview = vi.mocked(PreviewPriceSeries);
const save = vi.mocked(SetModelPrice);
const clear = vi.mocked(ClearModelPrice);
const loadAccount = vi.mocked(AccountUsageOverview);
const loadAccountBill = vi.mocked(AccountUsageBill);
const refreshCatalog = vi.mocked(RefreshModelCatalog);
const serverState = vi.mocked(ServerGetState);
const syncNow = vi.mocked(SyncNow);

const emit = (name: string, payload?: unknown) =>
  act(async () =>
    runtime.handlers.get(name)?.forEach((handler) => handler(payload)),
  );
const listening = () =>
  [...runtime.handlers].filter(([, l]) => l.size > 0).map(([name]) => name);

function overview(output: number) {
  const tokens = { input: 0, output, cacheRead: 0, cacheWrite: 0 };
  const none = { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 };
  const day = { day: "2026-12-22", main: tokens, subagent: none };
  const rank = { avatarColor: "", avatarIcon: "", avatarDataUrl: "", tokens };
  return {
    empty: false,
    today: "2026-12-22",
    from: "2026-11-23",
    heatmap: [day],
    days: [day],
    agents: [{ ...rank, key: "deleted", kind: "deleted", name: "" }],
    projects: [{ ...rank, key: "none", kind: "none", name: "" }],
    models: [{ ...rank, key: "none", kind: "none", name: "" }],
  };
}

function signedIn(yes: boolean, serverURL = "https://hub.example/") {
  serverState.mockResolvedValue({
    ID: 1,
    ServerURL: yes ? serverURL : "",
    DeviceID: yes ? 3 : 0,
    DeviceFingerprint: "",
    ServerUserID: yes ? 7 : 0,
    KeychainAccount: yes ? "acct" : "",
    Updatetime: 0,
  } as never);
}

function renderSettings() {
  return render(
    <MemoryRouter>
      <SettingsPage
        effectiveTheme="light"
        onThemePreferenceChange={() => {}}
        themePreference="system"
      />
    </MemoryRouter>,
  );
}

beforeEach(async () => {
  runtime.handlers.clear();
  for (const mock of [
    load,
    loadBill,
    loadPrices,
    preview,
    save,
    clear,
    loadAccount,
    loadAccountBill,
    runtime.open,
  ]) {
    mock.mockReset();
  }
  refreshCatalog.mockReset().mockResolvedValue(undefined);
  syncNow.mockReset().mockResolvedValue(undefined);
  signedIn(false);
  useSettingsDialogStore.setState({ page: "appearance" });
  await i18n.changeLanguage("zh-CN");
});

describe("设置 → 引擎 → 用量", () => {
  it("从导航进入，读本机近 30 天，切范围重新读", async () => {
    load.mockResolvedValue(overview(1500) as never);
    const user = userEvent.setup();
    renderSettings();
    await user.click(screen.getByRole("button", { name: "用量" }));

    expect(screen.getByRole("heading", { name: "用量" })).toBeInTheDocument();
    expect(
      await screen.findByRole("radio", { name: "总量 1.5K" }),
    ).toBeChecked();
    expect(load).toHaveBeenLastCalledWith({ range: "30d" });
    for (const name of ["已删除的 Agent", "未归属项目", "未知模型"]) {
      expect(screen.getByText(name)).toBeInTheDocument();
    }

    await user.click(screen.getByRole("tab", { name: "全部" }));
    expect(load).toHaveBeenLastCalledWith({ range: "all" });
  });

  it("记下新用量时数字自动更新；离开页面就不再听", async () => {
    load.mockResolvedValueOnce(overview(1500) as never);
    useSettingsDialogStore.setState({ page: "usage" });
    const view = renderSettings();
    await screen.findByRole("radio", { name: "总量 1.5K" });

    load.mockResolvedValueOnce(overview(2500) as never);
    await emit("usage:changed");
    await waitFor(
      () =>
        expect(
          screen.getByRole("radio", { name: "总量 2.5K" }),
        ).toBeInTheDocument(),
      { timeout: 3000 },
    );
    view.unmount();
    expect(listening()).not.toContain("usage:changed");
  });

  it("读取失败给出重试，不显示后端原话", async () => {
    load.mockRejectedValueOnce(new Error("database is locked"));
    useSettingsDialogStore.setState({ page: "usage" });
    const user = userEvent.setup();
    renderSettings();
    expect(await screen.findByRole("alert")).toHaveTextContent("用量加载失败");
    expect(screen.queryByText(/locked/)).toBeNull();
    load.mockResolvedValueOnce(overview(1500) as never);
    await user.click(screen.getByRole("button", { name: "重试" }));
    expect(
      await screen.findByRole("radio", { name: "总量 1.5K" }),
    ).toBeInTheDocument();
  });
});

const money = (cents: number) => ({
  usd: String(cents / 100),
  cents,
  underOneCent: false,
});
const relay = { key: "relay", kind: "", name: "示例中转" };
const bill = (cents: number, source = "custom") => ({
  month: "2026-12",
  thisMonth: "2026-12",
  firstMonth: "2026-11",
  from: "2026-12-01",
  to: "2026-12-22",
  total: money(cents),
  providers: money(cents),
  unbound: money(0),
  days: [{ day: "2026-12-01", providers: money(cents), unbound: money(0) }],
  groups: [
    {
      provider: relay,
      cost: money(cents),
      rows: [
        {
          model: "example-preview",
          tokens: { input: 1, output: 0, cacheRead: 0, cacheWrite: 0 },
          cost: money(cents),
          source,
          series: "",
        },
      ],
    },
  ],
  agents: [],
  projects: [],
});
const prices = {
  groups: [
    {
      provider: relay,
      rows: [
        {
          name: "example-preview",
          series: false,
          covers: 0,
          source: "unpriced",
          pricedBy: "",
          clearable: false,
          afterClear: "",
        },
      ],
    },
  ],
};

let hidden = false;
const setHidden = (value: boolean) =>
  act(async () => {
    hidden = value;
    document.dispatchEvent(new Event("visibilitychange"));
  });

describe("整个账号", () => {
  const total = (text: string) =>
    screen.queryByRole("radio", { name: `总量 ${text}` });
  const answer = (output: number) =>
    ({
      notEnabled: false,
      overview: { ...overview(output), devices: [] },
    }) as never;

  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    hidden = false;
    vi.spyOn(document, "visibilityState", "get").mockImplementation(() =>
      hidden ? "hidden" : "visible",
    );
    signedIn(true);
    load.mockResolvedValue(overview(1500) as never);
    useSettingsDialogStore.setState({ page: "usage" });
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });
  const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

  async function openAccount() {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    const view = renderSettings();
    await user.click(await screen.findByRole("tab", { name: "整个账号" }));
    return { user, view };
  }

  it("没登录时没有这个切换；登录后出现", async () => {
    signedIn(false);
    renderSettings();
    await waitFor(() => expect(total("1.5K")).toBeInTheDocument());
    expect(screen.queryByRole("tab", { name: "整个账号" })).toBeNull();
    signedIn(true);
    await emit("server.state", { kind: "logged_in" });
    expect(await screen.findByRole("tab", { name: "本机" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(loadAccount).not.toHaveBeenCalled();
  });

  it("读账号；每分钟重取，收到更新通知也重取；藏起来不取，关掉不再取", async () => {
    loadAccount.mockResolvedValue(answer(8000));
    const { view } = await openAccount();
    await waitFor(() => expect(total("8.0K")).toBeInTheDocument());
    expect(loadAccount).toHaveBeenCalledWith({ range: "30d" });

    loadAccount.mockResolvedValue(answer(9000));
    await pass(USAGE_POLL_MS + 2000);
    expect(loadAccount).toHaveBeenCalledTimes(2);
    expect(total("9.0K")).toBeInTheDocument();
    await emit("usage.account.changed");
    await pass(2000);
    expect(loadAccount).toHaveBeenCalledTimes(3);

    await setHidden(true);
    await emit("usage.account.changed");
    await pass(USAGE_POLL_MS * 3);
    expect(loadAccount).toHaveBeenCalledTimes(3);
    await setHidden(false);
    await pass(2000);
    expect(loadAccount).toHaveBeenCalledTimes(4);

    view.unmount();
    await pass(USAGE_POLL_MS * 2);
    expect(loadAccount).toHaveBeenCalledTimes(4);
    expect(listening()).not.toContain("usage.account.changed");
  });

  it("没开启活跃统计：在浏览器打开控制台的隐私设置", async () => {
    loadAccount.mockResolvedValue({ notEnabled: true } as never);
    const { user } = await openAccount();
    await user.click(
      await screen.findByRole("button", { name: "去控制台开启" }),
    );
    expect(runtime.open).toHaveBeenCalledWith(
      "https://hub.example/settings?tab=privacy",
    );
  });

  it("看着整个账号时登出：回到本机", async () => {
    loadAccount.mockResolvedValue(answer(8000));
    await openAccount();
    await waitFor(() => expect(total("8.0K")).toBeInTheDocument());
    signedIn(false);
    await emit("server.state", { kind: "logged_out" });
    await waitFor(() => expect(total("1.5K")).toBeInTheDocument());
    expect(screen.queryByRole("tab", { name: "整个账号" })).toBeNull();
  });

  it("改完单价再看账号账单：先把单价送到账号，再读重算的账单", async () => {
    const order: string[] = [];
    const accountBill = (cents: number) =>
      ({ notEnabled: false, bill: { ...bill(cents), devices: [] } }) as never;
    loadAccount.mockResolvedValue(answer(8000));
    loadPrices.mockResolvedValue(prices as never);
    loadAccountBill.mockImplementation(async () => {
      order.push("bill");
      return accountBill(order.includes("sync") ? 300 : 100);
    });
    syncNow.mockImplementation(async () => {
      order.push("sync");
    });
    const { user } = await openAccount();
    await user.click(screen.getByRole("tab", { name: "账单" }));
    await waitFor(() =>
      expect(screen.getByTestId("bill-totals")).toHaveTextContent("$1.00"),
    );
    expect(loadAccountBill).toHaveBeenCalledWith({ month: "" });
    await user.click(screen.getByRole("tab", { name: "单价" }));
    await user.click(await screen.findByRole("button", { name: /^修改单价/ }));
    await user.type(await screen.findByRole("textbox", { name: "输入" }), "3");
    await user.type(screen.getByRole("textbox", { name: "输出" }), "15");
    save.mockResolvedValueOnce(null as never);
    await user.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(order).toEqual(["bill", "sync", "bill"]));
    await user.click(screen.getByRole("tab", { name: "账单" }));
    expect(screen.getByTestId("bill-totals")).toHaveTextContent("$3.00");
    // 送到过了，之后的读取不再每次都同步。
    await emit("sync:applied");
    await pass(2000);
    expect(order).toEqual(["bill", "sync", "bill", "bill"]);
  });
});

describe("模型资料", () => {
  it("打开时取一次，开着时每分钟取，藏起来不取，取不到不影响页面", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    vi.spyOn(document, "visibilityState", "get").mockImplementation(() =>
      hidden ? "hidden" : "visible",
    );
    try {
      load.mockResolvedValue(overview(1500) as never);
      refreshCatalog.mockRejectedValue(new Error("offline"));
      useSettingsDialogStore.setState({ page: "usage" });
      const view = renderSettings();
      await screen.findByRole("radio", { name: "总量 1.5K" });
      const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
      expect(refreshCatalog).toHaveBeenCalledTimes(1);
      await pass(USAGE_POLL_MS);
      expect(refreshCatalog).toHaveBeenCalledTimes(2);
      await setHidden(true);
      await pass(USAGE_POLL_MS * 2);
      expect(refreshCatalog).toHaveBeenCalledTimes(2);
      await setHidden(false);
      await pass(0);
      expect(refreshCatalog).toHaveBeenCalledTimes(3);
      view.unmount();
      await pass(USAGE_POLL_MS * 2);
      expect(refreshCatalog).toHaveBeenCalledTimes(3);
    } finally {
      vi.useRealTimers();
      vi.restoreAllMocks();
    }
  });
});

describe("账单与单价", () => {
  async function openBill(first: ReturnType<typeof bill>) {
    const user = userEvent.setup();
    load.mockResolvedValue(overview(1) as never);
    loadBill.mockResolvedValue(first as never);
    loadPrices.mockResolvedValue(prices as never);
    useSettingsDialogStore.setState({ page: "usage" });
    const view = renderSettings();
    await user.click(await screen.findByRole("tab", { name: "账单" }));
    await screen.findByText("2026年12月");
    return { user, view };
  }
  const totals = () => screen.getByTestId("bill-totals");

  it("从未定价去填单价：系列交给后端预览与保存，存好后账单重算", async () => {
    const { user } = await openBill(bill(0, "unpriced"));
    expect(loadBill).toHaveBeenLastCalledWith({ month: "" });
    await user.click(screen.getByRole("button", { name: /^未定价/ }));

    preview.mockResolvedValue({
      problem: "",
      applies: ["example-preview"],
      ownPriced: [],
      otherSeries: [],
    } as never);
    await user.type(await screen.findByRole("textbox", { name: "输入" }), "3");
    await user.type(screen.getByRole("textbox", { name: "输出" }), "15");
    await user.click(screen.getByRole("tab", { name: "一个系列" }));
    await screen.findByText("会用上这个价格：");
    expect(preview).toHaveBeenCalledWith({
      providerKey: "relay",
      pattern: "example-*",
      model: "example-preview",
    });

    save.mockResolvedValueOnce({ field: "name", reason: "duplicate" } as never);
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(
      await screen.findByText("这家供应商已有相同的系列"),
    ).toBeInTheDocument();
    expect(loadBill).toHaveBeenCalledTimes(1);

    save.mockResolvedValueOnce(null as never);
    loadBill.mockResolvedValue(bill(300) as never);
    await user.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
    expect(save).toHaveBeenLastCalledWith({
      providerKey: "relay",
      name: "example-*",
      price: {
        input: 3,
        output: 15,
        cacheRead: null,
        cacheWrite5m: null,
        cacheWrite1h: null,
      },
      add: true,
    });
    await user.click(screen.getByRole("tab", { name: "账单" }));
    expect(totals()).toHaveTextContent("合计估算$3.00");
  });

  it("写库失败说清是本机没写成，不显示后端原话；带码的说出那句话", async () => {
    const { user } = await openBill(bill(0, "unpriced"));
    await user.click(screen.getByRole("button", { name: /^未定价/ }));
    await user.type(await screen.findByRole("textbox", { name: "输入" }), "3");
    await user.type(screen.getByRole("textbox", { name: "输出" }), "15");
    save.mockRejectedValueOnce("database is locked");
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      /^没能保存，原单价不变。本机数据没有写成，可以再试一次。$/,
    );
    save.mockRejectedValueOnce("agentre-code:10001 参数不对");
    await user.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() =>
      expect(screen.getByRole("alert")).toHaveTextContent("参数不对"),
    );
  });

  // 新用量、别的设备改了单价（同步落地）、改了供应商，都会让账单变。
  it.each(["usage:changed", "sync:applied", "config:changed"])(
    "%s 之后账单自动更新",
    async (event) => {
      const { view } = await openBill(bill(100));
      expect(totals()).toHaveTextContent("合计估算$1.00");
      loadBill.mockResolvedValue(bill(200) as never);
      await emit(event);
      await waitFor(() => expect(totals()).toHaveTextContent("合计估算$2.00"), {
        timeout: 3000,
      });
      view.unmount();
      expect(listening()).not.toContain(event);
    },
  );
});
