import {
  SurfaceRegistry,
  type SurfacePlugin,
  type SurfacesPort,
} from "@agentre-hub/agentre-ui";

const NO_PLUGINS = SurfaceRegistry.empty<SurfacePlugin>();

/** 桌面端的界面插件接入：这台设备上还没有界面插件的来源，登记表恒为空。 */
export const desktopSurfaces: SurfacesPort = {
  registry: {
    getSnapshot: () => NO_PLUGINS,
    subscribe: () => () => {},
  },
  loadFile: () => Promise.reject(new Error("no UI plugin is installed")),
};
