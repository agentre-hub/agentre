import * as React from "react";

/**
 * 标签栏横向滚动的两件事（tab 有了最小宽度，放不下就横向滚）：
 *
 * - 竖向滚轮横向滚标签栏。触控板横滑本来就能滚，横向分量更大时交给浏览器；
 *   放得下时什么都不拦。React 的 onWheel 是 passive 的，拦不住页面滚动，所以挂原生监听。
 * - 切到的 tab（⌘数字、侧栏点开、新开会话）滚到刚好看得见：不居中，也不动纵向。
 *   不这样做的话，新开的会话会出现在看不见的地方。
 */
export function useTabStripScroll(
  scrollerRef: React.RefObject<HTMLElement | null>,
  activeTabId: string | null,
): void {
  React.useEffect(() => {
    const el = scrollerRef.current;
    if (!el) return;
    const onWheel = (e: WheelEvent) => {
      if (Math.abs(e.deltaY) <= Math.abs(e.deltaX)) return;
      if (el.scrollWidth <= el.clientWidth) return;
      el.scrollLeft += e.deltaY;
      e.preventDefault();
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, [scrollerRef]);

  React.useEffect(() => {
    if (!activeTabId) return;
    const tab = scrollerRef.current?.querySelector<HTMLElement>(
      `[data-tab-id="${CSS.escape(activeTabId)}"]`,
    );
    tab?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [scrollerRef, activeTabId]);
}
