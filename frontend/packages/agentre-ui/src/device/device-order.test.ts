import { describe, expect, it } from "vitest";

import { moveDeviceOrder } from "./device-order";

// 设备顺序即账号设备顺序；「本机始终排第一」开着时本机固定在第一位、不可拖动。

describe("moveDeviceOrder", () => {
  it("moves a device to the target position", () => {
    expect(moveDeviceOrder(["a", "b", "c"], 2, 0)).toEqual(["c", "a", "b"]);
    expect(moveDeviceOrder(["a", "b", "c"], 0, 1)).toEqual(["b", "a", "c"]);
  });

  it("returns the same list for a no-op or out-of-range move", () => {
    const order = ["a", "b"];
    expect(moveDeviceOrder(order, 1, 1)).toBe(order);
    expect(moveDeviceOrder(order, 0, 5)).toBe(order);
    expect(moveDeviceOrder(order, -1, 0)).toBe(order);
  });

  it("Given a pinned first device, Then it never moves and nothing moves above it", () => {
    const order = ["self", "a", "b"];
    expect(moveDeviceOrder(order, 0, 2, "self")).toBe(order);
    expect(moveDeviceOrder(order, 2, 0, "self")).toBe(order);
    expect(moveDeviceOrder(order, 2, 1, "self")).toEqual(["self", "b", "a"]);
  });
});
