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
};

export const FrameSlotsContext = React.createContext<FrameSlots | null>(null);
