import * as React from "react";

/**
 * 整屏界面开着时，页面其余部分不能被 Tab、点按或读屏到达，常驻层除外——内容在那里。
 * 模态弹窗做不到后半句：它把自己以外的一切都挡住。之后才弹出来的浮层（挂在 body 上）
 * 不受影响。
 */
export function useIsolatedScreen(screen: HTMLElement | null): void {
  React.useLayoutEffect(() => {
    if (screen === null) return;
    const kept = [
      screen,
      ...document.querySelectorAll("[data-keep-alive-layer]"),
    ];
    const blocked = new Set<Element>();
    const observer = new MutationObserver((records) => {
      for (const { target } of records) isolate(target as Element);
    });
    const isolate = (parent: Element) => {
      for (const child of parent.children) {
        if (kept.includes(child) || child.hasAttribute("inert")) continue;
        if (kept.some((el) => child.contains(el))) {
          observer.observe(child, { childList: true });
          isolate(child);
        } else {
          child.setAttribute("inert", "");
          blocked.add(child);
        }
      }
    };
    isolate(document.body);
    return () => {
      observer.disconnect();
      for (const el of blocked) el.removeAttribute("inert");
    };
  }, [screen]);
}
