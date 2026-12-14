import * as React from "react";
import { ChevronDown, ChevronRight } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";

export type PluginErrorCode =
  | "needs_config"
  | "needs_login"
  | "oauth_denied"
  | "oauth_timeout"
  | "missing_runtime"
  | "device_offline"
  | "no_online_device"
  | "device_needs_upgrade"
  | "connect_failed"
  | "crash_loop"
  | "manifest_invalid"
  | "path_traversal"
  | "checksum_mismatch"
  | "duplicate_key"
  | "bind_expired"
  | "bind_too_many_attempts"
  | "catalog_fetch_failed"
  | "unknown";

const KNOWN_CODES = new Set<string>([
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
  "path_traversal",
  "checksum_mismatch",
  "duplicate_key",
  "bind_expired",
  "bind_too_many_attempts",
  "catalog_fetch_failed",
]);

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

export type PluginErrorSubject = "plugin" | "app";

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
  const items = input.missingConfig?.filter(Boolean) ?? [];
  const command = input.missingCommand?.trim();
  const isApp = subject === "app";

  let summary: string;
  switch (resolved.code) {
    case "needs_config":
      summary =
        items.length > 0
          ? t("plugins.error.needsConfigNamed", { items: items.join(", ") })
          : t("plugins.error.needsConfig");
      break;
    case "needs_login":
      summary = t("plugins.error.needsLogin");
      break;
    case "oauth_denied":
      summary = t("plugins.error.oauthDenied");
      break;
    case "oauth_timeout":
      summary = t("plugins.error.oauthTimeout");
      break;
    case "missing_runtime":
      summary = command
        ? t("plugins.error.missingRuntimeNamed", { command })
        : t("plugins.error.missingRuntime");
      break;
    case "device_offline":
      summary = t("plugins.error.deviceOffline");
      break;
    case "no_online_device":
      summary = t("plugins.error.noOnlineDevice");
      break;
    case "device_needs_upgrade":
      summary = isApp
        ? t("apps.error.deviceNeedsUpgrade")
        : t("plugins.error.deviceNeedsUpgrade");
      break;
    case "connect_failed":
      summary = t("plugins.error.connectFailed");
      break;
    case "crash_loop":
      summary = isApp
        ? t("apps.error.crashLoop")
        : t("plugins.error.crashLoop");
      break;
    case "manifest_invalid":
      summary = isApp
        ? t("apps.error.manifestInvalid")
        : t("plugins.error.manifestInvalid");
      break;
    case "path_traversal":
      summary = isApp
        ? t("apps.error.pathTraversal")
        : t("plugins.error.pathTraversal");
      break;
    case "checksum_mismatch":
      summary = t("plugins.error.checksumMismatch");
      break;
    case "duplicate_key":
      summary = isApp
        ? t("apps.error.duplicateKey")
        : t("plugins.error.duplicateKey");
      break;
    case "bind_expired":
      summary = t("plugins.error.bindExpired");
      break;
    case "bind_too_many_attempts":
      summary = t("plugins.error.bindTooManyAttempts");
      break;
    case "catalog_fetch_failed":
      summary = t("plugins.error.catalogFetchFailed");
      break;
    default:
      summary = t("plugins.error.unknown");
      break;
  }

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
            className="inline-flex cursor-pointer items-center gap-0.5 rounded text-2xs text-muted-foreground transition-colors hover:text-foreground focus-visible:focus-outline"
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
