import fs from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";
import {
  AGENTRE_UI_NAMESPACE,
  formatPluginErrorText,
  resolvePluginError,
  type PluginErrorCode,
} from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";

import { pluginSettingsPath, pluginsPath } from "../app-routing";
import {
  DesktopPluginPortError,
  PLUGIN_REASON_MAP,
  decodePluginPageResultJson,
  localizePluginPageError,
  mapPluginReasonToErrorCode,
  parsePluginErrorReason,
  toDesktopPluginPortError,
} from "../plugin-page-errors";

describe("plugin-page-errors", () => {
  it("Given agentre-plugin prefixed errors, When parsing and localizing, Then it maps to localized copy without leaking raw peer strings or internal ids", () => {
    const cases: Array<[string, string]> = [
      [
        "agentre-plugin:plugin_device_offline dial tcp 10.0.0.42:7456 refused",
        "plugin_device_offline",
      ],
      [
        "agentre-plugin:plugin_not_found plugin plg-secret-id missing",
        "plugin_not_found",
      ],
      [
        "agentre-plugin:plugin_unavailable peer sha256:abcdef down",
        "plugin_unavailable",
      ],
      ["agentre-plugin:plugin_disabled plg-1 disabled", "plugin_disabled"],
      [
        "agentre-plugin:plugin_tool_not_found tool missing",
        "plugin_tool_not_found",
      ],
      [
        "agentre-plugin:plugin_wrong_device device sha256:deadbeef",
        "plugin_wrong_device",
      ],
      [
        "agentre-plugin:plugin_agent_not_granted agent ag-1",
        "plugin_agent_not_granted",
      ],
      ["agentre-plugin:plugin_tool_off tool off", "plugin_tool_off"],
      [
        "agentre-plugin:plugin_page_call_mismatch call-99",
        "plugin_page_call_mismatch",
      ],
      ["agentre-plugin:plugin_needs_config TOKEN", "plugin_needs_config"],
      ["agentre-plugin:plugin_needs_login oauth", "plugin_needs_login"],
      ["agentre-plugin:plugin_oauth_failed denied", "plugin_oauth_failed"],
      [
        "agentre-plugin:plugin_missing_runtime missing node",
        "plugin_missing_runtime",
      ],
    ];

    for (const [raw, expectedReason] of cases) {
      expect(parsePluginErrorReason(new Error(raw))).toBe(expectedReason);
      const localized = localizePluginPageError(new Error(raw));
      expect(localized.length).toBeGreaterThan(0);
      expect(localized).not.toContain("agentre-plugin:");
      expect(localized).not.toContain("10.0.0.42");
      expect(localized).not.toContain("sha256:");
      expect(localized).not.toContain("plg-secret-id");
      expect(localized).not.toContain("call-99");
    }
  });

  it("Given an unknown raw error string, When localized, Then it returns a generic localized message without leaking raw details", () => {
    const localized = localizePluginPageError(
      new Error("rpc error: peer sha256:12345 internal stack"),
    );
    expect(localized.length).toBeGreaterThan(0);
    expect(localized).not.toContain("sha256:12345");
    expect(localized).not.toContain("rpc error");
  });

  it("Given JSON objects, UTF-8 byte arrays, Uint8Arrays, or raw strings, When decoded, Then decodePluginPageResultJson returns parsed values", () => {
    expect(decodePluginPageResultJson(undefined)).toBeUndefined();
    expect(decodePluginPageResultJson({ ok: true })).toEqual({ ok: true });
    expect(decodePluginPageResultJson('{"rows":[1,2]}')).toEqual({
      rows: [1, 2],
    });
    const encoded = Array.from(
      new TextEncoder().encode('{"content":[{"type":"text","text":"hi"}]}'),
    );
    expect(decodePluginPageResultJson(encoded)).toEqual({
      content: [{ type: "text", text: "hi" }],
    });
    expect(decodePluginPageResultJson(new Uint8Array(encoded))).toEqual({
      content: [{ type: "text", text: "hi" }],
    });
    expect(decodePluginPageResultJson("plain text")).toBe("plain text");
  });
});

describe("pluginSettingsPath", () => {
  it("Given a plugin syncId, When building settings path, Then it produces /plugins/<encoded-syncId>", () => {
    expect(pluginsPath).toBe("/plugins");
    expect(pluginSettingsPath("plg-linear")).toBe("/plugins/plg-linear");
    expect(pluginSettingsPath("a/b")).toBe("/plugins/a%2Fb");
    expect(pluginSettingsPath("")).toBe("/plugins");
  });
});

function extractGoReasonConstants(relativePath: string): string[] {
  const repoRoot = path.resolve(process.cwd(), "..");
  const content = fs.readFileSync(path.join(repoRoot, relativePath), "utf8");
  const matches = content.matchAll(/\bReason\w+\s*=\s*"([^"]+)"/g);
  return Array.from(matches, (m) => m[1]);
}

const EXPECTED_GO_REASON_CODES: Record<
  string,
  Exclude<PluginErrorCode, "unknown">
> = {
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

describe("exhaustive backend reason code mapping", () => {
  it("Given every Go Reason* constant in plugin_svc and pluginrpc, When mapped for desktop UI, Then each maps to its exact expected shared PluginErrorCode", () => {
    const svcReasons = extractGoReasonConstants(
      "internal/service/plugin_svc/errors.go",
    );
    const rpcReasons = extractGoReasonConstants(
      "internal/pkg/pluginrpc/errors.go",
    );
    const allReasons = Array.from(
      new Set([...svcReasons, ...rpcReasons]),
    ).sort();

    expect(svcReasons.length).toBeGreaterThanOrEqual(15);
    expect(rpcReasons.length).toBeGreaterThanOrEqual(20);
    expect(Object.keys(EXPECTED_GO_REASON_CODES).sort()).toEqual(allReasons);
    expect(PLUGIN_REASON_MAP).toEqual(EXPECTED_GO_REASON_CODES);

    const sharedT = i18n.getFixedT(null, AGENTRE_UI_NAMESPACE);

    for (const reason of allReasons) {
      const expectedCode = EXPECTED_GO_REASON_CODES[reason];
      const code = mapPluginReasonToErrorCode(reason);
      expect(code, `reason ${reason}`).toBe(expectedCode);
      expect(code).not.toBe("unknown");
      expect(resolvePluginError({ code }).code).toBe(code);

      const wrapped = toDesktopPluginPortError(
        new Error(`agentre-plugin:${reason} raw diagnostic detail`),
      );
      expect(wrapped).toBeInstanceOf(DesktopPluginPortError);
      expect(wrapped.code).toBe(expectedCode);
      expect(wrapped.message).not.toContain("agentre-plugin:");

      const localized = localizePluginPageError(
        new Error(`agentre-plugin:${reason} internal sha256:deadbeef`),
      );
      expect(localized).toBe(formatPluginErrorText(expectedCode, sharedT));
      expect(localized.length).toBeGreaterThan(0);
      expect(localized).not.toContain("agentre-plugin:");
      expect(localized).not.toContain("sha256:deadbeef");
    }
  });

  it("Given context-sensitive Go reasons, When raw details indicate timeout/denied/too-many/crash/traversal, Then mapping refines to the exact PluginErrorCode", () => {
    expect(
      mapPluginReasonToErrorCode("plugin_oauth_failed", "oauth timeout"),
    ).toBe("oauth_timeout");
    expect(
      mapPluginReasonToErrorCode("plugin_oauth_failed", "access denied"),
    ).toBe("oauth_denied");
    expect(
      mapPluginReasonToErrorCode(
        "plugin_bind_invalid",
        "too many failed attempts",
      ),
    ).toBe("bind_too_many_attempts");
    expect(
      mapPluginReasonToErrorCode("plugin_failed", "crashed 4 times in 10m"),
    ).toBe("crash_loop");
    expect(
      mapPluginReasonToErrorCode(
        "app_invalid_manifest",
        "symlink points outside plugin root",
      ),
    ).toBe("path_traversal");
  });
});
