import { describe, expect, it } from "vitest";

import {
  APP_PANEL_PERMISSIONS,
  AddDirectoryAppDialog,
  AgentAccessDialog,
  AppDetail,
  AppSecretDialog,
  AppsView,
  DeleteAppDialog,
  ShareDialog,
  appOriginFromDevice,
  decodeProgramAppId,
  effectiveAppStatus,
  encodeProgramAppId,
  isCrashLoopStopped,
  isDirectoryApp,
  isMarketManagedApp,
  isShareExpired,
  requiresShareVisitorAck,
} from "../index";

describe("apps public API", () => {
  it("exports AppsView, AppDetail, dialogs, and helpers from the package barrel", () => {
    expect(typeof AppsView).toBe("function");
    expect(typeof AppDetail).toBe("function");
    expect(typeof AgentAccessDialog).toBe("function");
    expect(typeof ShareDialog).toBe("function");
    expect(typeof encodeProgramAppId).toBe("function");
    expect(typeof decodeProgramAppId).toBe("function");
    expect(typeof AddDirectoryAppDialog).toBe("function");
    expect(typeof DeleteAppDialog).toBe("function");
    expect(typeof AppSecretDialog).toBe("function");
    expect(typeof effectiveAppStatus).toBe("function");
    expect(typeof isDirectoryApp).toBe("function");
    expect(typeof isMarketManagedApp).toBe("function");
    expect(typeof isCrashLoopStopped).toBe("function");
    expect(typeof isShareExpired).toBe("function");
    expect(typeof requiresShareVisitorAck).toBe("function");
    expect(typeof appOriginFromDevice).toBe("function");
    expect(APP_PANEL_PERMISSIONS).toEqual([
      "clipboard-read",
      "clipboard-write",
      "fullscreen",
    ]);
  });

  it("maps device app source strings to AppOriginView with desktop rules", () => {
    expect(appOriginFromDevice(undefined)).toEqual({
      type: "directory",
      managed: false,
    });
    expect(appOriginFromDevice("")).toEqual({
      type: "directory",
      managed: false,
    });
    expect(appOriginFromDevice("  directory  ")).toEqual({
      type: "directory",
      managed: false,
    });
    expect(appOriginFromDevice("agent")).toEqual({
      type: "agent",
      managed: false,
    });
    expect(
      appOriginFromDevice("https://github.com/agentre-hub/extensions"),
    ).toEqual({
      type: "market",
      managed: true,
      url: "https://github.com/agentre-hub/extensions",
    });
    expect(appOriginFromDevice("http://example.com/repo")).toEqual({
      type: "market",
      managed: true,
      url: "http://example.com/repo",
    });
  });
});
