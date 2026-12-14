import { describe, expect, it } from "vitest";

import {
  AddDirectoryAppDialog,
  AgentAccessDialog,
  AppDetail,
  AppSecretDialog,
  AppsView,
  DeleteAppDialog,
  ShareDialog,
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
  });
});
