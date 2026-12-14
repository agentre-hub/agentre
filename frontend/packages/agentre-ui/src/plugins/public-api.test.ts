import { describe, expect, it } from "vitest";

import {
  AddPluginDialog,
  MarketInstallConfirmDialog,
  MarketSourcesDialog,
  MarketView,
  PluginAvatar,
  PluginBindDialog,
  PluginErrorText,
  PluginLogDialog,
  PluginSecretDialog,
  PluginsView,
  UninstallPluginDialog,
  UpdatePluginDiffDialog,
  hasPluginLinkTab,
  isRemoteOnlyPlugin,
  requiresDevicePlacement,
  resolvePluginError,
} from "../index";

describe("plugins & market public API", () => {
  it("exports PluginsView, MarketView, dialogs, and helpers from the package barrel", () => {
    expect(typeof PluginsView).toBe("function");
    expect(typeof MarketView).toBe("function");
    expect(typeof AddPluginDialog).toBe("function");
    expect(typeof PluginSecretDialog).toBe("function");
    expect(typeof UpdatePluginDiffDialog).toBe("function");
    expect(typeof PluginBindDialog).toBe("function");
    expect(typeof PluginLogDialog).toBe("function");
    expect(typeof UninstallPluginDialog).toBe("function");
    expect(typeof MarketSourcesDialog).toBe("function");
    expect(typeof MarketInstallConfirmDialog).toBe("function");
    expect(typeof PluginErrorText).toBe("function");
    expect(typeof PluginAvatar).toBe("function");
    expect(typeof resolvePluginError).toBe("function");
    expect(typeof requiresDevicePlacement).toBe("function");
    expect(typeof hasPluginLinkTab).toBe("function");
    expect(typeof isRemoteOnlyPlugin).toBe("function");
  });
});
