// 提交意见的摆法：默认页签行右端按钮 + 浮层；窄屏（< 640px）固定在页底。
import * as React from "react";

const NARROW_QUERY = "(max-width: 639px)";

function getMediaQuery(): MediaQueryList | null {
  if (
    typeof window === "undefined" ||
    typeof window.matchMedia !== "function"
  ) {
    return null;
  }
  return window.matchMedia(NARROW_QUERY);
}

export function useSubmitVariant(): "bottom" | "popover" {
  return React.useSyncExternalStore(
    (cb) => {
      const mq = getMediaQuery();
      if (!mq || typeof mq.addEventListener !== "function") return () => {};
      mq.addEventListener("change", cb);
      return () => mq.removeEventListener("change", cb);
    },
    () => (getMediaQuery()?.matches ? "bottom" : "popover"),
    () => "popover",
  );
}
