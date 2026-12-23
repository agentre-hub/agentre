import * as React from "react";
import { ChevronDown, ChevronRight } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { TOUCH_HIT_AREA, useTouch } from "../ui/touch";
import type { PluginClaimConflictView } from "./types";

export const PLUGIN_ERROR_CODES = [
  "needs_config",
  "needs_login",
  "oauth_denied",
  "oauth_timeout",
  "missing_runtime",
  "device_offline",
  "no_online_device",
  "device_needs_upgrade",
  "connect_failed",
  "crash_loop",
  "manifest_invalid",
  "source_dir_not_found",
  "source_manifest_missing",
  "source_invalid",
  "account_server_unreachable",
  "account_version_mismatch",
  "account_changed",
  "account_refused",
  "source_refused",
  "source_unavailable",
  "source_too_large",
  "preview_stale",
  "storage_full",
  "path_traversal",
  "checksum_mismatch",
  "duplicate_key",
  "bind_expired",
  "bind_too_many_attempts",
  "bind_invalid",
  "catalog_fetch_failed",
  "catalog_invalid_source",
  "update_confirm_required",
  "claim_conflict",
  "official_source_protected",
  "device_placement_required",
  "plugin_starting",
  "plugin_stopped",
  "plugin_disabled",
  "plugin_not_found",
  "plugin_unavailable",
  "wrong_device",
  "tool_not_found",
  "tool_off",
  "agent_not_granted",
  "page_call_mismatch",
  "download_failed",
  "invalid_params",
  "secret_too_large",
  "secret_not_declared",
  "secret_in_config",
  "payload_too_large",
  "html_too_large",
  "executor_only",
  "plugin_failed",
  "app_not_found",
  "app_not_running",
  "app_already_exists",
  "app_start_timeout",
  "app_start_failed",
  "app_failed",
  "app_unsupported_kind",
  "app_install_unsupported",
  "web_app_too_large",
  "share_not_logged_in",
  "share_domain_not_configured",
  "share_not_found",
  "share_agent_ack_required",
  "share_password_too_short",
  "share_password_too_long",
  "share_content_too_large",
  "share_content_required",
  "share_invalid_expiry",
  "share_failed",
  "unknown",
] as const;

export type PluginErrorCode = (typeof PLUGIN_ERROR_CODES)[number];

const KNOWN_CODES = new Set<string>(
  PLUGIN_ERROR_CODES.filter((code) => code !== "unknown"),
);

export interface ResolvePluginErrorInput {
  code?: string | null;
  raw?: string | null;
  missingConfig?: string[];
  missingCommand?: string;
}

export interface ResolvedPluginError {
  code: PluginErrorCode;
  raw?: string;
}

/**
 * 将后端或外部返回的英文/结构化错误归类为稳定的原因码，
 * 让界面始终先用自己的话说明原因与下一步，再按需展开原文。
 */
export function resolvePluginError(
  input: ResolvePluginErrorInput,
): ResolvedPluginError {
  const raw = input.raw?.trim() || undefined;
  const normalizedCode = input.code?.trim().toLowerCase();
  if (normalizedCode && KNOWN_CODES.has(normalizedCode)) {
    return { code: normalizedCode as PluginErrorCode, raw };
  }

  const text = (raw ?? normalizedCode ?? "").toLowerCase();
  if (!text) return { code: "unknown", raw };

  if (
    text.includes("duplicate") &&
    (text.includes("key") || text.includes("already exists"))
  ) {
    return { code: "duplicate_key", raw };
  }
  if (
    text.includes("path traversal") ||
    text.includes("outside plugin") ||
    text.includes("symlink")
  ) {
    return { code: "path_traversal", raw };
  }
  if (text.includes("sha256") || text.includes("checksum")) {
    return { code: "checksum_mismatch", raw };
  }
  if (text.includes("manifest") || text.includes("plugin.json")) {
    return { code: "manifest_invalid", raw };
  }
  if (
    text.includes("enoent") ||
    text.includes("executable file not found") ||
    text.includes("command not found")
  ) {
    return { code: "missing_runtime", raw };
  }
  if (text.includes("oauth") && text.includes("timeout")) {
    return { code: "oauth_timeout", raw };
  }
  if (
    text.includes("oauth") &&
    (text.includes("denied") || text.includes("cancel"))
  ) {
    return { code: "oauth_denied", raw };
  }
  if (text.includes("unauthorized") || text.includes("401")) {
    return { code: "needs_login", raw };
  }
  if (text.includes("no online device")) {
    return { code: "no_online_device", raw };
  }
  if (text.includes("offline")) {
    return { code: "device_offline", raw };
  }
  if (text.includes("upgrade")) {
    return { code: "device_needs_upgrade", raw };
  }
  if (text.includes("crash") || text.includes("4 times")) {
    return { code: "crash_loop", raw };
  }
  if (
    text.includes("econnrefused") ||
    text.includes("connection refused") ||
    text.includes("timed out") ||
    text.includes("timeout") ||
    text.includes("dial tcp") ||
    text.includes("fetch failed")
  ) {
    return { code: "connect_failed", raw };
  }
  if (text.includes("expired") && text.includes("bind")) {
    return { code: "bind_expired", raw };
  }
  return { code: "unknown", raw };
}

/** 从抛出的未知错误对象里提取展示用的原因码与原文（不暴露敏感字段）。 */
export function extractErrorInfo(error: unknown): ResolvePluginErrorInput {
  if (!error) return {};
  if (typeof error === "string") return { raw: error };
  if (error instanceof Error) {
    const withCode = error as Error & { code?: unknown };
    return {
      code: typeof withCode.code === "string" ? withCode.code : undefined,
      raw: error.message,
    };
  }
  if (typeof error === "object") {
    const obj = error as Record<string, unknown>;
    return {
      code: typeof obj.code === "string" ? obj.code : undefined,
      raw: typeof obj.message === "string" ? obj.message : undefined,
    };
  }
  return {};
}

/** 从抛出的冲突错误中提取占用者清单（桌面端与控制台共用约定）。 */
export function extractClaimConflicts(error: unknown): {
  conflicts: PluginClaimConflictView[];
  localOverride?: boolean;
} | null {
  if (!error || typeof error !== "object") return null;
  const obj = error as Record<string, unknown>;
  if (!Array.isArray(obj.conflicts) || obj.conflicts.length === 0) return null;
  const conflicts: PluginClaimConflictView[] = [];
  for (const item of obj.conflicts) {
    if (!item || typeof item !== "object") continue;
    const rec = item as Record<string, unknown>;
    if (typeof rec.syncId !== "string" || typeof rec.name !== "string")
      continue;
    const claims = Array.isArray(rec.claims)
      ? rec.claims
          .filter(
            (c): c is { placement: string; name: string } =>
              Boolean(c) &&
              typeof c === "object" &&
              typeof (c as Record<string, unknown>).placement === "string" &&
              typeof (c as Record<string, unknown>).name === "string",
          )
          .map((c) => ({ placement: c.placement, name: c.name }))
      : [];
    conflicts.push({ syncId: rec.syncId, name: rec.name, claims });
  }
  if (conflicts.length === 0) return null;
  return {
    conflicts,
    localOverride: obj.localOverride === true ? true : undefined,
  };
}

export type PluginErrorSubject = "plugin" | "app";

export type PluginErrorTranslate = (
  key: string,
  options?: Record<string, unknown>,
) => string;

export interface FormatPluginErrorOptions {
  /** 错误主语：应用视图传 `"app"` 以避免出现「插件」措辞。 */
  subject?: PluginErrorSubject;
  missingConfig?: string[];
  missingCommand?: string;
}

/**
 * 将稳定的 `PluginErrorCode` 转为带事实与下一步指引的本地化文案。
 * `t` 应绑定到 `AGENTRE_UI_NAMESPACE`（React 内用 `useUiTranslation().t`，
 * 非 React 宿主代码用 `i18n.getFixedT(null, AGENTRE_UI_NAMESPACE)`），
 * 供 `PluginErrorText`、toast 与会话内插件页面共用同一份文案表。
 */
export function formatPluginErrorText(
  code: PluginErrorCode | string | null | undefined,
  t: PluginErrorTranslate,
  options?: FormatPluginErrorOptions,
): string {
  const normalized = code?.trim().toLowerCase() ?? "";
  const resolvedCode: PluginErrorCode = KNOWN_CODES.has(normalized)
    ? (normalized as PluginErrorCode)
    : "unknown";
  const items = options?.missingConfig?.filter(Boolean) ?? [];
  const command = options?.missingCommand?.trim();
  const isApp = options?.subject === "app";

  switch (resolvedCode) {
    case "needs_config":
      return items.length > 0
        ? t("plugins.error.needsConfigNamed", { items: items.join(", ") })
        : t("plugins.error.needsConfig");
    case "needs_login":
      return t("plugins.error.needsLogin");
    case "oauth_denied":
      return t("plugins.error.oauthDenied");
    case "oauth_timeout":
      return t("plugins.error.oauthTimeout");
    case "missing_runtime":
      return command
        ? t("plugins.error.missingRuntimeNamed", { command })
        : t("plugins.error.missingRuntime");
    case "device_offline":
      return t("plugins.error.deviceOffline");
    case "no_online_device":
      return t("plugins.error.noOnlineDevice");
    case "device_needs_upgrade":
      return isApp
        ? t("apps.error.deviceNeedsUpgrade")
        : t("plugins.error.deviceNeedsUpgrade");
    case "connect_failed":
      return t("plugins.error.connectFailed");
    case "crash_loop":
      return isApp ? t("apps.error.crashLoop") : t("plugins.error.crashLoop");
    case "manifest_invalid":
      return isApp
        ? t("apps.error.manifestInvalid")
        : t("plugins.error.manifestInvalid");
    case "source_dir_not_found":
      return t("plugins.error.sourceDirNotFound");
    case "source_manifest_missing":
      return isApp
        ? t("apps.error.manifestInvalid")
        : t("plugins.error.sourceManifestMissing");
    case "source_invalid":
      return t("plugins.error.sourceInvalid");
    case "account_server_unreachable":
      return t("plugins.error.accountServerUnreachable");
    case "account_version_mismatch":
      return t("plugins.error.accountVersionMismatch");
    case "account_changed":
      return t("plugins.error.accountChanged");
    case "account_refused":
      return t("plugins.error.accountRefused");
    case "source_refused":
      return t("plugins.error.sourceRefused");
    case "source_unavailable":
      return t("plugins.error.sourceUnavailable");
    case "source_too_large":
      return t("plugins.error.sourceTooLarge");
    case "preview_stale":
      return t("plugins.error.previewStale");
    case "storage_full":
      return t("plugins.error.storageFull");
    case "path_traversal":
      return isApp
        ? t("apps.error.pathTraversal")
        : t("plugins.error.pathTraversal");
    case "checksum_mismatch":
      return t("plugins.error.checksumMismatch");
    case "duplicate_key":
      return isApp
        ? t("apps.error.duplicateKey")
        : t("plugins.error.duplicateKey");
    case "bind_expired":
      return t("plugins.error.bindExpired");
    case "bind_too_many_attempts":
      return t("plugins.error.bindTooManyAttempts");
    case "bind_invalid":
      return t("plugins.error.bindInvalid");
    case "catalog_fetch_failed":
      return t("plugins.error.catalogFetchFailed");
    case "catalog_invalid_source":
      return t("plugins.error.catalogInvalidSource");
    case "update_confirm_required":
      return t("plugins.error.updateConfirmRequired");
    case "claim_conflict":
      return isApp ? t("apps.error.failed") : t("plugins.error.claimConflict");
    case "official_source_protected":
      return t("plugins.error.officialSourceProtected");
    case "device_placement_required":
      return isApp
        ? t("apps.error.devicePlacementRequired")
        : t("plugins.error.devicePlacementRequired");
    case "plugin_starting":
      return isApp ? t("apps.error.starting") : t("plugins.error.starting");
    case "plugin_stopped":
      return isApp ? t("apps.error.notRunning") : t("plugins.error.stopped");
    case "plugin_disabled":
      return isApp ? t("apps.error.disabled") : t("plugins.error.disabled");
    case "plugin_not_found":
      return isApp ? t("apps.error.notFound") : t("plugins.error.notFound");
    case "plugin_unavailable":
      return isApp
        ? t("apps.error.unavailable")
        : t("plugins.error.unavailable");
    case "wrong_device":
      return isApp
        ? t("apps.error.wrongDevice")
        : t("plugins.error.wrongDevice");
    case "tool_not_found":
      return isApp
        ? t("apps.error.toolNotFound")
        : t("plugins.error.toolNotFound");
    case "tool_off":
      return isApp ? t("apps.error.toolOff") : t("plugins.error.toolOff");
    case "agent_not_granted":
      return isApp
        ? t("apps.error.agentNotGranted")
        : t("plugins.error.agentNotGranted");
    case "page_call_mismatch":
      return isApp
        ? t("apps.error.pageCallMismatch")
        : t("plugins.error.pageCallMismatch");
    case "download_failed":
      return isApp
        ? t("apps.error.downloadFailed")
        : t("plugins.error.downloadFailed");
    case "invalid_params":
      return t("plugins.error.invalidParams");
    case "secret_too_large":
      return t("plugins.error.secretTooLarge");
    case "secret_not_declared":
      return isApp
        ? t("apps.error.secretNotDeclared")
        : t("plugins.error.secretNotDeclared");
    case "secret_in_config":
      return t("plugins.error.secretInConfig");
    case "payload_too_large":
      return t("plugins.error.payloadTooLarge");
    case "html_too_large":
      return isApp
        ? t("apps.error.htmlTooLarge")
        : t("plugins.error.htmlTooLarge");
    case "executor_only":
      return t("plugins.error.executorOnly");
    case "plugin_failed":
      return isApp ? t("apps.error.failed") : t("plugins.error.failed");
    case "app_not_found":
      return t("apps.error.notFound");
    case "app_not_running":
      return t("apps.error.notRunning");
    case "app_already_exists":
      return t("apps.error.duplicateKey");
    case "app_start_timeout":
      return t("apps.error.startTimeout");
    case "app_start_failed":
      return t("apps.error.startFailed");
    case "app_failed":
      return t("apps.error.failed");
    case "app_unsupported_kind":
      return t("apps.error.unsupportedKind");
    case "app_install_unsupported":
      return t("apps.error.installUnsupported");
    case "web_app_too_large":
      return t("apps.error.webAppTooLarge");
    case "share_not_logged_in":
      return t("apps.error.shareNotLoggedIn");
    case "share_domain_not_configured":
      return t("apps.error.shareDomainNotConfigured");
    case "share_not_found":
      return t("apps.error.shareNotFound");
    case "share_agent_ack_required":
      return t("apps.error.shareAgentAckRequired");
    case "share_password_too_short":
      return t("apps.error.sharePasswordTooShort");
    case "share_password_too_long":
      return t("apps.error.sharePasswordTooLong");
    case "share_content_too_large":
      return t("apps.error.shareContentTooLarge");
    case "share_content_required":
      return t("apps.error.shareContentRequired");
    case "share_invalid_expiry":
      return t("apps.error.shareInvalidExpiry");
    case "share_failed":
      return t("apps.error.shareFailed");
    case "unknown":
      return t("plugins.error.unknown");
  }
}

export interface PluginErrorTextProps {
  code?: string | null;
  raw?: string | null;
  missingConfig?: string[];
  missingCommand?: string;
  /** 错误主语：应用视图传 `"app"` 以避免出现「插件」措辞。 */
  subject?: PluginErrorSubject;
  className?: string;
  inline?: boolean;
}

function useFormattedPluginError(
  input: ResolvePluginErrorInput,
  subject: PluginErrorSubject = "plugin",
): {
  summary: string;
  raw?: string;
} {
  const { t } = useUiTranslation();
  const resolved = resolvePluginError(input);
  const summary = formatPluginErrorText(resolved.code, t, {
    subject,
    missingConfig: input.missingConfig,
    missingCommand: input.missingCommand,
  });

  return {
    summary,
    raw: resolved.raw && resolved.raw !== summary ? resolved.raw : undefined,
  };
}

export function PluginErrorText({
  code,
  raw,
  missingConfig,
  missingCommand,
  subject = "plugin",
  className,
  inline = false,
}: PluginErrorTextProps) {
  const { t } = useUiTranslation();
  const [expanded, setExpanded] = React.useState(false);
  const touch = useTouch();
  const formatted = useFormattedPluginError(
    {
      code,
      raw,
      missingConfig,
      missingCommand,
    },
    subject,
  );

  return (
    <div
      className={cn(
        inline ? "inline-flex flex-col gap-1" : "flex flex-col gap-1",
        className,
      )}
    >
      <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
        <span className="text-xs leading-relaxed">{formatted.summary}</span>
        {formatted.raw ? (
          <button
            type="button"
            aria-expanded={expanded}
            onClick={() => setExpanded((v) => !v)}
            className={cn(
              "inline-flex cursor-pointer items-center gap-0.5 rounded text-2xs text-muted-foreground transition-colors hover:text-foreground focus-visible:focus-outline",
              touch && TOUCH_HIT_AREA,
            )}
          >
            {expanded ? (
              <ChevronDown className="size-3" aria-hidden="true" />
            ) : (
              <ChevronRight className="size-3" aria-hidden="true" />
            )}
            {expanded ? t("plugins.error.hideRaw") : t("plugins.error.showRaw")}
          </button>
        ) : null}
      </div>
      {expanded && formatted.raw ? (
        <pre className="select-text overflow-x-auto whitespace-pre-wrap break-all rounded-md bg-field-fill px-2.5 py-2 font-mono text-2xs text-muted-foreground">
          {formatted.raw}
        </pre>
      ) : null}
    </div>
  );
}

/** 列表读取失败时的「原因」与原文：认不出原因就不给，免得用「操作失败」去说一次读取。 */
export function usePluginLoadFailure(
  input: ResolvePluginErrorInput | null,
  subject: PluginErrorSubject = "plugin",
): { reason?: string; detail?: string } {
  const formatted = useFormattedPluginError(input ?? {}, subject);
  if (!input) return {};
  const { code } = resolvePluginError(input);
  const known = code !== "unknown";
  return {
    reason: known ? formatted.summary : undefined,
    detail: formatted.raw,
  };
}
