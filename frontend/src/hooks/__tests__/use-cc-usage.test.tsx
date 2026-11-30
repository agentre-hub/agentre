import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const appMocks = vi.hoisted(() => ({
  GetCCUsage: vi.fn(),
}));
const runtimeMocks = vi.hoisted(() => ({
  EventsOn: vi.fn(() => vi.fn()),
}));

vi.mock("../../../wailsjs/go/app/App", () => appMocks);
vi.mock("../../../wailsjs/runtime/runtime", () => runtimeMocks);

import { GetCCUsage } from "../../../wailsjs/go/app/App";
import { useCCUsageStore, type UsageState } from "../../stores/cc-usage-store";
import { useCCUsage } from "../use-cc-usage";

const getCCUsage = GetCCUsage as ReturnType<typeof vi.fn>;

const state = (weeklyPercent: number) =>
  ({
    reason: "ok",
    data: { fiveHourPercent: 12, weeklyPercent },
    stale: false,
    fetchedAtMs: 1,
  }) as UsageState;

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((r) => {
    resolve = r;
  });
  return { promise, resolve };
}

beforeEach(() => {
  getCCUsage.mockReset();
  useCCUsageStore.getState().__reset();
});

describe("useCCUsage 隐藏与切换", () => {
  it("Given the meter is hidden (empty key), When the hook mounts, Then it fetches nothing", () => {
    renderHook(() => useCCUsage(""));
    expect(getCCUsage).not.toHaveBeenCalled();
  });

  it("Given the previous device answers late, When the current device is another one, Then the old answer cannot overwrite the new device", async () => {
    const oldAnswer = deferred<UsageState>();
    getCCUsage.mockImplementation((key: string) =>
      key === "quota-old-device"
        ? oldAnswer.promise
        : Promise.resolve(state(20)),
    );
    const { result, rerender } = renderHook(
      ({ key }: { key: string }) => useCCUsage(key),
      { initialProps: { key: "quota-old-device" } },
    );
    await waitFor(() =>
      expect(getCCUsage).toHaveBeenCalledWith("quota-old-device"),
    );

    rerender({ key: "quota-new-device" });
    await waitFor(() => expect(result.current?.data?.weeklyPercent).toBe(20));

    act(() => oldAnswer.resolve(state(10)));
    await waitFor(() =>
      expect(
        useCCUsageStore.getState().byDevice.get("quota-old-device")?.data
          ?.weeklyPercent,
      ).toBe(10),
    );
    expect(result.current?.data?.weeklyPercent).toBe(20);
  });

  it("Given two views share one device, When one becomes hidden, Then the other keeps its data and nobody fetches twice", async () => {
    getCCUsage.mockResolvedValue(state(30));
    const first = renderHook(() => useCCUsage("quota-shared-device"));
    const second = renderHook(({ key }: { key: string }) => useCCUsage(key), {
      initialProps: { key: "quota-shared-device" },
    });
    await waitFor(() =>
      expect(first.result.current?.data?.weeklyPercent).toBe(30),
    );
    expect(second.result.current?.data?.weeklyPercent).toBe(30);

    second.rerender({ key: "" });
    expect(second.result.current).toBeUndefined();
    expect(first.result.current?.data?.weeklyPercent).toBe(30);
    expect(useCCUsageStore.getState().byDevice.has("quota-shared-device")).toBe(
      true,
    );
    expect(getCCUsage).toHaveBeenCalledTimes(1);
  });
});
