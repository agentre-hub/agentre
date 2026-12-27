/**
 * 应用页与授权/分享写操作的唯一原因码映射表与错误本地化。
 *
 * 后端 Wails 桥对应用领域错误统一加 `agentre-app:<reasonCode> ...` 前缀，
 * `AppView.reasonCode` 也使用同一套后端原因码（定义于 `internal/service/app_svc/errors.go`
 * 与 `internal/pkg/pluginrpc/errors.go`）。
 *
 * 桌面端只维护一份后端原因码到共享包 `PluginErrorCode` 的一对一映射表；
 * 所有用户可见文案统一来自 `@agentre-hub/agentre-ui` 的 `formatPluginErrorText`
 * （`subject: "app"`），绝不把对端原始错误串、内部同步标识或地址暴露给用户。
 */

import {
  AGENTRE_UI_NAMESPACE,
  formatPluginErrorText,
  resolvePluginError,
  type PluginErrorCode,
} from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";

const APP_ERROR_PREFIX = "agentre-app:";

export type KnownAppErrorCode = Exclude<PluginErrorCode, "unknown">;

/**
 * 后端应用领域及经 pluginrpc 透传到应用的原因码到共享 `PluginErrorCode` 的唯一映射表
 * （永不落到 `"unknown"`）。
 */
export const APP_REASON_MAP: Readonly<Record<string, KnownAppErrorCode>> = {
  // internal/service/app_svc/errors.go
  app_not_found: "app_not_found",
  app_already_exists: "app_already_exists",
  app_not_running: "app_not_running",
  app_invalid_manifest: "manifest_invalid",
  needs_config: "needs_config",
  start_timeout: "app_start_timeout",
  crash_loop: "crash_loop",
  missing_runtime: "missing_runtime",
  app_failed: "app_failed",
  app_unsupported_kind: "app_unsupported_kind",
  app_device_offline: "device_offline",
  // 只有内嵌打开会返回它，应用面板自己换成「在浏览器中打开」，不走这里的文案。
  app_cannot_embed: "app_failed",
  web_app_too_large: "web_app_too_large",
  invalid_params: "invalid_params",
  share_not_logged_in: "share_not_logged_in",
  share_domain_not_configured: "share_domain_not_configured",
  share_not_found: "share_not_found",
  share_agent_ack_required: "share_agent_ack_required",
  share_not_allowed: "share_not_allowed",
  share_password_too_short: "share_password_too_short",
  share_password_too_long: "share_password_too_long",
  share_content_too_large: "share_content_too_large",
  share_content_required: "share_content_required",
  share_invalid_expiry: "share_invalid_expiry",
  share_failed: "share_failed",

  // internal/pkg/pluginrpc/errors.go（可经设备 RPC 传到应用路径的原因码）
  unknown_enum: "invalid_params",
  secret_too_large: "secret_too_large",
  secret_not_declared: "secret_not_declared",
  secret_in_config: "secret_in_config",
  payload_too_large: "payload_too_large",
  html_too_large: "html_too_large",
  executor_only: "executor_only",
  plugin_unavailable: "plugin_unavailable",
  app_start_failed: "app_start_failed",
  app_missing_config: "needs_config",
  app_missing_runtime: "missing_runtime",
};

function rawErrorMessage(error: unknown): string {
  if (error instanceof Error) return error.message;
  if (typeof error === "string") return error;
  return "";
}

/** 从 Wails 返回的应用错误中提取稳定原因码；不含前缀时返回空串。 */
export function parseAppErrorReason(error: unknown): string {
  const msg = rawErrorMessage(error);
  const idx = msg.indexOf(APP_ERROR_PREFIX);
  if (idx < 0) return "";
  const rest = msg.slice(idx + APP_ERROR_PREFIX.length).trimStart();
  const spaceIdx = rest.search(/\s/);
  return spaceIdx < 0 ? rest : rest.slice(0, spaceIdx);
}

/**
 * 把后端应用原因码映射为共享包 `PluginErrorText` 识别的 `PluginErrorCode`；
 * 未知或空原因码统一回退为 `"app_failed"`。
 */
export function mapAppReasonToErrorCode(
  reason: string | null | undefined,
): KnownAppErrorCode {
  const normalized = (reason ?? "").trim().toLowerCase();
  if (normalized) {
    const mapped = APP_REASON_MAP[normalized];
    if (mapped) return mapped;

    const direct = resolvePluginError({ code: normalized }).code;
    if (direct !== "unknown") return direct;
  }
  return "app_failed";
}

function formatSharedAppError(code: KnownAppErrorCode): string {
  return formatPluginErrorText(
    code,
    i18n.getFixedT(null, AGENTRE_UI_NAMESPACE),
    { subject: "app" },
  );
}

/** 把应用调用失败折成本地化事实与下一步，绝不透出对端原始错误串或内部标识。 */
export function localizeAppError(error: unknown): string {
  const code = mapAppReasonToErrorCode(parseAppErrorReason(error));
  return formatSharedAppError(code);
}

/**
 * 转为交给共享 AppsView / ShareDialog / AgentAccessDialog 消费的错误对象：
 * `code` 始终为共享 `PluginErrorCode`，`message` 始终是共享包本地化文本。
 */
export function toAppPortError(
  error: unknown,
): Error & { code: KnownAppErrorCode } {
  const code = mapAppReasonToErrorCode(parseAppErrorReason(error));
  const localized = formatSharedAppError(code);
  const out = new Error(localized, { cause: error }) as Error & {
    code: KnownAppErrorCode;
  };
  out.code = code;
  return out;
}
