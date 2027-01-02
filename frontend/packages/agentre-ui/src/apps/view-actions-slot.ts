import * as React from "react";

/**
 * 应用详情页签那一行右侧的位置，留给「界面」里的内嵌页面放自己的操作；还没挂上时为
 * null。不在应用详情里为 undefined，页面自己画一行。
 */
export const ViewActionsSlotContext = React.createContext<
  HTMLElement | null | undefined
>(undefined);
