/**
 * 界面插件调用后端错误码（`plugingate.CallCode` + `send_in_progress`）的唯一映射表与安全文案。
 *
 * 后端经 Wails 抛出的错误带 `agentre-plugin:<code> <说明>` 前缀，结束事件的 `reason` 使用
 * 同一套码。页面只拿到稳定的类别 `SurfaceCallErrorKind` 与本地化文案，绝不透出内部地址、
 * 设备指纹或原始对端错误串。
 */

import {
  AGENTRE_UI_NAMESPACE,
  SURFACE_CALL_ERROR_KEYS,
  type SurfaceCallEnd,
  type SurfaceCallErrorKind,
  type SurfaceRefusal,
} from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";

import { parsePluginErrorReason } from "./plugin-page-errors";

/**
 * 全部后端非 `"result"` 的 `plugingate.CallCode` 及 `send_in_progress` 到页面类别的唯一映射表。
 */
export const PLUGIN_CALL_CODE_MAP: Readonly<
  Record<string, SurfaceCallErrorKind>
> = {
  // internal/pkg/pluginhost/open_call.go → internal/pkg/plugingate/call.go
  canceled: "canceled",
  ui_closed: "ui_closed",
  disabled: "disabled",
  tool_off: "tool_off",
  restarted: "restarted",
  overflow: "overflow",
  plugin_exited: "plugin_exited",
  connection_lost: "connection_lost",
  outcome_unknown: "outcome_unknown",
  plugin_error: "plugin_error",
  unavailable: "unavailable",

  // internal/pkg/plugingate/call.go
  device_offline: "device_offline",
  session_read_only: "session_read_only",
  not_claimed: "not_claimed",
  tool_not_found: "tool_not_found",
  user_activation_required: "user_activation_required",
  invalid_tool_args: "invalid_tool_args",
  tool_args_too_large: "tool_args_too_large",
  too_many_calls: "too_many_calls",
  duplicate_call: "duplicate_call",
  unsupported_option: "unsupported_option",
  page_refused: "page_refused",
  call_not_open: "call_not_open",
  call_not_held_open: "call_not_held_open",
  call_message_too_large: "call_message_too_large",
  invalid_call_message: "invalid_call_message",
  binary_unsupported: "binary_unsupported",

  // internal/service/plugin_svc/calls.go
  send_in_progress: "send_in_progress",
};

const SEND_REFUSAL_KINDS = new Set<SurfaceRefusal>([
  "call_not_open",
  "call_not_held_open",
  "call_message_too_large",
  "invalid_call_message",
  "binary_unsupported",
  "send_in_progress",
]);

/** 把后端结果码映射成页面类别；未知码统一落到 `"plugin_error"`。 */
export function mapPluginCallCode(
  code: string | null | undefined,
): SurfaceCallErrorKind {
  const normalized = (code ?? "").trim().toLowerCase();
  if (normalized && normalized in PLUGIN_CALL_CODE_MAP) {
    return PLUGIN_CALL_CODE_MAP[normalized]!;
  }
  return "plugin_error";
}

/** 根据类别产出不含内部地址或原始对端信息的本地化说明。 */
export function formatPluginCallError(kind: SurfaceCallErrorKind): string {
  const t = i18n.getFixedT(null, AGENTRE_UI_NAMESPACE);
  return t(SURFACE_CALL_ERROR_KEYS[kind]);
}

/** 构造页面收到的非正常结束对象（不含原始诊断信息）。 */
export function toSurfaceCallEnd(
  code: string | null | undefined,
): Extract<SurfaceCallEnd, { ok: false }> {
  const kind = mapPluginCallCode(code);
  return {
    ok: false,
    error: {
      kind,
      message: formatPluginCallError(kind),
    },
  };
}

/** 把 Wails 抛出的错误折成页面收到的非正常结束对象。 */
export function toSurfaceCallEndFromError(
  error: unknown,
  fallbackCode?: SurfaceCallErrorKind,
): Extract<SurfaceCallEnd, { ok: false }> {
  const parsed = parsePluginErrorReason(error);
  const kind = parsed
    ? mapPluginCallCode(parsed)
    : (fallbackCode ?? "plugin_error");
  return {
    ok: false,
    error: {
      kind,
      message: formatPluginCallError(kind),
    },
  };
}

export class SurfaceCallSendError extends Error {
  readonly kind: SurfaceCallErrorKind;
  readonly reason: SurfaceRefusal;

  constructor(kind: SurfaceCallErrorKind, options?: ErrorOptions) {
    super(formatPluginCallError(kind), options);
    this.name = "SurfaceCallSendError";
    this.kind = kind;
    this.reason = SEND_REFUSAL_KINDS.has(kind as SurfaceRefusal)
      ? (kind as SurfaceRefusal)
      : "call_failed";
  }
}

/** 把 `SendPluginCall` 抛出的错误折成带安全文案与稳定原因的错误。 */
export function toSurfaceCallSendError(error: unknown): SurfaceCallSendError {
  if (error instanceof SurfaceCallSendError) return error;
  const parsed = parsePluginErrorReason(error);
  const kind = parsed ? mapPluginCallCode(parsed) : "plugin_error";
  return new SurfaceCallSendError(kind, { cause: error });
}
