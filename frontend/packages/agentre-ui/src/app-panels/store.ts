import * as React from "react";

import { decodeProgramAppId } from "../apps/program-app-id";
import type { AppControlAction, AppView } from "../apps/types";
import type { PluginDeviceOption } from "../plugins/types";
import type { SlotId } from "../tool-window";
import { SLOT_IDS, asRecord } from "../tool-window/layout-model";

import type { AppPanelsPort } from "./ports";

/** 加到右侧的一个应用。 */
export type AppPanelEntry = {
  /** 见 appPanelKey。 */
  app: string;
  /** 用户挪过才有；没有就用应用声明的默认位置。 */
  slot?: SlotId;
  /** 固定到哪台设备（指纹）；没有就跟随会话所在设备。 */
  device?: string;
};

export type AppPanelsState = {
  /** error 只在手上一份清单都没有时出现；之后读失败保留原来那份。 */
  status: "loading" | "ready" | "error";
  apps: readonly AppView[];
  devices: readonly PluginDeviceOption[];
  /** 每个范围（一个项目一份，没有项目的对话合用一份）加了哪些应用，按添加次序。 */
  entries: Readonly<Record<string, readonly AppPanelEntry[]>>;
  /** 要求重新加载的次数，按内容的常驻 key 记。 */
  reloads: Readonly<Record<string, number>>;
};

/** 应用面板的数据与记忆。一个账号一份，所有对话共用。 */
export type AppPanels = {
  port: AppPanelsPort;
  getState: () => AppPanelsState;
  subscribe: (listener: () => void) => () => void;
  /** 有人在看时保持清单最新；返回的函数表示不看了。 */
  watch: () => () => void;
  refresh: () => Promise<void>;
  control: (app: AppView, action: AppControlAction) => Promise<void>;
  /** 加到这个范围；已经加过的保持原样。 */
  add: (scope: string, entry: AppPanelEntry) => void;
  remove: (scope: string, app: string) => void;
  /** null = 回到应用声明的默认位置。 */
  setSlot: (scope: string, app: string, slot: SlotId | null) => void;
  /** null = 跟随会话所在设备。 */
  setDevice: (scope: string, app: string, device: string | null) => void;
  reload: (contentKey: string) => void;
};

/** 同一个程序应用装在几台设备上只算一个；网页应用按自己的 id。 */
export function appPanelKey(app: AppView): string {
  return app.kind === "web"
    ? `web:${app.id}`
    : programAppKey(decodeProgramAppId(app.id)?.rawAppId ?? app.id);
}

/** 按清单里的 id 认程序应用，与装在哪台设备无关。 */
export function programAppKey(manifestId: string): string {
  return `program:${manifestId}`;
}

export function createAppPanels({
  port,
  storage,
  storageKey,
}: {
  port: AppPanelsPort;
  /** 加了哪些应用存在哪；null = 不持久化。 */
  storage: Pick<Storage, "getItem" | "setItem"> | null;
  storageKey: string;
}): AppPanels {
  const listeners = new Set<() => void>();
  let state: AppPanelsState = {
    status: "loading",
    apps: [],
    devices: [],
    entries: readEntries(storage, storageKey),
    reloads: {},
  };
  const set = (next: Partial<AppPanelsState>) => {
    state = { ...state, ...next };
    for (const listener of listeners) listener();
  };

  let watchers = 0;
  let stopWatching: (() => void) | undefined;
  let inFlight: Promise<void> | null = null;
  let again = false;

  const load = async () => {
    do {
      again = false;
      if (state.status === "error") set({ status: "loading" });
      try {
        const [apps, devices] = await Promise.all([
          port.listApps(),
          port.listDevices(),
        ]);
        set({ status: "ready", apps, devices });
      } catch {
        if (state.status !== "ready") set({ status: "error" });
      }
    } while (again);
  };
  // 读到一半又变了：读完再读一次，中间再多的通知也只多读这一次。
  const refresh = () => {
    if (inFlight) again = true;
    else {
      inFlight = load().finally(() => {
        inFlight = null;
      });
    }
    return inFlight;
  };

  const edit = (
    scope: string,
    update: (entries: readonly AppPanelEntry[]) => readonly AppPanelEntry[],
  ) => {
    const entries = {
      ...state.entries,
      [scope]: update(state.entries[scope] ?? []),
    };
    set({ entries });
    try {
      storage?.setItem(storageKey, JSON.stringify(entries));
    } catch {
      // 存不进去（配额 / 隐私模式）时仍在内存里生效。
    }
  };
  const patch = (scope: string, app: string, next: Partial<AppPanelEntry>) =>
    edit(scope, (entries) =>
      entries.map((e) => (e.app === app ? { ...e, ...next } : e)),
    );

  return {
    port,
    getState: () => state,
    subscribe: (listener) => {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    watch: () => {
      if (watchers++ === 0) {
        stopWatching = port.onChanged(() => void refresh());
        void refresh();
      }
      let watching = true;
      return () => {
        if (!watching) return;
        watching = false;
        if (--watchers === 0) stopWatching?.();
      };
    },
    refresh,
    control: async (app, action) => {
      const updated = await port.controlApp(app.id, action);
      set({ apps: state.apps.map((a) => (a.id === updated.id ? updated : a)) });
    },
    add: (scope, entry) =>
      edit(scope, (entries) =>
        entries.some((e) => e.app === entry.app)
          ? entries
          : [...entries, entry],
      ),
    remove: (scope, app) =>
      edit(scope, (entries) => entries.filter((e) => e.app !== app)),
    setSlot: (scope, app, slot) =>
      patch(scope, app, { slot: slot ?? undefined }),
    setDevice: (scope, app, device) =>
      patch(scope, app, { device: device ?? undefined }),
    reload: (contentKey) =>
      set({
        reloads: {
          ...state.reloads,
          [contentKey]: (state.reloads[contentKey] ?? 0) + 1,
        },
      }),
  };
}

export function useAppPanelsState<T>(
  panels: AppPanels,
  selector: (state: AppPanelsState) => T,
): T {
  const getSnapshot = () => selector(panels.getState());
  return React.useSyncExternalStore(panels.subscribe, getSnapshot, getSnapshot);
}

function readEntries(
  storage: Pick<Storage, "getItem"> | null,
  key: string,
): Record<string, AppPanelEntry[]> {
  let saved: unknown;
  try {
    saved = JSON.parse(storage?.getItem(key) ?? "null");
  } catch {
    return {};
  }
  const out: Record<string, AppPanelEntry[]> = {};
  for (const [scope, list] of Object.entries(asRecord(saved))) {
    if (Array.isArray(list)) out[scope] = list.flatMap(readEntry);
  }
  return out;
}

function readEntry(raw: unknown): AppPanelEntry[] {
  const { app, slot, device } = asRecord(raw);
  if (typeof app !== "string" || app === "") return [];
  return [
    {
      app,
      slot: SLOT_IDS.find((id) => id === slot),
      device: typeof device === "string" && device ? device : undefined,
    },
  ];
}
