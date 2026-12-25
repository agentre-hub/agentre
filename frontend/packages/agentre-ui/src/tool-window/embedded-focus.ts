/** 焦点在内嵌页面里时，隔这么久看一眼它还在不在。 */
const RECHECK_MS = 250;

const listeners = new Set<() => void>();
let recheck: ReturnType<typeof setTimeout> | undefined;

function check() {
  for (const listener of listeners) listener();
  recheck =
    document.activeElement instanceof HTMLIFrameElement
      ? setTimeout(check, RECHECK_MS)
      : undefined;
}

/** 事件到的时候 activeElement 常常还没变，过一拍再看。 */
function checkSoon() {
  clearTimeout(recheck);
  recheck = setTimeout(check, 0);
}

/**
 * 焦点可能进出了内嵌页面时通知，监听者自己看 document.activeElement。焦点从一个内嵌页面
 * 直接走到另一个时父页面一个事件都收不到，所以它在内嵌页面里期间定时看一眼。
 */
export function watchEmbeddedFocus(listener: () => void): () => void {
  if (listeners.size === 0) {
    document.addEventListener("focusin", checkSoon);
    window.addEventListener("blur", checkSoon);
    window.addEventListener("focus", checkSoon);
    checkSoon();
  }
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
    if (listeners.size > 0) return;
    document.removeEventListener("focusin", checkSoon);
    window.removeEventListener("blur", checkSoon);
    window.removeEventListener("focus", checkSoon);
    clearTimeout(recheck);
  };
}
