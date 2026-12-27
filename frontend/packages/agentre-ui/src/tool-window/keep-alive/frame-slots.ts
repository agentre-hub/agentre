import * as React from "react";

/** 工具窗外壳交给内容的几个口子；内容挂在常驻层里时由层转交，效果与挂在外壳里相同。 */
export type FrameSlots = {
  /** 标题栏里留给工具窗自己的那一段（名称与 ⋯ 之间）；还没挂上时为 null。 */
  titleBar: HTMLElement | null;
  /**
   * 外壳的按键处理（⇧Esc / Esc / ⇧⌘'）。内容里有从别的 React 树挂进来的 DOM（终端
   * 面板住在常驻宿主里、只把容器挂进窗口）时，它们的按键不经 React 冒到外壳，内容
   * 用原生监听把按键交给这里。
   */
  handleKey: (event: KeyboardEvent) => void;
  /** 常驻层里的内容不是外壳的后代，指针在它上面时由层告诉外壳。 */
  setContentHovered: (hovered: boolean) => void;
  /** 把焦点还给对话的输入框。 */
  releaseFocus: () => void;
  /** 整个被最大化的另一个窗口盖住。内容照常留着，只是看不见。 */
  covered: boolean;
};

export const FrameSlotsContext = React.createContext<FrameSlots | null>(null);

/** 只藏起内容、不卸载它的地方，藏起时给 false。 */
export const ContentShownContext = React.createContext(true);

function subscribePageVisibility(listener: () => void) {
  document.addEventListener("visibilitychange", listener);
  return () => document.removeEventListener("visibilitychange", listener);
}

/** 内容此刻看不看得见：窗口收起、切到别的对话、被最大化的窗口盖住、浏览器标签页隐藏时都看不见。 */
export function useContentVisible(): boolean {
  const shown = React.useContext(ContentShownContext);
  const covered = React.useContext(FrameSlotsContext)?.covered ?? false;
  const pageVisible = React.useSyncExternalStore(
    subscribePageVisibility,
    () => document.visibilityState !== "hidden",
    () => true,
  );
  return shown && !covered && pageVisible;
}
