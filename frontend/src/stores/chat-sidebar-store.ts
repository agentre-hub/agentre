import { create } from "zustand";
import { persist } from "zustand/middleware";

/**
 * 对话上下文工具窗内容自己的偏好。哪些工具窗显示、在哪个槽位归工具窗布局
 * （tool-window-layout-store，另一个持久化键），两边互不读写。
 */
type ChatSidebarState = {
  showIgnored: boolean;
  setShowIgnored: (showIgnored: boolean) => void;
  /** 「变更」按目录树还是扁平列表显示；所有会话共用。 */
  changesView: ChangesView;
  setChangesView: (changesView: ChangesView) => void;
};

export type ChangesView = "tree" | "list";

// 「显示忽略项」与「变更」的显示方式是用户偏好；localStorage 里的值可能坏了或被手改过，
// 非法或缺失时一律回落到默认（隐藏忽略项、树）。
function sanitize(state: ChatSidebarState): ChatSidebarState {
  const showIgnored =
    typeof state.showIgnored === "boolean" ? state.showIgnored : false;
  const changesView = state.changesView === "list" ? "list" : "tree";
  return { ...state, showIgnored, changesView };
}

export const useChatSidebarStore = create<ChatSidebarState>()(
  persist(
    (set) => ({
      showIgnored: false,
      setShowIgnored: (showIgnored) => set({ showIgnored }),
      changesView: "tree",
      setChangesView: (changesView) => set({ changesView }),
    }),
    {
      name: "chat-sidebar-state",
      // 只从持久化数据里取本 store 认得的字段，别的不读进内存、也不会再写回去；
      // 取回来的值仍要过 sanitize。
      merge: (persisted, current) => {
        const saved = (persisted ?? {}) as Partial<ChatSidebarState>;
        return sanitize({
          ...current,
          showIgnored: saved.showIgnored as boolean,
          changesView: saved.changesView as ChangesView,
        });
      },
    },
  ),
);
