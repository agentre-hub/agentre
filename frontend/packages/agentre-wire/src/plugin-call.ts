/**
 * Browser client for UI-initiated plugin calls (`PLUGIN_CALL_OPEN` +
 * `plugin_call_messages` / `plugin_call_ack` / `plugin_call_end`).
 *
 * Contract: `PluginCallOpenRequest` in `pkg/wire/proto/agentre/wire/wire.proto`
 * and Go's `internal/pkg/pluginrpc/calls_wire.go` + `calls_client.go`.
 */
import type { MessageInitShape, MessageShape } from "@bufbuild/protobuf";

import {
  ErrCodeAccountServerUnreachable,
  ErrCodeCanceled,
  ErrCodeInvalidParams,
  ErrCodeMethodNotFound,
  ErrCodePeerExecutionUnavailable,
  ErrCodeProtocolVersion,
  ErrCodeScopeDenied,
  ErrCodeUnauthorized,
} from "./constants.gen";
import {
  FlowBudget,
  FlowReceiver,
  FlowSender,
  FlowStreamError,
  type FlowLimits,
  type FlowProgress,
} from "./flowstream";
import type {
  PluginCallAckNotificationFrame,
  PluginCallEndNotificationFrame,
  PluginCallMessagesNotificationFrame,
  RpcNotificationBody,
} from "./rpc";
import { rpcMethods, type AnyRpcMethod } from "./rpc-methods";

/** RPC error code emitted when a device refuses to open a plugin call; `details` carries `{"reason":"<call_code>"}`. */
export const PLUGIN_CALL_REFUSED_RPC_CODE = -32107;

export const MAX_PLUGIN_CALL_ARGS_BYTES = 1 << 20;
export const MAX_PLUGIN_CALL_MESSAGE_BYTES = 256 << 10;
export const PLUGIN_CALL_WINDOW_BYTES = 1 << 20;
export const PLUGIN_CALL_WINDOW_MESSAGES = 16;
export const PLUGIN_CALL_CONNECTION_WINDOW_BYTES = 4 << 20;
export const PLUGIN_CALL_CONNECTION_WINDOW_MESSAGES = 64;
export const MAX_PLUGIN_CALLS_PER_CONNECTION = 64;
/** 有调用没结束时隔多久探一次对端，见 `CallLink.probe`。 */
export const PLUGIN_CALL_PROBE_INTERVAL_MS = 5_000;
export const PLUGIN_CALL_MESSAGE_TEXT = "text";

const CALL_WINDOW: FlowLimits = {
  bytes: PLUGIN_CALL_WINDOW_BYTES,
  messages: PLUGIN_CALL_WINDOW_MESSAGES,
};

const CALL_ACK_THRESHOLD: FlowProgress = {
  bytes: Math.floor(PLUGIN_CALL_WINDOW_BYTES / 4),
  messages: Math.floor(PLUGIN_CALL_WINDOW_MESSAGES / 4),
};

const ZERO_PROGRESS: FlowProgress = { bytes: 0, messages: 0 };

const textEncoder = new TextEncoder();
const strictUtf8Decoder = new TextDecoder("utf-8", {
  fatal: true,
  ignoreBOM: true, // keep a leading U+FEFF: it belongs to the message
});

/** Stable outcome and refusal codes matching `plugingate.CallCode`. */
export type PluginCallCode =
  | "result"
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
  | "binary_unsupported";

const KNOWN_CALL_CODES: ReadonlySet<string> = new Set<PluginCallCode>([
  "result",
  "canceled",
  "ui_closed",
  "disabled",
  "tool_off",
  "restarted",
  "overflow",
  "plugin_exited",
  "connection_lost",
  "outcome_unknown",
  "plugin_error",
  "unavailable",
  "device_offline",
  "session_read_only",
  "not_claimed",
  "tool_not_found",
  "user_activation_required",
  "invalid_tool_args",
  "tool_args_too_large",
  "too_many_calls",
  "duplicate_call",
  "unsupported_option",
  "page_refused",
  "call_not_open",
  "call_not_held_open",
  "call_message_too_large",
  "invalid_call_message",
  "binary_unsupported",
]);

export type PluginCallNotification =
  | PluginCallMessagesNotificationFrame
  | PluginCallAckNotificationFrame
  | PluginCallEndNotificationFrame;

/**
 * Minimal connection surface needed by `openPluginCall`.
 * `request` must NOT enforce an execution timeout on `pluginCallOpen`.
 */
export interface PluginCallConnection {
  request<M extends AnyRpcMethod>(
    method: M,
    params: MessageInitShape<M["request"]>,
    options?: { signal?: AbortSignal },
  ): Promise<MessageShape<M["response"]>>;
  notify(notification: PluginCallNotification): void;
  onNotification(
    listener: (notification: RpcNotificationBody) => void,
  ): () => void;
  onDisconnect(listener: () => void): () => void;
}

/** Browser-allowed origins: surface or page (never pinned). */
export type PluginCallOrigin =
  | {
      kind: "surface";
      placement: string;
      name: string;
      contentId: string;
      userActivated: boolean;
    }
  | {
      kind: "page";
      callId: string;
    };

export interface OpenPluginCallInput {
  conversationId: string;
  pluginSyncId: string;
  tool: string;
  arguments?: unknown;
  options?: Record<string, string>;
  origin: PluginCallOrigin;
}

export interface PluginCallMessage {
  type: string;
  data: string;
}

export interface PluginCallEnd {
  reason: PluginCallCode;
  message: string;
  resultJson?: Uint8Array;
  isError?: boolean;
  /** The RPC error of a refused open that carried no call code of its own, for hosts that can name it better. */
  cause?: unknown;
}

export class PluginCallError extends Error {
  readonly code: PluginCallCode;

  constructor(code: PluginCallCode, message: string, options?: ErrorOptions) {
    super(message, options);
    this.name = "PluginCallError";
    this.code = code;
  }
}

/** 处理调用的设备给出的上限：单条消息，以及未确认内容的字节与条数。 */
export interface PluginCallLimits {
  maxMessageBytes: number;
  windowBytes: number;
  windowMessages: number;
}

export interface PluginCallHandle {
  readonly callId: string;
  /** 设备受理后给出上限；没能打开时为 null，原因由 `onEnd` 给出。不会 reject。 */
  readonly opened: Promise<PluginCallLimits | null>;
  readonly heldOpen: boolean;
  onMessage(
    listener: (message: PluginCallMessage) => void | Promise<void>,
  ): void;
  onEnd(listener: (end: PluginCallEnd) => void): void;
  send(message: PluginCallMessage): Promise<void>;
  close(reason?: "canceled" | "ui_closed"): void;
}

interface EnqueueWaiter {
  data: Uint8Array;
  resolve: () => void;
  reject: (err: PluginCallError) => void;
}

const linksByConnection = new WeakMap<PluginCallConnection, CallLink>();

function getCallLink(connection: PluginCallConnection): CallLink {
  let link = linksByConnection.get(connection);
  if (!link) {
    link = new CallLink(connection);
    linksByConnection.set(connection, link);
  }
  return link;
}

class CallLink {
  readonly connection: PluginCallConnection;
  readonly calls = new Map<string, WirePluginCall>();
  private budget: FlowBudget | null = null;
  private offNotification: (() => void) | null = null;
  private offDisconnect: (() => void) | null = null;
  private probing: ReturnType<typeof setInterval> | null = null;

  constructor(connection: PluginCallConnection) {
    this.connection = connection;
  }

  add(call: WirePluginCall): PluginCallCode | null {
    if (this.calls.has(call.callId)) {
      return "duplicate_call";
    }
    if (this.calls.size >= MAX_PLUGIN_CALLS_PER_CONNECTION) {
      return "too_many_calls";
    }
    if (this.calls.size === 0) {
      this.attach();
    }
    this.calls.set(call.callId, call);
    return null;
  }

  forget(call: WirePluginCall): void {
    if (this.calls.get(call.callId) !== call) {
      return;
    }
    this.calls.delete(call.callId);
    if (this.calls.size === 0) {
      this.detach();
    }
  }

  sharedBudget(limits: FlowLimits): FlowBudget {
    if (!this.budget) {
      this.budget = new FlowBudget(limits);
    }
    return this.budget;
  }

  private attach(): void {
    if (!this.offNotification) {
      this.offNotification = this.connection.onNotification((n) =>
        this.onNotification(n),
      );
    }
    if (!this.offDisconnect) {
      this.offDisconnect = this.connection.onDisconnect(() =>
        this.onDisconnect(),
      );
    }
    this.probing ??= setInterval(
      () => this.probe(),
      PLUGIN_CALL_PROBE_INTERVAL_MS,
    );
  }

  /**
   * 经中继时，对端设备掉线只有在这一侧发出一帧、被退回时才看得出来，而等结果的调用一帧都
   * 不发，又没有执行超时。确认是累计的，报 0 不推进任何进度。
   */
  private probe(): void {
    const [call] = this.calls.values();
    if (!call) return;
    try {
      this.connection.notify({
        case: "pluginCallAckNotification",
        callId: call.callId,
        ...ZERO_PROGRESS,
      });
    } catch {
      // Connection disconnect will finalize the call.
    }
  }

  private detach(): void {
    const offN = this.offNotification;
    const offD = this.offDisconnect;
    this.offNotification = null;
    this.offDisconnect = null;
    this.budget = null;
    if (this.probing) clearInterval(this.probing);
    this.probing = null;
    offN?.();
    offD?.();
  }

  private onNotification(notification: RpcNotificationBody): void {
    switch (notification.case) {
      case "pluginCallMessagesNotification": {
        const call = this.calls.get(notification.callId);
        call?.receive(notification.messages);
        return;
      }
      case "pluginCallAckNotification": {
        const call = this.calls.get(notification.callId);
        call?.peerAcked({
          bytes: notification.bytes,
          messages: notification.messages,
        });
        return;
      }
      case "pluginCallEndNotification": {
        const call = this.calls.get(notification.callId);
        call?.peerEnded(notification);
        return;
      }
      default:
        return;
    }
  }

  private onDisconnect(): void {
    const active = [...this.calls.values()];
    this.calls.clear();
    this.detach();
    for (const call of active) {
      call.handleDisconnect();
    }
  }
}

class WirePluginCall implements PluginCallHandle {
  readonly callId: string;
  readonly opened: Promise<PluginCallLimits | null>;
  private readonly link: CallLink;
  private readonly rx = new FlowReceiver(CALL_WINDOW);
  private readonly openAbort = new AbortController();

  private isHeldOpen = false;
  private maxMessageBytes = MAX_PLUGIN_CALL_MESSAGE_BYTES;
  private window: FlowLimits = { ...CALL_WINDOW };
  private tx: FlowSender | null = null;
  private isOpen = false;

  private readonly outbox: Uint8Array[] = [];
  private queued: FlowProgress = { bytes: 0, messages: 0 };
  private readonly enqueueWaiters: EnqueueWaiter[] = [];
  private pumpScheduled = false;
  private pumping = false;

  private messageListener:
    | ((message: PluginCallMessage) => void | Promise<void>)
    | null = null;
  private endListener: ((end: PluginCallEnd) => void) | null = null;
  private drainingInbound = false;

  private endState: PluginCallEnd | null = null;
  private endDelivered = false;
  private pendingEndForListener: PluginCallEnd | null = null;
  private endNotifiedToPeer = false;

  private resolveOpenReady!: (limits: PluginCallLimits) => void;
  private rejectOpenReady!: (err: PluginCallError) => void;
  private readonly openReady: Promise<PluginCallLimits>;

  constructor(link: CallLink, callId: string) {
    this.link = link;
    this.callId = callId;
    this.openReady = new Promise((resolve, reject) => {
      this.resolveOpenReady = resolve;
      this.rejectOpenReady = reject;
    });
    this.opened = this.openReady.catch(() => null);
  }

  get heldOpen(): boolean {
    return this.isHeldOpen;
  }

  onMessage(
    listener: (message: PluginCallMessage) => void | Promise<void>,
  ): void {
    this.messageListener = listener;
    this.drainInbound();
  }

  onEnd(listener: (end: PluginCallEnd) => void): void {
    this.endListener = listener;
    if (this.pendingEndForListener) {
      const end = this.pendingEndForListener;
      this.pendingEndForListener = null;
      this.endDelivered = true;
      listener(end);
    }
  }

  async send(message: PluginCallMessage): Promise<void> {
    if (this.endState) {
      throw new PluginCallError("call_not_open", "call has ended");
    }
    if (!this.isOpen) {
      await this.openReady;
    }
    if (this.endState || !this.tx) {
      throw new PluginCallError("call_not_open", "call has ended");
    }
    if (!this.isHeldOpen) {
      throw new PluginCallError(
        "call_not_held_open",
        "tool does not accept messages",
      );
    }
    if (message.type !== PLUGIN_CALL_MESSAGE_TEXT) {
      throw new PluginCallError(
        "binary_unsupported",
        "only text messages are supported",
      );
    }
    if (typeof message.data !== "string") {
      throw new PluginCallError(
        "invalid_call_message",
        "message data must be text",
      );
    }
    const bytes = textEncoder.encode(message.data);
    if (
      bytes.byteLength > this.maxMessageBytes ||
      (this.window.bytes > 0 && bytes.byteLength > this.window.bytes)
    ) {
      throw new PluginCallError(
        "call_message_too_large",
        "message exceeds max size",
      );
    }
    await this.enqueue(bytes);
  }

  close(reason: "canceled" | "ui_closed" = "canceled"): void {
    if (this.endState) {
      return;
    }
    this.terminate({ reason, message: "" }, true, true);
  }

  /** @internal */
  startOpen(input: OpenPluginCallInput, argumentsJson: Uint8Array): void {
    const req: MessageInitShape<(typeof rpcMethods.pluginCallOpen)["request"]> =
      {
        callId: this.callId,
        conversationId: input.conversationId,
        pluginSyncId: input.pluginSyncId,
        tool: input.tool,
        argumentsJson,
        ...(input.options ? { options: input.options } : {}),
        origin:
          input.origin.kind === "surface"
            ? {
                case: "surface",
                value: {
                  placement: input.origin.placement,
                  name: input.origin.name,
                  contentId: input.origin.contentId,
                  userActivated: input.origin.userActivated,
                },
              }
            : {
                case: "page",
                value: {
                  callId: input.origin.callId,
                },
              },
      };

    void this.link.connection
      .request(rpcMethods.pluginCallOpen, req, {
        signal: this.openAbort.signal,
      })
      .then(
        (res) => {
          this.handleOpenSuccess(res);
        },
        (err: unknown) => {
          this.handleOpenFailure(err);
        },
      );
  }

  /** @internal */
  failImmediately(code: PluginCallCode, message: string): void {
    this.terminate({ reason: code, message }, false, true);
  }

  /** @internal */
  handleDisconnect(): void {
    if (this.endState) {
      return;
    }
    this.terminate(this.brokenEnd(), false, true);
  }

  /** @internal */
  receive(
    messages: readonly { seq: number; type: string; data: Uint8Array }[],
  ): void {
    if (this.endState) {
      return;
    }
    const batch: { seq: number; data: Uint8Array }[] = [];
    for (const msg of messages) {
      const refused = validateInboundMessage(msg.type, msg.data);
      if (refused) {
        this.terminate(refused, true, true);
        return;
      }
      batch.push({ seq: msg.seq, data: msg.data });
    }
    try {
      this.rx.deliverBatch(batch);
    } catch (err) {
      if (err instanceof FlowStreamError) {
        if (err.code === "closed") {
          return;
        }
        if (err.code === "window_exceeded") {
          this.terminate(
            { reason: "overflow", message: "inbound window exceeded" },
            true,
            true,
          );
          return;
        }
      }
      this.terminate(this.brokenEnd(), true, true);
      return;
    }
    this.drainInbound();
  }

  /** @internal */
  peerAcked(progress: FlowProgress): void {
    if (!this.tx || this.endState) {
      return;
    }
    try {
      this.tx.ack(progress);
    } catch {
      // Negative ack from peer is ignored (matches Go wireCall.peerAcked).
      return;
    }
    this.flushEnqueueWaiters();
  }

  /** @internal */
  peerEnded(notification: PluginCallEndNotificationFrame): void {
    if (this.endState) {
      return;
    }
    const reason = normalizeCallCode(notification.reason);
    let end: PluginCallEnd = {
      reason,
      message: notification.message,
      ...(reason === "result"
        ? {
            resultJson: notification.resultJson,
            isError: notification.isError,
          }
        : {}),
    };
    if (
      reason === "result" &&
      this.rx.received().messages !== notification.messages
    ) {
      end = this.brokenEnd();
    }
    this.terminate(end, false, false);
  }

  private handleOpenSuccess(
    res: MessageShape<(typeof rpcMethods.pluginCallOpen)["response"]>,
  ): void {
    if (this.endState) {
      this.link.forget(this);
      return;
    }
    const budget = this.link.sharedBudget({
      bytes: Number(res.connectionWindowBytes),
      messages: Number(res.connectionWindowMessages),
    });
    this.isHeldOpen = res.heldOpen;
    this.maxMessageBytes = Number(res.maxMessageBytes);
    this.window = {
      bytes: Number(res.windowBytes),
      messages: Number(res.windowMessages),
    };
    this.tx = new FlowSender(this.window, budget);
    this.isOpen = true;
    this.resolveOpenReady({
      maxMessageBytes: this.maxMessageBytes,
      windowBytes: this.window.bytes,
      windowMessages: this.window.messages,
    });
  }

  private handleOpenFailure(err: unknown): void {
    if (this.endState) {
      return;
    }
    const mapped = mapOpenError(err);
    this.terminate(
      {
        reason: mapped.code,
        message: mapped.message,
        ...(isCallRefusal(err) ? {} : { cause: err }),
      },
      mapped.mayHaveOpened,
      true,
    );
  }

  private brokenEnd(): PluginCallEnd {
    if (this.isHeldOpen) {
      return {
        reason: "connection_lost",
        message: "device connection lost",
      };
    }
    return {
      reason: "outcome_unknown",
      message: "device connection lost before result",
    };
  }

  private terminate(
    end: PluginCallEnd,
    tellPeer: boolean,
    immediateEndDelivery: boolean,
  ): void {
    if (this.endState) {
      return;
    }
    this.endState = end;
    this.link.forget(this);
    if (!this.isOpen && !this.openAbort.signal.aborted) {
      this.openAbort.abort();
    }

    const sentMessages = this.tx ? this.tx.sent().messages : 0;
    if (this.tx) {
      this.tx.close({ reason: end.reason, message: end.message });
    }
    this.rx.close({ reason: end.reason, message: end.message });

    this.outbox.length = 0;
    this.queued = { bytes: 0, messages: 0 };

    const notOpenErr = new PluginCallError("call_not_open", "call has ended");
    this.rejectOpenReady(notOpenErr);
    const waiters = this.enqueueWaiters.splice(0, this.enqueueWaiters.length);
    for (const waiter of waiters) {
      waiter.reject(notOpenErr);
    }

    if (tellPeer && !this.endNotifiedToPeer) {
      this.endNotifiedToPeer = true;
      try {
        this.link.connection.notify({
          case: "pluginCallEndNotification",
          callId: this.callId,
          reason: end.reason,
          message: end.message,
          resultJson: new Uint8Array(0),
          isError: false,
          messages: sentMessages,
        });
      } catch {
        // Connection may already be closing.
      }
    }

    if (
      immediateEndDelivery ||
      (!this.drainingInbound && !this.rx.hasPending())
    ) {
      this.deliverEnd(end);
    } else {
      this.drainInbound();
    }
  }

  private deliverEnd(end: PluginCallEnd): void {
    if (this.endDelivered) {
      return;
    }
    if (this.endListener) {
      this.endDelivered = true;
      this.endListener(end);
    } else {
      this.pendingEndForListener = end;
    }
  }

  private drainInbound(): void {
    if (this.drainingInbound || !this.messageListener) {
      return;
    }
    this.drainingInbound = true;
    let handling: PromiseLike<unknown> | null = null;
    try {
      while (!this.endDelivered && !handling) {
        const msg = this.rx.tryTake();
        if (!msg) {
          break;
        }
        const result: unknown = this.messageListener({
          type: PLUGIN_CALL_MESSAGE_TEXT,
          data: strictUtf8Decoder.decode(msg.data),
        });
        if (isPromiseLike(result)) {
          handling = result;
        } else {
          this.acknowledge();
        }
      }
    } finally {
      // While the consumer is still handling a message, later frames only queue up.
      this.drainingInbound = handling !== null;
    }
    if (handling) {
      const resume = () => {
        this.drainingInbound = false;
        this.acknowledge();
        this.drainInbound();
      };
      handling.then(resume, resume);
      return;
    }
    if (this.endState && !this.rx.hasPending()) {
      this.deliverEnd(this.endState);
    }
  }

  private acknowledge(): void {
    if (this.endState) {
      return;
    }
    const received = this.rx.received();
    const consumed = this.rx.consumed();
    const threshold =
      received.bytes === consumed.bytes &&
      received.messages === consumed.messages
        ? ZERO_PROGRESS
        : CALL_ACK_THRESHOLD;
    const { progress, ok } = this.rx.ackIf(threshold);
    if (!ok) {
      return;
    }
    try {
      this.link.connection.notify({
        case: "pluginCallAckNotification",
        callId: this.callId,
        bytes: progress.bytes,
        messages: progress.messages,
      });
    } catch {
      // Connection disconnect will finalize the call.
    }
  }

  private canEnqueue(size: number): boolean {
    if (!this.tx) return false;
    const inFlight = this.tx.inFlight();
    return (
      this.queued.bytes + inFlight.bytes + size <= this.window.bytes &&
      this.queued.messages + inFlight.messages < this.window.messages
    );
  }

  private pushOutbox(data: Uint8Array): void {
    this.outbox.push(data);
    this.queued.bytes += data.byteLength;
    this.queued.messages += 1;
    this.schedulePump();
  }

  private enqueue(data: Uint8Array): Promise<void> {
    if (this.endState || !this.tx) {
      return Promise.reject(
        new PluginCallError("call_not_open", "call has ended"),
      );
    }
    if (this.enqueueWaiters.length === 0 && this.canEnqueue(data.byteLength)) {
      this.pushOutbox(data);
      return Promise.resolve();
    }
    return new Promise<void>((resolve, reject) => {
      this.enqueueWaiters.push({ data, resolve, reject });
    });
  }

  private flushEnqueueWaiters(): void {
    while (this.enqueueWaiters.length > 0 && !this.endState) {
      const head = this.enqueueWaiters[0]!;
      if (!this.canEnqueue(head.data.byteLength)) {
        break;
      }
      this.enqueueWaiters.shift();
      this.pushOutbox(head.data);
      head.resolve();
    }
  }

  private schedulePump(): void {
    if (this.pumping || this.pumpScheduled || this.endState) {
      return;
    }
    this.pumpScheduled = true;
    queueMicrotask(() => {
      this.pumpScheduled = false;
      void this.runPump();
    });
  }

  private async runPump(): Promise<void> {
    if (this.pumping || this.endState || !this.tx) {
      return;
    }
    this.pumping = true;
    try {
      while (!this.endState && this.outbox.length > 0 && this.tx) {
        const payloads = [...this.outbox];
        const frameLimit = Math.min(
          this.maxMessageBytes,
          MAX_PLUGIN_CALL_MESSAGE_BYTES,
        );
        let batch;
        try {
          batch = await this.tx.acquireBatch(payloads, frameLimit);
        } catch {
          return;
        }
        if (this.endState) {
          return;
        }
        this.outbox.splice(0, batch.messages.length);
        this.queued.bytes -= batch.bytes;
        this.queued.messages -= batch.messages.length;
        try {
          this.link.connection.notify({
            case: "pluginCallMessagesNotification",
            callId: this.callId,
            messages: batch.messages.map((m) => ({
              seq: m.seq,
              type: PLUGIN_CALL_MESSAGE_TEXT,
              data: m.data,
            })),
          });
        } catch {
          this.terminate(this.brokenEnd(), false, true);
          return;
        }
      }
    } finally {
      this.pumping = false;
      if (!this.endState && this.outbox.length > 0) {
        this.schedulePump();
      }
    }
  }
}

/**
 * Open a browser-side plugin call on `connection` (surface or page origin).
 *
 * Registers `call_id` before sending `PLUGIN_CALL_OPEN` so early notifications
 * are never lost, enforces per-call and shared connection flow windows, and
 * guarantees every call ends at most once with zero listener leaks afterwards.
 */
export function openPluginCall(
  connection: PluginCallConnection,
  input: OpenPluginCallInput,
): PluginCallHandle {
  const link = getCallLink(connection);
  const callId = generateCallId();
  const call = new WirePluginCall(link, callId);

  let argumentsJson: Uint8Array;
  try {
    argumentsJson = encodeArguments(input.arguments);
  } catch {
    call.failImmediately("invalid_tool_args", "arguments must be valid JSON");
    return call;
  }

  if (argumentsJson.byteLength > MAX_PLUGIN_CALL_ARGS_BYTES) {
    call.failImmediately("tool_args_too_large", "arguments exceed max size");
    return call;
  }

  const addRefusal = link.add(call);
  if (addRefusal) {
    call.failImmediately(addRefusal, "too many open calls on connection");
    return call;
  }

  call.startOpen(input, argumentsJson);
  return call;
}

function encodeArguments(args: unknown): Uint8Array {
  if (args instanceof Uint8Array) {
    return args;
  }
  const serialized = JSON.stringify(args === undefined ? {} : args);
  if (serialized === undefined) {
    throw new TypeError("arguments are not JSON-serializable");
  }
  return textEncoder.encode(serialized);
}

function validateInboundMessage(
  type: string,
  data: Uint8Array,
): PluginCallEnd | null {
  if (type !== PLUGIN_CALL_MESSAGE_TEXT) {
    return {
      reason: "binary_unsupported",
      message: "only text messages are supported",
    };
  }
  if (data.byteLength > MAX_PLUGIN_CALL_MESSAGE_BYTES) {
    return {
      reason: "call_message_too_large",
      message: "message exceeds max size",
    };
  }
  try {
    strictUtf8Decoder.decode(data);
  } catch {
    return {
      reason: "invalid_call_message",
      message: "message is not valid UTF-8",
    };
  }
  return null;
}

function normalizeCallCode(raw: string | null | undefined): PluginCallCode {
  const normalized = (raw ?? "").trim().toLowerCase();
  if (KNOWN_CALL_CODES.has(normalized)) {
    return normalized as PluginCallCode;
  }
  return "plugin_error";
}

function extractRpcReason(err: Record<string, unknown>): string | null {
  const candidate = err.details ?? err.raw;
  let text: string | null = null;
  if (ArrayBuffer.isView(candidate)) {
    text = new TextDecoder().decode(
      new Uint8Array(
        candidate.buffer,
        candidate.byteOffset,
        candidate.byteLength,
      ),
    );
  } else if (typeof candidate === "string") {
    text = candidate;
  } else if (
    typeof candidate === "object" &&
    candidate !== null &&
    "reason" in candidate &&
    typeof (candidate as { reason?: unknown }).reason === "string"
  ) {
    return (candidate as { reason: string }).reason;
  }
  if (!text) return null;
  try {
    const parsed: unknown = JSON.parse(text);
    if (
      typeof parsed === "object" &&
      parsed !== null &&
      "reason" in parsed &&
      typeof (parsed as { reason?: unknown }).reason === "string"
    ) {
      return (parsed as { reason: string }).reason;
    }
  } catch {
    return null;
  }
  return null;
}

function isCallRefusal(err: unknown): boolean {
  return (
    typeof err === "object" &&
    err !== null &&
    (err as { code?: unknown }).code === PLUGIN_CALL_REFUSED_RPC_CODE
  );
}

function mapOpenError(err: unknown): {
  code: PluginCallCode;
  message: string;
  mayHaveOpened: boolean;
} {
  const message = err instanceof Error ? err.message : String(err);

  if (err instanceof Error && err.name === "AbortError") {
    return { code: "canceled", message, mayHaveOpened: true };
  }

  if (typeof err === "object" && err !== null && "code" in err) {
    const rec = err as Record<string, unknown>;
    const rpcCode = typeof rec.code === "number" ? rec.code : undefined;

    if (isCallRefusal(err)) {
      const reason = extractRpcReason(rec);
      return {
        code: normalizeCallCode(reason),
        message,
        mayHaveOpened: false,
      };
    }

    if (rpcCode === -1) {
      if (rec.notSent === true) {
        return { code: "device_offline", message, mayHaveOpened: false };
      }
      return { code: "outcome_unknown", message, mayHaveOpened: true };
    }

    switch (rpcCode) {
      case ErrCodeInvalidParams:
        return { code: "invalid_tool_args", message, mayHaveOpened: false };
      case ErrCodeMethodNotFound:
      case ErrCodeUnauthorized:
      case ErrCodeScopeDenied:
      case ErrCodeProtocolVersion:
      case ErrCodeAccountServerUnreachable:
      case -32090: // plugin not found
      case -32091: // plugin unavailable
      case -32097: // plugin wrong device
        return { code: "unavailable", message, mayHaveOpened: false };
      case ErrCodePeerExecutionUnavailable:
        return { code: "device_offline", message, mayHaveOpened: false };
      case ErrCodeCanceled:
        return { code: "canceled", message, mayHaveOpened: true };
      case -32092: // plugin disabled
        return { code: "disabled", message, mayHaveOpened: false };
      case -32093: // plugin tool not found
        return { code: "tool_not_found", message, mayHaveOpened: false };
      case -32099: // plugin tool off
        return { code: "tool_off", message, mayHaveOpened: false };
      default:
        return { code: "plugin_error", message, mayHaveOpened: false };
    }
  }

  return { code: "plugin_error", message, mayHaveOpened: true };
}

function isPromiseLike(value: unknown): value is PromiseLike<unknown> {
  return (
    typeof value === "object" &&
    value !== null &&
    typeof (value as { then?: unknown }).then === "function"
  );
}

function generateCallId(): string {
  const cryptoObj = globalThis.crypto as
    | { randomUUID?: () => string }
    | undefined;
  if (typeof cryptoObj?.randomUUID === "function") {
    return cryptoObj.randomUUID();
  }
  return "xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx".replace(/[xy]/g, (ch) => {
    const r = Math.floor(Math.random() * 16);
    const v = ch === "x" ? r : (r & 0x3) | 0x8;
    return v.toString(16);
  });
}
