/**
 * 桌面端插件调用的错误：后端经 Wails 抛出的错误带 `agentre-plugin:<code> <说明>` 前缀，结束事件的
 * `reason` 用同一套码（`plugingate.CallCode` 与 `send_in_progress`）；归类与文案归共享包。
 */

import {
  AGENTRE_UI_NAMESPACE,
  SurfaceCallSendError,
  createSurfaceCallErrors,
  type SurfaceCallEnd,
  type SurfaceCallErrorKind,
} from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";

import { parsePluginErrorReason } from "./plugin-page-errors";

export const surfaceCallErrors = createSurfaceCallErrors((key) =>
  i18n.getFixedT(null, AGENTRE_UI_NAMESPACE)(key),
);

/** 把 Wails 抛出的错误折成页面收到的非正常结束。 */
export function toSurfaceCallEndFromError(
  error: unknown,
  fallback: SurfaceCallErrorKind = "plugin_error",
): Extract<SurfaceCallEnd, { ok: false }> {
  return surfaceCallErrors.end(parsePluginErrorReason(error) ?? fallback);
}

/** 把 `SendPluginCall` 抛出的错误折成页面认识的发送失败。 */
export function toSurfaceCallSendError(error: unknown): SurfaceCallSendError {
  if (error instanceof SurfaceCallSendError) return error;
  return surfaceCallErrors.sendError(parsePluginErrorReason(error), {
    cause: error,
  });
}
