import { create } from "zustand";

/**
 * 本地 ChatPanel 暴露给 ⌘K 命令面板的会话动作与可用性。
 *
 * 多个 ChatPanel 随标签页同时保持挂载，按 sessionId 索引：每个面板带唯一 owner
 * 令牌注册，卸载或切换会话时只清理自己那一条，避免误删新挂载实例的注册。
 */
export type ActiveChatActionsEntry = {
  canGenerateTitle: boolean;
  titleRegenerating: boolean;
  canCopyLaunchCommand: boolean;
  rename: () => void;
  regenerateTitle: () => void;
  copyLaunchCommand: () => void;
};

type State = {
  entries: Map<number, ActiveChatActionsEntry>;
  owners: Map<number, object>;
};

type Actions = {
  register: (
    sessionId: number,
    entry: ActiveChatActionsEntry,
    owner: object,
  ) => void;
  unregister: (sessionId: number, owner: object) => void;
  /** 仅测试隔离用，生产代码不应调用。 */
  __reset: () => void;
};

function sameEntry(
  a: ActiveChatActionsEntry,
  b: ActiveChatActionsEntry,
): boolean {
  return (
    a.canGenerateTitle === b.canGenerateTitle &&
    a.titleRegenerating === b.titleRegenerating &&
    a.canCopyLaunchCommand === b.canCopyLaunchCommand &&
    a.rename === b.rename &&
    a.regenerateTitle === b.regenerateTitle &&
    a.copyLaunchCommand === b.copyLaunchCommand
  );
}

export const useActiveChatActionsStore = create<State & Actions>((set) => ({
  entries: new Map(),
  owners: new Map(),
  register: (sessionId, entry, owner) => {
    if (sessionId <= 0) return;
    set((state) => {
      const prevEntry = state.entries.get(sessionId);
      const prevOwner = state.owners.get(sessionId);
      if (prevOwner === owner && prevEntry && sameEntry(prevEntry, entry)) {
        return state;
      }
      const entries = new Map(state.entries);
      const owners = new Map(state.owners);
      entries.set(sessionId, entry);
      owners.set(sessionId, owner);
      return { entries, owners };
    });
  },
  unregister: (sessionId, owner) => {
    if (sessionId <= 0) return;
    set((state) => {
      if (state.owners.get(sessionId) !== owner) return state;
      const entries = new Map(state.entries);
      const owners = new Map(state.owners);
      entries.delete(sessionId);
      owners.delete(sessionId);
      return { entries, owners };
    });
  },
  __reset: () => set({ entries: new Map(), owners: new Map() }),
}));
