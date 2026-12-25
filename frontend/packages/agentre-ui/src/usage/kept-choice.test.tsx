import { act, renderHook, waitFor } from "@testing-library/react";
import { useState } from "react";
import { describe, expect, it, vi } from "vitest";

import { bill } from "./__testing__/fixtures";
import type { UsageRange } from "./types";
import { useBill } from "./use-bill";
import { useTokenUsage } from "./use-token-usage";

describe("宿主保管所选的范围与月份", () => {
  it("Token 范围：开场就按宿主记着的取数，改动报给宿主", async () => {
    const loadOverview = vi.fn(() => new Promise<never>(() => {}));
    const port = { loadOverview };
    const { result } = renderHook(() => {
      const kept = useState<UsageRange>("7d");
      return { kept: kept[0], usage: useTokenUsage(port, kept) };
    });
    expect(result.current.usage.range).toBe("7d");
    expect(loadOverview).toHaveBeenCalledWith("7d");
    act(() => result.current.usage.setRange("all"));
    expect(result.current.kept).toBe("all");
  });

  it("账单月份：开场就取宿主记着的那个月；翻回本月时记成「本月」而不是具体月份", async () => {
    const data = bill();
    const loadBill = vi.fn(async (_month: string | null) => data);
    const port = { loadBill };
    const { result } = renderHook(() => {
      const kept = useState<string | null>("2026-11");
      return { kept: kept[0], bill: useBill(port, true, kept) };
    });
    await waitFor(() => expect(result.current.bill.bill).not.toBeNull());
    expect(loadBill).toHaveBeenCalledWith("2026-11");
    expect(result.current.bill.month).toBe("2026-11");
    act(() => result.current.bill.next?.());
    expect(result.current.kept).toBeNull();
  });
});
