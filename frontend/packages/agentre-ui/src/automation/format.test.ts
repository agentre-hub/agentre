import { describe, expect, it } from "vitest";

import { formatAutomationDuration, RUN_STATUS_META } from "./format";

describe("formatAutomationDuration", () => {
  it("Given zero or negative duration, Then it returns an em dash", () => {
    expect(formatAutomationDuration(0)).toBe("—");
    expect(formatAutomationDuration(-100)).toBe("—");
  });

  it("Given positive sub-second durations under 500ms, Then it renders <1s instead of 0s", () => {
    expect(formatAutomationDuration(1)).toBe("<1s");
    expect(formatAutomationDuration(499)).toBe("<1s");
  });

  it("Given boundary durations that round up across units, Then no unit ever renders as 60", () => {
    expect(formatAutomationDuration(59_600)).toBe("1m 0s");
    expect(formatAutomationDuration(3_599_600)).toBe("1h 0m");
    expect(formatAutomationDuration(7_190_000)).toBe("2h 0m");
  });

  it("Given standard durations, Then it formats seconds, minutes, and hours", () => {
    expect(formatAutomationDuration(38_000)).toBe("38s");
    expect(formatAutomationDuration(125_000)).toBe("2m 5s");
    expect(formatAutomationDuration(26 * 3_600_000 + 4 * 60_000)).toBe(
      "26h 4m",
    );
  });
});

describe("RUN_STATUS_META", () => {
  it("Given queued status, Then both dot and icon tone use grey muted foreground", () => {
    expect(RUN_STATUS_META.queued.dotClass).toBe("bg-muted-foreground/40");
    expect(RUN_STATUS_META.queued.toneClass).toBe("text-muted-foreground");
  });
});
