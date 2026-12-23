import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const runtime = vi.hoisted(() => ({
  handlers: new Map<string, (...args: unknown[]) => void>(),
}));

vi.mock("../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: (name: string, handler: (...args: unknown[]) => void) => {
    runtime.handlers.set(name, handler);
    return () => runtime.handlers.delete(name);
  },
}));

import { useProviderChangeReload } from "./use-provider-change-reload";

describe("useProviderChangeReload", () => {
  beforeEach(() => runtime.handlers.clear());

  it.each(["config:changed", "sync:applied"])(
    "Given an open session, When %s carries a provider change, Then the session is read again at once and other kinds leave it alone",
    (event) => {
      const reload = vi.fn();
      renderHook(() => useProviderChangeReload(reload));
      runtime.handlers.get(event)!(["project", "issue"]);
      expect(reload).not.toHaveBeenCalled();
      runtime.handlers.get(event)!(["project", "llm_provider"]);
      expect(reload).toHaveBeenCalledTimes(1);
    },
  );

  it("Given the panel closes, Then it stops listening", () => {
    const { unmount } = renderHook(() => useProviderChangeReload(vi.fn()));
    expect(runtime.handlers.size).toBe(2);
    unmount();
    expect(runtime.handlers.size).toBe(0);
  });
});
