// 审阅容器窄宽判定（< 768px）：优先按容器宽度（ResizeObserver），未测量时回退媒体查询。
// 因为审阅详情也会嵌在对话侧边，所以按容器宽度而非视口宽度决定抽屉文件树 / 统一视图 / 页底提交栏。
import * as React from "react";

export const REVIEW_NARROW_BREAKPOINT = 768;

const NARROW_QUERY_767 = "(max-width: 767px)";
const NARROW_QUERY_639 = "(max-width: 639px)";

/** 由 ReviewDetailPage 测得的容器窄宽态；缺省为 null（退回组件自测或媒体查询）。 */
export const ReviewNarrowContext = React.createContext<boolean | null>(null);

function queryMediaNarrow(): boolean {
  if (
    typeof window === "undefined" ||
    typeof window.matchMedia !== "function"
  ) {
    return false;
  }
  return Boolean(
    window.matchMedia(NARROW_QUERY_767)?.matches ||
    window.matchMedia(NARROW_QUERY_639)?.matches,
  );
}

function useMediaNarrow(): boolean {
  return React.useSyncExternalStore(
    (cb) => {
      if (
        typeof window === "undefined" ||
        typeof window.matchMedia !== "function"
      ) {
        return () => {};
      }
      const mq767 = window.matchMedia(NARROW_QUERY_767);
      const mq639 = window.matchMedia(NARROW_QUERY_639);
      mq767?.addEventListener?.("change", cb);
      mq639?.addEventListener?.("change", cb);
      return () => {
        mq767?.removeEventListener?.("change", cb);
        mq639?.removeEventListener?.("change", cb);
      };
    },
    queryMediaNarrow,
    () => false,
  );
}

/** 监听容器宽度是否小于 768px；使用回调 ref 确保异步加载后挂载的容器也能立即被观察。 */
export function useContainerNarrow(): [
  boolean,
  (el: HTMLElement | null) => void,
] {
  const mediaNarrow = useMediaNarrow();
  const [el, setEl] = React.useState<HTMLElement | null>(null);
  const [measured, setMeasured] = React.useState<boolean | null>(null);

  React.useEffect(() => {
    if (!el || typeof ResizeObserver === "undefined") {
      setMeasured(null);
      return;
    }
    const update = (width: number) => {
      if (width > 0) setMeasured(width < REVIEW_NARROW_BREAKPOINT);
    };
    update(el.getBoundingClientRect().width);
    const ro = new ResizeObserver((entries) => {
      const w = entries[0]?.contentRect.width;
      if (typeof w === "number" && w > 0) update(w);
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, [el]);

  return [measured ?? mediaNarrow, setEl];
}

export function useSubmitVariant(): "bottom" | "popover" {
  const ctxNarrow = React.useContext(ReviewNarrowContext);
  const mediaNarrow = useMediaNarrow();
  const narrow = ctxNarrow ?? mediaNarrow;
  return narrow ? "bottom" : "popover";
}
