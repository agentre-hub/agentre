import {
  SurfaceRegistry,
  type SurfaceAction,
  type SurfaceClaim,
  type SurfacePlugin,
  type SurfacePluginInput,
  type SurfacesPort,
} from "@agentre-hub/agentre-ui";

import { ListPluginSurfaces, ReadPluginUIFile } from "../../wailsjs/go/app/App";
import type { plugin_svc } from "../../wailsjs/go/models";
import { EventsOn } from "../../wailsjs/runtime/runtime";

const PLUGINS_CHANGED_EVENT = "plugins:changed";

const VALID_SURFACE_ACTIONS = new Set<SurfaceAction>([
  "message",
  "open-link",
  "call",
  "expand",
  "draft",
  "text",
]);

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

/**
 * 构造桌面端界面插件宿主接入（`SurfacesPort`）：
 * - 复用插件页的 `plugins:changed` 事件，安装、启停、更新与改配置后重拉当前生效登记表；
 * - 登记表内容未变时保持同一个 `SurfaceRegistry` 引用且不触发通知；
 * - `loadFile` 仅传递插件标识与内容哈希，不向后端传任何路径。
 */
export function createDesktopSurfacesPort(): SurfacesPort {
  let snapshot: SurfaceRegistry<SurfacePlugin> =
    SurfaceRegistry.empty<SurfacePlugin>();
  let fingerprint = "[]";
  let seq = 0;
  let stopEvent: (() => void) | undefined;
  const listeners = new Set<() => void>();

  const load = async () => {
    const current = ++seq;
    let rows: readonly plugin_svc.PluginSurfaceView[] | null;
    try {
      rows = await ListPluginSurfaces();
    } catch {
      return;
    }
    if (current !== seq) return;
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

  return {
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
  };
}

/** 桌面端的界面插件接入：模块级稳定实例，供转录按端口对象缓存界面文件。 */
export const desktopSurfaces: SurfacesPort = createDesktopSurfacesPort();
