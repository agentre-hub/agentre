import { beforeEach, describe, expect, it, vi } from "vitest";

import { createPluginNameSource } from "./plugin-name-source";

const flush = () => new Promise((resolve) => setTimeout(resolve, 0));

describe("createPluginNameSource", () => {
  let changed: (() => void) | undefined;
  const off = vi.fn();
  const onChanged = vi.fn((listener: () => void) => {
    changed = listener;
    return off;
  });

  beforeEach(() => {
    changed = undefined;
    vi.clearAllMocks();
  });

  it("Given nobody is looking, Then nothing is loaded; When the first row subscribes, Then names load once and refresh on plugin changes", async () => {
    const list = vi
      .fn()
      .mockResolvedValueOnce([{ key: "github", name: "GitHub" }])
      .mockResolvedValueOnce([{ key: "github", name: "GitHub Pro" }]);
    const source = createPluginNameSource({ list, onChanged });
    expect(list).not.toHaveBeenCalled();

    const listener = vi.fn();
    const stop = source.subscribe(listener);
    const stopSecond = source.subscribe(vi.fn());
    await flush();
    expect(list).toHaveBeenCalledOnce();
    expect(source.getSnapshot().get("github")).toBe("GitHub");
    expect(listener).toHaveBeenCalledOnce();

    changed?.();
    await flush();
    expect(source.getSnapshot().get("github")).toBe("GitHub Pro");

    stop();
    expect(off).not.toHaveBeenCalled();
    stopSecond();
    expect(off).toHaveBeenCalledOnce();
  });

  it("Given loading fails, Then the previous names stay and nothing throws", async () => {
    const list = vi
      .fn()
      .mockResolvedValueOnce([{ key: "github", name: "GitHub" }])
      .mockRejectedValueOnce(new Error("db closed"));
    const source = createPluginNameSource({ list, onChanged });
    source.subscribe(vi.fn());
    await flush();
    changed?.();
    await flush();
    expect(source.getSnapshot().get("github")).toBe("GitHub");
  });
});
