import { afterEach, describe, expect, it, vi } from "vitest";

import { disableDefaultContextMenu } from "./default-context-menu";

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("disableDefaultContextMenu", () => {
  it("Given the Wails runtime, When called, Then only the context menu flag changes", () => {
    const flags = { disableDefaultContextMenu: false, enableResize: true };
    vi.stubGlobal("wails", { flags });

    disableDefaultContextMenu();

    expect(flags).toEqual({
      disableDefaultContextMenu: true,
      enableResize: true,
    });
  });

  it("Given no Wails runtime, When called, Then startup is not interrupted", () => {
    vi.stubGlobal("wails", undefined);

    expect(() => disableDefaultContextMenu()).not.toThrow();
  });
});
