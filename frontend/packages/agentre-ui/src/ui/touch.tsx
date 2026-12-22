import * as React from "react";

// 触屏档位：菜单行 44px、按钮按下态等「只在触屏上换」的外观，由宿主显式打开。
// 不靠 `(pointer: coarse)` 媒体查询——桌面端的触摸屏笔记本也会命中，而本包的
// 约定（ChatComposer inputMode="touch"、session-row touch）一直是宿主说了算。
// 宿主在手机壳外包一层 TouchProvider，或对单个组件传 `touch`；显式入参优先。
const TouchContext = React.createContext(false);

function TouchProvider({
  touch = true,
  children,
}: {
  touch?: boolean;
  children?: React.ReactNode;
}) {
  return <TouchContext value={touch}>{children}</TouchContext>;
}

function useTouch(override?: boolean): boolean {
  const inherited = React.useContext(TouchContext);
  return override ?? inherited;
}

export { TouchProvider, useTouch };

/** 触屏档的菜单行：44px 高、15px 字（两种菜单共用，样式只写一份）。 */
const TOUCH_MENU_ROW = "min-h-11 text-prose";
export { TOUCH_MENU_ROW };

/**
 * 触屏档的点按区：看得见的部分不变，透明 ::before 把可点高度补到 44px、左右各多 4px
 * （再宽就会盖住紧挨着的下一颗）。放在调用方类名之前，调用方的定位方式优先。
 */
const TOUCH_HIT_AREA =
  "relative before:absolute before:-inset-x-1 before:top-1/2 before:min-h-11 before:h-full before:-translate-y-1/2";
/** 触屏档能打字的控件：16px，iOS 聚焦更小的字会放大整个视口。放在调用方类名之后。 */
const TOUCH_TEXT = "text-base md:text-base";
export { TOUCH_HIT_AREA, TOUCH_TEXT };
