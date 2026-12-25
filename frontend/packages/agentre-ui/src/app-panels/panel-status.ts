import type { AppView } from "../apps/types";
import type { PluginDeviceOption } from "../plugins/types";

import type { AppPanelsPort } from "./ports";
import { appPanelKey } from "./store";

/** 会话所在、或面板固定到的设备。 */
export type AppPanelDevice = {
  /** 空串 = 宿主自己这台。 */
  fingerprint: string;
  /** 设备清单里查不到它（例如已移除）时用这个名字。 */
  name: string;
};

export type AppPanelTarget = AppPanelDevice & {
  online: boolean;
  /** 装在这台设备上的那一份；没装为 null。 */
  app: AppView | null;
};

/** 同一个应用在各处的那几份。 */
export function appCopies(
  apps: readonly AppView[],
  key: string,
): readonly AppView[] {
  return apps.filter((app) => appPanelKey(app) === key);
}

export function resolveAppPanelTarget(
  copies: readonly AppView[],
  devices: readonly PluginDeviceOption[],
  device: AppPanelDevice,
): AppPanelTarget {
  const known = devices.find((d) =>
    device.fingerprint === ""
      ? d.isCurrent
      : d.fingerprint === device.fingerprint,
  );
  const fingerprint = known?.fingerprint ?? device.fingerprint;
  const app = copies.find((c) => c.deviceFingerprint === fingerprint) ?? null;
  return {
    fingerprint,
    name: known?.name || app?.deviceName || device.name,
    online: known?.online ?? app?.deviceOnline ?? false,
    app,
  };
}

export type AppPanelStatus =
  | { kind: "forwardingDisabled" | "offline" | "notInstalled" }
  | {
      kind:
        | "needsConfig"
        | "stopped"
        | "starting"
        | "failed"
        | "crossSite"
        | "running";
      app: AppView;
    };

/** 程序应用此刻处于哪种状态；每种状态只给一个主要操作。 */
export function appPanelStatus(
  { online, app }: Pick<AppPanelTarget, "online" | "app">,
  hosting: AppPanelsPort["hosting"],
): AppPanelStatus {
  if (hosting === "forwarding_disabled") return { kind: "forwardingDisabled" };
  if (!online) return { kind: "offline" };
  if (app === null) return { kind: "notInstalled" };
  if (app.state === "running") {
    return { kind: hosting === "cross_site" ? "crossSite" : "running", app };
  }
  if (app.state === "starting") return { kind: "starting", app };
  if (app.missingConfig?.some(Boolean) || app.reasonCode === "needs_config") {
    return { kind: "needsConfig", app };
  }
  return { kind: app.state, app };
}

/** 没安装时能不能从市场装：至少有一处的那一份是市场来的。 */
export function isFromMarket(copies: readonly AppView[]): boolean {
  return copies.some((app) => app.source.managed === true);
}
