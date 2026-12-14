/**
 * 插件页面调用与插件写操作的错误本地化，以及回包 JSON 解码。
 *
 * 后端 Wails 桥对插件领域错误统一加 `agentre-plugin:<reasonCode> ...` 前缀。
 * 界面只按稳定 reasonCode 映射成本地化事实与下一步操作，绝不把对端原始错误串、
 * 内部同步标识或地址直接暴露给用户。
 */

import i18n from "@/i18n";

const PLUGIN_ERROR_PREFIX = "agentre-plugin:";

const REASON_TO_I18N_KEY: Readonly<Record<string, string>> = {
  plugin_device_offline: "chatPanel.pluginPage.errors.offline",
  plugin_not_found: "chatPanel.pluginPage.errors.notFound",
  plugin_unavailable: "chatPanel.pluginPage.errors.unavailable",
  plugin_disabled: "chatPanel.pluginPage.errors.disabled",
  plugin_tool_not_found: "chatPanel.pluginPage.errors.toolNotFound",
  plugin_wrong_device: "chatPanel.pluginPage.errors.wrongDevice",
  plugin_agent_not_granted: "chatPanel.pluginPage.errors.notGranted",
  plugin_tool_off: "chatPanel.pluginPage.errors.toolOff",
  plugin_page_call_mismatch: "chatPanel.pluginPage.errors.mismatch",
  plugin_needs_config: "chatPanel.pluginPage.errors.needsConfig",
  plugin_needs_login: "chatPanel.pluginPage.errors.needsLogin",
  plugin_oauth_failed: "chatPanel.pluginPage.errors.needsLogin",
  plugin_missing_runtime: "chatPanel.pluginPage.errors.missingRuntime",
};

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

/** 把插件页面调用失败折成本地化事实与下一步，绝不透出对端原始错误串或内部 ID。 */
export function localizePluginPageError(error: unknown): string {
  const reason = parsePluginErrorReason(error);
  const key =
    REASON_TO_I18N_KEY[reason] ?? "chatPanel.pluginPage.errors.failed";
  return i18n.t(key);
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
