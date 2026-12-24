/**
 * 界面插件页面与宿主之间的协议（版本 1），沿用隔离框的 JSON-RPC 2.0 消息格式。
 *
 * 页面 → 宿主
 * - 总是允许：`surface/ready`、`surface/unrecognized`、`surface/asset`，以及与插件自带
 *   页面相同的 `ui/notifications/size-changed`、`agentre/error`、`ping`；
 * - 须在清单声明对应动作：`surface/send`（message）、`ui/open-link`（open-link）、
 *   `surface/call-open`（call）、`ui/request-display-mode`（expand）、
 *   `surface/draft`（draft）、`surface/text`（text）。
 *
 * 宿主 → 页面
 * - `surface/ready` 的应答带完整状态与上次未发送的值；
 * - `surface/state` 只带变化了的顶层字段；
 * - `surface/call-message` 与 `surface/call-end`。
 *
 * 请求被拒时 `error.data.reason` 是 `SurfaceRefusal` 之一，供页面判断。
 */

import {
  buildJsonRpcError,
  MAX_SANDBOX_MESSAGE_LENGTH,
  MAX_SANDBOX_TOOL_NAME_LENGTH,
  parseFrameMessage,
  SURFACE_SEND_METHOD,
  SURFACE_STATE_METHOD,
  type ParsedFrameMessage,
  type SandboxRpcId,
} from "../sandbox/protocol";
import type { SandboxColorScheme } from "../sandbox/theme";

export const SURFACE_PROTOCOL_VERSION = 1;

/** 插件清单可声明的动作，名称与清单一致。 */
export const SURFACE_ACTIONS = [
  "message",
  "open-link",
  "call",
  "expand",
  "draft",
  "text",
  "remote-images",
] as const;
export type SurfaceAction = (typeof SURFACE_ACTIONS)[number];

export const MAX_SURFACE_MESSAGE_LENGTH = MAX_SANDBOX_MESSAGE_LENGTH;
/** 随消息发出的值与未发送的值，各自的上限。 */
export const MAX_SURFACE_VALUES_BYTES = 64 * 1024;
export const MAX_SURFACE_TEXT_BYTES = 256 * 1024;
export const MAX_SURFACE_CALL_ARGS_BYTES = 1024 * 1024;
export const MAX_SURFACE_CALL_MESSAGE_BYTES = 256 * 1024;
/** 一次调用未确认内容的上限，字节与条数同时生效；与 `plugingate` 的同名上限一致。 */
export const MAX_SURFACE_CALL_WINDOW_BYTES = 1024 * 1024;
export const MAX_SURFACE_CALL_WINDOW_MESSAGES = 16;
export const MAX_SURFACE_OPEN_CALLS = 8;
const MAX_CALL_ID_LENGTH = 128;

export type SurfaceValues = Record<string, unknown>;

export interface SurfaceState {
  content: { text: string; complete: boolean };
  theme: { colorScheme: SandboxColorScheme; tokens: Record<string, string> };
  locale: string;
  /** `height` 只在放大时给出，是可用的高度。 */
  layout: {
    displayMode: "inline" | "expanded";
    width: number;
    height?: number;
  };
  interaction: { canSend: boolean; reason?: string };
  /** 已发送的结果；有值即定格。 */
  reply: { values: SurfaceValues } | null;
  config: Record<string, unknown>;
}

export interface SurfaceSendRequest {
  text: string;
  values: SurfaceValues;
}

export interface SurfaceCallMessage {
  type: "text";
  data: string;
}

export type SurfaceCallEnd =
  | { ok: true; result: unknown }
  | { ok: false; error: { kind: string; message: string } };

/** 插件调用失败或非正常结束的稳定类别，与后端 `plugingate.CallCode` 一致。 */
export type SurfaceCallErrorKind =
  | "canceled"
  | "ui_closed"
  | "disabled"
  | "tool_off"
  | "restarted"
  | "overflow"
  | "plugin_exited"
  | "connection_lost"
  | "outcome_unknown"
  | "plugin_error"
  | "unavailable"
  | "device_offline"
  | "session_read_only"
  | "not_claimed"
  | "tool_not_found"
  | "user_activation_required"
  | "invalid_tool_args"
  | "tool_args_too_large"
  | "too_many_calls"
  | "duplicate_call"
  | "unsupported_option"
  | "page_refused"
  | "call_not_open"
  | "call_not_held_open"
  | "call_message_too_large"
  | "invalid_call_message"
  | "binary_unsupported"
  | "send_in_progress";

/** 每个 `SurfaceCallErrorKind` 对应的共享包 i18n 文案键，供桌面端与控制台共用。 */
export const SURFACE_CALL_ERROR_KEYS: Readonly<
  Record<SurfaceCallErrorKind, string>
> = {
  canceled: "surface.callError.canceled",
  ui_closed: "surface.callError.ui_closed",
  disabled: "surface.callError.disabled",
  tool_off: "surface.callError.tool_off",
  restarted: "surface.callError.restarted",
  overflow: "surface.callError.overflow",
  plugin_exited: "surface.callError.plugin_exited",
  connection_lost: "surface.callError.connection_lost",
  outcome_unknown: "surface.callError.outcome_unknown",
  plugin_error: "surface.callError.plugin_error",
  unavailable: "surface.callError.unavailable",
  device_offline: "surface.callError.device_offline",
  session_read_only: "surface.callError.session_read_only",
  not_claimed: "surface.callError.not_claimed",
  tool_not_found: "surface.callError.tool_not_found",
  user_activation_required: "surface.callError.user_activation_required",
  invalid_tool_args: "surface.callError.invalid_tool_args",
  tool_args_too_large: "surface.callError.tool_args_too_large",
  too_many_calls: "surface.callError.too_many_calls",
  duplicate_call: "surface.callError.duplicate_call",
  unsupported_option: "surface.callError.unsupported_option",
  page_refused: "surface.callError.page_refused",
  call_not_open: "surface.callError.call_not_open",
  call_not_held_open: "surface.callError.call_not_held_open",
  call_message_too_large: "surface.callError.call_message_too_large",
  invalid_call_message: "surface.callError.invalid_call_message",
  binary_unsupported: "surface.callError.binary_unsupported",
  send_in_progress: "surface.callError.send_in_progress",
};

export type SurfaceRefusal =
  | "action_not_declared"
  | "already_sent"
  | "asset_unavailable"
  | "binary_unsupported"
  | "call_failed"
  | "call_message_too_large"
  | "call_not_held_open"
  | "call_not_open"
  | "cancelled"
  | "duplicate_call"
  | "empty_message"
  | "invalid_call_id"
  | "invalid_call_message"
  | "invalid_content"
  | "invalid_display_mode"
  | "invalid_height"
  | "invalid_path"
  | "invalid_size"
  | "invalid_text"
  | "invalid_tool_args"
  | "invalid_tool_name"
  | "invalid_url"
  | "invalid_values"
  | "invalid_width"
  | "link_pending"
  | "message_too_long"
  | "method_not_found"
  | "open_failed"
  | "send_failed"
  | "send_in_progress"
  | "sending_unavailable"
  | "session_read_only"
  | "text_too_large"
  | "too_many_calls"
  | "tool_args_too_large"
  | "unknown_asset"
  | "unsupported_option"
  | "unsupported_version"
  | "user_activation_required"
  | "values_too_large";

type SharedFrameMessage = Extract<
  ParsedFrameMessage,
  {
    kind:
      | "size-changed"
      | "error"
      | "open-link"
      | "request-display-mode"
      | "ping"
      | "unknown-method"
      | "rejected";
  }
>;

type SurfaceRequest =
  | { kind: "ready" }
  | { kind: "unrecognized" }
  | { kind: "asset"; path: string }
  | { kind: "draft"; values: SurfaceValues | null }
  | ({ kind: "send" } & SurfaceSendRequest)
  | { kind: "text"; text: string }
  | {
      kind: "call-open";
      callId: string;
      tool: string;
      arguments: Record<string, unknown>;
    }
  | { kind: "call-send"; callId: string; message: SurfaceCallMessage }
  | { kind: "call-close"; callId: string };

export type ParsedSurfaceMessage = {
  id?: SandboxRpcId;
  /** 由隔离框外层填写；页面自己写的值会被外层覆盖。 */
  userActivated: boolean;
} & (SharedFrameMessage | SurfaceRequest);

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function byteLength(text: string): number {
  return new TextEncoder().encode(text).length;
}

/**
 * 把页面给的对象收成纯 JSON 并核对大小。结构化克隆能带进 `Map`、`Date` 这类值，它们序列化后
 * 可能很小，所以往下传的是重新解析的结果，不是原对象。
 */
function readJsonObject(
  value: unknown,
  maxBytes: number,
): { value: Record<string, unknown> } | "invalid" | "too_large" {
  if (!isRecord(value)) return "invalid";
  let serialized: string;
  try {
    serialized = JSON.stringify(value);
  } catch {
    return "invalid";
  }
  if (serialized.length > maxBytes || byteLength(serialized) > maxBytes) {
    return "too_large";
  }
  const parsed: unknown = JSON.parse(serialized);
  return isRecord(parsed) ? { value: parsed } : "invalid";
}

function parseSurfaceRequest(
  method: string,
  params: Record<string, unknown>,
): SurfaceRequest | SurfaceRefusal {
  switch (method) {
    case "surface/ready":
      return params.protocolVersion === SURFACE_PROTOCOL_VERSION
        ? { kind: "ready" }
        : "unsupported_version";

    case "surface/unrecognized":
      return { kind: "unrecognized" };

    case "surface/asset":
      return typeof params.path === "string"
        ? { kind: "asset", path: params.path }
        : "invalid_path";

    case "surface/draft": {
      if (params.values === null) return { kind: "draft", values: null };
      const values = readJsonObject(params.values, MAX_SURFACE_VALUES_BYTES);
      if (values === "invalid") return "invalid_values";
      if (values === "too_large") return "values_too_large";
      return { kind: "draft", values: values.value };
    }

    case SURFACE_SEND_METHOD: {
      if (typeof params.text !== "string") return "invalid_content";
      if (!params.text.trim()) return "empty_message";
      if (params.text.length > MAX_SURFACE_MESSAGE_LENGTH) {
        return "message_too_long";
      }
      const values = readJsonObject(params.values, MAX_SURFACE_VALUES_BYTES);
      if (values === "invalid") return "invalid_values";
      if (values === "too_large") return "values_too_large";
      return { kind: "send", text: params.text, values: values.value };
    }

    case "surface/text": {
      if (typeof params.text !== "string") return "invalid_text";
      if (
        params.text.length > MAX_SURFACE_TEXT_BYTES ||
        byteLength(params.text) > MAX_SURFACE_TEXT_BYTES
      ) {
        return "text_too_large";
      }
      return { kind: "text", text: params.text };
    }

    case "surface/call-open": {
      const callId = readCallId(params);
      if (!callId) return "invalid_call_id";
      const tool = typeof params.tool === "string" ? params.tool.trim() : "";
      if (!tool || tool.length > MAX_SANDBOX_TOOL_NAME_LENGTH) {
        return "invalid_tool_name";
      }
      // 目前没有任何可选项；不认识的明确拒绝，免得页面以为已经生效。
      if (params.options !== undefined) {
        if (!isRecord(params.options) || Object.keys(params.options).length) {
          return "unsupported_option";
        }
      }
      const args = readJsonObject(
        params.arguments ?? {},
        MAX_SURFACE_CALL_ARGS_BYTES,
      );
      if (args === "invalid") return "invalid_tool_args";
      if (args === "too_large") return "tool_args_too_large";
      return { kind: "call-open", callId, tool, arguments: args.value };
    }

    case "surface/call-send": {
      const callId = readCallId(params);
      if (!callId) return "invalid_call_id";
      if (params.type === "binary") return "binary_unsupported";
      if (params.type !== "text" || typeof params.data !== "string") {
        return "invalid_call_message";
      }
      if (
        params.data.length > MAX_SURFACE_CALL_MESSAGE_BYTES ||
        byteLength(params.data) > MAX_SURFACE_CALL_MESSAGE_BYTES
      ) {
        return "call_message_too_large";
      }
      return {
        kind: "call-send",
        callId,
        message: { type: "text", data: params.data },
      };
    }

    case "surface/call-close": {
      const callId = readCallId(params);
      return callId ? { kind: "call-close", callId } : "invalid_call_id";
    }

    default:
      return "method_not_found";
  }
}

function readCallId(params: Record<string, unknown>): string | null {
  const { callId } = params;
  return typeof callId === "string" &&
    callId.length > 0 &&
    callId.length <= MAX_CALL_ID_LENGTH
    ? callId
    : null;
}

export function parseSurfaceMessage(
  data: unknown,
): ParsedSurfaceMessage | null {
  // 消息格式、标识与两类页面共用的方法只有一份解析。
  const shared = parseFrameMessage(data);
  if (!shared || !isRecord(data)) return null;
  const id = "id" in shared ? shared.id : undefined;
  const userActivated = data.userActivated === true;
  const method = data.method as string;

  switch (shared.kind) {
    case "size-changed":
    case "error":
    case "open-link":
    case "request-display-mode":
    case "ping":
    case "rejected":
      // 插件自带页面专有的方法参数不合法时也会落到 rejected，这里没有那些方法。
      if (method === "ui/message" || method === "tools/call") break;
      return { ...shared, id, userActivated };
    case "unknown-method": {
      const request = parseSurfaceRequest(
        method,
        isRecord(data.params) ? data.params : {},
      );
      if (request === "method_not_found") break;
      return typeof request === "string"
        ? { kind: "rejected", method, id, userActivated, reason: request }
        : { ...request, id, userActivated };
    }
  }
  return { kind: "unknown-method", method, id, userActivated };
}

const REFUSAL_CODES: Partial<Record<SurfaceRefusal, number>> = {
  action_not_declared: -32601,
  method_not_found: -32601,
};

export function buildSurfaceRefusal(
  id: SandboxRpcId,
  reason: SurfaceRefusal,
  message: string = reason,
) {
  return buildJsonRpcError(id, REFUSAL_CODES[reason] ?? -32000, message, {
    reason,
  });
}

/** 只含变化了的顶层字段；没有变化时返回 null。 */
export function diffSurfaceState(
  previous: SurfaceState,
  next: SurfaceState,
): Partial<SurfaceState> | null {
  const changed = (Object.keys(next) as Array<keyof SurfaceState>).filter(
    (key) =>
      previous[key] !== next[key] &&
      JSON.stringify(previous[key]) !== JSON.stringify(next[key]),
  );
  if (changed.length === 0) return null;
  return Object.fromEntries(changed.map((key) => [key, next[key]]));
}

export function buildSurfaceStateNotification(patch: Partial<SurfaceState>) {
  return {
    jsonrpc: "2.0" as const,
    method: SURFACE_STATE_METHOD,
    params: patch,
  };
}

export function buildSurfaceCallMessageNotification(
  callId: string,
  message: SurfaceCallMessage,
) {
  return {
    jsonrpc: "2.0" as const,
    method: "surface/call-message" as const,
    params: { callId, ...message },
  };
}

export function buildSurfaceCallEndNotification(
  callId: string,
  end: SurfaceCallEnd,
) {
  return {
    jsonrpc: "2.0" as const,
    method: "surface/call-end" as const,
    params: { callId, ...end },
  };
}
