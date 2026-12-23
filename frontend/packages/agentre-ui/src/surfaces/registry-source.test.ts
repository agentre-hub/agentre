import { describe, expect, it, vi } from "vitest";

import type { SurfacePluginRow } from "./normalize-plugin";
import { createSurfaceRegistrySource } from "./registry-source";

async function flushMicrotasks() {
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
}

function makeRow(overrides: Partial<SurfacePluginRow> = {}): SurfacePluginRow {
  return {
    key: "quill-ui",
    version: "1.0.0",
    entryHash: "a".repeat(64),
    claims: [
      { placement: "tag", name: "quill" },
      { placement: "fence", name: "spark" },
    ],
    actions: ["message", "expand"],
    domains: ["https://api.quill.example"],
    assets: { "assets/lib.js": "b".repeat(64) },
    config: { density: "compact" },
    ...overrides,
  };
}

describe("createSurfaceRegistrySource", () => {
  it("Given no listeners, When created, Then it stays empty and does not subscribe or fetch until first listener subscribes", async () => {
    const unsubscribeChanges = vi.fn();
    let triggerChange: (() => void) | null = null;
    const fetchRows = vi.fn().mockResolvedValue([makeRow()]);
    const subscribeChanges = vi.fn((refresh: () => void) => {
      triggerChange = refresh;
      return unsubscribeChanges;
    });

    const source = createSurfaceRegistrySource({ fetchRows, subscribeChanges });
    const initial = source.getSnapshot();
    expect(initial.isEmpty).toBe(true);
    expect(source.getSnapshot()).toBe(initial);
    expect(fetchRows).not.toHaveBeenCalled();
    expect(subscribeChanges).not.toHaveBeenCalled();

    const listener1 = vi.fn();
    const listener2 = vi.fn();
    const off1 = source.subscribe(listener1);
    const off2 = source.subscribe(listener2);
    await flushMicrotasks();

    expect(subscribeChanges).toHaveBeenCalledTimes(1);
    expect(fetchRows).toHaveBeenCalledTimes(1);
    expect(listener1).toHaveBeenCalledTimes(1);
    expect(listener2).toHaveBeenCalledTimes(1);
    expect(source.getSnapshot().get("tag", "quill")?.pluginKey).toBe(
      "quill-ui",
    );

    // Unsubscribing one of two listeners keeps change subscription active.
    off1();
    expect(unsubscribeChanges).not.toHaveBeenCalled();

    // Unsubscribing the last listener tears down change subscription.
    off2();
    expect(unsubscribeChanges).toHaveBeenCalledTimes(1);
    expect(triggerChange).not.toBeNull();
  });

  it("Given identical content on refresh, When change fires, Then registry reference is preserved and listeners are not notified", async () => {
    let triggerChange!: () => void;
    const v1 = [makeRow()];
    const fetchRows = vi
      .fn()
      .mockResolvedValueOnce(v1)
      .mockResolvedValueOnce(structuredClone(v1))
      .mockResolvedValueOnce([makeRow({ config: { density: "comfortable" } })])
      .mockResolvedValueOnce([]);

    const source = createSurfaceRegistrySource({
      fetchRows,
      subscribeChanges: (refresh) => {
        triggerChange = refresh;
        return () => {};
      },
    });

    const listener = vi.fn();
    const off = source.subscribe(listener);
    await flushMicrotasks();

    const snap1 = source.getSnapshot();
    expect(listener).toHaveBeenCalledTimes(1);

    // Identical content: same object, no notification.
    triggerChange();
    await flushMicrotasks();
    expect(source.getSnapshot()).toBe(snap1);
    expect(listener).toHaveBeenCalledTimes(1);

    // Changed config: new object, notifies.
    triggerChange();
    await flushMicrotasks();
    const snap2 = source.getSnapshot();
    expect(snap2).not.toBe(snap1);
    expect(snap2.get("tag", "quill")?.ref.config).toEqual({
      density: "comfortable",
    });
    expect(listener).toHaveBeenCalledTimes(2);

    // Emptied: notifies and returns empty registry.
    triggerChange();
    await flushMicrotasks();
    expect(source.getSnapshot().isEmpty).toBe(true);
    expect(listener).toHaveBeenCalledTimes(3);

    off();
  });

  it("Given a failed refresh, When fetchRows rejects, Then the last good registry is kept and listeners are not notified", async () => {
    let triggerChange!: () => void;
    const fetchRows = vi
      .fn()
      .mockResolvedValueOnce([makeRow()])
      .mockRejectedValueOnce(new Error("network down"));

    const source = createSurfaceRegistrySource({
      fetchRows,
      subscribeChanges: (refresh) => {
        triggerChange = refresh;
        return () => {};
      },
    });

    const listener = vi.fn();
    const off = source.subscribe(listener);
    await flushMicrotasks();
    const goodSnap = source.getSnapshot();
    expect(goodSnap.get("tag", "quill")?.pluginKey).toBe("quill-ui");
    expect(listener).toHaveBeenCalledTimes(1);

    triggerChange();
    await flushMicrotasks();
    expect(source.getSnapshot()).toBe(goodSnap);
    expect(listener).toHaveBeenCalledTimes(1);

    off();
  });

  it("Given overlapping refreshes, When an earlier response arrives late, Then the late answer is ignored", async () => {
    let triggerChange!: () => void;
    let resolveFirst!: (rows: SurfacePluginRow[]) => void;
    let resolveSecond!: (rows: SurfacePluginRow[]) => void;

    const fetchRows = vi
      .fn()
      .mockImplementationOnce(
        () =>
          new Promise<SurfacePluginRow[]>((resolve) => {
            resolveFirst = resolve;
          }),
      )
      .mockImplementationOnce(
        () =>
          new Promise<SurfacePluginRow[]>((resolve) => {
            resolveSecond = resolve;
          }),
      );

    const source = createSurfaceRegistrySource({
      fetchRows,
      subscribeChanges: (refresh) => {
        triggerChange = refresh;
        return () => {};
      },
    });

    const listener = vi.fn();
    const off = source.subscribe(listener);

    // Start second fetch before first resolves.
    triggerChange();

    resolveSecond([makeRow({ version: "2.0.0" })]);
    await flushMicrotasks();
    const snap2 = source.getSnapshot();
    expect(snap2.get("tag", "quill")?.version).toBe("2.0.0");
    expect(listener).toHaveBeenCalledTimes(1);

    // First fetch arrives late: must be ignored.
    resolveFirst([makeRow({ version: "1.0.0" })]);
    await flushMicrotasks();
    expect(source.getSnapshot()).toBe(snap2);
    expect(source.getSnapshot().get("tag", "quill")?.version).toBe("2.0.0");
    expect(listener).toHaveBeenCalledTimes(1);

    off();
  });

  it("Given dispose is called, Then change subscription stops, snapshot resets, in-flight responses are ignored, and future subscribes are no-ops", async () => {
    let resolveInFlight!: (rows: SurfacePluginRow[]) => void;
    const unsub = vi.fn();
    const fetchRows = vi
      .fn()
      .mockResolvedValueOnce([makeRow({ version: "1.0.0" })])
      .mockImplementationOnce(
        () =>
          new Promise<SurfacePluginRow[]>((resolve) => {
            resolveInFlight = resolve;
          }),
      );
    let triggerChange!: () => void;
    const subscribeChanges = vi.fn((refresh: () => void) => {
      triggerChange = refresh;
      return unsub;
    });

    const source = createSurfaceRegistrySource({
      fetchRows,
      subscribeChanges,
      maxApiVersion: 1,
    });

    // Without apiVersion, maxApiVersion=1 filters out; test with apiVersion: 1.
    fetchRows.mockReset();
    fetchRows
      .mockResolvedValueOnce([makeRow({ version: "1.0.0", apiVersion: 1 })])
      .mockImplementationOnce(
        () =>
          new Promise<SurfacePluginRow[]>((resolve) => {
            resolveInFlight = resolve;
          }),
      );

    const listener = vi.fn();
    source.subscribe(listener);
    await flushMicrotasks();
    expect(source.getSnapshot().get("tag", "quill")?.version).toBe("1.0.0");
    expect(listener).toHaveBeenCalledTimes(1);

    triggerChange();
    source.dispose();

    expect(unsub).toHaveBeenCalledTimes(1);
    expect(source.getSnapshot().isEmpty).toBe(true);

    resolveInFlight([makeRow({ version: "2.0.0", apiVersion: 1 })]);
    await flushMicrotasks();
    expect(source.getSnapshot().isEmpty).toBe(true);
    expect(listener).toHaveBeenCalledTimes(1);

    // Subscribing after dispose does nothing.
    const lateListener = vi.fn();
    const offLate = source.subscribe(lateListener);
    expect(subscribeChanges).toHaveBeenCalledTimes(1);
    expect(fetchRows).toHaveBeenCalledTimes(2);
    offLate();
  });
});
