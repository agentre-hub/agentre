import * as React from "react";

// useNarrowTabIds: 哪些 tab 被压窄到胶囊收起（外壳宽 < 88px，与 Tab 的 @max-[88px] 同一条线）。
// 那一档胶囊让位给方块角标，溢出按钮的计数要把它们算作「看不清」。
// 用 ResizeObserver 观察每个带 data-tab-id 的外壳（外壳没有内边距，contentRect 就是
// 容器查询看到的宽度）；环境没有 ResizeObserver（测试）时恒为空集，宿主改走 TabStrip
// 的 narrowTabIds 注入。
const PILL_MIN_WIDTH = 88;

export function useNarrowTabIds(
  scrollerRef: React.RefObject<HTMLElement | null>,
  tabIds: readonly string[],
): ReadonlySet<string> {
  const [narrow, setNarrow] = React.useState<ReadonlySet<string>>(
    () => new Set(),
  );
  const key = tabIds.join("\u0000");

  React.useEffect(() => {
    const live = new Set(tabIds);
    // 关掉的 tab 不再回报，先把它们从集合里剔掉。
    setNarrow((prev) => {
      const next = new Set([...prev].filter((id) => live.has(id)));
      return next.size === prev.size ? prev : next;
    });
    const root = scrollerRef.current;
    if (!root || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver((entries) => {
      setNarrow((prev) => {
        const next = new Set([...prev].filter((id) => live.has(id)));
        for (const e of entries) {
          const id = (e.target as HTMLElement).dataset.tabId;
          if (!id) continue;
          if (e.contentRect.width < PILL_MIN_WIDTH) next.add(id);
          else next.delete(id);
        }
        if (next.size === prev.size && [...next].every((id) => prev.has(id))) {
          return prev;
        }
        return next;
      });
    });
    root
      .querySelectorAll<HTMLElement>("[data-tab-id]")
      .forEach((el) => observer.observe(el));
    return () => observer.disconnect();
    // key 代表 tabIds 的内容；tabIds 引用每次渲染都新，不能直接当依赖。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [scrollerRef, key]);

  return narrow;
}
