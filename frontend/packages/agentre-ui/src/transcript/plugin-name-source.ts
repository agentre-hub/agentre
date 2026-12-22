import type { PluginNameSource } from "./ports";

/**
 * 插件键 → 显示名，供转录把插件工具写成「插件名 · 工具名」。第一处用到时才读插件列表，
 * 之后宿主说插件有变化就重读；没人看了就停掉订阅。取数与变化信号由宿主给。
 */
export function createPluginNameSource({
  list,
  onChanged,
}: {
  list: () => Promise<readonly { key: string; name: string }[] | null>;
  onChanged: (listener: () => void) => () => void;
}): PluginNameSource {
  let names: ReadonlyMap<string, string> = new Map();
  let seq = 0;
  let stop: (() => void) | undefined;
  const listeners = new Set<() => void>();

  const load = async () => {
    const current = ++seq;
    let rows: readonly { key: string; name: string }[] | null;
    try {
      rows = await list();
    } catch {
      // 读不到就继续用手上的名字：界面会写插件键，不影响工具行本身。
      return;
    }
    if (current !== seq) return;
    names = new Map((rows ?? []).map((row) => [row.key, row.name]));
    listeners.forEach((listener) => listener());
  };

  return {
    getSnapshot: () => names,
    subscribe(listener) {
      listeners.add(listener);
      if (!stop) {
        stop = onChanged(() => void load());
        void load();
      }
      return () => {
        listeners.delete(listener);
        if (listeners.size === 0) {
          stop?.();
          stop = undefined;
        }
      };
    },
  };
}
