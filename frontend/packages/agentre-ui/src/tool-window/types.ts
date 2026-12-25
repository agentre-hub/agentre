import type * as React from "react";

import type { SlotId } from "./layout-model";

/** 图标：lucide 与 Iconify 包装都满足。 */
export type ToolWindowIcon = React.ComponentType<{
  className?: string;
  "aria-hidden"?: boolean | "true" | "false";
}>;

/** 宿主挂进工具窗骨架的一个窗口。图标条按清单出图标，槽位只画清单里有的窗口。 */
export type ToolWindowDefinition = {
  /** 布局按它记住窗口，跨重启不能变。 */
  id: string;
  /** 工具窗名称（已翻译）：图标的可及名与悬停提示、区域名、标题栏都用它。 */
  label: string;
  icon: ToolWindowIcon;
  /**
   * 带数量的工具窗（变更）的数字：图标条角标与标题栏都显示它。null / 缺省 =
   * 不带数量或数据未就绪；为 0 时图标条不显示角标。
   */
  count?: number | null;
  /**
   * 数量只显示在标题栏、不在图标条上画角标（关联：数的是条目总数，不是待处理项）。
   * 缺省 = true，即带数量的工具窗两处都显示。
   */
  countBadge?: boolean;
  /** 工具窗里有需要留意的情况：图标条上的图标显示提醒色圆点。 */
  alert?: boolean;
  /** 工具窗里有进程在跑（终端）：图标条上的图标显示运行中圆点。缺省 = 无此概念。 */
  running?: boolean;
  /**
   * 内容换位置（停靠 / 浮动 / 最大化 / 换槽）时不重新挂载。key 相同就是同一份，换了 key
   * 是另一份，两份可以同时活着。离开画面 idleMs 后回收；不给 idleMs 时宿主还列着这个
   * 窗口就一直留着。内容只读得到常驻层以上的 context（见 KeepAliveProvider）。
   */
  keepAlive?: { key: string; idleMs?: number };
  /**
   * 位置由宿主记（应用按项目记）时给出：窗口此刻在哪个槽位，以及用户挪动后告诉宿主；
   * null = 恢复默认。缺省 = 位置随布局全局记一份。
   */
  placement?: {
    slot: SlotId;
    onMove: (slot: SlotId | null) => void;
  };
  /** 标题栏里跟在名称后面的内容。它不属于 keepAlive 的那份内容，换了 key 也留在原处。 */
  titleExtra?: React.ReactNode;
  /** 这个窗口自己的菜单项，排在通用的几项之后。 */
  menuItems?: readonly { label: string; onSelect: () => void }[];
  /** 工具窗的内容；标题栏由外壳画，内容超出可视高度时在外壳内滚动。 */
  content: React.ReactNode;
};

/** 焦点在工具窗里时的按键动作：隐藏、把焦点还给输入框、最大化 / 还原。 */
export type FocusedToolWindowAction = "hide" | "returnFocus" | "maximize";

/** 宿主的快捷键绑定。缺省 = 没有这些快捷键，也不显示按键文案。 */
export type ToolWindowShortcuts = {
  /** 焦点在工具窗里时，这次按键是哪个动作；不是就返回 null。 */
  matchFocused: (event: KeyboardEvent) => FocusedToolWindowAction | null;
  /** 切换这个窗口的按键文案；没有绑定时返回空串。 */
  toggleLabel: (id: string) => string;
  /** 菜单里「最大化」「隐藏」的按键文案；没有绑定时返回空串。 */
  actionLabel: (action: "hide" | "maximize") => string;
};
