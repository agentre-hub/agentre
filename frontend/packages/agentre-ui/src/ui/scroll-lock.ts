import type * as React from "react";

/**
 * 模态 Dialog 的滚动锁（react-remove-scroll）挂在 document 上，只放行 DialogContent
 * 自己的 DOM；portal 到 document.body 且未挂载自身 RemoveScroll 的非模态浮层，其
 * 滚轮和触摸滑动会冒泡到 document 被整块 preventDefault。在 body 处于滚动锁定时把
 * 这两类事件拦在 portal 根（document.body）以内，让浮层内可滚区域正常滚动，同时
 * 保留非模态浮层的可访问性树与触发器交互语义。
 */
export function releasePortalScrollLock(
  event: React.WheelEvent<HTMLElement> | React.TouchEvent<HTMLElement>,
  modal = false,
): void {
  if (!modal && document.body.hasAttribute("data-scroll-locked")) {
    event.stopPropagation();
  }
}
