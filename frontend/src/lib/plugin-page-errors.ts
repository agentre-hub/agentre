/**
 * 桌面端插件领域错误的唯一原因码映射表、本地化与回包 JSON 解码。
 *
 * 后端 Wails 桥对插件领域错误统一加 `agentre-plugin:<reasonCode> ...` 前缀，
 * 设备状态与市场来源上的 `reasonCode` / `errorCode` 也使用同一套后端原因码
 * （定义于 `internal/service/plugin_svc/errors.go` 与 `internal/pkg/pluginrpc/errors.go`）。
 *
 * 桌面端只维护一份后端原因码到共享包 `PluginErrorCode` 的一对一映射表；
 * 所有用户可见文案统一来自 `@agentre-hub/agentre-ui` 的 `formatPluginErrorText` /
 * `PluginErrorText`，桌面端不再保留第二份文案副本。
 */

import {
  AGENTRE_UI_NAMESPACE,
  formatPluginErrorText,
  resolvePluginError,
  type PluginClaimConflictView,
  type PluginErrorCode,
} from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";

const PLUGIN_ERROR_PREFIX = "agentre-plugin:";

export type KnownPluginErrorCode = Exclude<PluginErrorCode, "unknown">;

/**
 * 后端全部稳定插件/应用原因码到共享 `PluginErrorCode` 的唯一映射表
 * （穷举覆盖 plugin_svc 与 pluginrpc 常量，永不落到 `"unknown"`）。
 */
export const PLUGIN_REASON_MAP: Readonly<Record<string, KnownPluginErrorCode>> =
  {
    // internal/service/plugin_svc/errors.go
    plugin_key_exists: "duplicate_key",
    plugin_update_confirm_required: "update_confirm_required",
    plugin_claim_conflict: "claim_conflict",
    official_source_protected: "official_source_protected",
    device_placement_required: "device_placement_required",
    plugin_page_call_mismatch: "page_call_mismatch",
    plugin_starting: "plugin_starting",
    plugin_stopped: "plugin_stopped",
    plugin_needs_config: "needs_config",
    plugin_needs_login: "needs_login",
    plugin_missing_runtime: "missing_runtime",
    plugin_device_offline: "device_offline",
    plugin_download_failed: "download_failed",
    plugin_failed: "plugin_failed",
    catalog_fetch_failed: "catalog_fetch_failed",
    catalog_invalid_source: "catalog_invalid_source",
    checksum_mismatch: "checksum_mismatch",
    app_install_unsupported: "app_install_unsupported",
    plugin_source_dir_not_found: "source_dir_not_found",
    plugin_source_manifest_missing: "source_manifest_missing",
    plugin_source_invalid: "source_invalid",
    account_server_unreachable: "account_server_unreachable",
    account_version_mismatch: "account_version_mismatch",
    account_changed: "account_changed",
    plugin_account_refused: "account_refused",
    plugin_source_refused: "source_refused",
    plugin_source_unavailable: "source_unavailable",
    plugin_source_too_large: "source_too_large",
    plugin_preview_stale: "preview_stale",
    plugin_storage_full: "storage_full",

    // internal/pkg/pluginrpc/errors.go
    invalid_params: "invalid_params",
    unknown_enum: "invalid_params",
    secret_too_large: "secret_too_large",
    secret_not_declared: "secret_not_declared",
    secret_in_config: "secret_in_config",
    payload_too_large: "payload_too_large",
    html_too_large: "html_too_large",
    executor_only: "executor_only",
    plugin_not_found: "plugin_not_found",
    plugin_unavailable: "plugin_unavailable",
    plugin_disabled: "plugin_disabled",
    plugin_tool_not_found: "tool_not_found",
    plugin_oauth_failed: "oauth_denied",
    plugin_bind_invalid: "bind_invalid",
    plugin_bind_expired: "bind_expired",
    plugin_wrong_device: "wrong_device",
    plugin_agent_not_granted: "agent_not_granted",
    plugin_tool_off: "tool_off",
    app_not_found: "app_not_found",
    app_not_running: "app_not_running",
    app_already_exists: "app_already_exists",
    app_invalid_manifest: "manifest_invalid",
    app_start_failed: "app_start_failed",
    app_missing_config: "needs_config",
    app_missing_runtime: "missing_runtime",
  };

/** 带有共享包 `PluginErrorCode` 的桌面端插件端口错误，供 `PluginErrorText` 统一展示。 */
export class DesktopPluginPortError extends Error {
  readonly code: PluginErrorCode;
  readonly reason?: string;
  readonly conflicts?: PluginClaimConflictView[];
  readonly localOverride?: boolean;

  constructor(
    code: PluginErrorCode,
    message?: string,
    options?: ErrorOptions & {
      reason?: string;
      conflicts?: PluginClaimConflictView[];
      localOverride?: boolean;
    },
  ) {
    super(message ?? code, options);
    this.name = "DesktopPluginPortError";
    this.code = code;
    this.reason = options?.reason;
    this.conflicts = options?.conflicts;
    this.localOverride = options?.localOverride;
  }
}

function rawErrorMessage(error: unknown): string {
  if (error instanceof Error) return error.message;
  if (typeof error === "string") return error;
  return "";
}

/** 从 Wails 返回的插件错误中提取稳定原因码；不含前缀时返回空串。 */
export function parsePluginErrorReason(error: unknown): string {
  const msg = rawErrorMessage(error);
  const idx = msg.indexOf(PLUGIN_ERROR_PREFIX);
  if (idx < 0) return "";
  const rest = msg.slice(idx + PLUGIN_ERROR_PREFIX.length).trimStart();
  const spaceIdx = rest.search(/\s/);
  return spaceIdx < 0 ? rest : rest.slice(0, spaceIdx);
}

/** 剥离内部的 `agentre-plugin:<reasonCode>` 桥接前缀，仅保留可供展开查看的诊断原文。 */
export function stripPluginErrorPrefix(message: string): string {
  const idx = message.indexOf(PLUGIN_ERROR_PREFIX);
  if (idx < 0) return message.trim();
  const rest = message.slice(idx + PLUGIN_ERROR_PREFIX.length).trimStart();
  const spaceIdx = rest.search(/\s/);
  if (spaceIdx < 0) return "";
  return rest.slice(spaceIdx + 1).trim();
}

/**
 * 把后端原因码（及可选诊断原文）映射成共享包 `PluginErrorText` 识别的 `PluginErrorCode`。
 * 所有已知后端原因码都不会落到 `"unknown"`。
 */
export function mapPluginReasonToErrorCode(
  reason: string | null | undefined,
  raw?: string | null,
): PluginErrorCode {
  const normalized = (reason ?? "").trim().toLowerCase();
  const detail = (raw ?? "").trim().toLowerCase();

  if (normalized) {
    // 对少数后端复用原因码结合诊断原文做更精确细分，仍只产出已知 PluginErrorCode。
    if (normalized === "plugin_oauth_failed") {
      if (detail.includes("timeout") || detail.includes("expired")) {
        return "oauth_timeout";
      }
      if (detail.includes("denied") || detail.includes("cancel")) {
        return "oauth_denied";
      }
      return PLUGIN_REASON_MAP[normalized];
    }
    if (normalized === "plugin_bind_invalid") {
      if (detail.includes("too many") || detail.includes("attempts")) {
        return "bind_too_many_attempts";
      }
      return PLUGIN_REASON_MAP[normalized];
    }
    if (normalized === "plugin_failed") {
      if (
        detail.includes("crash") ||
        detail.includes("4 times") ||
        detail.includes("gave up")
      ) {
        return "crash_loop";
      }
      return PLUGIN_REASON_MAP[normalized];
    }
    if (normalized === "app_invalid_manifest") {
      if (
        detail.includes("path traversal") ||
        detail.includes("outside plugin") ||
        detail.includes("symlink")
      ) {
        return "path_traversal";
      }
      return PLUGIN_REASON_MAP[normalized];
    }

    const mapped = PLUGIN_REASON_MAP[normalized];
    if (mapped) return mapped;

    // 已是共享包原生 PluginErrorCode 时直接保留。
    const direct = resolvePluginError({ code: normalized }).code;
    if (direct !== "unknown") return direct;
  }

  return resolvePluginError({ raw }).code;
}

function formatSharedPluginError(code: PluginErrorCode): string {
  return formatPluginErrorText(
    code,
    i18n.getFixedT(null, AGENTRE_UI_NAMESPACE),
  );
}

function parseClaimConflictPayload(raw: string): {
  conflicts?: PluginClaimConflictView[];
  localOverride?: boolean;
} {
  try {
    const parsed = JSON.parse(raw) as {
      conflicts?: Array<{
        syncId?: string;
        name?: string;
        claims?: Array<{ placement?: string; name?: string }>;
      }>;
      localOverride?: boolean;
    };
    const conflicts: PluginClaimConflictView[] = [];
    for (const item of parsed.conflicts ?? []) {
      if (!item?.syncId || !item?.name) continue;
      conflicts.push({
        syncId: item.syncId,
        name: item.name,
        claims: (item.claims ?? [])
          .filter((c): c is { placement: string; name: string } =>
            Boolean(c?.placement && c?.name),
          )
          .map((c) => ({ placement: c.placement, name: c.name })),
      });
    }
    return {
      conflicts: conflicts.length > 0 ? conflicts : undefined,
      localOverride: parsed.localOverride === true ? true : undefined,
    };
  } catch {
    return {};
  }
}

/** 把任意 Wails 插件调用错误统一折成 `DesktopPluginPortError`。 */
export function toDesktopPluginPortError(
  error: unknown,
): DesktopPluginPortError {
  if (error instanceof DesktopPluginPortError) return error;

  const rawMsg = rawErrorMessage(error);
  const reason = parsePluginErrorReason(error);
  const cleanedRaw = stripPluginErrorPrefix(rawMsg);
  const code = mapPluginReasonToErrorCode(reason, cleanedRaw || rawMsg);
  const conflictExtra =
    reason === "plugin_claim_conflict" && cleanedRaw
      ? parseClaimConflictPayload(cleanedRaw)
      : {};
  const message =
    (reason === "plugin_claim_conflict"
      ? formatSharedPluginError(code)
      : cleanedRaw) ||
    (reason ? formatSharedPluginError(code) : rawMsg) ||
    code;

  return new DesktopPluginPortError(code, message, {
    cause: error,
    reason: reason || undefined,
    conflicts: conflictExtra.conflicts,
    localOverride: conflictExtra.localOverride,
  });
}

/** 把插件页面调用失败折成本地化事实与下一步，绝不透出对端原始错误串或内部 ID。 */
export function localizePluginPageError(error: unknown): string {
  const reason = parsePluginErrorReason(error);
  const code: PluginErrorCode = reason
    ? mapPluginReasonToErrorCode(
        reason,
        stripPluginErrorPrefix(rawErrorMessage(error)),
      )
    : "plugin_failed";
  return formatSharedPluginError(code);
}

/**
 * 解码 `CallPluginPage` 回包的 `resultJson`：
 * Wails 运行时将 Go `json.RawMessage` 直接解成 JS 值；若上层或测试传入 UTF-8 字节
 * 数组、`Uint8Array` 或 JSON 字符串，也一并安全还原。
 */
export function decodePluginPageResultJson(raw: unknown): unknown {
  if (raw === undefined || raw === null) return undefined;

  if (ArrayBuffer.isView(raw)) {
    if (raw.byteLength === 0) return undefined;
    const text = new TextDecoder()
      .decode(new Uint8Array(raw.buffer, raw.byteOffset, raw.byteLength))
      .trim();
    if (!text) return undefined;
    try {
      return JSON.parse(text) as unknown;
    } catch {
      return text;
    }
  }

  if (
    Array.isArray(raw) &&
    raw.length > 0 &&
    raw.every(
      (b) => typeof b === "number" && Number.isInteger(b) && b >= 0 && b <= 255,
    )
  ) {
    const text = new TextDecoder().decode(new Uint8Array(raw)).trim();
    if (!text) return undefined;
    try {
      return JSON.parse(text) as unknown;
    } catch {
      return text;
    }
  }

  if (typeof raw === "string") {
    const trimmed = raw.trim();
    if (!trimmed) return undefined;
    try {
      return JSON.parse(trimmed) as unknown;
    } catch {
      return raw;
    }
  }

  return raw;
}
