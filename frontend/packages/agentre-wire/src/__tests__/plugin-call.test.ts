import type { MessageInitShape, MessageShape } from "@bufbuild/protobuf";
import { describe, expect, it, vi } from "vitest";

import {
  ErrCodeInvalidParams,
  ErrCodeMethodNotFound,
  ErrCodePeerExecutionUnavailable,
  MAX_PLUGIN_CALLS_PER_CONNECTION,
  MAX_PLUGIN_CALL_MESSAGE_BYTES,
  PLUGIN_CALL_PROBE_INTERVAL_MS,
  PLUGIN_CALL_REFUSED_RPC_CODE,
  PluginCallError,
  openPluginCall,
  rpcMethods,
  type AnyRpcMethod,
  type PluginCallConnection,
  type PluginCallEnd,
  type PluginCallMessage,
  type PluginCallNotification,
  type RpcNotificationBody,
} from "../index";

const encoder = new TextEncoder();
const decoder = new TextDecoder();

interface PendingOpen {
  params: MessageInitShape<(typeof rpcMethods.pluginCallOpen)["request"]>;
  signal?: AbortSignal;
  resolve: (
    value: MessageShape<(typeof rpcMethods.pluginCallOpen)["response"]>,
  ) => void;
  reject: (err: unknown) => void;
}

function makeOpenResponse(
  overrides: Partial<{
    heldOpen: boolean;
    maxMessageBytes: bigint;
    windowBytes: bigint;
    windowMessages: bigint;
    connectionWindowBytes: bigint;
    connectionWindowMessages: bigint;
  }> = {},
): MessageShape<(typeof rpcMethods.pluginCallOpen)["response"]> {
  return {
    $typeName: "agentre.wire.PluginCallOpenResponse",
    heldOpen: overrides.heldOpen ?? true,
    maxMessageBytes:
      overrides.maxMessageBytes ?? BigInt(MAX_PLUGIN_CALL_MESSAGE_BYTES),
    windowBytes: overrides.windowBytes ?? BigInt(1 << 20),
    windowMessages: overrides.windowMessages ?? 16n,
    connectionWindowBytes: overrides.connectionWindowBytes ?? BigInt(4 << 20),
    connectionWindowMessages: overrides.connectionWindowMessages ?? 64n,
  };
}

class FakeRpcError extends Error {
  constructor(
    public readonly code: number,
    message: string,
    public readonly details?: Uint8Array,
    public readonly options?: { notSent?: boolean; raw?: unknown },
  ) {
    super(message);
    this.name = "FakeRpcError";
    if (options?.notSent) this.notSent = true;
    if (options?.raw !== undefined) this.raw = options.raw;
  }
  notSent?: boolean;
  raw?: unknown;
}

class FakePluginCallConnection implements PluginCallConnection {
  readonly openRequests: PendingOpen[] = [];
  readonly sentNotifications: PluginCallNotification[] = [];
  private readonly notificationListeners = new Set<
    (n: RpcNotificationBody) => void
  >();
  private readonly disconnectListeners = new Set<() => void>();
  onOpenRequest?: (pending: PendingOpen) => void;

  get notificationListenerCount(): number {
    return this.notificationListeners.size;
  }

  get disconnectListenerCount(): number {
    return this.disconnectListeners.size;
  }

  request<M extends AnyRpcMethod>(
    method: M,
    params: MessageInitShape<M["request"]>,
    options?: { signal?: AbortSignal },
  ): Promise<MessageShape<M["response"]>> {
    if (method.id !== rpcMethods.pluginCallOpen.id) {
      return Promise.reject(new Error(`unexpected method ${method.name}`));
    }
    return new Promise((resolve, reject) => {
      const pending: PendingOpen = {
        params: params as PendingOpen["params"],
        signal: options?.signal,
        resolve: resolve as PendingOpen["resolve"],
        reject,
      };
      if (options?.signal?.aborted) {
        reject(new DOMException("aborted", "AbortError"));
        return;
      }
      options?.signal?.addEventListener(
        "abort",
        () => {
          reject(new DOMException("aborted", "AbortError"));
        },
        { once: true },
      );
      this.openRequests.push(pending);
      this.onOpenRequest?.(pending);
    });
  }

  notify(notification: PluginCallNotification): void {
    this.sentNotifications.push(notification);
  }

  onNotification(listener: (n: RpcNotificationBody) => void): () => void {
    this.notificationListeners.add(listener);
    return () => {
      this.notificationListeners.delete(listener);
    };
  }

  onDisconnect(listener: () => void): () => void {
    this.disconnectListeners.add(listener);
    return () => {
      this.disconnectListeners.delete(listener);
    };
  }

  emitNotification(n: RpcNotificationBody): void {
    for (const listener of [...this.notificationListeners]) {
      listener(n);
    }
  }

  emitDisconnect(): void {
    for (const listener of [...this.disconnectListeners]) {
      listener();
    }
  }

  sentAcks(callId: string) {
    return this.sentNotifications.filter(
      (n) => n.case === "pluginCallAckNotification" && n.callId === callId,
    );
  }

  sentMessages(callId: string) {
    return this.sentNotifications.filter(
      (n) => n.case === "pluginCallMessagesNotification" && n.callId === callId,
    );
  }

  sentEnds(callId: string) {
    return this.sentNotifications.filter(
      (n) => n.case === "pluginCallEndNotification" && n.callId === callId,
    );
  }
}

async function flushMicrotasks(): Promise<void> {
  for (let i = 0; i < 8; i += 1) {
    await Promise.resolve();
  }
}

function surfaceInput(
  overrides: Partial<Parameters<typeof openPluginCall>[1]> = {},
) {
  return {
    conversationId: "conv-1",
    pluginSyncId: "plg-1",
    tool: "run",
    arguments: { x: 1 },
    origin: {
      kind: "surface" as const,
      placement: "tag",
      name: "demo-box",
      contentId: "m-1:0",
      userActivated: true,
    },
    ...overrides,
  };
}

describe("openPluginCall", () => {
  it("tells the caller the limits the device answered with, or null when it never opened", async () => {
    const conn = new FakePluginCallConnection();
    const call = openPluginCall(conn, surfaceInput());
    conn.openRequests[0]!.resolve(
      makeOpenResponse({
        maxMessageBytes: 10n,
        windowBytes: 100n,
        windowMessages: 2n,
      }),
    );
    await expect(call.opened).resolves.toEqual({
      maxMessageBytes: 10,
      windowBytes: 100,
      windowMessages: 2,
    });

    const refused = openPluginCall(conn, surfaceInput());
    conn.openRequests[1]!.reject(new FakeRpcError(ErrCodeInvalidParams, "no"));
    await expect(refused.opened).resolves.toBeNull();
  });

  it("Given surface and page origins, When opened, Then encodes origin without pinned and registers call_id before sending request", async () => {
    const conn = new FakePluginCallConnection();
    let seenNotificationBeforeResolve = false;

    conn.onOpenRequest = (pending) => {
      // Simulate notifications arriving synchronously while request is in flight (before open response).
      conn.emitNotification({
        case: "pluginCallMessagesNotification",
        callId: pending.params.callId!,
        messages: [{ seq: 1, type: "text", data: encoder.encode("early") }],
      });
      seenNotificationBeforeResolve = true;
    };

    const surfaceCall = openPluginCall(conn, surfaceInput());
    expect(seenNotificationBeforeResolve).toBe(true);
    expect(conn.openRequests).toHaveLength(1);
    expect(conn.openRequests[0]!.params).toMatchObject({
      callId: surfaceCall.callId,
      conversationId: "conv-1",
      pluginSyncId: "plg-1",
      tool: "run",
      origin: {
        case: "surface",
        value: {
          placement: "tag",
          name: "demo-box",
          contentId: "m-1:0",
          userActivated: true,
        },
      },
    });
    expect(decoder.decode(conn.openRequests[0]!.params.argumentsJson)).toBe(
      '{"x":1}',
    );

    const received: PluginCallMessage[] = [];
    const ends: PluginCallEnd[] = [];
    surfaceCall.onMessage((m) => received.push(m));
    surfaceCall.onEnd((e) => ends.push(e));
    expect(received).toEqual([{ type: "text", data: "early" }]);

    // Result arrives even before open response resolves.
    conn.emitNotification({
      case: "pluginCallEndNotification",
      callId: surfaceCall.callId,
      reason: "result",
      message: "",
      resultJson: encoder.encode('{"ok":true}'),
      isError: false,
      messages: 1,
    });
    expect(ends).toHaveLength(1);
    expect(ends[0]).toMatchObject({ reason: "result", isError: false });
    expect(decoder.decode(ends[0]!.resultJson)).toBe('{"ok":true}');

    // Open response arrives late: must not emit a second end, and cleans up listeners.
    conn.openRequests[0]!.resolve(makeOpenResponse({ heldOpen: false }));
    await flushMicrotasks();
    expect(ends).toHaveLength(1);
    expect(conn.notificationListenerCount).toBe(0);
    expect(conn.disconnectListenerCount).toBe(0);

    // Page origin encodes PluginCallPage.
    conn.onOpenRequest = undefined;
    const pageCall = openPluginCall(conn, {
      conversationId: "conv-1",
      pluginSyncId: "plg-1",
      tool: "inspect",
      origin: { kind: "page", callId: "tool-call-99" },
    });
    expect(conn.openRequests[1]!.params.origin).toEqual({
      case: "page",
      value: { callId: "tool-call-99" },
    });
    pageCall.close("ui_closed");
    await flushMicrotasks();
    expect(conn.notificationListenerCount).toBe(0);
    expect(conn.disconnectListenerCount).toBe(0);
  });

  it("Given unknown call_id notifications, When received, Then they are ignored", async () => {
    const conn = new FakePluginCallConnection();
    const call = openPluginCall(conn, surfaceInput());
    const received: PluginCallMessage[] = [];
    const ends: PluginCallEnd[] = [];
    call.onMessage((m) => received.push(m));
    call.onEnd((e) => ends.push(e));

    conn.openRequests[0]!.resolve(makeOpenResponse());
    await flushMicrotasks();

    conn.emitNotification({
      case: "pluginCallMessagesNotification",
      callId: "unknown-id",
      messages: [{ seq: 1, type: "text", data: encoder.encode("nope") }],
    });
    conn.emitNotification({
      case: "pluginCallEndNotification",
      callId: "unknown-id",
      reason: "canceled",
      message: "",
      resultJson: new Uint8Array(0),
      isError: false,
      messages: 0,
    });

    expect(received).toEqual([]);
    expect(ends).toEqual([]);

    call.close("canceled");
    expect(ends).toHaveLength(1);
    expect(conn.notificationListenerCount).toBe(0);
  });

  it("Given open refusal (-32107) and other RPC errors, When open fails, Then maps to exact CallCode and emits exactly one end", async () => {
    const cases: Array<{
      err: unknown;
      want: string;
      expectEndNotify: boolean;
    }> = [
      {
        err: new FakeRpcError(
          PLUGIN_CALL_REFUSED_RPC_CODE,
          "needs click",
          encoder.encode(
            JSON.stringify({ reason: "user_activation_required" }),
          ),
        ),
        want: "user_activation_required",
        expectEndNotify: false,
      },
      {
        // RelayError puts details in .raw
        err: new FakeRpcError(
          PLUGIN_CALL_REFUSED_RPC_CODE,
          "read only",
          undefined,
          {
            raw: encoder.encode(
              JSON.stringify({ reason: "session_read_only" }),
            ),
          },
        ),
        want: "session_read_only",
        expectEndNotify: false,
      },
      {
        err: new FakeRpcError(ErrCodeInvalidParams, "bad params"),
        want: "invalid_tool_args",
        expectEndNotify: false,
      },
      {
        err: new FakeRpcError(ErrCodeMethodNotFound, "old daemon"),
        want: "unavailable",
        expectEndNotify: false,
      },
      {
        err: new FakeRpcError(ErrCodePeerExecutionUnavailable, "offline"),
        want: "device_offline",
        expectEndNotify: false,
      },
      {
        err: new FakeRpcError(-1, "not sent", undefined, { notSent: true }),
        want: "device_offline",
        expectEndNotify: false,
      },
      {
        err: new FakeRpcError(-1, "broken before reply"),
        want: "outcome_unknown",
        expectEndNotify: true,
      },
    ];

    for (const tc of cases) {
      const conn = new FakePluginCallConnection();
      const call = openPluginCall(conn, surfaceInput());
      const ends: PluginCallEnd[] = [];
      call.onEnd((e) => ends.push(e));

      conn.openRequests[0]!.reject(tc.err);
      await flushMicrotasks();

      expect(ends).toHaveLength(1);
      expect(ends[0]!.reason).toBe(tc.want);
      // 执行端用调用码拒绝时原因已经说清；其余错误原样带上，宿主才能说得更具体。
      const refused =
        (tc.err as { code?: number }).code === PLUGIN_CALL_REFUSED_RPC_CODE;
      expect(ends[0]!.cause).toBe(refused ? undefined : tc.err);
      expect(conn.sentEnds(call.callId).length > 0).toBe(tc.expectEndNotify);
      expect(conn.notificationListenerCount).toBe(0);
      expect(conn.disconnectListenerCount).toBe(0);
    }
  });

  it("Given cancel while opening, When close is called before open resolves, Then aborts open, sends end notification, and ends once", async () => {
    const conn = new FakePluginCallConnection();
    const call = openPluginCall(conn, surfaceInput());
    const ends: PluginCallEnd[] = [];
    call.onEnd((e) => ends.push(e));

    expect(conn.openRequests[0]!.signal?.aborted).toBe(false);
    call.close("canceled");
    expect(conn.openRequests[0]!.signal?.aborted).toBe(true);

    await flushMicrotasks();

    expect(ends).toHaveLength(1);
    expect(ends[0]!.reason).toBe("canceled");
    expect(conn.sentEnds(call.callId)).toHaveLength(1);
    expect(conn.sentEnds(call.callId)[0]).toMatchObject({
      callId: call.callId,
      reason: "canceled",
      messages: 0,
    });
    expect(conn.notificationListenerCount).toBe(0);
    expect(conn.disconnectListenerCount).toBe(0);
  });

  it("Given disconnect, When connection drops, Then ordinary call ends with outcome_unknown and held-open call ends with connection_lost without sending end", async () => {
    const conn = new FakePluginCallConnection();
    const ordinary = openPluginCall(conn, surfaceInput({ tool: "one" }));
    const held = openPluginCall(conn, surfaceInput({ tool: "two" }));
    const opening = openPluginCall(conn, surfaceInput({ tool: "three" }));

    const ordinaryEnds: PluginCallEnd[] = [];
    const heldEnds: PluginCallEnd[] = [];
    const openingEnds: PluginCallEnd[] = [];
    ordinary.onEnd((e) => ordinaryEnds.push(e));
    held.onEnd((e) => heldEnds.push(e));
    opening.onEnd((e) => openingEnds.push(e));

    conn.openRequests[0]!.resolve(makeOpenResponse({ heldOpen: false }));
    conn.openRequests[1]!.resolve(makeOpenResponse({ heldOpen: true }));
    await flushMicrotasks();

    conn.emitDisconnect();
    await flushMicrotasks();

    expect(ordinaryEnds).toHaveLength(1);
    expect(ordinaryEnds[0]!.reason).toBe("outcome_unknown");
    expect(heldEnds).toHaveLength(1);
    expect(heldEnds[0]!.reason).toBe("connection_lost");
    expect(openingEnds).toHaveLength(1);
    expect(openingEnds[0]!.reason).toBe("outcome_unknown");

    // Disconnect never sends pluginCallEnd back to the peer.
    expect(conn.sentNotifications).toEqual([]);
    expect(conn.notificationListenerCount).toBe(0);
    expect(conn.disconnectListenerCount).toBe(0);
  });

  it("Given calls that are waiting without anything to send, When time passes, Then the connection is probed until the last call ends, so a device that vanished is noticed", async () => {
    vi.useFakeTimers();
    try {
      const conn = new FakePluginCallConnection();
      const open = () =>
        openPluginCall(conn, {
          conversationId: "conv",
          pluginSyncId: "plugin",
          tool: "slow",
          origin: { kind: "page", callId: "page" },
        });
      const opening = open();
      const ordinary = open();
      conn.openRequests[1].resolve(makeOpenResponse({ heldOpen: false }));
      await vi.advanceTimersByTimeAsync(PLUGIN_CALL_PROBE_INTERVAL_MS - 1);
      expect(conn.sentNotifications).toEqual([]);

      await vi.advanceTimersByTimeAsync(1);
      // 一条连接探一次就够，且确认的进度不前进，对端据此什么都不会多发。
      expect(conn.sentNotifications).toEqual([
        {
          case: "pluginCallAckNotification",
          callId: opening.callId,
          bytes: 0,
          messages: 0,
        },
      ]);

      opening.close();
      ordinary.close();
      const sent = conn.sentNotifications.length;
      await vi.advanceTimersByTimeAsync(PLUGIN_CALL_PROBE_INTERVAL_MS * 3);
      expect(conn.sentNotifications).toHaveLength(sent);
    } finally {
      vi.useRealTimers();
    }
  });

  it("Given a sequence gap or mismatched result message count, Then only that call ends like a disconnect", async () => {
    const conn = new FakePluginCallConnection();
    const c1 = openPluginCall(conn, surfaceInput({ tool: "gap" }));
    const c2 = openPluginCall(conn, surfaceInput({ tool: "mismatch" }));
    const healthy = openPluginCall(conn, surfaceInput({ tool: "healthy" }));

    const e1: PluginCallEnd[] = [];
    const e2: PluginCallEnd[] = [];
    const eHealthy: PluginCallEnd[] = [];
    c1.onEnd((e) => e1.push(e));
    c2.onEnd((e) => e2.push(e));
    healthy.onEnd((e) => eHealthy.push(e));

    conn.openRequests[0]!.resolve(makeOpenResponse({ heldOpen: true }));
    conn.openRequests[1]!.resolve(makeOpenResponse({ heldOpen: false }));
    conn.openRequests[2]!.resolve(makeOpenResponse({ heldOpen: true }));
    await flushMicrotasks();

    // Gap on c1 (seq 2 without seq 1) -> connection_lost (held-open) + tells peer.
    conn.emitNotification({
      case: "pluginCallMessagesNotification",
      callId: c1.callId,
      messages: [{ seq: 2, type: "text", data: encoder.encode("oops") }],
    });
    expect(e1).toHaveLength(1);
    expect(e1[0]!.reason).toBe("connection_lost");
    expect(conn.sentEnds(c1.callId)).toHaveLength(1);

    // Mismatched count on c2 (result claims 2 messages, 0 arrived) -> outcome_unknown (ordinary).
    conn.emitNotification({
      case: "pluginCallEndNotification",
      callId: c2.callId,
      reason: "result",
      message: "",
      resultJson: encoder.encode("{}"),
      isError: false,
      messages: 2,
    });
    expect(e2).toHaveLength(1);
    expect(e2[0]!.reason).toBe("outcome_unknown");

    // Healthy call is unaffected!
    expect(eHealthy).toEqual([]);
    healthy.close("canceled");
    expect(eHealthy).toHaveLength(1);
    expect(conn.notificationListenerCount).toBe(0);
  });

  it("Given inbound messages, When consumed, Then acknowledges cumulatively at threshold and always flushes remainder; overflow ends call", async () => {
    const conn = new FakePluginCallConnection();
    const call = openPluginCall(conn, surfaceInput());
    const received: string[] = [];
    const ends: PluginCallEnd[] = [];
    call.onMessage((m) => received.push(m.data));
    call.onEnd((e) => ends.push(e));

    conn.openRequests[0]!.resolve(makeOpenResponse({ heldOpen: true }));
    await flushMicrotasks();

    // Deliver 6 small messages in one notification frame:
    // threshold is 4 messages -> ack at 4, then remainder flush at 6!
    conn.emitNotification({
      case: "pluginCallMessagesNotification",
      callId: call.callId,
      messages: [1, 2, 3, 4, 5, 6].map((seq) => ({
        seq,
        type: "text",
        data: encoder.encode(`m${seq}`),
      })),
    });

    expect(received).toEqual(["m1", "m2", "m3", "m4", "m5", "m6"]);
    expect(conn.sentAcks(call.callId)).toEqual([
      {
        case: "pluginCallAckNotification",
        callId: call.callId,
        bytes: 8,
        messages: 4,
      },
      {
        case: "pluginCallAckNotification",
        callId: call.callId,
        bytes: 12,
        messages: 6,
      },
    ]);

    call.close("canceled");

    // Overflow test: consumer hasn't registered onMessage yet, 17 messages exceed 16-message window.
    const call2 = openPluginCall(conn, surfaceInput());
    const ends2: PluginCallEnd[] = [];
    call2.onEnd((e) => ends2.push(e));
    conn.openRequests[1]!.resolve(makeOpenResponse({ heldOpen: true }));
    await flushMicrotasks();

    conn.emitNotification({
      case: "pluginCallMessagesNotification",
      callId: call2.callId,
      messages: Array.from({ length: 16 }, (_, i) => ({
        seq: i + 1,
        type: "text",
        data: encoder.encode("a"),
      })),
    });
    expect(ends2).toEqual([]);
    expect(conn.sentAcks(call2.callId)).toEqual([]);

    conn.emitNotification({
      case: "pluginCallMessagesNotification",
      callId: call2.callId,
      messages: [{ seq: 17, type: "text", data: encoder.encode("b") }],
    });
    expect(ends2).toHaveLength(1);
    expect(ends2[0]!.reason).toBe("overflow");
    expect(conn.sentEnds(call2.callId)[0]).toMatchObject({
      reason: "overflow",
    });
  });

  it("Given a slow async consumer on one call, When another call receives messages, Then the slow consumer does not block it and acks only after completion", async () => {
    const conn = new FakePluginCallConnection();
    const slow = openPluginCall(conn, surfaceInput({ tool: "slow" }));
    const fast = openPluginCall(conn, surfaceInput({ tool: "fast" }));

    conn.openRequests[0]!.resolve(makeOpenResponse({ heldOpen: true }));
    conn.openRequests[1]!.resolve(makeOpenResponse({ heldOpen: true }));
    await flushMicrotasks();

    let releaseSlow!: () => void;
    const slowReceived: string[] = [];
    const fastReceived: string[] = [];

    slow.onMessage(
      (m) =>
        new Promise<void>((resolve) => {
          slowReceived.push(m.data);
          releaseSlow = resolve;
        }),
    );
    fast.onMessage((m) => fastReceived.push(m.data));

    // Notification handler must return synchronously without waiting.
    conn.emitNotification({
      case: "pluginCallMessagesNotification",
      callId: slow.callId,
      messages: [{ seq: 1, type: "text", data: encoder.encode("heavy") }],
    });
    conn.emitNotification({
      case: "pluginCallMessagesNotification",
      callId: fast.callId,
      messages: [{ seq: 1, type: "text", data: encoder.encode("quick") }],
    });

    expect(slowReceived).toEqual(["heavy"]);
    expect(conn.sentAcks(slow.callId)).toEqual([]); // Not acked yet while slow consumer is working!
    expect(fastReceived).toEqual(["quick"]);
    expect(conn.sentAcks(fast.callId)).toEqual([
      {
        case: "pluginCallAckNotification",
        callId: fast.callId,
        bytes: 5,
        messages: 1,
      },
    ]);

    // A later frame must wait for the message being handled, and must not be acked with it.
    conn.emitNotification({
      case: "pluginCallMessagesNotification",
      callId: slow.callId,
      messages: [{ seq: 2, type: "text", data: encoder.encode("later") }],
    });
    expect(slowReceived).toEqual(["heavy"]);

    releaseSlow();
    await flushMicrotasks();
    expect(slowReceived).toEqual(["heavy", "later"]);
    expect(conn.sentAcks(slow.callId)).toEqual([]);
    releaseSlow();
    await flushMicrotasks();
    expect(conn.sentAcks(slow.callId)).toEqual([
      {
        case: "pluginCallAckNotification",
        callId: slow.callId,
        bytes: 10,
        messages: 2,
      },
    ]);

    slow.close("canceled");
    fast.close("canceled");
  });

  it("Given a message that starts with U+FEFF, When it is delivered, Then the character is kept", async () => {
    const conn = new FakePluginCallConnection();
    const call = openPluginCall(conn, surfaceInput());
    conn.openRequests[0]!.resolve(makeOpenResponse({ heldOpen: true }));
    await flushMicrotasks();
    const received: string[] = [];
    call.onMessage((m) => received.push(m.data));

    conn.emitNotification({
      case: "pluginCallMessagesNotification",
      callId: call.callId,
      messages: [{ seq: 1, type: "text", data: encoder.encode("\uFEFFhello") }],
    });

    expect(received).toEqual(["\uFEFFhello"]);
    call.close("canceled");
  });

  it("Given sending on held-open calls, Then coalesces small messages, enforces UTF-8 byte limits & refusals, and shares connection window fairly across calls", async () => {
    const conn = new FakePluginCallConnection();
    const c1 = openPluginCall(conn, surfaceInput({ tool: "c1" }));
    const c2 = openPluginCall(conn, surfaceInput({ tool: "c2" }));
    const ordinary = openPluginCall(conn, surfaceInput({ tool: "ord" }));

    conn.openRequests[0]!.resolve(
      makeOpenResponse({
        heldOpen: true,
        maxMessageBytes: 6n,
        windowBytes: 20n,
        windowMessages: 2n,
        connectionWindowBytes: 20n,
        connectionWindowMessages: 2n,
      }),
    );
    conn.openRequests[1]!.resolve(
      makeOpenResponse({
        heldOpen: true,
        maxMessageBytes: 6n,
        windowBytes: 20n,
        windowMessages: 2n,
        connectionWindowBytes: 20n,
        connectionWindowMessages: 2n,
      }),
    );
    conn.openRequests[2]!.resolve(makeOpenResponse({ heldOpen: false }));
    await flushMicrotasks();

    // Refusals: not held open, binary, UTF-8 byte length > maxMessageBytes (3 CJK chars = 9 UTF-8 bytes > 6, even though .length === 3).
    await expect(
      ordinary.send({ type: "text", data: "hi" }),
    ).rejects.toMatchObject({
      name: "PluginCallError",
      code: "call_not_held_open",
    });
    await expect(c1.send({ type: "binary", data: "hi" })).rejects.toMatchObject(
      {
        name: "PluginCallError",
        code: "binary_unsupported",
      },
    );
    await expect(
      c1.send({ type: "text", data: "你好吗" }),
    ).rejects.toMatchObject({
      name: "PluginCallError",
      code: "call_message_too_large",
    });

    // Two small neighbouring messages on c1 merge into one frame (total 5 <= 6 bytes) and fill connection window (2 msgs).
    await Promise.all([
      c1.send({ type: "text", data: "aa" }),
      c1.send({ type: "text", data: "bbb" }),
    ]);
    await flushMicrotasks();

    const c1Frames = conn.sentMessages(c1.callId);
    expect(c1Frames).toHaveLength(1);
    expect(
      c1Frames[0]!.messages.map((m) => [m.seq, decoder.decode(m.data)]),
    ).toEqual([
      [1, "aa"],
      [2, "bbb"],
    ]);

    // c1's per-call window (2 msgs) is now full: a 3rd send waits until ack!
    let c1ThirdResolved = false;
    const c1Third = c1.send({ type: "text", data: "c" }).then(() => {
      c1ThirdResolved = true;
    });
    await flushMicrotasks();
    expect(c1ThirdResolved).toBe(false);

    // c2's per-call window is free, so c2.send() queues and resolves, but its frame waits on the shared connection window!
    await c2.send({ type: "text", data: "x" });
    await flushMicrotasks();
    expect(conn.sentMessages(c2.callId)).toHaveLength(0);

    // Ack 1 message on c1 -> frees 1 connection slot -> c2 (queued first on budget) gets its turn!
    conn.emitNotification({
      case: "pluginCallAckNotification",
      callId: c1.callId,
      bytes: 2,
      messages: 1,
    });
    await flushMicrotasks();
    expect(c1ThirdResolved).toBe(true);
    await c1Third;
    expect(conn.sentMessages(c2.callId)).toHaveLength(1);
    expect(
      conn
        .sentMessages(c2.callId)[0]!
        .messages.map((m) => [m.seq, decoder.decode(m.data)]),
    ).toEqual([[1, "x"]]);
    // c1's 3rd message still waits on shared budget (c1 has 1 in-flight + c2 has 1 in-flight = 2/2).
    expect(conn.sentMessages(c1.callId)).toHaveLength(1);

    // Ack c2 -> c1's 3rd message now gets sent!
    conn.emitNotification({
      case: "pluginCallAckNotification",
      callId: c2.callId,
      bytes: 1,
      messages: 1,
    });
    await flushMicrotasks();
    expect(conn.sentMessages(c1.callId)).toHaveLength(2);
    expect(
      conn
        .sentMessages(c1.callId)[1]!
        .messages.map((m) => [m.seq, decoder.decode(m.data)]),
    ).toEqual([[3, "c"]]);

    c1.close("canceled");
    c2.close("canceled");
    ordinary.close("canceled");

    await expect(
      c1.send({ type: "text", data: "after" }),
    ).rejects.toBeInstanceOf(PluginCallError);
    await expect(
      c1.send({ type: "text", data: "after" }),
    ).rejects.toMatchObject({
      code: "call_not_open",
    });
  });

  it("Given 64 open calls on a connection, When opening a 65th, Then refuses with too_many_calls without sending RPC", async () => {
    const conn = new FakePluginCallConnection();
    const calls = Array.from(
      { length: MAX_PLUGIN_CALLS_PER_CONNECTION },
      (_, i) => openPluginCall(conn, surfaceInput({ tool: `t${i}` })),
    );
    expect(conn.openRequests).toHaveLength(MAX_PLUGIN_CALLS_PER_CONNECTION);

    const overflow = openPluginCall(conn, surfaceInput({ tool: "overflow" }));
    const ends: PluginCallEnd[] = [];
    overflow.onEnd((e) => ends.push(e));

    expect(ends).toHaveLength(1);
    expect(ends[0]!.reason).toBe("too_many_calls");
    expect(conn.openRequests).toHaveLength(MAX_PLUGIN_CALLS_PER_CONNECTION);

    // Closing one frees a slot.
    calls[0]!.close("canceled");
    const next = openPluginCall(conn, surfaceInput({ tool: "next" }));
    expect(conn.openRequests).toHaveLength(MAX_PLUGIN_CALLS_PER_CONNECTION + 1);

    next.close("canceled");
    for (const c of calls.slice(1)) c.close("canceled");
    expect(conn.notificationListenerCount).toBe(0);
    expect(conn.disconnectListenerCount).toBe(0);
  });
});
