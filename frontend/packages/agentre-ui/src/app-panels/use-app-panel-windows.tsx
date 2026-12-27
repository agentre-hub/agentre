import * as React from "react";

import type { AppView } from "../apps/types";
import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { PluginIcon } from "../plugins/plugin-icon";
import type {
  ToolWindowDefinition,
  ToolWindowIcon,
  ToolWindowLayoutStore,
} from "../tool-window";

import type { AppPanelProps } from "./app-panel";
import { AppPanelDeviceMenu } from "./app-panel-device-menu";
import {
  appCopies,
  resolveAppPanelTarget,
  type AppPanelDevice,
} from "./panel-status";
import { useAppPanelsState, type AppPanelEntry, type AppPanels } from "./store";

/** 应用离开画面后，页面与连接保留这么久。 */
const KEEP_ALIVE_MS = 5 * 60_000;

const NO_ENTRIES: readonly AppPanelEntry[] = [];

/** 应用在右侧栏里的窗口 id。 */
export function appPanelWindowId(appKey: string): string {
  return `app:${appKey}`;
}

/**
 * 这条对话右侧的应用窗口。清单里找不到的应用（已删除）不出窗口，记录留着，回来后照旧。
 */
export function useAppPanelWindows({
  panels,
  scope,
  sessionDevice,
  layout,
  renderPanel,
}: {
  panels: AppPanels;
  /** 应用按它分开记：一个项目一份，没有项目的对话合用一份。null = 还不知道属于哪份。 */
  scope: string | null;
  /** 会话所在设备。 */
  sessionDevice: AppPanelDevice;
  /** 窗口所在的布局，移除应用时关掉它的窗口。 */
  layout: ToolWindowLayoutStore;
  /** 内容渲染在常驻层里，读不到对话页的 context。 */
  renderPanel: (
    props: Omit<AppPanelProps, "onOpenSettings">,
  ) => React.ReactNode;
}): ToolWindowDefinition[] {
  const { t } = useUiTranslation();
  const entries = useAppPanelsState(panels, (s) =>
    scope === null ? NO_ENTRIES : (s.entries[scope] ?? NO_ENTRIES),
  );
  const apps = useAppPanelsState(panels, (s) => s.apps);
  const devices = useAppPanelsState(panels, (s) => s.devices);
  const used = entries.length > 0;
  React.useEffect(() => (used ? panels.watch() : undefined), [panels, used]);

  const { fingerprint, name } = sessionDevice;
  return React.useMemo(() => {
    if (scope === null) return [];
    const session = { fingerprint, name };
    return entries.flatMap((entry): ToolWindowDefinition[] => {
      const copies = appCopies(apps, entry.app);
      if (copies.length === 0) return [];
      const id = appPanelWindowId(entry.app);
      const web = copies[0].kind === "web";
      const target = web
        ? null
        : resolveAppPanelTarget(
            copies,
            devices,
            entry.device ? { fingerprint: entry.device, name: "" } : session,
          );
      const app = target?.app ?? copies[0];
      const contentKey = target ? `${id}@${target.fingerprint}` : id;
      return [
        {
          id,
          label: app.name,
          icon: appIcon(entry.app, app),
          running: target?.online && target.app?.state === "running",
          keepAlive: { key: contentKey, idleMs: KEEP_ALIVE_MS },
          placement: {
            slot: entry.slot ?? app.panel?.defaultSlot ?? "rightTop",
            onMove: (slot) => panels.setSlot(scope, entry.app, slot),
          },
          titleExtra: target ? (
            <AppPanelDeviceMenu
              target={target}
              pinned={entry.device}
              sessionDeviceName={
                resolveAppPanelTarget(copies, devices, session).name
              }
              copies={copies}
              onChange={(device) => panels.setDevice(scope, entry.app, device)}
            />
          ) : undefined,
          menuItems: [
            ...(web
              ? []
              : [
                  {
                    label: t("appPanels.reload"),
                    onSelect: () => panels.reload(contentKey),
                  },
                ]),
            {
              label: t("appPanels.remove"),
              onSelect: () => {
                layout.getState().hide(id);
                panels.remove(scope, entry.app);
              },
            },
          ],
          content: renderPanel({
            panels,
            appKey: entry.app,
            device: target
              ? { fingerprint: target.fingerprint, name: target.name }
              : null,
            contentKey,
            onUseDevice: (device) => panels.setDevice(scope, entry.app, device),
          }),
        },
      ];
    });
  }, [
    panels,
    scope,
    entries,
    apps,
    devices,
    fingerprint,
    name,
    layout,
    renderPanel,
    t,
  ]);
}

// 图标是组件，换了引用就整个重挂（图片会闪一下）：同一个应用一直用同一个，名称或图标变了才换。
const icons = new Map<
  string,
  { name: string; icon: string | undefined; component: ToolWindowIcon }
>();

function appIcon(key: string, { name, icon }: AppView): ToolWindowIcon {
  const known = icons.get(key);
  if (known && known.name === name && known.icon === icon) {
    return known.component;
  }
  const component: ToolWindowIcon = ({ className }) => (
    <PluginIcon
      name={name}
      seed={key}
      icon={icon}
      size="xs"
      className={cn("pointer-events-none", className)}
    />
  );
  icons.set(key, { name, icon, component });
  return component;
}
