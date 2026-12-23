import type { SurfaceIdentity } from "./identity";
import type { SurfaceDraftsPort } from "./port";
import { MAX_SURFACE_VALUES_BYTES, type SurfaceValues } from "./protocol";

/** 合并连续草稿写入的防抖窗口（毫秒）。 */
export const SURFACE_DRAFT_DEBOUNCE_MS = 300;

interface PendingDraft {
  sessionId: number;
  identity: SurfaceIdentity;
  values: SurfaceValues | null;
}

function fitsDraftLimit(values: SurfaceValues): boolean {
  let serialized: string;
  try {
    serialized = JSON.stringify(values);
  } catch {
    return false;
  }
  if (serialized.length > MAX_SURFACE_VALUES_BYTES) return false;
  return (
    new TextEncoder().encode(serialized).length <= MAX_SURFACE_VALUES_BYTES
  );
}

export interface SurfaceDraftWriter {
  schedule(
    sessionId: number,
    identity: SurfaceIdentity,
    values: SurfaceValues,
  ): void;
  clear(sessionId: number, identity: SurfaceIdentity): void;
  flush(): void;
}

/**
 * 为单段界面插件内容防抖写草稿，并在回收、切换会话或页面关闭前立即落盘。
 * 存储异常与超限值均静默忽略，不打断界面交互。
 */
export function createSurfaceDraftWriter(
  port: SurfaceDraftsPort | undefined,
): SurfaceDraftWriter {
  let pending: PendingDraft | null = null;
  let timer: ReturnType<typeof setTimeout> | null = null;
  let listenersAttached = false;

  const clearTimer = () => {
    if (timer !== null) {
      clearTimeout(timer);
      timer = null;
    }
  };

  const writeNow = (
    sessionId: number,
    identity: SurfaceIdentity,
    values: SurfaceValues | null,
  ) => {
    if (!port) return;
    try {
      port.save(sessionId, identity, values);
    } catch {
      // 存储不可用或配额满时静默忽略。
    }
  };

  const onVisibilityChange = () => {
    if (document.visibilityState === "hidden") flush();
  };

  const detachListeners = () => {
    if (!listenersAttached) return;
    listenersAttached = false;
    window.removeEventListener("pagehide", flush);
    window.removeEventListener("beforeunload", flush);
    document.removeEventListener("visibilitychange", onVisibilityChange);
  };

  const attachListeners = () => {
    if (listenersAttached) return;
    listenersAttached = true;
    window.addEventListener("pagehide", flush);
    window.addEventListener("beforeunload", flush);
    document.addEventListener("visibilitychange", onVisibilityChange);
  };

  const flush = () => {
    clearTimer();
    const next = pending;
    pending = null;
    detachListeners();
    if (!next) return;
    writeNow(next.sessionId, next.identity, next.values);
  };

  return {
    schedule(sessionId, identity, values) {
      if (!port) return;
      if (!fitsDraftLimit(values)) return;
      pending = { sessionId, identity, values };
      attachListeners();
      clearTimer();
      timer = setTimeout(flush, SURFACE_DRAFT_DEBOUNCE_MS);
    },
    clear(sessionId, identity) {
      clearTimer();
      pending = null;
      detachListeners();
      writeNow(sessionId, identity, null);
    },
    flush,
  };
}
