import {
  SURFACE_CALL_ERROR_KEYS,
  type SurfaceCallEnd,
  type SurfaceCallErrorKind,
  type SurfaceRefusal,
} from "./protocol";

/** 发送被拒时页面能区分的原因；其余一律是 `call_failed`。 */
const SEND_REFUSALS: ReadonlySet<string> = new Set<SurfaceRefusal>([
  "call_not_open",
  "call_not_held_open",
  "call_message_too_large",
  "invalid_call_message",
  "binary_unsupported",
  "send_in_progress",
]);

/** 把执行端的结果码归成页面类别；不认识的归为 `plugin_error`。 */
export function surfaceCallErrorKind(
  code: string | null | undefined,
): SurfaceCallErrorKind {
  const normalized = (code ?? "").trim().toLowerCase();
  return Object.hasOwn(SURFACE_CALL_ERROR_KEYS, normalized)
    ? (normalized as SurfaceCallErrorKind)
    : "plugin_error";
}

/** 一条消息没有发出去；`message` 是可以给用户看的说明。 */
export class SurfaceCallSendError extends Error {
  readonly reason: SurfaceRefusal;

  constructor(
    kind: SurfaceCallErrorKind,
    message: string,
    options?: ErrorOptions,
  ) {
    super(message, options);
    this.name = "SurfaceCallSendError";
    this.reason = SEND_REFUSALS.has(kind)
      ? (kind as SurfaceRefusal)
      : "call_failed";
  }
}

export interface SurfaceCallErrors {
  text(kind: SurfaceCallErrorKind): string;
  /** 页面收到的非正常结束。 */
  end(code: string | null | undefined): Extract<SurfaceCallEnd, { ok: false }>;
  sendError(
    code: string | null | undefined,
    options?: ErrorOptions,
  ): SurfaceCallSendError;
}

/**
 * 插件调用失败时交给页面的内容：只有类别与本地化说明，不带执行端的原文，里面可能有内部地址。
 * `translate` 按本包的文案键取当前语言的文字。
 */
export function createSurfaceCallErrors(
  translate: (key: string) => string,
): SurfaceCallErrors {
  const text = (kind: SurfaceCallErrorKind) =>
    translate(SURFACE_CALL_ERROR_KEYS[kind]);
  return {
    text,
    end(code) {
      const kind = surfaceCallErrorKind(code);
      return { ok: false, error: { kind, message: text(kind) } };
    },
    sendError(code, options) {
      const kind = surfaceCallErrorKind(code);
      return new SurfaceCallSendError(kind, text(kind), options);
    },
  };
}
