import * as React from "react";

import { useCommandPaletteStore } from "@/stores/command-palette-store";

import { PALETTE_COMMANDS_ID } from "../shortcuts/registry";
import { useOptionalShortcutsContext } from "../shortcuts/shortcuts-provider";

// 把 paletteStore.toggle / openWith 通过 ShortcutsContext.setPaletteScope 注入到
// ShortcutsProvider 的 paletteRef 里，并注册 PALETTE_COMMANDS_ID（⌘K）。这样
// ShortcutsProvider 不直接 import store，⌘P / ⌘N / ⌘K 都能按对应模式开合或切换面板。
export function PaletteScopeBridge(): null {
  const ctx = useOptionalShortcutsContext();
  React.useEffect(() => {
    if (!ctx) return;
    const toggle = () => useCommandPaletteStore.getState().toggle();
    const openWith = (query: string) =>
      useCommandPaletteStore.getState().openWith(query);
    ctx.setPaletteScope({ toggle, openWith });
    const unregisterCommands = ctx.registerAction(PALETTE_COMMANDS_ID, () => {
      useCommandPaletteStore.getState().toggleMode("commands");
    });
    return () => {
      unregisterCommands();
      ctx.setPaletteScope(null);
    };
  }, [ctx]);
  return null;
}
