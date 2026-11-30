import { create } from "zustand";
import { persist } from "zustand/middleware";

/**
 * 对话上下文工具窗内容自己的偏好。哪些工具窗显示、在哪个槽位归工具窗布局
 * （tool-window-layout-store，另一个持久化键），两边互不读写。
 */
type ChatSidebarState = {
  showIgnored: boolean;
  setShowIgnored: (showIgnored: boolean) => void;
};

// 「显示忽略项」是用户偏好；localStorage 里的值可能坏了或被手改过，非法或缺失时
// 一律回落到隐藏。
function sanitize(state: ChatSidebarState): ChatSidebarState {
  const showIgnored =
    typeof state.showIgnored === "boolean" ? state.showIgnored : false;
  return { ...state, showIgnored };
}

export const useChatSidebarStore = create<ChatSidebarState>()(
  persist(
    (set) => ({
      showIgnored: false,
      setShowIgnored: (showIgnored) => set({ showIgnored }),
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
        });
      },
    },
  ),
);
