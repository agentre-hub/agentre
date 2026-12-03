import { describe, expect, it } from "vitest";

import * as pkg from "../index";

// 设备页的呈现件要被控制台复用（spec「控制台」：没有「这台电脑」、没有本机优先开关，
// 设备顺序即账号顺序），没从 barrel 放出去的东西 agentre-server 根本看不见。
describe("设备页的对外契约", () => {
  it("从 barrel 出得去", () => {
    const missing = [
      "DeviceListRow",
      "DeviceFactsDetail",
      "DeviceLocalFirstSwitch",
      "moveDeviceOrder",
      "deviceRuntimeSummary",
      "DEVICE_KNOWN_RUNTIMES",
      "deviceLabels",
      "DeviceLabel",
      "deviceLabelSuffix",
      "deviceLabelText",
      "DeviceSortableList",
      "SortableDevice",
    ].filter((name) => !(name in pkg));

    expect(missing).toEqual([]);
  });
});
