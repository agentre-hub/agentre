import {
  SurfaceRegistry,
  type OpenSurfaceCallInput,
  type SurfaceAction,
  type SurfaceCallEnd,
  type SurfaceCallHandle,
  type SurfaceCallMessage,
  type SurfaceClaim,
  type SurfacePlugin,
  type SurfacePluginInput,
  type SurfacesPort,
} from "@agentre-hub/agentre-ui";

import { useSessionMetaStore } from "@/stores/session-meta-store";

import {
  AckPluginCall,
  AttachPluginCallPage,
  CancelPluginCall,
  ListPluginSurfaces,
  OpenPluginCall,
  ReadPluginUIFile,
  SendPluginCall,
} from "../../wailsjs/go/app/App";
import { plugin_svc, plugingate } from "../../wailsjs/go/models";
import { EventsOn } from "../../wailsjs/runtime/runtime";
import {
  SurfaceCallSendError,
  toSurfaceCallEnd,
  toSurfaceCallEndFromError,
  toSurfaceCallSendError,
} from "./plugin-call-errors";
import { decodePluginPageResultJson } from "./plugin-page-errors";

const PLUGINS_CHANGED_EVENT = "plugins:changed";
const PLUGIN_CALL_EVENT_PREFIX = "plugin:call:";

const VALID_SURFACE_ACTIONS = new Set<SurfaceAction>([
  "message",
  "open-link",
  "call",
  "expand",
  "draft",
  "text",
]);

interface PluginCallEventPayload {
  seq?: number;
  message?: { type?: string; data?: string };
  end?: {
    reason?: string;
    message?: string;
    result?: unknown;
    isError?: boolean;
  };
}

export interface SurfaceCallTarget {
  conversationId?: string;
  deviceFingerprint?: string;
}

const CALL_TARGET_OVERRIDE = Symbol("desktopSurfaceCallTarget");

interface DesktopSurfacesPortInternal extends SurfacesPort {
  [CALL_TARGET_OVERRIDE]?: (
    input: OpenSurfaceCallInput,
    target: SurfaceCallTarget,
  ) => SurfaceCallHandle;
}

let pageIdPromise: Promise<string> | null = null;

/**
 * 登记当前窗口的一次页面加载；每次页面加载只调一次 `AttachPluginCallPage`，
 * 即使从未打开任何界面插件也会结束上一次加载留下的调用。
 */
export function attachDesktopPluginCallPage(): Promise<string> {
  if (!pageIdPromise) {
    let raw: Promise<string>;
    try {
      raw = Promise.resolve(AttachPluginCallPage());
    } catch (error) {
      return Promise.reject(error);
    }
    const pending = raw.catch((error) => {
      if (pageIdPromise === pending) pageIdPromise = null;
      throw error;
    });
    pageIdPromise = pending;
  }
  return pageIdPromise;
}

/** 仅供测试模拟页面重新加载时清空模块级 pageId 缓存。 */
export function resetDesktopPluginCallPageForTest(): void {
  pageIdPromise = null;
}

function generateCallId(): string {
  if (
    typeof crypto !== "undefined" &&
    typeof crypto.randomUUID === "function"
  ) {
    return crypto.randomUUID();
  }
  return "xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx".replace(/[xy]/g, (ch) => {
    const r = Math.floor(Math.random() * 16);
    const v = ch === "x" ? r : (r & 0x3) | 0x8;
    return v.toString(16);
  });
}

function isSurfaceAction(value: string): value is SurfaceAction {
  return VALID_SURFACE_ACTIONS.has(value as SurfaceAction);
}

function isSurfaceClaim(
  claim: plugin_svc.PluginUIClaimView | undefined,
): claim is SurfaceClaim {
  return Boolean(
    claim &&
    (claim.placement === "tag" || claim.placement === "fence") &&
    claim.name,
  );
}

function sortedEntries(
  record: Record<string, string> | undefined,
): Record<string, string> {
  if (!record) return {};
  const keys = Object.keys(record).sort();
  const out: Record<string, string> = {};
  for (const key of keys) {
    out[key] = record[key]!;
  }
  return out;
}

function toSurfaceInputs(
  rows: readonly plugin_svc.PluginSurfaceView[] | null | undefined,
): SurfacePluginInput<SurfacePlugin>[] {
  if (!rows?.length) return [];
  const inputs: SurfacePluginInput<SurfacePlugin>[] = [];
  for (const row of rows) {
    if (!row || !row.key || !row.entryHash) continue;
    const claims: SurfaceClaim[] = (row.claims ?? [])
      .filter(isSurfaceClaim)
      .map((c) => ({ placement: c.placement, name: c.name }));
    if (claims.length === 0) continue;

    inputs.push({
      pluginKey: row.key,
      version: row.version,
      entryHash: row.entryHash,
      enabled: true,
      claims,
      ref: {
        actions: (row.actions ?? []).filter(isSurfaceAction),
        domains: [...(row.domains ?? [])],
        assets: sortedEntries(row.assets),
        config: sortedEntries(row.config),
      },
    });
  }
  return inputs;
}

/**
 * 解码 Wails 绑定返回的 Go `[]byte`：Go `encoding/json` 跨 IPC 恒为 base64 字符串。
 */
function decodeWailsBytes(raw: unknown): ArrayBuffer {
  if (typeof raw !== "string") {
    throw new Error("unexpected UI file payload");
  }
  const binary = atob(raw);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i += 1) {
    bytes[i] = binary.charCodeAt(i);
  }
  return bytes.buffer;
}

function openDesktopPluginCall(
  input: OpenSurfaceCallInput,
  pluginSyncId: string,
  target: SurfaceCallTarget,
): SurfaceCallHandle {
  const callId = generateCallId();
  const conversationId =
    target.conversationId?.trim() ||
    useSessionMetaStore
      .getState()
      .metas.get(input.sessionId)
      ?.conversationId?.trim() ||
    "";
  const deviceFingerprint = target.deviceFingerprint?.trim() || undefined;

  let messageListener: ((message: SurfaceCallMessage) => void) | null = null;
  let endListener: ((end: SurfaceCallEnd) => void) | null = null;
  const pendingMessages: Array<{ seq: number; message: SurfaceCallMessage }> =
    [];
  let pendingEnd: SurfaceCallEnd | null = null;
  let ended = false;
  let cancelRequested: "canceled" | "ui_closed" | null = null;
  let openInvoked = false;
  let stopEvent: (() => void) | undefined;

  let expectedSeq = 1;
  const reorderBuffer = new Map<number, PluginCallEventPayload>();

  let resolveOpenReady!: () => void;
  let rejectOpenReady!: (error: Error) => void;
  const openReady = new Promise<void>((resolve, reject) => {
    resolveOpenReady = resolve;
    rejectOpenReady = reject;
  });
  // 防止无人调用 send 时 openReady reject 变成未处理异常。
  openReady.catch(() => {});

  let sendChain: Promise<void> = Promise.resolve();

  const cleanupListener = () => {
    if (!stopEvent) return;
    const off = stopEvent;
    stopEvent = undefined;
    try {
      off();
    } catch {
      // 忽略运行时注销异常。
    }
  };

  const finish = (end: SurfaceCallEnd) => {
    if (ended) return;
    ended = true;
    cleanupListener();
    reorderBuffer.clear();
    rejectOpenReady(new SurfaceCallSendError("call_not_open"));
    if (endListener) {
      const listener = endListener;
      listener(end);
    } else {
      pendingEnd = end;
    }
  };

  const ackSeq = (seq: number) => {
    try {
      void Promise.resolve(AckPluginCall(callId, seq)).catch(() => {});
    } catch {
      // 忽略确认异常；后端会在结束或断线时收尾。
    }
  };

  const deliverPendingMessages = () => {
    if (!messageListener || pendingMessages.length === 0) return;
    let highestAck = 0;
    while (pendingMessages.length > 0 && !ended) {
      const item = pendingMessages.shift()!;
      messageListener(item.message);
      highestAck = Math.max(highestAck, item.seq);
    }
    if (highestAck > 0 && !ended) {
      ackSeq(highestAck);
    }
  };

  const processOrderedEvents = () => {
    let highestAck = 0;
    while (!ended && reorderBuffer.has(expectedSeq)) {
      const seq = expectedSeq;
      const ev = reorderBuffer.get(seq)!;
      reorderBuffer.delete(seq);
      expectedSeq += 1;

      if (ev.end) {
        if (highestAck > 0) {
          ackSeq(highestAck);
        }
        if (ev.end.reason === "result") {
          const decoded = decodePluginPageResultJson(ev.end.result);
          finish({ ok: true, result: decoded ?? null });
        } else {
          finish(toSurfaceCallEnd(ev.end.reason));
        }
        return;
      }

      if (
        ev.message &&
        ev.message.type === "text" &&
        typeof ev.message.data === "string"
      ) {
        const msg: SurfaceCallMessage = { type: "text", data: ev.message.data };
        if (messageListener) {
          messageListener(msg);
          highestAck = seq;
        } else {
          pendingMessages.push({ seq, message: msg });
        }
      }
    }
    if (highestAck > 0 && !ended) {
      ackSeq(highestAck);
    }
  };

  const handleEvent = (raw: unknown) => {
    if (ended || typeof raw !== "object" || raw === null) return;
    const ev = raw as PluginCallEventPayload;
    const seq =
      typeof ev.seq === "number" && Number.isInteger(ev.seq) ? ev.seq : 0;
    if (seq <= 0 || seq < expectedSeq) return;
    if (!reorderBuffer.has(seq)) {
      reorderBuffer.set(seq, ev);
    }
    processOrderedEvents();
  };

  const requestCancel = (reason: "canceled" | "ui_closed") => {
    const uiClosed = reason === "ui_closed";
    try {
      void Promise.resolve(CancelPluginCall(callId, uiClosed)).catch(() => {
        finish(toSurfaceCallEnd(reason));
      });
    } catch {
      finish(toSurfaceCallEnd(reason));
    }
  };

  const start = async () => {
    if (!conversationId || !pluginSyncId) {
      finish(toSurfaceCallEnd("unavailable"));
      return;
    }

    let pageId: string;
    try {
      pageId = await attachDesktopPluginCallPage();
    } catch (error) {
      finish(toSurfaceCallEndFromError(error, "unavailable"));
      return;
    }

    if (ended) return;
    if (cancelRequested) {
      finish(toSurfaceCallEnd(cancelRequested));
      return;
    }

    try {
      const off = EventsOn(PLUGIN_CALL_EVENT_PREFIX + callId, handleEvent);
      stopEvent = typeof off === "function" ? off : () => {};
    } catch (error) {
      finish(toSurfaceCallEndFromError(error, "plugin_error"));
      return;
    }

    openInvoked = true;
    try {
      await OpenPluginCall(
        plugin_svc.OpenPluginCallInput.createFrom({
          pageId,
          callId,
          conversationId,
          pluginSyncId,
          surface: plugin_svc.PluginCallSurface.createFrom({
            placement: input.surface.placement,
            name: input.surface.name,
            contentId: input.surface.contentId,
          }),
          tool: input.tool,
          arguments: (input.arguments ?? {}) as unknown as number[],
          userActivated: input.userActivated,
          ...(deviceFingerprint ? { deviceFingerprint } : {}),
        }),
      );
    } catch (error) {
      finish(
        toSurfaceCallEndFromError(error, cancelRequested ?? "plugin_error"),
      );
      return;
    }

    if (ended) {
      cleanupListener();
      return;
    }

    resolveOpenReady();

    if (cancelRequested) {
      requestCancel(cancelRequested);
    }
    ackSeq(0);
  };

  void start();

  return {
    onMessage(listener) {
      messageListener = listener;
      deliverPendingMessages();
    },
    onEnd(listener) {
      endListener = listener;
      if (pendingEnd) {
        const end = pendingEnd;
        pendingEnd = null;
        listener(end);
      }
    },
    send(message) {
      if (ended) {
        return Promise.reject(new SurfaceCallSendError("call_not_open"));
      }
      const run = sendChain
        .catch(() => {})
        .then(async () => {
          await openReady;
          if (ended) {
            throw new SurfaceCallSendError("call_not_open");
          }
          try {
            await SendPluginCall(
              callId,
              plugingate.CallMessage.createFrom({
                type: message.type,
                data: message.data,
              }),
            );
          } catch (error) {
            throw toSurfaceCallSendError(error);
          }
        });
      sendChain = run.catch(() => {});
      return run;
    },
    close(reason = "canceled") {
      if (ended || cancelRequested !== null) return;
      cancelRequested = reason;
      if (openInvoked) {
        requestCancel(reason);
      } else {
        finish(toSurfaceCallEnd(reason));
      }
    },
  };
}

/**
 * 构造桌面端界面插件宿主接入（`SurfacesPort`）：
 * - 复用插件页的 `plugins:changed` 事件，安装、启停、更新与改配置后重拉当前生效登记表；
 * - 登记表内容未变时保持同一个 `SurfaceRegistry` 引用且不触发通知；
 * - `loadFile` 仅传递插件标识与内容哈希，不向后端传任何路径；
 * - `openCall` 经 `AttachPluginCallPage` / `OpenPluginCall` / `SendPluginCall` / `AckPluginCall` /
 *   `CancelPluginCall` 与 `plugin:call:<callId>` 事件流完成双向调用。
 */
export function createDesktopSurfacesPort(): SurfacesPort {
  let snapshot: SurfaceRegistry<SurfacePlugin> =
    SurfaceRegistry.empty<SurfacePlugin>();
  let fingerprint = "[]";
  let seq = 0;
  let stopEvent: (() => void) | undefined;
  const listeners = new Set<() => void>();
  const syncIdByKey = new Map<string, string>();

  const load = async () => {
    const current = ++seq;
    let rows: readonly plugin_svc.PluginSurfaceView[] | null;
    try {
      rows = await ListPluginSurfaces();
    } catch {
      return;
    }
    if (current !== seq) return;
    for (const row of rows ?? []) {
      if (row?.key && row?.syncId) {
        syncIdByKey.set(row.key, row.syncId);
      }
    }
    const inputs = toSurfaceInputs(rows);
    const nextFingerprint = JSON.stringify(inputs);
    if (nextFingerprint === fingerprint) return;
    fingerprint = nextFingerprint;
    snapshot =
      inputs.length === 0
        ? SurfaceRegistry.empty<SurfacePlugin>()
        : SurfaceRegistry.fromPlugins<SurfacePlugin>(inputs);
    listeners.forEach((listener) => listener());
  };

  const attachEvent = () => {
    try {
      const off = EventsOn(PLUGINS_CHANGED_EVENT, () => {
        void load();
      });
      return typeof off === "function" ? off : () => {};
    } catch {
      return () => {};
    }
  };

  const openWithTarget = (
    input: OpenSurfaceCallInput,
    target: SurfaceCallTarget,
  ): SurfaceCallHandle => {
    const syncId = syncIdByKey.get(input.plugin.pluginKey) ?? "";
    return openDesktopPluginCall(input, syncId, target);
  };

  const port: DesktopSurfacesPortInternal = {
    registry: {
      getSnapshot: () => snapshot,
      subscribe(listener) {
        listeners.add(listener);
        if (!stopEvent) {
          stopEvent = attachEvent();
          void load();
        }
        return () => {
          listeners.delete(listener);
          if (listeners.size === 0) {
            stopEvent?.();
            stopEvent = undefined;
          }
        };
      },
    },
    async loadFile(plugin, hash) {
      const raw = await ReadPluginUIFile(plugin.pluginKey, hash);
      return decodeWailsBytes(raw);
    },
    openCall(input) {
      return openWithTarget(input, {});
    },
    [CALL_TARGET_OVERRIDE]: openWithTarget,
  };

  return port;
}

/**
 * 为单个会话或对端标签页派生带目标（conversationId / deviceFingerprint）的 `SurfacesPort`，
 * 并在切换会话或卸载时以 `ui_closed` 结束仍未收尾的调用。
 */
export function createScopedSurfacesPort(
  base: SurfacesPort,
  target: SurfaceCallTarget,
): { port: SurfacesPort; dispose: () => void } {
  const openTarget = (base as DesktopSurfacesPortInternal)[
    CALL_TARGET_OVERRIDE
  ];
  const active = new Set<SurfaceCallHandle>();

  const track = (handle: SurfaceCallHandle): SurfaceCallHandle => {
    active.add(handle);
    return {
      onMessage: (listener) => handle.onMessage(listener),
      onEnd: (listener) => {
        handle.onEnd((end) => {
          active.delete(handle);
          listener(end);
        });
      },
      send: (message) => handle.send(message),
      close: (reason) => handle.close(reason),
    };
  };

  const port: SurfacesPort = {
    registry: base.registry,
    loadFile: (plugin, hash) => base.loadFile(plugin, hash),
    ...(base.openCall
      ? {
          openCall: (input: OpenSurfaceCallInput) =>
            track(
              openTarget ? openTarget(input, target) : base.openCall!(input),
            ),
        }
      : {}),
  };

  return {
    port,
    dispose() {
      const handles = [...active];
      active.clear();
      for (const handle of handles) {
        handle.close("ui_closed");
      }
    },
  };
}

/** 桌面端的界面插件接入：模块级稳定实例，供转录按端口对象缓存界面文件。 */
export const desktopSurfaces: SurfacesPort = createDesktopSurfacesPort();
