// 设备页的另一半取数（spec 2026-11-25「设备页」）：账号设备顺序与本机优先开关
// （device_pref）、各设备上报的情况（device_facts）、引擎配置名与项目（设备情况里的端点与
// 项目路径都按 sync_id 报）。配对行与账号清单仍由 useRemoteDevices 负责。
import { useCallback, useEffect, useRef, useState } from "react";

import {
  GetDeviceCLIPath,
  Info,
  ListDeviceFacts,
  ListDevicePrefs,
  ListEngineProfiles,
  ProjectClearLocalPath,
  ProjectListTree,
  ProjectLocationList,
  ProjectLocationRemove,
  ProjectLocationUpsert,
  ProjectSetLocalPath,
  RefreshDeviceFacts,
  ReorderDevices,
  SetDeviceCLIPath,
  SetDeviceLocalFirst,
  UpdateDeviceLabels,
} from "../../../../wailsjs/go/app/App";
import { Environment } from "../../../../wailsjs/runtime/runtime";
import type {
  app,
  device_facts_svc,
  device_pref_svc,
} from "../../../../wailsjs/go/models";

/** 设备上报的项目路径按 project_sync_id 认回这台电脑上的项目。 */
export type DevicePageProject = { id: number; name: string };

/**
 * 这台桌面端为某台配对 agentred 记下的项目路径（project_locations，与项目设置里同一份）。
 * agentred 不上报路径，所以设备页上它的路径只能从这里来。
 */
export type DevicePageHeldPath = { project_sync_id: string; path: string };

export type DevicePageState = {
  /** 账号设备顺序；null = 没读到（不能拖、不画开关）。 */
  prefs: device_pref_svc.DeviceItem[] | null;
  localFirst: boolean;
  facts: device_facts_svc.DeviceFactsView[];
  engineNames: ReadonlyMap<string, string>;
  /** 项目 sync_id → 这台电脑上的项目。 */
  projects: ReadonlyMap<string, DevicePageProject>;
  /** 设备指纹 → 这台桌面端为它记下的项目路径（只有配对的 agentred 有）。 */
  heldPaths: ReadonlyMap<string, readonly DevicePageHeldPath[]>;
  /**
   * 这台桌面端自己的版本与系统（未登录账号时本机那一行没有账号清单可读）。系统写成
   * GOOS/GOARCH，与登录时自报给 server 的同一种写法；读不出时为空串。
   */
  self: { version: string; platform: string };
};

const EMPTY: DevicePageState = {
  prefs: null,
  localFirst: true,
  facts: [],
  engineNames: new Map(),
  projects: new Map(),
  heldPaths: new Map(),
  self: { version: "", platform: "" },
};

function indexProjects(
  nodes: app.ProjectTreeNode[] | null | undefined,
  out: Map<string, DevicePageProject>,
) {
  for (const n of nodes ?? []) {
    if (n.project?.syncId) {
      out.set(n.project.syncId, { id: n.project.id, name: n.project.name });
    }
    indexProjects(n.children, out);
  }
  return out;
}

async function orNull<T>(read: () => Promise<T>): Promise<T | null> {
  try {
    return await read();
  } catch {
    return null;
  }
}

export function useDevicePage() {
  const [state, setState] = useState<DevicePageState>(EMPTY);
  // 每个读各有一格序号：聚焦重读、写后重读会让同一份读重叠，先发的晚回不能盖住新的。
  const sequence = useRef(0);
  const factsSequence = useRef(0);
  const heldPathsSequence = useRef(0);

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
    const seq = ++factsSequence.current;
    try {
      const facts = (await ListDeviceFacts()) ?? [];
      if (seq !== factsSequence.current) return;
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

  // 项目位置表只能按项目读：每个项目读一次，按设备指纹归拢。读不到的项目就少那几行。
  const loadHeldPaths = useCallback(
    async (projects: ReadonlyMap<string, DevicePageProject>) => {
      const seq = ++heldPathsSequence.current;
      const held = new Map<string, DevicePageHeldPath[]>();
      await Promise.all(
        [...projects].map(async ([syncId, p]) => {
          const locs = await orNull(() => ProjectLocationList(p.id));
          for (const l of locs ?? []) {
            if (!l.deviceFingerprint || !l.path) continue;
            const rows = held.get(l.deviceFingerprint) ?? [];
            rows.push({ project_sync_id: syncId, path: l.path });
            held.set(l.deviceFingerprint, rows);
          }
        }),
      );
      if (seq !== heldPathsSequence.current) return;
      setState((s) => ({ ...s, heldPaths: held }));
    },
    [],
  );

  const loadProjects = useCallback(async () => {
    try {
      const projects = indexProjects(await ProjectListTree(), new Map());
      setState((s) => ({ ...s, projects }));
      await loadHeldPaths(projects);
    } catch {
      // 认不出的项目只显示路径，不阻塞设备页。
    }
  }, [loadHeldPaths]);

  const loadSelf = useCallback(async () => {
    // 浏览器预览没有 Wails runtime：读不出就只是少了版本与系统那两格。
    const [info, env] = await Promise.all([
      orNull(() => Info()),
      orNull(() => Environment()),
    ]);
    const version = info?.version?.trim() ?? "";
    const platform =
      env?.platform && env.arch ? `${env.platform}/${env.arch}` : "";
    setState((s) => ({ ...s, self: { version, platform } }));
  }, []);

  const reload = useCallback(async () => {
    await Promise.all([
      loadPrefs(),
      loadFacts(),
      loadEngineNames(),
      loadProjects(),
    ]);
  }, [loadPrefs, loadFacts, loadEngineNames, loadProjects]);

  // 版本与系统在这次运行里不会变，取一次就够。
  useEffect(() => {
    void loadSelf();
  }, [loadSelf]);

  useEffect(() => {
    void reload();
    const onFocus = () => void reload();
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [reload]);

  // order 是页面显示的顺序（本机优先开着时本机在最前）：本机在账号顺序里的位置由
  // ReorderDevices 那一侧保住，这里不必另算账号顺序。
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

  // 本机项目路径与项目设置是同一份数据（projects.path）：写完立刻重探本机，让展开区显示
  // 新路径，不等下一次上报。
  const setProjectPath = useCallback(
    async (fingerprint: string, projectSyncId: string, path: string) => {
      const project = state.projects.get(projectSyncId);
      if (!project) throw new Error(`unknown project ${projectSyncId}`);
      if (path === "") await ProjectClearLocalPath(project.id);
      else await ProjectSetLocalPath({ id: project.id, path });
      await refreshFacts(fingerprint).catch(() => {});
    },
    [state.projects, refreshFacts],
  );

  // 配对 agentred 的项目路径写进这台桌面端的项目位置表（项目设置里同一份）：pairedId 是
  // 配对行的数字 id；空串 = 去掉。写完重读那一份，不等 agentred 上报（它不报路径）。
  const setHeldProjectPath = useCallback(
    async (pairedId: number, projectSyncId: string, path: string) => {
      const project = state.projects.get(projectSyncId);
      if (!project) throw new Error(`unknown project ${projectSyncId}`);
      if (path === "")
        await ProjectLocationRemove(project.id, String(pairedId));
      else await ProjectLocationUpsert(project.id, String(pairedId), path);
      await loadHeldPaths(state.projects);
    },
    [state.projects, loadHeldPaths],
  );

  return {
    ...state,
    setHeldProjectPath,
    reload,
    reorder,
    setLocalFirst,
    saveLabels,
    getCLIPath,
    setCLIPath,
    refreshFacts,
    setProjectPath,
  };
}
