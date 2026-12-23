import { create } from "zustand";

export type PaletteMode = "find" | "new-chat" | "commands";

type State = {
  open: boolean;
  mode: PaletteMode;
  // 历史入口（如 session-index、ShortcutsProvider 的 ⌘N）仍传 openWith("> ")；
  // 面板打开或切换模式时消费一次并立刻清零，避免残留串进下一次打开。
  initialQuery: string;
};

type Actions = {
  setOpen: (open: boolean) => void;
  toggle: () => void;
  toggleMode: (mode: PaletteMode) => void;
  openMode: (mode: PaletteMode, initialQuery?: string) => void;
  setMode: (mode: PaletteMode, initialQuery?: string) => void;
  close: () => void;
  // 兼容旧调用方：前缀 ">" 落入 new-chat 模式（如 ⌘N / session-index 的 "+" 按钮），
  // 其余落入 find 模式；保留 initialQuery 供既有调用方与测试观察，面板消费后清零。
  openWith: (query: string) => void;
};

const CLOSED_STATE: State = {
  open: false,
  mode: "find",
  initialQuery: "",
};

// Zustand store for the command palette dialog. UI state only — palette
// data sources own their own data. Kept in the store (not a React context)
// so that ⌘P / ⌘N / ⌘K dispatched from ShortcutsProvider can toggle or switch
// modes without prop drilling.
export const useCommandPaletteStore = create<State & Actions>((set, get) => ({
  ...CLOSED_STATE,
  // 所有"翻成关"的路径都必须重置 mode 与 initialQuery，否则下次 ⌘P/toggle 会复读
  // 上一次的模式或 stale seed。收口在 store：setOpen / toggleMode / close 统一重置。
  setOpen: (open) => set(open ? { open } : CLOSED_STATE),
  toggle: () => {
    get().toggleMode("find");
  },
  toggleMode: (mode) => {
    const { open, mode: currentMode } = get();
    if (open && currentMode === mode) {
      set(CLOSED_STATE);
      return;
    }
    set({ open: true, mode, initialQuery: "" });
  },
  openMode: (mode, initialQuery = "") => {
    set({ open: true, mode, initialQuery });
  },
  setMode: (mode, initialQuery = "") => {
    set({ mode, initialQuery });
  },
  close: () => set(CLOSED_STATE),
  openWith: (query) => {
    const mode: PaletteMode = query.startsWith(">") ? "new-chat" : "find";
    set({ open: true, mode, initialQuery: query });
  },
}));
