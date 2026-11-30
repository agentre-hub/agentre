import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const handlers = new Map<string, Set<(payload: unknown) => void>>();

vi.mock("../../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: (name: string, cb: (payload: unknown) => void) => {
    const set = handlers.get(name) ?? new Set<(payload: unknown) => void>();
    set.add(cb);
    handlers.set(name, set);
    return () => {
      set.delete(cb);
    };
  },
}));

vi.mock("../../../../../wailsjs/go/app/App", () => ({
  ListEngineProfiles: vi.fn(),
}));

import { ListEngineProfiles } from "../../../../../wailsjs/go/app/App";
import { useEngineProfiles } from "../use-engine-profiles";

const listEngineProfiles = ListEngineProfiles as ReturnType<typeof vi.fn>;

type Deferred<T> = {
  promise: Promise<T>;
  resolve: (value: T) => void;
  reject: (reason: unknown) => void;
};

function deferred<T>(): Deferred<T> {
  let resolve!: (value: T) => void;
  let reject!: (reason: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function profile(id: number, name: string, active = true) {
  return { id, name, active };
}

function emit(name: string) {
  for (const cb of [...(handlers.get(name) ?? [])]) cb(undefined);
}

describe("useEngineProfiles", () => {
  beforeEach(() => {
    handlers.clear();
    listEngineProfiles.mockReset();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("Given a first read succeeds, When it lands, Then only active profiles are exposed and loaded is true", async () => {
    listEngineProfiles.mockResolvedValueOnce({
      items: [profile(1, "kept"), profile(2, "gone", false)],
    });

    const { result } = renderHook(() => useEngineProfiles(true));
    await act(async () => {
      await Promise.resolve();
    });

    expect(result.current.profiles.map((p) => p.name)).toEqual(["kept"]);
    expect(result.current.loaded).toBe(true);
  });

  it("Given the list is already on screen, When config:changed arrives, Then it is read again and the new list replaces it", async () => {
    listEngineProfiles.mockResolvedValueOnce({ items: [profile(1, "old")] });
    const { result } = renderHook(() => useEngineProfiles(true));
    await act(async () => {
      await Promise.resolve();
    });
    expect(result.current.profiles[0].name).toBe("old");

    listEngineProfiles.mockResolvedValueOnce({ items: [profile(2, "new")] });
    await act(async () => {
      emit("config:changed");
    });
    await act(async () => {
      await Promise.resolve();
    });

    expect(listEngineProfiles).toHaveBeenCalledTimes(2);
    expect(result.current.profiles.map((p) => p.name)).toEqual(["new"]);
  });

  it("Given sync:applied arrives, When the re-read lands, Then the list is refreshed as well", async () => {
    listEngineProfiles.mockResolvedValueOnce({ items: [profile(1, "old")] });
    const { result } = renderHook(() => useEngineProfiles(true));
    await act(async () => {
      await Promise.resolve();
    });

    listEngineProfiles.mockResolvedValueOnce({ items: [profile(2, "new")] });
    await act(async () => {
      emit("sync:applied");
    });
    await act(async () => {
      await Promise.resolve();
    });

    expect(result.current.profiles.map((p) => p.name)).toEqual(["new"]);
  });

  it("Given a re-read is still running, When the page renders, Then the current list stays on screen", async () => {
    listEngineProfiles.mockResolvedValueOnce({ items: [profile(1, "old")] });
    const { result } = renderHook(() => useEngineProfiles(true));
    await act(async () => {
      await Promise.resolve();
    });

    const pending = deferred<{ items: unknown[] }>();
    listEngineProfiles.mockReturnValueOnce(pending.promise);
    act(() => {
      emit("config:changed");
    });

    expect(result.current.profiles.map((p) => p.name)).toEqual(["old"]);
    expect(result.current.loaded).toBe(true);

    await act(async () => {
      pending.resolve({ items: [profile(2, "new")] });
      await pending.promise;
    });
    expect(result.current.profiles.map((p) => p.name)).toEqual(["new"]);
  });

  it("Given the list is already on screen, When the re-read fails, Then the list and loaded stay as they were", async () => {
    const error = vi.spyOn(console, "error").mockImplementation(() => {});
    listEngineProfiles.mockResolvedValueOnce({ items: [profile(1, "old")] });
    const { result } = renderHook(() => useEngineProfiles(true));
    await act(async () => {
      await Promise.resolve();
    });

    const pending = deferred<{ items: unknown[] }>();
    listEngineProfiles.mockReturnValueOnce(pending.promise);
    act(() => {
      emit("config:changed");
    });
    await act(async () => {
      pending.reject(new Error("boom"));
      await pending.promise.catch(() => undefined);
    });

    expect(result.current.profiles.map((p) => p.name)).toEqual(["old"]);
    expect(result.current.loaded).toBe(true);
    expect(error).toHaveBeenCalled();
  });

  it("Given the first read fails, When it lands, Then the list is empty and loaded stays false", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    const pending = deferred<{ items: unknown[] }>();
    listEngineProfiles.mockReturnValueOnce(pending.promise);
    const { result } = renderHook(() => useEngineProfiles(true));

    await act(async () => {
      pending.reject(new Error("boom"));
      await pending.promise.catch(() => undefined);
    });

    expect(result.current.profiles).toEqual([]);
    expect(result.current.loaded).toBe(false);
  });

  it("Given a re-read was requested, When the older answer arrives last, Then it does not replace the newer one", async () => {
    const first = deferred<{ items: unknown[] }>();
    listEngineProfiles.mockReturnValueOnce(first.promise);
    const { result } = renderHook(() => useEngineProfiles(true));

    const second = deferred<{ items: unknown[] }>();
    listEngineProfiles.mockReturnValueOnce(second.promise);
    act(() => {
      emit("config:changed");
    });

    await act(async () => {
      second.resolve({ items: [profile(2, "fresh")] });
      await second.promise;
    });
    await act(async () => {
      first.resolve({ items: [profile(1, "stale")] });
      await first.promise;
    });

    expect(result.current.profiles.map((p) => p.name)).toEqual(["fresh"]);
  });

  it("Given enabled became false while reading, When the answer arrives, Then it is ignored", async () => {
    const pending = deferred<{ items: unknown[] }>();
    listEngineProfiles.mockReturnValueOnce(pending.promise);
    const { result, rerender } = renderHook(
      ({ enabled }: { enabled: boolean }) => useEngineProfiles(enabled),
      { initialProps: { enabled: true } },
    );

    rerender({ enabled: false });
    await act(async () => {
      pending.resolve({ items: [profile(1, "late")] });
      await pending.promise;
    });

    expect(result.current.profiles).toEqual([]);
    expect(result.current.loaded).toBe(false);
  });

  it("Given the hook unmounted while reading, When the read fails, Then nothing is reported", async () => {
    const error = vi.spyOn(console, "error").mockImplementation(() => {});
    const pending = deferred<{ items: unknown[] }>();
    listEngineProfiles.mockReturnValueOnce(pending.promise);
    const { unmount } = renderHook(() => useEngineProfiles(true));

    unmount();
    await act(async () => {
      pending.reject(new Error("boom"));
      await pending.promise.catch(() => undefined);
    });

    expect(error).not.toHaveBeenCalled();
  });
});
