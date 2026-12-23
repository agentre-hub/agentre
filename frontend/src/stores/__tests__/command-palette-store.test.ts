import { beforeEach, describe, expect, it } from "vitest";

import { useCommandPaletteStore } from "../command-palette-store";

describe("useCommandPaletteStore", () => {
  beforeEach(() => {
    useCommandPaletteStore.setState({
      open: false,
      mode: "find",
      initialQuery: "",
    });
  });

  it("defaults open=false and mode='find'", () => {
    const s = useCommandPaletteStore.getState();
    expect(s.open).toBe(false);
    expect(s.mode).toBe("find");
  });

  it("setOpen toggles state", () => {
    useCommandPaletteStore.getState().setOpen(true);
    expect(useCommandPaletteStore.getState().open).toBe(true);
    useCommandPaletteStore.getState().setOpen(false);
    expect(useCommandPaletteStore.getState().open).toBe(false);
  });

  it("toggle flips state on each call", () => {
    useCommandPaletteStore.getState().toggle();
    expect(useCommandPaletteStore.getState().open).toBe(true);
    useCommandPaletteStore.getState().toggle();
    expect(useCommandPaletteStore.getState().open).toBe(false);
    useCommandPaletteStore.getState().toggle();
    expect(useCommandPaletteStore.getState().open).toBe(true);
  });

  it("close forces open=false regardless of current state", () => {
    useCommandPaletteStore.setState({ open: true });
    useCommandPaletteStore.getState().close();
    expect(useCommandPaletteStore.getState().open).toBe(false);
    // idempotent
    useCommandPaletteStore.getState().close();
    expect(useCommandPaletteStore.getState().open).toBe(false);
  });

  it("initialQuery defaults to empty string", () => {
    expect(useCommandPaletteStore.getState().initialQuery).toBe("");
  });

  it("openWith('> ...') opens new-chat mode and keeps initialQuery for legacy callers", () => {
    useCommandPaletteStore.getState().openWith("> New chat with ");
    const s = useCommandPaletteStore.getState();
    expect(s.open).toBe(true);
    expect(s.mode).toBe("new-chat");
    expect(s.initialQuery).toBe("> New chat with ");
  });

  it("openWith(plain) opens find mode with initialQuery", () => {
    useCommandPaletteStore.getState().openWith("search text");
    const s = useCommandPaletteStore.getState();
    expect(s.open).toBe(true);
    expect(s.mode).toBe("find");
    expect(s.initialQuery).toBe("search text");
  });

  it("close clears mode back to find and initialQuery so reopen doesn't replay last mode", () => {
    useCommandPaletteStore.getState().openMode("commands");
    useCommandPaletteStore.getState().close();
    const s = useCommandPaletteStore.getState();
    expect(s.open).toBe(false);
    expect(s.mode).toBe("find");
    expect(s.initialQuery).toBe("");
  });

  it("setOpen(false) also resets mode to find and clears initialQuery — Dialog's onOpenChange uses setOpen, must not leak mode", () => {
    // 还原 bug：用户 ⌘N → 关弹窗（Dialog onOpenChange(false) 走 setOpen(false)）
    // → ⌘P 用 toggle，不能停留在上一次的模式。
    useCommandPaletteStore.getState().openWith("> ");
    expect(useCommandPaletteStore.getState().mode).toBe("new-chat");
    useCommandPaletteStore.getState().setOpen(false);
    expect(useCommandPaletteStore.getState().open).toBe(false);
    expect(useCommandPaletteStore.getState().mode).toBe("find");
    expect(useCommandPaletteStore.getState().initialQuery).toBe("");
  });

  it("setOpen(true) doesn't touch initialQuery (caller controls seeding)", () => {
    useCommandPaletteStore.setState({ initialQuery: "> foo" });
    useCommandPaletteStore.getState().setOpen(true);
    expect(useCommandPaletteStore.getState().initialQuery).toBe("> foo");
  });

  it("toggle() (⌘P) switches to find when another mode is open, then closes on next toggle()", () => {
    useCommandPaletteStore.getState().openWith("> hi");
    useCommandPaletteStore.getState().toggle();
    expect(useCommandPaletteStore.getState()).toMatchObject({
      open: true,
      mode: "find",
      initialQuery: "",
    });
    useCommandPaletteStore.getState().toggle();
    expect(useCommandPaletteStore.getState()).toMatchObject({
      open: false,
      mode: "find",
      initialQuery: "",
    });
  });

  it("toggleMode('commands') (⌘K) opens commands when closed, closes when in commands, and switches from find/new-chat", () => {
    const store = useCommandPaletteStore.getState();
    store.toggleMode("commands");
    expect(useCommandPaletteStore.getState()).toMatchObject({
      open: true,
      mode: "commands",
      initialQuery: "",
    });

    store.toggleMode("commands");
    expect(useCommandPaletteStore.getState()).toMatchObject({
      open: false,
      mode: "find",
      initialQuery: "",
    });

    store.openMode("new-chat");
    store.toggleMode("commands");
    expect(useCommandPaletteStore.getState()).toMatchObject({
      open: true,
      mode: "commands",
      initialQuery: "",
    });
  });

  it("openMode opens or switches to the explicit mode and clears initialQuery", () => {
    useCommandPaletteStore.getState().openWith("> seed");
    useCommandPaletteStore.getState().openMode("commands");
    expect(useCommandPaletteStore.getState()).toMatchObject({
      open: true,
      mode: "commands",
      initialQuery: "",
    });
  });

  it("setMode switches mode and optionally seeds initialQuery", () => {
    useCommandPaletteStore.getState().openMode("find");
    useCommandPaletteStore.getState().setMode("commands", "settings");
    expect(useCommandPaletteStore.getState()).toMatchObject({
      open: true,
      mode: "commands",
      initialQuery: "settings",
    });
  });

  it("toggle() to open does NOT seed and opens in find mode", () => {
    expect(useCommandPaletteStore.getState().initialQuery).toBe("");
    useCommandPaletteStore.getState().toggle();
    expect(useCommandPaletteStore.getState()).toMatchObject({
      open: true,
      mode: "find",
      initialQuery: "",
    });
  });
});
