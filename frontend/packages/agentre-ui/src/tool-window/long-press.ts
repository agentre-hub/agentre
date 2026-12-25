import * as React from "react";

/** 指针移动超过它才算开始拖，免得点一下手抖就成了拖动。 */
export const DRAG_THRESHOLD = 4;

/** 手指按住这么久弹出菜单，与系统长按相当。 */
const LONG_PRESS_MS = 500;

/** 手指按住不动就触发；移开、松手都取消。鼠标有右键，不参与。 */
export function useLongPress(onLongPress: () => void) {
  const cancelRef = React.useRef<(() => void) | null>(null);
  const firedRef = React.useRef(false);
  React.useEffect(() => () => cancelRef.current?.(), []);

  const start = (down: React.PointerEvent) => {
    cancelRef.current?.();
    firedRef.current = false;
    if (down.pointerType === "mouse") return;
    const { clientX, clientY } = down;
    const onMove = (ev: PointerEvent) => {
      if (
        Math.hypot(ev.clientX - clientX, ev.clientY - clientY) >= DRAG_THRESHOLD
      ) {
        cancel();
      }
    };
    const cancel = () => {
      clearTimeout(timer);
      document.removeEventListener("pointermove", onMove);
      document.removeEventListener("pointerup", cancel);
      document.removeEventListener("pointercancel", cancel);
      cancelRef.current = null;
    };
    const timer = setTimeout(() => {
      cancel();
      firedRef.current = true;
      onLongPress();
    }, LONG_PRESS_MS);
    document.addEventListener("pointermove", onMove);
    document.addEventListener("pointerup", cancel);
    document.addEventListener("pointercancel", cancel);
    cancelRef.current = cancel;
  };
  const consumeClick = () => {
    const fired = firedRef.current;
    firedRef.current = false;
    return fired;
  };
  return { start, consumeClick };
}
