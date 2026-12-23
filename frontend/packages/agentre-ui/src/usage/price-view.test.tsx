import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { priceList, priceRow } from "./__testing__/fixtures";
import { SERIES_PREVIEW_DELAY_MS } from "./price-editor";
import { PriceView } from "./price-view";
import type {
  PriceFocus,
  PriceList,
  PricePort,
  PriceSaveResult,
  SeriesPreview,
} from "./types";
import { usePrices } from "./use-prices";

const preview = (over: Partial<SeriesPreview> = {}): SeriesPreview => ({
  problem: "",
  applies: [],
  ownPriced: [],
  otherSeries: [],
  ...over,
});

function Prices({
  port,
  target,
  onChanged,
}: {
  port: PricePort;
  target?: PriceFocus;
  onChanged?: () => void;
}) {
  return (
    <PriceView prices={usePrices(port)} target={target} onChanged={onChanged} />
  );
}

function fakePort(list: PriceList = priceList()) {
  const state = { list };
  const port = {
    loadPrices: vi.fn(async () => state.list),
    previewSeries: vi.fn(async (_provider: string, _pattern: string) =>
      preview({ applies: ["example-preview"] }),
    ),
    savePrice: vi.fn(async (): Promise<PriceSaveResult> => ({ ok: true })),
    clearPrice: vi.fn(async (): Promise<PriceSaveResult> => ({ ok: true })),
  };
  return { port: port satisfies PricePort, state };
}

async function open(name: string, over?: Partial<PricePort>) {
  const user = userEvent.setup();
  const { port, state } = fakePort();
  const onChanged = vi.fn();
  const merged = { ...port, ...over };
  render(<Prices port={merged} onChanged={onChanged} />);
  await user.click(
    (
      await screen.findAllByRole("button", { name: `Edit prices for ${name}` })
    )[0],
  );
  return { user, port: merged as typeof port, state, onChanged };
}

const field = (name: string) => screen.getByRole("textbox", { name });
const save = () => screen.getByRole("button", { name: "Save" });
const group = (name: string) => screen.getByRole("region", { name });

describe("单价列表", () => {
  it("按供应商分组；系列在前并注明用在几个模型上；来源、系列与五格都写出来", async () => {
    render(<Prices port={fakePort().port} />);
    const relay = await screen.findByRole("region", { name: "Relay" });
    const text = within(relay)
      .getAllByRole("listitem")
      .map((li) => li.textContent);
    expect(text).toEqual([
      "claude-*Custom seriesUsed by 2 modelsInput1Output2Cache readSame as inputWrite, 5 minSame as inputWrite, 1 hSame as input",
      "claude-haiku-5-5Custom · Series claude-*Input1Output2Cache readSame as inputWrite, 5 minSame as inputWrite, 1 hSame as input",
      "claude-opus-5-6CustomInput3Output15Cache read0.3Write, 5 min3.75Write, 1 h0",
      "example-previewNo priceInput–Output–Cache read–Write, 5 min–Write, 1 h–",
    ]);
    expect(group("Deleted provider")).toHaveTextContent(
      "List price · Series glm-*",
    );
    expect(group("No linked provider")).toBeInTheDocument();
  });

  it("什么都没有时说明会列出什么；读取失败可以重试", async () => {
    const user = userEvent.setup();
    const { port } = fakePort({ groups: [] });
    port.loadPrices.mockRejectedValueOnce(new Error("db"));
    render(<Prices port={port} />);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Couldn't load usage",
    );
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(
      await screen.findByText("No models to price yet"),
    ).toBeInTheDocument();
  });
});

describe("修改单价", () => {
  it("原位展开并带出现价；同时只编辑一行；取消不保存", async () => {
    const { user, port } = await open("claude-opus-5-6");
    expect(field("Input")).toHaveFocus();
    expect(field("Input")).toHaveValue("3");
    expect(field("Cache read")).toHaveValue("0.3");
    expect(field("Write, 1 h")).toHaveValue("0");

    await user.click(
      screen.getByRole("button", { name: "Edit prices for example-preview" }),
    );
    expect(screen.getAllByRole("textbox")).toHaveLength(5);
    expect(field("Input")).toHaveValue("");
    expect(field("Cache read")).toHaveAttribute("placeholder", "Same as input");

    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("textbox")).toBeNull();
    expect(
      screen.getByRole("button", { name: "Edit prices for example-preview" }),
    ).toHaveFocus();
    expect(port.savePrice).not.toHaveBeenCalled();
  });

  it("保存交出精确的数，留空的缓存格交空值；列表换成新价后才收起，账单同时重算", async () => {
    const { user, port, state, onChanged } = await open("example-preview");
    await user.type(field("Input"), "0.000001");
    await user.type(field("Output"), "12.5");
    await user.type(field("Write, 5 min"), "0");
    state.list = priceList({
      "example-preview": priceRow("example-preview", {
        source: "custom",
        price: { input: 0.000001, output: 12.5, cacheWrite5m: 0 },
        clearable: true,
      }),
    });
    await user.keyboard("{Enter}");

    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
    expect(port.savePrice).toHaveBeenCalledExactlyOnceWith({
      providerKey: "relay",
      name: "example-preview",
      price: {
        input: 0.000001,
        output: 12.5,
        cacheRead: null,
        cacheWrite5m: 0,
        cacheWrite1h: null,
      },
      add: false,
    });
    expect(onChanged).toHaveBeenCalledTimes(1);
    expect(group("Relay")).toHaveTextContent(
      "example-previewCustomInput0.000001Output12.5",
    );
  });

  it("不合法的在框下说明，不交出去：必填、不是数字、超出范围、小数太多", async () => {
    const { user, port } = await open("example-preview");
    await user.click(save());
    expect(field("Input")).toHaveAccessibleDescription("Required");
    expect(field("Output")).toHaveAccessibleDescription("Required");
    expect(field("Cache read")).toBeValid();
    expect(field("Input")).toHaveFocus();

    for (const [text, message] of [
      ["1.5.2", "Numbers only"],
      ["1e3", "Numbers only"],
      ["-1", "0 to 10,000"],
      ["10000.1", "0 to 10,000"],
      ["0.0000001", "Up to 6 decimal places"],
    ]) {
      await user.clear(field("Cache read"));
      await user.type(field("Cache read"), text);
      expect(field("Cache read")).toHaveAccessibleDescription(message);
      expect(field("Cache read")).toBeInvalid();
    }
    await user.click(save());
    expect(port.savePrice).not.toHaveBeenCalled();
  });

  it("后端指出的字段落在那个框下；改动它之后就消失", async () => {
    const { user } = await open("claude-opus-5-6", {
      savePrice: async () => ({
        ok: false,
        problem: { field: "cacheWrite1h", reason: "out_of_range" },
      }),
    });
    await user.click(save());
    await waitFor(() =>
      expect(field("Write, 1 h")).toHaveAccessibleDescription("0 to 10,000"),
    );
    expect(field("Write, 1 h")).toHaveFocus();
    await user.type(field("Write, 1 h"), "1");
    expect(field("Write, 1 h")).toBeValid();
  });

  it("保存失败：留着填好的内容，说明原因，单价没有变", async () => {
    const { user, port, onChanged } = await open("claude-opus-5-6", {
      savePrice: vi.fn(async () => {
        throw new Error("database is locked");
      }),
    });
    await user.clear(field("Input"));
    await user.type(field("Input"), "4");
    await user.click(save());
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Couldn't save. The price is unchanged.",
    );
    expect(screen.queryByText(/locked/)).toBeNull();
    expect(field("Input")).toHaveValue("4");
    expect(onChanged).not.toHaveBeenCalled();
    expect(port.loadPrices).toHaveBeenCalledTimes(1);
  });

  it("宿主说得出原因时照实说", async () => {
    const { user } = await open("claude-opus-5-6", {
      savePrice: async () => ({ ok: false, message: "You are offline" }),
    });
    await user.click(save());
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "The price is unchanged. You are offline",
    );
  });

  it("存好了但列表读不出新价：说读取失败，不拿旧价充数", async () => {
    const { user, port } = await open("claude-opus-5-6");
    port.loadPrices.mockRejectedValueOnce(new Error("db"));
    await user.click(save());
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Couldn't load usage",
    );
  });
});

describe("应用到一个系列", () => {
  it("列出会用上的模型，并说明哪些不受影响；保存的是这个写法", async () => {
    const { user, port } = await open("example-preview");
    port.previewSeries.mockResolvedValue(
      preview({
        applies: ["example-preview", "example-pro"],
        ownPriced: ["example-max"],
        otherSeries: ["example-mini"],
      }),
    );
    await user.click(screen.getByRole("tab", { name: "A series" }));
    const pattern = field("Series pattern");
    expect(pattern).toHaveValue("example-*");
    expect(
      await screen.findByText("example-preview, example-pro"),
    ).toBeInTheDocument();
    expect(screen.getByTestId("series-preview")).toHaveTextContent(
      "Priced on their own, unaffected: example-max",
    );
    expect(screen.getByTestId("series-preview")).toHaveTextContent(
      "Covered by a more specific series, unaffected: example-mini",
    );

    await user.type(field("Input"), "1");
    await user.type(field("Output"), "2");
    await user.click(save());
    expect(port.savePrice).toHaveBeenCalledWith(
      expect.objectContaining({
        providerKey: "relay",
        name: "example-*",
        add: true,
      }),
    );
  });

  it("写法不合法或重复就地说明，不交出去", async () => {
    const { user, port } = await open("claude-opus-5-6");
    port.previewSeries.mockResolvedValue(preview({ problem: "duplicate" }));
    await user.click(screen.getByRole("tab", { name: "A series" }));
    await waitFor(() =>
      expect(field("Series pattern")).toHaveAccessibleDescription(
        "This provider already has this series",
      ),
    );
    await user.click(save());
    expect(field("Series pattern")).toHaveFocus();
    expect(port.savePrice).not.toHaveBeenCalled();

    // 换回「这个模型」就与写法无关了。
    await user.click(screen.getByRole("tab", { name: "This model" }));
    await user.click(save());
    expect(port.savePrice).toHaveBeenCalledWith(
      expect.objectContaining({ name: "claude-opus-5-6", add: false }),
    );
  });

  it("连着输入只问最后一次；晚到的旧结果不会盖掉新写法的", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
      const answers: ((p: SeriesPreview) => void)[] = [];
      const { port } = fakePort();
      port.previewSeries.mockImplementation(
        () => new Promise((resolve) => answers.push(resolve)),
      );
      render(
        <Prices
          port={port}
          target={{ providerKey: "relay", name: "example-preview" }}
        />,
      );
      await user.click(await screen.findByRole("tab", { name: "A series" }));
      const wait = () =>
        act(() => vi.advanceTimersByTimeAsync(SERIES_PREVIEW_DELAY_MS));
      await wait();
      await user.clear(field("Series pattern"));
      await user.type(field("Series pattern"), "ex*");
      await wait();
      expect(port.previewSeries.mock.calls.map((c) => c[1])).toEqual([
        "example-*",
        "ex*",
      ]);
      await act(async () => answers[1](preview({ applies: ["new-one"] })));
      await act(async () => answers[0](preview({ applies: ["old-one"] })));
      expect(screen.getByText("new-one")).toBeInTheDocument();
      expect(screen.queryByText("old-one")).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it("还没预览完就保存：由后端把关，重复的指到写法框下", async () => {
    const { user } = await open("example-preview", {
      previewSeries: () => new Promise(() => {}),
      savePrice: async () => ({
        ok: false,
        problem: { field: "name", reason: "duplicate" },
      }),
    });
    await user.type(field("Input"), "1");
    await user.type(field("Output"), "2");
    await user.click(screen.getByRole("tab", { name: "A series" }));
    await user.click(save());
    await waitFor(() =>
      expect(field("Series pattern")).toHaveAccessibleDescription(
        "This provider already has this series",
      ),
    );
  });

  it("修改已有的系列只改价格，写法不动", async () => {
    const { user, port } = await open("claude-*");
    expect(screen.queryByRole("tab")).toBeNull();
    await user.click(save());
    expect(port.savePrice).toHaveBeenCalledWith(
      expect.objectContaining({ name: "claude-*", add: false }),
    );
  });
});

describe("恢复与清除", () => {
  it("清掉后回到官方价的叫恢复官方价，否则叫清除单价", async () => {
    const user = userEvent.setup();
    const { port } = fakePort();
    const onChanged = vi.fn();
    render(<Prices port={port} onChanged={onChanged} />);
    expect(
      await screen.findByRole("button", { name: "Clear price for claude-*" }),
    ).toBeInTheDocument();
    await user.click(
      screen.getByRole("button", {
        name: "Restore list price for claude-opus-5-6",
      }),
    );
    expect(port.clearPrice).toHaveBeenCalledWith("relay", "claude-opus-5-6");
    await waitFor(() => expect(port.loadPrices).toHaveBeenCalledTimes(2));
    expect(onChanged).toHaveBeenCalledTimes(1);
  });

  it("清除失败就地说明", async () => {
    const user = userEvent.setup();
    const { port } = fakePort();
    port.clearPrice.mockRejectedValueOnce(new Error("db"));
    render(<Prices port={port} />);
    await user.click(
      await screen.findByRole("button", { name: "Clear price for claude-*" }),
    );
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Couldn't clear. The price is unchanged.",
    );
    expect(port.loadPrices).toHaveBeenCalledTimes(1);
  });
});

it("带着目标打开时，数据一到就展开那一行", async () => {
  const { port } = fakePort();
  render(
    <Prices
      port={port}
      target={{ providerKey: "relay", name: "example-preview" }}
    />,
  );
  expect(await screen.findByRole("textbox", { name: "Input" })).toHaveFocus();
  expect(
    screen.queryByRole("button", { name: "Edit prices for example-preview" }),
  ).toBeNull();
});

describe("从整个账号的账单过来，这台机器的列表里没有那个模型", () => {
  const empty = { groups: [] };
  it("供应商在列表里：补在它那一组，直接展开；预览带上这个模型", async () => {
    const user = userEvent.setup();
    const { port } = fakePort();
    render(
      <Prices
        port={port}
        target={{ providerKey: "relay", name: "elsewhere-preview" }}
      />,
    );
    const group = await screen.findByRole("region", { name: "Relay" });
    expect(within(group).getByText("elsewhere-preview")).toBeInTheDocument();
    expect(within(group).getByRole("textbox", { name: "Input" })).toHaveFocus();
    await user.click(screen.getByRole("tab", { name: "A series" }));
    await waitFor(() =>
      expect(port.previewSeries).toHaveBeenCalledWith(
        "relay",
        "elsewhere-*",
        "elsewhere-preview",
      ),
    );
  });

  it("供应商也没有：连同那一组补上，存好之后换成列表里的", async () => {
    const user = userEvent.setup();
    const { port, state } = fakePort(empty);
    const provider = { key: "far", kind: "" as const, name: "Far relay" };
    render(
      <Prices
        port={port}
        target={{ providerKey: "far", name: "elsewhere-preview", provider }}
      />,
    );
    const group = await screen.findByRole("region", { name: "Far relay" });
    await user.type(within(group).getByRole("textbox", { name: "Input" }), "1");
    await user.type(
      within(group).getByRole("textbox", { name: "Output" }),
      "2",
    );
    state.list = {
      groups: [
        {
          provider,
          rows: [
            priceRow("elsewhere-preview", {
              source: "custom",
              price: { input: 1, output: 2 },
              clearable: true,
            }),
          ],
        },
      ],
    };
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
    expect(screen.getAllByText("elsewhere-preview")).toHaveLength(1);
  });
});
