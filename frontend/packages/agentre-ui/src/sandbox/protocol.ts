/**
 * 隔离框与宿主之间的 JSON-RPC 2.0 协议校验与消息构造。
 *
 * 消息命名遵循 MCP Apps (2026-01-26)：
 * - 帧 → 宿主：`ui/initialize`、`ui/notifications/size-changed`、`ui/message`、
 *   `ui/open-link`、`tools/call`、`agentre/error`、`agentre/ready`、`panel/release-focus`；
 * - 宿主 → 帧：`ui/notifications/host-context-changed`、`ui/notifications/tool-input`、
 *   `ui/notifications/tool-result`、`panel/visibility` 与 JSON-RPC 应答。
 *
 * 程序应用（跨源 iframe）用其中的 `host-context-changed` 与两条 `panel/*`，格式相同。
 */

import type { SandboxColorScheme } from "./theme";

export const MCP_APPS_PROTOCOL_VERSION = "2026-01-26";
export const MAX_SANDBOX_MESSAGE_LENGTH = 8000;
export const MAX_SANDBOX_URL_LENGTH = 2048;
export const MAX_SANDBOX_ERROR_LENGTH = 2000;
export const MAX_SANDBOX_TOOL_NAME_LENGTH = 256;
export const MAX_SANDBOX_TOOL_ARGS_BYTES = 64 * 1024;
export const MIN_SANDBOX_FRAME_HEIGHT = 40;
export const MAX_SANDBOX_FRAME_HEIGHT = 12000;

/** 界面插件发消息与接收状态的方法名：外层中继与内层桥接要认得，其余见 `surfaces/protocol`。 */
export const SURFACE_SEND_METHOD = "surface/send";
export const SURFACE_STATE_METHOD = "surface/state";

const PANEL_RELEASE_FOCUS_METHOD = "panel/release-focus";

export type SandboxRpcId = string | number;

export type SandboxErrorPhase = "init" | "runtime";

export type McpUiDisplayMode = "inline" | "fullscreen" | "pip";

export interface SandboxToolCallRequest {
  name: string;
  arguments: Record<string, unknown>;
}

export interface SandboxToolCallResult {
  content?: unknown;
  structuredContent?: unknown;
  _meta?: Record<string, unknown>;
  isError?: boolean;
}

export interface SandboxErrorEvent {
  message: string;
  phase: SandboxErrorPhase;
}

export type ParsedFrameMessage =
  | { kind: "initialize"; id?: SandboxRpcId }
  | { kind: "initialized" }
  | { kind: "ready" }
  | { kind: "size-changed"; height?: number; width?: number }
  | { kind: "message"; id?: SandboxRpcId; text: string }
  | { kind: "open-link"; id?: SandboxRpcId; url: string }
  | {
      kind: "request-display-mode";
      id?: SandboxRpcId;
      mode: McpUiDisplayMode;
    }
  | { kind: "ping"; id?: SandboxRpcId }
  | {
      kind: "tools-call";
      id?: SandboxRpcId;
      name: string;
      arguments: Record<string, unknown>;
    }
  | { kind: "error"; message: string; phase: SandboxErrorPhase }
  | { kind: "release-focus" }
  | { kind: "unknown-method"; method: string; id?: SandboxRpcId }
  | { kind: "rejected"; method?: string; id?: SandboxRpcId; reason: string };

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isRpcId(value: unknown): value is SandboxRpcId {
  return (
    (typeof value === "string" && value.length > 0 && value.length <= 128) ||
    (typeof value === "number" && Number.isFinite(value))
  );
}

/** 仅允许 http 与 https 的绝对链接，防止 javascript: / data: / file: 注入。 */
export function parseAllowedLinkUrl(raw: unknown): string | null {
  if (typeof raw !== "string") return null;
  const trimmed = raw.trim();
  if (!trimmed || trimmed.length > MAX_SANDBOX_URL_LENGTH) return null;
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
      return null;
    }
    return parsed.href;
  } catch {
    return null;
  }
}

function extractMessageText(params: Record<string, unknown>): string | null {
  const content = params.content;
  if (isRecord(content) && content.type === "text") {
    return typeof content.text === "string" ? content.text : null;
  }
  if (Array.isArray(content)) {
    const parts: string[] = [];
    for (const item of content) {
      if (
        isRecord(item) &&
        item.type === "text" &&
        typeof item.text === "string"
      ) {
        parts.push(item.text);
      }
    }
    return parts.length > 0 ? parts.join("\n") : null;
  }
  return null;
}

/**
 * 没有 allow-same-origin 的隔离框，源是不透明的：收到的消息上写作字符串 "null"。它也没有能写
 * 进 targetOrigin 的值，发给它只能用 "*"——窗口是我们自己的 iframe，页面跳到别处仍是不透明源。
 */
export const OPAQUE_ORIGIN = "null";

/**
 * 校验 `MessageEvent.source` 严格等于当前框自身的 `contentWindow`；给了 origin 时还要求消息
 * 正是从这个源发来的——框里的页面可能已经跳到别的站点。
 */
export function isAllowedMessageSource(
  event: Pick<MessageEvent, "source"> & { origin?: string },
  frameWindow: Window | null | undefined,
  origin?: string,
): boolean {
  return (
    Boolean(frameWindow) &&
    event.source === frameWindow &&
    (origin === undefined || event.origin === origin)
  );
}

export function parseFrameMessage(data: unknown): ParsedFrameMessage | null {
  if (!isRecord(data) || data.jsonrpc !== "2.0") return null;
  if (typeof data.method !== "string") return null;

  const id = isRpcId(data.id) ? data.id : undefined;
  const method = data.method;
  const params = isRecord(data.params) ? data.params : {};

  switch (method) {
    case "ui/initialize":
      return { kind: "initialize", id };

    case "ui/notifications/initialized":
      return { kind: "initialized" };

    case "agentre/ready":
      return { kind: "ready" };

    case "ui/notifications/size-changed": {
      const hasHeight = params.height !== undefined;
      const hasWidth = params.width !== undefined;
      if (!hasHeight && !hasWidth) {
        return { kind: "rejected", method, id, reason: "invalid_size" };
      }

      let clampedHeight: number | undefined;
      if (hasHeight) {
        if (
          typeof params.height !== "number" ||
          !Number.isFinite(params.height) ||
          params.height < 0
        ) {
          return { kind: "rejected", method, id, reason: "invalid_height" };
        }
        clampedHeight = Math.min(
          MAX_SANDBOX_FRAME_HEIGHT,
          Math.max(MIN_SANDBOX_FRAME_HEIGHT, Math.ceil(params.height)),
        );
      }

      let clampedWidth: number | undefined;
      if (hasWidth) {
        if (
          typeof params.width !== "number" ||
          !Number.isFinite(params.width) ||
          params.width < 0
        ) {
          return { kind: "rejected", method, id, reason: "invalid_width" };
        }
        clampedWidth = Math.ceil(params.width);
      }

      return {
        kind: "size-changed",
        ...(clampedHeight !== undefined ? { height: clampedHeight } : {}),
        ...(clampedWidth !== undefined ? { width: clampedWidth } : {}),
      };
    }

    case "ui/request-display-mode": {
      const mode = params.mode;
      if (mode !== "inline" && mode !== "fullscreen" && mode !== "pip") {
        return { kind: "rejected", method, id, reason: "invalid_display_mode" };
      }
      return { kind: "request-display-mode", id, mode };
    }

    case "ping":
      return { kind: "ping", id };

    case "ui/message": {
      const text = extractMessageText(params);
      if (text === null) {
        return { kind: "rejected", method, id, reason: "invalid_content" };
      }
      if (text.trim().length === 0) {
        return { kind: "rejected", method, id, reason: "empty_message" };
      }
      if (text.length > MAX_SANDBOX_MESSAGE_LENGTH) {
        return { kind: "rejected", method, id, reason: "message_too_long" };
      }
      return { kind: "message", id, text };
    }

    case "ui/open-link": {
      const url = parseAllowedLinkUrl(params.url);
      if (!url) {
        return { kind: "rejected", method, id, reason: "invalid_url" };
      }
      return { kind: "open-link", id, url };
    }

    case "tools/call": {
      const rawName = typeof params.name === "string" ? params.name.trim() : "";
      if (!rawName || rawName.length > MAX_SANDBOX_TOOL_NAME_LENGTH) {
        return { kind: "rejected", method, id, reason: "invalid_tool_name" };
      }
      let args: Record<string, unknown> = {};
      if (params.arguments !== undefined) {
        if (!isRecord(params.arguments)) {
          return { kind: "rejected", method, id, reason: "invalid_tool_args" };
        }
        try {
          if (
            JSON.stringify(params.arguments).length >
            MAX_SANDBOX_TOOL_ARGS_BYTES
          ) {
            return {
              kind: "rejected",
              method,
              id,
              reason: "tool_args_too_large",
            };
          }
        } catch {
          return { kind: "rejected", method, id, reason: "invalid_tool_args" };
        }
        args = params.arguments;
      }
      return { kind: "tools-call", id, name: rawName, arguments: args };
    }

    case "agentre/error": {
      const rawMessage =
        typeof params.message === "string" ? params.message.trim() : "";
      const message = (rawMessage || "Script error").slice(
        0,
        MAX_SANDBOX_ERROR_LENGTH,
      );
      const phase: SandboxErrorPhase =
        params.phase === "runtime" ? "runtime" : "init";
      return { kind: "error", message, phase };
    }

    case PANEL_RELEASE_FOCUS_METHOD:
      return { kind: "release-focus" };

    default:
      return { kind: "unknown-method", method, id };
  }
}

export interface HostContextChangedOptions {
  theme: SandboxColorScheme;
  /** 界面语言（BCP 47）。 */
  locale?: string;
  variables: Record<string, string>;
  /** 供纯网页应用同步 13 个 Agentre 令牌的 CSS 声明串，作为规格允许的扩展字段下发。 */
  agentreCss?: string;
}

export function buildHostContextChangedNotification({
  theme,
  locale,
  variables,
  agentreCss,
}: HostContextChangedOptions) {
  return {
    jsonrpc: "2.0" as const,
    method: "ui/notifications/host-context-changed" as const,
    params: {
      theme,
      ...(locale !== undefined ? { locale } : {}),
      styles: { variables },
      ...(agentreCss !== undefined ? { agentreCss } : {}),
    },
  };
}

/** 告诉应用它此刻看不看得见；看不见时页面仍在运行。 */
export function buildPanelVisibilityNotification(visible: boolean) {
  return {
    jsonrpc: "2.0" as const,
    method: "panel/visibility" as const,
    params: { visible },
  };
}

export function buildResourceTeardownRequest(id: SandboxRpcId) {
  return {
    jsonrpc: "2.0" as const,
    id,
    method: "ui/resource-teardown" as const,
    params: {},
  };
}

export function buildToolInputNotification(args: Record<string, unknown>) {
  return {
    jsonrpc: "2.0" as const,
    method: "ui/notifications/tool-input" as const,
    params: {
      arguments: args,
    },
  };
}

export function buildToolResultNotification(result: SandboxToolCallResult) {
  return {
    jsonrpc: "2.0" as const,
    method: "ui/notifications/tool-result" as const,
    params: result,
  };
}

export function buildJsonRpcResult(id: SandboxRpcId, result: unknown) {
  return {
    jsonrpc: "2.0" as const,
    id,
    result,
  };
}

export function buildJsonRpcError(
  id: SandboxRpcId,
  code: number,
  message: string,
  data?: unknown,
) {
  return {
    jsonrpc: "2.0" as const,
    id,
    error: { code, message, ...(data !== undefined ? { data } : {}) },
  };
}
