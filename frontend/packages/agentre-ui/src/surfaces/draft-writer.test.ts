import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  createSurfaceDraftWriter,
  SURFACE_DRAFT_DEBOUNCE_MS,
} from "./draft-writer";
import type { SurfaceIdentity } from "./identity";
import type { SurfaceDraftsPort } from "./port";
import { MAX_SURFACE_VALUES_BYTES } from "./protocol";

const ID: SurfaceIdentity = {
  message: 7,
  surface: "tag:poll",
  index: 0,
  digest: "0123456789abcd",
};

function makePort() {
  const store = new Map<string, Record<string, unknown>>();
  const key = (s: number, id: SurfaceIdentity) =>
    `${s}:${id.message}:${id.surface}:${id.index}:${id.digest}`;
  const load = vi.fn((s: number, id: SurfaceIdentity) => store.get(key(s, id)));
  const save = vi.fn(
    (
      s: number,
      id: SurfaceIdentity,
      values: Record<string, unknown> | null,
    ) => {
      if (values === null) store.delete(key(s, id));
      else store.set(key(s, id), values);
    },
  );
  return { port: { load, save } satisfies SurfaceDraftsPort, load, save };
}

describe("createSurfaceDraftWriter", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("Given rapid edits, When scheduled, Then writes are debounced and only the latest value is saved", () => {
    const { port, save } = makePort();
    const writer = createSurfaceDraftWriter(port);

    writer.schedule(42, ID, { choice: "a" });
    writer.schedule(42, ID, { choice: "b" });
    expect(save).not.toHaveBeenCalled();

    vi.advanceTimersByTime(SURFACE_DRAFT_DEBOUNCE_MS - 1);
    expect(save).not.toHaveBeenCalled();

    vi.advanceTimersByTime(1);
    expect(save).toHaveBeenCalledExactlyOnceWith(42, ID, { choice: "b" });
    writer.flush();
  });

  it("Given a pending write, When flush is called, Then it writes immediately without a second write later", () => {
    const { port, save } = makePort();
    const writer = createSurfaceDraftWriter(port);

    writer.schedule(42, ID, { choice: "tea" });
    writer.flush();
    expect(save).toHaveBeenCalledExactlyOnceWith(42, ID, { choice: "tea" });

    vi.advanceTimersByTime(SURFACE_DRAFT_DEBOUNCE_MS * 2);
    expect(save).toHaveBeenCalledTimes(1);

    writer.schedule(42, ID, { choice: "coffee" });
    writer.flush();
    expect(save).toHaveBeenCalledTimes(2);
    expect(save).toHaveBeenLastCalledWith(42, ID, { choice: "coffee" });
  });

  it("Given a pending write, When pagehide, beforeunload or hidden visibilitychange fires, Then it flushes immediately", () => {
    const { port, save } = makePort();
    const writer = createSurfaceDraftWriter(port);

    writer.schedule(42, ID, { step: 1 });
    window.dispatchEvent(new Event("pagehide"));
    expect(save).toHaveBeenLastCalledWith(42, ID, { step: 1 });

    writer.schedule(42, ID, { step: 2 });
    window.dispatchEvent(new Event("beforeunload"));
    expect(save).toHaveBeenLastCalledWith(42, ID, { step: 2 });

    writer.schedule(42, ID, { step: 3 });
    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      value: "hidden",
    });
    document.dispatchEvent(new Event("visibilitychange"));
    expect(save).toHaveBeenLastCalledWith(42, ID, { step: 3 });

    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      value: "visible",
    });
    writer.flush();
  });

  it("Given a pending write, When clear is called, Then the pending write is cancelled and null is saved immediately", () => {
    const { port, save } = makePort();
    const writer = createSurfaceDraftWriter(port);

    writer.schedule(42, ID, { choice: "a" });
    writer.clear(42, ID);
    expect(save).toHaveBeenCalledExactlyOnceWith(42, ID, null);

    vi.advanceTimersByTime(SURFACE_DRAFT_DEBOUNCE_MS * 2);
    expect(save).toHaveBeenCalledTimes(1);
    writer.flush();
  });

  it("Given a draft exceeding MAX_SURFACE_VALUES_BYTES or a throwing store, When scheduled and flushed, Then it does not write oversized values or throw", () => {
    const { port, save } = makePort();
    const writer = createSurfaceDraftWriter(port);

    writer.schedule(42, ID, { huge: "x".repeat(MAX_SURFACE_VALUES_BYTES) });
    writer.flush();
    expect(save).not.toHaveBeenCalled();

    save.mockImplementation(() => {
      throw new Error("QuotaExceededError");
    });
    expect(() => {
      writer.schedule(42, ID, { ok: true });
      writer.flush();
    }).not.toThrow();
    writer.flush();
  });
});
