import fs from "node:fs";
import path from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import {
  AGENTRE_UI_NAMESPACE,
  formatPluginErrorText,
  resolvePluginError,
  type PluginErrorCode,
} from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";
import {
  APP_REASON_MAP,
  localizeAppError,
  mapAppReasonToErrorCode,
  parseAppErrorReason,
  toAppPortError,
} from "../app-page-errors";

function extractGoReasonConstMap(relativePath: string): Map<string, string> {
  const repoRoot = path.resolve(process.cwd(), "..");
  const content = fs.readFileSync(path.join(repoRoot, relativePath), "utf8");
  const out = new Map<string, string>();
  for (const match of content.matchAll(/\b(Reason\w+)\s*=\s*"([^"]+)"/g)) {
    out.set(match[1], match[2]);
  }
  return out;
}

function extractAppSvcReasons(): string[] {
  const repoRoot = path.resolve(process.cwd(), "..");
  const rpcMap = extractGoReasonConstMap("internal/pkg/pluginrpc/errors.go");
  const content = fs.readFileSync(
    path.join(repoRoot, "internal/service/app_svc/errors.go"),
    "utf8",
  );
  const reasons: string[] = [];
  for (const match of content.matchAll(
    /\bReason\w+\s*=\s*(?:"([^"]+)"|pluginrpc\.(Reason\w+))/g,
  )) {
    if (match[1]) {
      reasons.push(match[1]);
    } else if (match[2]) {
      const resolved = rpcMap.get(match[2]);
      if (!resolved) {
        throw new Error(`Unresolved pluginrpc constant: ${match[2]}`);
      }
      reasons.push(resolved);
    }
  }
  return Array.from(new Set(reasons)).sort();
}

const EXPECTED_APP_REASON_CODES: Record<
  string,
  Exclude<PluginErrorCode, "unknown">
> = {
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

  // internal/pkg/pluginrpc/errors.go (reasons that can reach apps over RPC)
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

afterEach(async () => {
  await i18n.changeLanguage("zh-CN");
});

describe("app-page-errors", () => {
  it("Given a Wails app error with prefix, When parsed, Then it extracts the stable reason code", () => {
    expect(
      parseAppErrorReason(
        new Error("agentre-app:app_device_offline target device is offline"),
      ),
    ).toBe("app_device_offline");
    expect(
      parseAppErrorReason(
        "wrapped: agentre-app:share_not_logged_in login required",
      ),
    ).toBe("share_not_logged_in");
    expect(parseAppErrorReason(new Error("plain failure"))).toBe("");
  });

  it("Given every app_svc and app-reachable pluginrpc reason code, When mapped and localized, Then APP_REASON_MAP matches the exact expected table and formats via shared agentre-ui copy", async () => {
    const appSvcReasons = extractAppSvcReasons();
    expect(appSvcReasons.length).toBeGreaterThanOrEqual(20);
    for (const reason of appSvcReasons) {
      expect(EXPECTED_APP_REASON_CODES).toHaveProperty(reason);
    }
    expect(APP_REASON_MAP).toEqual(EXPECTED_APP_REASON_CODES);

    for (const lang of ["zh-CN", "en"] as const) {
      await i18n.changeLanguage(lang);
      const sharedT = i18n.getFixedT(null, AGENTRE_UI_NAMESPACE);

      for (const [reason, expectedCode] of Object.entries(
        EXPECTED_APP_REASON_CODES,
      )) {
        expect(mapAppReasonToErrorCode(reason), `reason ${reason}`).toBe(
          expectedCode,
        );
        expect(resolvePluginError({ code: expectedCode }).code).toBe(
          expectedCode,
        );

        const expectedText = formatPluginErrorText(expectedCode, sharedT, {
          subject: "app",
        });
        expect(expectedText.length).toBeGreaterThan(0);

        const rawErr = new Error(
          `agentre-app:${reason} raw daemon error 192.168.1.99:9000 secret-id`,
        );
        const localized = localizeAppError(rawErr);
        expect(localized, `${lang}:${reason}`).toBe(expectedText);
        expect(localized).not.toContain("agentre-app:");
        expect(localized).not.toContain("192.168.1.99");
        expect(localized).not.toContain("secret-id");

        const portErr = toAppPortError(rawErr);
        expect(portErr.code, `${lang}:${reason}`).toBe(expectedCode);
        expect(portErr.message, `${lang}:${reason}`).toBe(expectedText);
      }
    }
  });

  it("Given an unknown or unprefixed error, When mapped or wrapped, Then it falls back to app_failed with code always set", () => {
    const sharedT = i18n.getFixedT(null, AGENTRE_UI_NAMESPACE);
    const expectedFallback = formatPluginErrorText("app_failed", sharedT, {
      subject: "app",
    });

    expect(mapAppReasonToErrorCode("")).toBe("app_failed");
    expect(mapAppReasonToErrorCode("unrecognized_reason")).toBe("app_failed");

    const unprefixed = toAppPortError(new Error("dial tcp 10.0.0.1 refused"));
    expect(unprefixed.code).toBe("app_failed");
    expect(unprefixed.message).toBe(expectedFallback);
    expect(unprefixed.message).not.toContain("10.0.0.1");

    const unknownPrefixed = toAppPortError(
      new Error("agentre-app:totally_new_reason raw detail"),
    );
    expect(unknownPrefixed.code).toBe("app_failed");
    expect(unknownPrefixed.message).toBe(expectedFallback);
  });
});
