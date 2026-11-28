// 设备页的另一半取数（spec 2026-11-25「设备页」）：账号设备顺序与本机优先开关
// （device_pref）、各设备上报的情况（device_facts）、引擎配置名（设备情况里的端点按引擎
// 配置 sync_id 报）。配对行与账号清单仍由 useRemoteDevices 负责。
import { useCallback, useEffect, useRef, useState } from "react";

import {
  GetDeviceCLIPath,
  ListDeviceFacts,
  ListDevicePrefs,
  ListEngineProfiles,
  RefreshDeviceFacts,
  ReorderDevices,
  SetDeviceCLIPath,
  SetDeviceLocalFirst,
  UpdateDeviceLabels,
} from "../../../../wailsjs/go/app/App";
import type {
  device_facts_svc,
  device_pref_svc,
} from "../../../../wailsjs/go/models";

export type DevicePageState = {
  /** 账号设备顺序；null = 没读到（不能拖、不画开关）。 */
  prefs: device_pref_svc.DeviceItem[] | null;
  localFirst: boolean;
  facts: device_facts_svc.DeviceFactsView[];
  engineNames: ReadonlyMap<string, string>;
};

const EMPTY: DevicePageState = {
  prefs: null,
  localFirst: true,
  facts: [],
  engineNames: new Map(),
};

export function useDevicePage() {
  const [state, setState] = useState<DevicePageState>(EMPTY);
  const sequence = useRef(0);

  const loadPrefs = useCallback(async () => {
    const seq = ++sequence.current;
    try {
      const res = await ListDevicePrefs();
      if (seq !== sequence.current) return;
      setState((s) => ({
        ...s,
        prefs: res?.items ?? [],
        localFirst: res?.localFirst ?? true,
      }));
    } catch {
      if (seq === sequence.current) setState((s) => ({ ...s, prefs: null }));
    }
  }, []);

  const loadFacts = useCallback(async () => {
    try {
      const facts = (await ListDeviceFacts()) ?? [];
      setState((s) => ({ ...s, facts }));
    } catch {
      // 读不到就保留上一份：设备离线后界面仍显示最后一次上报。
    }
  }, []);

  const loadEngineNames = useCallback(async () => {
    try {
      const res = await ListEngineProfiles();
      const names = new Map<string, string>();
      for (const p of res?.items ?? []) {
        if (p.syncId) names.set(p.syncId, p.name);
      }
      setState((s) => ({ ...s, engineNames: names }));
    } catch {
      // 认不出的端点写「已删除的引擎配置」之外没有别的退路，不阻塞设备页。
    }
  }, []);

  const reload = useCallback(async () => {
    await Promise.all([loadPrefs(), loadFacts(), loadEngineNames()]);
  }, [loadPrefs, loadFacts, loadEngineNames]);

  useEffect(() => {
    void reload();
    const onFocus = () => void reload();
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [reload]);

  const reorder = useCallback(
    async (order: string[]) => {
      // 先按新顺序画出来，写完再以后端的有效顺序为准（失败时也回到后端那一份）。
      setState((s) => {
        if (!s.prefs) return s;
        const byFP = new Map(s.prefs.map((p) => [p.fingerprint, p] as const));
        const next = order.flatMap((fp) => {
          const p = byFP.get(fp);
          return p ? [p] : [];
        });
        const rest = s.prefs.filter((p) => !order.includes(p.fingerprint));
        return { ...s, prefs: [...next, ...rest] };
      });
      try {
        await ReorderDevices(order);
      } finally {
        await loadPrefs();
      }
    },
    [loadPrefs],
  );

  const setLocalFirst = useCallback(
    async (on: boolean) => {
      setState((s) => ({ ...s, localFirst: on }));
      try {
        await SetDeviceLocalFirst(on);
      } finally {
        await loadPrefs();
      }
    },
    [loadPrefs],
  );

  const saveLabels = useCallback(
    async (fingerprint: string, labels: string[]) => {
      await UpdateDeviceLabels({ deviceFingerprint: fingerprint, labels });
      await loadPrefs();
    },
    [loadPrefs],
  );

  const getCLIPath = useCallback(
    async (fingerprint: string, runtimeType: string) =>
      (await GetDeviceCLIPath({
        runtimeType,
        deviceFingerprint: fingerprint,
      })) ?? "",
    [],
  );

  const setCLIPath = useCallback(
    async (fingerprint: string, runtimeType: string, cliPath: string) => {
      await SetDeviceCLIPath({
        runtimeType,
        deviceFingerprint: fingerprint,
        cliPath,
      });
    },
    [],
  );

  const refreshFacts = useCallback(async (fingerprint: string) => {
    const view = await RefreshDeviceFacts(fingerprint);
    if (!view) return;
    setState((s) => ({
      ...s,
      facts: s.facts.some((f) => f.fingerprint === view.fingerprint)
        ? s.facts.map((f) => (f.fingerprint === view.fingerprint ? view : f))
        : [...s.facts, view],
    }));
  }, []);

  return {
    ...state,
    reload,
    reorder,
    setLocalFirst,
    saveLabels,
    getCLIPath,
    setCLIPath,
    refreshFacts,
  };
}
