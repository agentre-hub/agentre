/** 「整个账号」与模型资料多久重新取一次。 */
export const USAGE_POLL_MS = 60_000;

/**
 * 给要问服务器的数据来源用的通知节奏：页面看得见时每分钟一次，再加上 `subscribe` 送来的变化。
 * 藏起来时一次也不通知；回来时，期间有过变化或已满一分钟的立刻补一次。交回取消。
 */
export function whileVisible(
  notify: () => void,
  subscribe?: (changed: () => void) => () => void,
): () => void {
  let timer: ReturnType<typeof setTimeout> | undefined;
  let due = Date.now() + USAGE_POLL_MS;
  let missed = false;
  const hidden = () => document.visibilityState === "hidden";

  const tick = () => {
    due = Date.now() + USAGE_POLL_MS;
    missed = false;
    schedule();
    notify();
  };
  const schedule = () => {
    clearTimeout(timer);
    timer = setTimeout(tick, Math.max(0, due - Date.now()));
  };
  const onVisibilityChange = () => {
    if (hidden()) clearTimeout(timer);
    else if (missed) tick();
    else schedule();
  };

  const unsubscribe = subscribe?.(() => {
    if (hidden()) missed = true;
    else notify();
  });
  document.addEventListener("visibilitychange", onVisibilityChange);
  if (!hidden()) schedule();
  return () => {
    clearTimeout(timer);
    document.removeEventListener("visibilitychange", onVisibilityChange);
    unsubscribe?.();
  };
}
