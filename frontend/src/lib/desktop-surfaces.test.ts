import { beforeEach, describe, expect, it, vi } from "vitest";

const eventHandlers = vi.hoisted(
  () => new Map<string, Set<(...args: unknown[]) => void>>(),
);

const appMocks = vi.hoisted(() => ({
  ListPluginSurfaces: vi.fn(),
  ReadPluginUIFile: vi.fn(),
  AttachPluginCallPage: vi.fn(),
  OpenPluginCall: vi.fn(),
  SendPluginCall: vi.fn(),
  AckPluginCall: vi.fn(),
  CancelPluginCall: vi.fn(),
  LogClient: vi.fn(),
}));

const runtimeMocks = vi.hoisted(() => ({
  EventsOn: vi.fn((event: string, cb: (...args: unknown[]) => void) => {
    let set = eventHandlers.get(event);
    if (!set) {
      set = new Set();
      eventHandlers.set(event, set);
    }
    set.add(cb);
    return () => {
      set?.delete(cb);
    };
  }),
}));

vi.mock("../../wailsjs/go/app/App", () => appMocks);
vi.mock("../../wailsjs/runtime/runtime", () => runtimeMocks);

import {
  attachDesktopPluginCallPage,
  createDesktopSurfacesPort,
  createScopedSurfacesPort,
  desktopSurfaces,
  resetDesktopPluginCallPageForTest,
} from "./desktop-surfaces";
import { useSessionMetaStore } from "@/stores/session-meta-store";

function emitEvent(event: string, ...args: unknown[]) {
  for (const cb of eventHandlers.get(event) ?? []) {
    cb(...args);
  }
}

async function flushMicrotasks() {
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
}

const LIMITS = { maxMessageBytes: 10, windowBytes: 100, windowMessages: 2 };

beforeEach(() => {
  eventHandlers.clear();
  appMocks.ListPluginSurfaces.mockReset();
  appMocks.ReadPluginUIFile.mockReset();
  appMocks.AttachPluginCallPage.mockReset().mockResolvedValue("page-1");
  appMocks.OpenPluginCall.mockReset().mockResolvedValue({
    heldOpen: false,
    ...LIMITS,
  });
  appMocks.SendPluginCall.mockReset().mockResolvedValue(undefined);
  appMocks.AckPluginCall.mockReset().mockResolvedValue(undefined);
  appMocks.CancelPluginCall.mockReset().mockResolvedValue(undefined);
  appMocks.LogClient.mockReset().mockResolvedValue(undefined);
  runtimeMocks.EventsOn.mockClear();
  resetDesktopPluginCallPageForTest();
  useSessionMetaStore.getState().__reset();
});

describe("desktopSurfaces", () => {
  it("exports a stable singleton SurfacesPort object", () => {
    expect(desktopSurfaces).toBeDefined();
    expect(typeof desktopSurfaces.registry.getSnapshot).toBe("function");
    expect(typeof desktopSurfaces.registry.subscribe).toBe("function");
    expect(typeof desktopSurfaces.loadFile).toBe("function");
  });

  it("Given enabled UI plugins, When subscribed and plugins:changed fires on install/config/update/disable, Then snapshot updates only on real changes and preserves identity otherwise", async () => {
    const hashV1 = "a".repeat(64);
    const assetHash = "b".repeat(64);
    const hashV2 = "c".repeat(64);

    const v1 = [
      {
        syncId: "plg-quill",
        key: "quill-ui",
        version: "1.0.0",
        entryHash: hashV1,
        claims: [
          { placement: "tag", name: "quill" },
          { placement: "fence", name: "spark" },
        ],
        actions: ["message", "expand", "unknown-future-action"],
        domains: ["https://api.quill.example"],
        assets: { "assets/lib.js": assetHash },
        config: { density: "compact" },
      },
    ];

    appMocks.ListPluginSurfaces.mockResolvedValueOnce(v1)
      // 无关的 plugins:changed（返回内容逐项一致的新对象）：不得换快照、不得通知。
      .mockResolvedValueOnce(structuredClone(v1))
      // 配置更新：快照换新并通知。
      .mockResolvedValueOnce([
        { ...structuredClone(v1[0]), config: { density: "comfortable" } },
      ])
      // 版本升级：快照换新并通知。
      .mockResolvedValueOnce([
        {
          ...structuredClone(v1[0]),
          version: "2.0.0",
          entryHash: hashV2,
          config: { density: "comfortable" },
        },
      ])
      // 停用插件：登记表变空并通知。
      .mockResolvedValueOnce([]);

    const port = createDesktopSurfacesPort();
    const initialSnap = port.registry.getSnapshot();
    expect(initialSnap.isEmpty).toBe(true);
    expect(port.registry.getSnapshot()).toBe(initialSnap);

    const listener = vi.fn();
    const unsubscribe = port.registry.subscribe(listener);
    await flushMicrotasks();

    expect(runtimeMocks.EventsOn).toHaveBeenCalledWith(
      "plugins:changed",
      expect.any(Function),
    );
    expect(listener).toHaveBeenCalledTimes(1);

    const snap1 = port.registry.getSnapshot();
    expect(snap1).not.toBe(initialSnap);
    const tagEntry = snap1.get("tag", "quill");
    expect(tagEntry).toEqual({
      pluginKey: "quill-ui",
      version: "1.0.0",
      entryHash: hashV1,
      ref: {
        actions: ["message", "expand"],
        domains: ["https://api.quill.example"],
        assets: { "assets/lib.js": assetHash },
        config: { density: "compact" },
      },
    });
    expect(snap1.get("fence", "SPARK")?.pluginKey).toBe("quill-ui");

    // 触发无变化的 plugins:changed：快照引用必须保持不变且不重复通知。
    emitEvent("plugins:changed");
    await flushMicrotasks();
    expect(port.registry.getSnapshot()).toBe(snap1);
    expect(listener).toHaveBeenCalledTimes(1);

    // 触发配置变化：通知并更新 config。
    emitEvent("plugins:changed");
    await flushMicrotasks();
    const snap2 = port.registry.getSnapshot();
    expect(snap2).not.toBe(snap1);
    expect(snap2.get("tag", "quill")?.ref.config).toEqual({
      density: "comfortable",
    });
    expect(listener).toHaveBeenCalledTimes(2);

    // 触发版本更新：通知并更新 version 与 entryHash。
    emitEvent("plugins:changed");
    await flushMicrotasks();
    const snap3 = port.registry.getSnapshot();
    expect(snap3).not.toBe(snap2);
    expect(snap3.get("tag", "quill")?.version).toBe("2.0.0");
    expect(snap3.get("tag", "quill")?.entryHash).toBe(hashV2);
    expect(listener).toHaveBeenCalledTimes(3);

    // 触发停用：登记表清空并通知。
    emitEvent("plugins:changed");
    await flushMicrotasks();
    const snap4 = port.registry.getSnapshot();
    expect(snap4.isEmpty).toBe(true);
    expect(listener).toHaveBeenCalledTimes(4);

    // 取消最后一个订阅后，事件监听被注销。
    unsubscribe();
    expect(eventHandlers.get("plugins:changed")?.size ?? 0).toBe(0);
  });

  it("Given loadFile is called with plugin and hash, Then it calls ReadPluginUIFile without any path, decodes base64 into ArrayBuffer, and rejects non-string payloads", async () => {
    const port = createDesktopSurfacesPort();
    const entryHash = "a".repeat(64);
    const plugin = {
      pluginKey: "quill-ui",
      version: "1.0.0",
      entryHash,
      ref: { actions: [], domains: [], assets: {}, config: {} },
    };

    // Wails 运行时把 Go []byte 序列化成 base64 字符串。
    appMocks.ReadPluginUIFile.mockResolvedValueOnce(btoa("<html>hi</html>"));
    const buf1 = await port.loadFile(plugin, entryHash);
    expect(appMocks.ReadPluginUIFile).toHaveBeenCalledWith(
      "quill-ui",
      entryHash,
    );
    expect(new TextDecoder().decode(buf1)).toBe("<html>hi</html>");

    // 非字符串载荷直接报错，不做兼容猜测。
    appMocks.ReadPluginUIFile.mockResolvedValueOnce([111, 107]);
    await expect(port.loadFile(plugin, "b".repeat(64))).rejects.toThrow(
      "unexpected UI file payload",
    );

    // 后端报错时照实 reject。
    appMocks.ReadPluginUIFile.mockRejectedValueOnce(new Error("hash mismatch"));
    await expect(port.loadFile(plugin, "c".repeat(64))).rejects.toThrow(
      "hash mismatch",
    );
  });
});

describe("desktopSurfaces.openCall", () => {
  const samplePlugin = {
    pluginKey: "quill-ui",
    version: "1.0.0",
    entryHash: "a".repeat(64),
    ref: {
      actions: ["call" as const],
      domains: [],
      assets: {},
      config: {},
    },
  };

  async function loadedPort() {
    appMocks.ListPluginSurfaces.mockResolvedValueOnce([
      {
        syncId: "plg-quill",
        key: "quill-ui",
        version: "1.0.0",
        entryHash: "a".repeat(64),
        claims: [{ placement: "tag", name: "quill" }],
        actions: ["call"],
        domains: [],
        assets: {},
        config: {},
      },
    ]);
    const port = createDesktopSurfacesPort();
    const off = port.registry.subscribe(() => {});
    await flushMicrotasks();
    off();
    useSessionMetaStore.getState().setMeta(7, {
      agentId: 1,
      agentName: "A",
      agentColor: "blue",
      title: "t",
      conversationId: "conv-7",
    });
    return port;
  }

  it("Given a page load, When attachDesktopPluginCallPage is called even without opening any surface, Then AttachPluginCallPage runs once per page load and again after reload", async () => {
    appMocks.AttachPluginCallPage.mockResolvedValueOnce(
      "page-load-1",
    ).mockResolvedValueOnce("page-load-2");

    await expect(attachDesktopPluginCallPage()).resolves.toBe("page-load-1");
    await expect(attachDesktopPluginCallPage()).resolves.toBe("page-load-1");
    expect(appMocks.AttachPluginCallPage).toHaveBeenCalledTimes(1);

    // Simulate page reload.
    resetDesktopPluginCallPageForTest();
    await expect(attachDesktopPluginCallPage()).resolves.toBe("page-load-2");
    expect(appMocks.AttachPluginCallPage).toHaveBeenCalledTimes(2);
  });

  it("Given an ordinary call, When opened, Then it generates a host UUID callId, registers listener before Ack(0), delivers the result, and cleans up the listener", async () => {
    const port = await loadedPort();
    const order: string[] = [];
    runtimeMocks.EventsOn.mockImplementationOnce(
      (event: string, cb: (...args: unknown[]) => void) => {
        order.push(`listen:${event}`);
        let set = eventHandlers.get(event);
        if (!set) {
          set = new Set();
          eventHandlers.set(event, set);
        }
        set.add(cb);
        return () => {
          set?.delete(cb);
        };
      },
    );
    appMocks.AckPluginCall.mockImplementationOnce(
      async (id: string, seq: number) => {
        order.push(`ack:${id}:${seq}`);
      },
    );

    const handle = port.openCall!({
      sessionId: 7,
      plugin: samplePlugin,
      surface: {
        placement: "tag",
        name: "quill",
        contentId: "1:tag:quill:0:abc",
      },
      tool: "inspect",
      arguments: { id: 42 },
      userActivated: true,
    });
    const ends: unknown[] = [];
    handle.onMessage(() => {});
    handle.onEnd((e) => ends.push(e));
    await flushMicrotasks();

    expect(appMocks.OpenPluginCall).toHaveBeenCalledTimes(1);
    const req = appMocks.OpenPluginCall.mock.calls[0]![0];
    expect(req.pageId).toBe("page-1");
    expect(req.callId).toMatch(
      /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i,
    );
    expect(req.conversationId).toBe("conv-7");
    expect(req.pluginSyncId).toBe("plg-quill");
    expect(req.surface).toEqual({
      placement: "tag",
      name: "quill",
      contentId: "1:tag:quill:0:abc",
    });
    expect(req.tool).toBe("inspect");
    expect(req.userActivated).toBe(true);
    expect(order).toEqual([
      `listen:plugin:call:${req.callId}`,
      `ack:${req.callId}:0`,
    ]);

    emitEvent(`plugin:call:${req.callId}`, {
      seq: 1,
      end: { reason: "result", result: { ok: true, count: 3 } },
    });
    expect(ends).toEqual([{ ok: true, result: { ok: true, count: 3 } }]);
    // Listener cleaned up; late events ignored.
    expect(eventHandlers.get(`plugin:call:${req.callId}`)?.size ?? 0).toBe(0);
    emitEvent(`plugin:call:${req.callId}`, {
      seq: 2,
      end: { reason: "plugin_error", message: "late" },
    });
    expect(ends).toHaveLength(1);
  });

  it("Given a held-open call, When events arrive out of order and messages are sent back-to-back, Then events deliver in seq order, ack happens only after the page took them, and sends are serialized", async () => {
    const port = await loadedPort();
    appMocks.OpenPluginCall.mockResolvedValueOnce({
      heldOpen: true,
      ...LIMITS,
    });

    const handle = port.openCall!({
      sessionId: 7,
      plugin: samplePlugin,
      surface: {
        placement: "tag",
        name: "quill",
        contentId: "1:tag:quill:0:abc",
      },
      tool: "stream",
      arguments: {},
      userActivated: false,
    });
    await flushMicrotasks();
    const callId = appMocks.OpenPluginCall.mock.calls[0]![0].callId as string;
    await expect(handle.opened).resolves.toEqual(LIMITS);

    // Emit seq 2 before seq 1, and BEFORE onMessage is registered: must NOT ack yet.
    emitEvent(`plugin:call:${callId}`, {
      seq: 2,
      message: { type: "text", data: "second" },
    });
    emitEvent(`plugin:call:${callId}`, {
      seq: 1,
      message: { type: "text", data: "first" },
    });
    // Duplicate seq 1 must be ignored.
    emitEvent(`plugin:call:${callId}`, {
      seq: 1,
      message: { type: "text", data: "dup-first" },
    });
    expect(appMocks.AckPluginCall).toHaveBeenCalledTimes(1); // only Ack(0)

    const trace: string[] = [];
    appMocks.AckPluginCall.mockImplementation(
      async (_id: string, seq: number) => {
        trace.push(`ack:${seq}`);
      },
    );

    handle.onMessage((msg) => {
      trace.push(`msg:${msg.data}`);
    });
    // Both messages delivered in order BEFORE acking seq 2.
    expect(trace).toEqual(["msg:first", "msg:second", "ack:2"]);

    // Serialized sends: second send waits until first SendPluginCall resolves.
    let resolveFirst!: () => void;
    appMocks.SendPluginCall.mockImplementationOnce(
      () =>
        new Promise<void>((resolve) => {
          resolveFirst = resolve;
        }),
    ).mockResolvedValueOnce(undefined);

    const p1 = handle.send({ type: "text", data: "a" });
    const p2 = handle.send({ type: "text", data: "b" });
    await flushMicrotasks();
    expect(appMocks.SendPluginCall).toHaveBeenCalledTimes(1);
    expect(appMocks.SendPluginCall).toHaveBeenNthCalledWith(
      1,
      callId,
      expect.objectContaining({ type: "text", data: "a" }),
    );

    resolveFirst();
    await Promise.all([p1, p2]);
    expect(appMocks.SendPluginCall).toHaveBeenCalledTimes(2);
    expect(appMocks.SendPluginCall).toHaveBeenNthCalledWith(
      2,
      callId,
      expect.objectContaining({ type: "text", data: "b" }),
    );

    const ends: unknown[] = [];
    handle.onEnd((e) => ends.push(e));
    handle.close("canceled");
    expect(appMocks.CancelPluginCall).toHaveBeenCalledWith(callId, false);
    emitEvent(`plugin:call:${callId}`, {
      seq: 3,
      end: { reason: "canceled", message: "user canceled" },
    });
    expect(ends).toHaveLength(1);
    expect(ends[0]).toMatchObject({ ok: false, error: { kind: "canceled" } });
  });

  it("Given a cancel while OpenPluginCall is still pending, When open rejects or resolves, Then CancelPluginCall is sent and the page receives exactly one end", async () => {
    const port = await loadedPort();
    let rejectOpen!: (err: Error) => void;
    appMocks.OpenPluginCall.mockImplementationOnce(
      () =>
        new Promise((_, reject) => {
          rejectOpen = reject;
        }),
    );

    const handle = port.openCall!({
      sessionId: 7,
      plugin: samplePlugin,
      surface: {
        placement: "tag",
        name: "quill",
        contentId: "1:tag:quill:0:abc",
      },
      tool: "slow",
      arguments: {},
      userActivated: true,
    });
    const ends: unknown[] = [];
    handle.onEnd((e) => ends.push(e));
    await flushMicrotasks();
    const callId = appMocks.OpenPluginCall.mock.calls[0]![0].callId as string;

    handle.close("ui_closed");
    expect(appMocks.CancelPluginCall).toHaveBeenCalledWith(callId, true);

    rejectOpen(new Error("agentre-plugin:ui_closed cancelled while opening"));
    await flushMicrotasks();

    expect(ends).toHaveLength(1);
    expect(ends[0]).toMatchObject({ ok: false, error: { kind: "ui_closed" } });
    expect(eventHandlers.get(`plugin:call:${callId}`)?.size ?? 0).toBe(0);

    // Also when OpenPluginCall resolves after cancel was already requested.
    let resolveOpen!: (val: typeof LIMITS & { heldOpen: boolean }) => void;
    appMocks.OpenPluginCall.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveOpen = resolve;
        }),
    );
    const h2 = port.openCall!({
      sessionId: 7,
      plugin: samplePlugin,
      surface: {
        placement: "tag",
        name: "quill",
        contentId: "1:tag:quill:0:abc",
      },
      tool: "slow2",
      arguments: {},
      userActivated: true,
    });
    const ends2: unknown[] = [];
    h2.onEnd((e) => ends2.push(e));
    await flushMicrotasks();
    const callId2 = appMocks.OpenPluginCall.mock.calls[1]![0].callId as string;

    h2.close("canceled");
    expect(appMocks.CancelPluginCall).toHaveBeenCalledWith(callId2, false);
    resolveOpen({ heldOpen: true, ...LIMITS });
    await flushMicrotasks();
    emitEvent(`plugin:call:${callId2}`, {
      seq: 1,
      end: { reason: "canceled", message: "cancelled" },
    });
    expect(ends2).toHaveLength(1);
    expect(ends2[0]).toMatchObject({ ok: false, error: { kind: "canceled" } });
    expect(eventHandlers.get(`plugin:call:${callId2}`)?.size ?? 0).toBe(0);
  });

  it("Given every backend end reason on the event stream, Then each delivers its mapped category and safe message and cleans up its listener", async () => {
    const port = await loadedPort();
    const reasons = [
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
    ] as const;

    for (const reason of reasons) {
      appMocks.OpenPluginCall.mockClear();
      const handle = port.openCall!({
        sessionId: 7,
        plugin: samplePlugin,
        surface: {
          placement: "tag",
          name: "quill",
          contentId: "1:tag:quill:0:abc",
        },
        tool: "check",
        arguments: {},
        userActivated: true,
      });
      const ends: Array<{
        ok: boolean;
        error?: { kind: string; message: string };
      }> = [];
      handle.onEnd((e) => ends.push(e));
      await flushMicrotasks();
      const callId = appMocks.OpenPluginCall.mock.calls[0]![0].callId as string;

      emitEvent(`plugin:call:${callId}`, {
        seq: 1,
        end: { reason, message: "dial tcp 10.0.0.99:7456 sha256:secret" },
      });
      expect(ends).toHaveLength(1);
      expect(ends[0]?.ok).toBe(false);
      expect(ends[0]?.error?.kind).toBe(reason);
      expect(ends[0]?.error?.message.length).toBeGreaterThan(0);
      expect(ends[0]?.error?.message).not.toContain("10.0.0.99");
      expect(ends[0]?.error?.message).not.toContain("sha256:");
      expect(eventHandlers.get(`plugin:call:${callId}`)?.size ?? 0).toBe(0);
    }
  });

  it("Given OpenPluginCall rejects or throws synchronously, Then the page gets exactly one end without leaking internal addresses", async () => {
    const port = await loadedPort();
    appMocks.OpenPluginCall.mockRejectedValueOnce(
      new Error("agentre-plugin:device_offline dial tcp 10.0.0.42:7456"),
    );

    const h1 = port.openCall!({
      sessionId: 7,
      plugin: samplePlugin,
      surface: {
        placement: "tag",
        name: "quill",
        contentId: "1:tag:quill:0:abc",
      },
      tool: "ping",
      arguments: {},
      userActivated: true,
    });
    const ends1: Array<{
      ok: boolean;
      error?: { kind: string; message: string };
    }> = [];
    h1.onEnd((e) => ends1.push(e));
    await flushMicrotasks();
    expect(ends1).toHaveLength(1);
    expect(ends1[0]?.ok).toBe(false);
    expect(ends1[0]?.error?.kind).toBe("device_offline");
    await expect(h1.opened).resolves.toBeNull();
    expect(ends1[0]?.error?.message).not.toContain("10.0.0.42");

    // Synchronous throw inside OpenPluginCall.
    appMocks.OpenPluginCall.mockImplementationOnce(() => {
      throw new Error("sync boom 192.168.0.1");
    });
    const h2 = port.openCall!({
      sessionId: 7,
      plugin: samplePlugin,
      surface: {
        placement: "tag",
        name: "quill",
        contentId: "1:tag:quill:0:abc",
      },
      tool: "ping",
      arguments: {},
      userActivated: true,
    });
    const ends2: Array<{
      ok: boolean;
      error?: { kind: string; message: string };
    }> = [];
    h2.onEnd((e) => ends2.push(e));
    await flushMicrotasks();
    expect(ends2).toHaveLength(1);
    expect(ends2[0]?.error?.kind).toBe("plugin_error");
    expect(ends2[0]?.error?.message).not.toContain("192.168.0.1");
  });

  it("Given a scoped port for a peer tab, When opening a call and then disposing on switch/unmount, Then deviceFingerprint is sent and active calls are cancelled with uiClosed=true", async () => {
    const base = await loadedPort();
    const scoped = createScopedSurfacesPort(base, {
      conversationId: "peer-conv-9",
      deviceFingerprint: "sha256:remote-box",
    });

    const handle = scoped.port.openCall!({
      sessionId: -1,
      plugin: samplePlugin,
      surface: {
        placement: "tag",
        name: "quill",
        contentId: "2:tag:quill:0:def",
      },
      tool: "status",
      arguments: {},
      userActivated: false,
    });
    handle.onEnd(() => {});
    await flushMicrotasks();

    const req = appMocks.OpenPluginCall.mock.calls[0]![0];
    expect(req.conversationId).toBe("peer-conv-9");
    expect(req.deviceFingerprint).toBe("sha256:remote-box");

    scoped.dispose();
    expect(appMocks.CancelPluginCall).toHaveBeenCalledWith(req.callId, true);
  });

  it("Given a segment could not be shown in a session, When reported, Then agentre.log gets the plugin and the reason", () => {
    vi.spyOn(console, "warn").mockImplementation(() => {});
    const { port } = createScopedSurfacesPort(createDesktopSurfacesPort(), {
      conversationId: "conv-1",
    });
    const failure = {
      sessionId: 42,
      messageId: 2,
      pluginKey: "cards",
      version: "0.1.0",
      surface: "tag:card",
      stage: "init" as const,
      message: "Script error.",
    };

    port.reportFailure!(failure);

    expect(appMocks.LogClient).toHaveBeenCalledExactlyOnceWith({
      level: "warn",
      scope: "desktop-surfaces",
      message: "plugin surface failed",
      fields: failure,
    });
  });
});
