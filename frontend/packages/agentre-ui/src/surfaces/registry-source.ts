/**
 * 可订阅的界面插件登记表数据源工厂：
 * - 仅在存在监听者时订阅宿主变更信号并触发刷新；
 * - 内容未变时保持同一个 `SurfaceRegistry` 引用且不通知；
 * - 刷新失败时保留上一份可用登记表，晚到的过期响应一律忽略；
 * - `dispose()` 注销监听、清空登记表并作废所有在途响应。
 */

import {
  normalizeSurfacePlugins,
  type SurfacePluginRow,
} from "./normalize-plugin";
import type { SurfacePlugin, SurfaceRegistrySource } from "./port";
import { SurfaceRegistry } from "./registry";

export interface DisposableSurfaceRegistrySource extends SurfaceRegistrySource {
  dispose(): void;
}

export interface CreateSurfaceRegistrySourceOptions {
  /** 拉取最新的一批插件行；失败时保留上一份可用登记表。 */
  fetchRows: () => Promise<
    readonly (SurfacePluginRow | null | undefined)[] | null | undefined
  >;
  /** 订阅宿主变更信号并在变化时调用 `refresh`；返回注销函数。 */
  subscribeChanges: (refresh: () => void) => (() => void) | void;
  /** 允许的最高界面接口版本，透传给 `normalizeSurfacePlugins`。 */
  maxApiVersion?: number;
}

export function createSurfaceRegistrySource(
  options: CreateSurfaceRegistrySourceOptions,
): DisposableSurfaceRegistrySource {
  let snapshot: SurfaceRegistry<SurfacePlugin> =
    SurfaceRegistry.empty<SurfacePlugin>();
  let fingerprint = "[]";
  let seq = 0;
  let disposed = false;
  let stopChanges: (() => void) | null = null;
  const listeners = new Set<() => void>();

  const load = async () => {
    if (disposed) return;
    const current = ++seq;
    let rows:
      | readonly (SurfacePluginRow | null | undefined)[]
      | null
      | undefined;
    try {
      rows = await options.fetchRows();
    } catch {
      return;
    }
    if (disposed || current !== seq) return;
    const inputs = normalizeSurfacePlugins(rows, {
      maxApiVersion: options.maxApiVersion,
    });
    const nextFingerprint = JSON.stringify(inputs);
    if (nextFingerprint === fingerprint) return;
    fingerprint = nextFingerprint;
    snapshot =
      inputs.length === 0
        ? SurfaceRegistry.empty<SurfacePlugin>()
        : SurfaceRegistry.fromPlugins<SurfacePlugin>(inputs);
    for (const listener of [...listeners]) {
      listener();
    }
  };

  const attachChanges = (): (() => void) => {
    try {
      const off = options.subscribeChanges(() => {
        void load();
      });
      return typeof off === "function" ? off : () => {};
    } catch {
      return () => {};
    }
  };

  const detachChanges = () => {
    const off = stopChanges;
    stopChanges = null;
    if (!off) return;
    try {
      off();
    } catch {
      // 忽略宿主注销异常。
    }
  };

  return {
    getSnapshot: () => snapshot,
    subscribe(listener) {
      if (disposed) return () => {};
      listeners.add(listener);
      if (!stopChanges) {
        stopChanges = attachChanges();
        void load();
      }
      return () => {
        listeners.delete(listener);
        if (listeners.size === 0) {
          detachChanges();
        }
      };
    },
    dispose() {
      if (disposed) return;
      disposed = true;
      seq += 1;
      detachChanges();
      listeners.clear();
      snapshot = SurfaceRegistry.empty<SurfacePlugin>();
      fingerprint = "[]";
    },
  };
}
