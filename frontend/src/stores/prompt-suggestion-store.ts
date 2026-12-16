import { create } from "zustand";

type State = {
  suggestions: Map<number, string>;
};

type Actions = {
  setSuggestion: (sessionId: number, text: string) => void;
  clearSuggestion: (sessionId: number) => void;
  __reset: () => void;
};

/**
 * 存放每个会话当前最新的原生下一轮输入提示（prompt_suggestion / thread/prediction/updated）。
 * 瞬时态、不落库：发消息、新一轮开跑、用户打字 / Esc / 点击关闭时按 sessionId 清除。
 */
export const usePromptSuggestionStore = create<State & Actions>((set) => ({
  suggestions: new Map(),
  setSuggestion: (sessionId, text) => {
    if (sessionId <= 0) return;
    const trimmed = text.trim();
    if (!trimmed) return;
    set((state) => {
      if (state.suggestions.get(sessionId) === trimmed) return state;
      const next = new Map(state.suggestions);
      next.set(sessionId, trimmed);
      return { suggestions: next };
    });
  },
  clearSuggestion: (sessionId) => {
    if (sessionId <= 0) return;
    set((state) => {
      if (!state.suggestions.has(sessionId)) return state;
      const next = new Map(state.suggestions);
      next.delete(sessionId);
      return { suggestions: next };
    });
  },
  __reset: () => set({ suggestions: new Map() }),
}));
