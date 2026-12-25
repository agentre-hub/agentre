import { createAppPanels, type AppPanelsPort } from "@agentre-hub/agentre-ui";

import { getBrowserStorage } from "@/lib/platform";

import { BrowserOpenURL, EventsOn } from "../../../../wailsjs/runtime/runtime";

import { createDesktopAppsPort } from "../apps-page/apps-port-desktop";
import { createDesktopPluginsPort } from "../plugins-page/plugins-port-desktop";

import { createDesktopAppOpener } from "./desktop-app-opener";

/** 应用、设备清单与设备在线状态变化时后端推的事件。 */
const CHANGE_EVENTS = [
  "apps:changed",
  "remote.device.state",
  "remote.devices.changed",
];

function createPort(): AppPanelsPort {
  // 面板只用它读写应用；要跳转页面的那几项由面板组件自己做。
  const { listApps, listDevices, controlApp, getAppLog, openExternalUrl } =
    createDesktopAppsPort({ navigate: () => {} });
  return {
    ...createDesktopAppOpener(BrowserOpenURL),
    listApps,
    listDevices,
    controlApp,
    getAppLog,
    openExternalUrl,
    market: createDesktopPluginsPort(),
    onChanged(listener) {
      const offs = CHANGE_EVENTS.map((event) => EventsOn(event, listener));
      return () => offs.forEach((off) => off());
    },
  };
}

/** 对话右侧的应用面板：所有对话共用一份清单与记忆。 */
export const desktopAppPanels = createAppPanels({
  port: createPort(),
  storage: getBrowserStorage(),
  storageKey: "app-panels",
});
