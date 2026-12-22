// 审阅里按钮排得密：Button 触屏档的透明点按区左右各多 4px，紧挨着的两颗会互相盖住。
// 这两串把它真的加高并去掉透明区；放在调用方类名最后，只在触屏档带上。

/** 图标键：真的 44×44。 */
export const TOUCH_ICON_BUTTON = "size-11 before:hidden";
/** 带字的按钮：真的 44px 高。 */
export const TOUCH_TALL_BUTTON = "min-h-11 before:hidden";
