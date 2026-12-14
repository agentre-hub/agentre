import { describe, expect, it } from "vitest";

import { pluginSettingsPath, pluginsPath } from "../app-routing";
import {
  decodePluginPageResultJson,
  localizePluginPageError,
  parsePluginErrorReason,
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
