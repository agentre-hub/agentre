import { renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { createEngineSettingsBridge } from "../port-bridge";
import type { EngineSettingsPorts } from "../ports";
import { useCliProbes } from "./use-cli-probes";

function minimalPorts(
  overrides: Partial<EngineSettingsPorts> = {},
): EngineSettingsPorts {
  return {
    listProviders: vi.fn().mockResolvedValue([]),
    listModels: vi.fn().mockResolvedValue([]),
    createProvider: vi.fn(),
    updateProvider: vi.fn(),
    deleteProvider: vi.fn(),
    setProviderEnabled: vi.fn(),
    setModelEnabled: vi.fn(),
    createModels: vi.fn(),
    updateModel: vi.fn(),
    deleteModel: vi.fn(),
    setDefaultModel: vi.fn(),
    listEngineProfiles: vi.fn().mockResolvedValue([]),
    createEngineProfile: vi.fn(),
    updateEngineProfile: vi.fn(),
    deleteEngineProfile: vi.fn(),
    engineProfiles: {
      references: vi.fn().mockResolvedValue({ agents: [], departments: [] }),
      setAccountDefault: vi.fn(),
      deviceStatus: vi.fn().mockResolvedValue([]),
    },
    ...overrides,
  };
}

describe("useCliProbes", () => {
  it("Given a bridge without resolveBackendCLIPath, When create opens, Then it does not probe, never enters probing state, and leaves cliProbes empty", async () => {
    const bridge = createEngineSettingsBridge(() => minimalPorts());
    expect(bridge.canProbeCLIPath()).toBe(false);
    // 端口缺席时直接调桥接方法仍然抛错，绝不把「没问过」捏造成「未安装」。
    await expect(
      bridge.ResolveEngineProfileCLIPath({ type: "claudecode" }),
    ).rejects.toThrow();

    const resolveSpy = vi.fn(bridge.ResolveEngineProfileCLIPath);
    const { result } = renderHook(() =>
      useCliProbes({
        stateKind: "create",
        canProbe: bridge.canProbeCLIPath,
        resolveCliPath: resolveSpy,
      }),
    );

    expect(result.current.cliProbes).toEqual({});
    expect(resolveSpy).not.toHaveBeenCalled();
  });

  it("Given a bridge with resolveBackendCLIPath, When probes return found, not found, or throw, Then cliProbes records installed, missing, and failed", async () => {
    const resolveBackendCLIPath = vi.fn(async (backendType: string) => {
      if (backendType === "claudecode") {
        return { found: true, path: "/usr/local/bin/claude" };
      }
      if (backendType === "codex") {
        return { found: false, path: "" };
      }
      throw new Error("probe failed");
    });
    const bridge = createEngineSettingsBridge(() =>
      minimalPorts({ resolveBackendCLIPath }),
    );
    expect(bridge.canProbeCLIPath()).toBe(true);

    const { result } = renderHook(() =>
      useCliProbes({
        stateKind: "create",
        canProbe: bridge.canProbeCLIPath,
        resolveCliPath: bridge.ResolveEngineProfileCLIPath,
      }),
    );

    await waitFor(() => {
      expect(result.current.cliProbes).toEqual({
        claudecode: { state: "installed", path: "/usr/local/bin/claude" },
        codex: { state: "missing", path: "" },
        piagent: { state: "failed", path: "" },
        antigravity: { state: "failed", path: "" },
      });
    });
    expect(resolveBackendCLIPath).toHaveBeenCalledTimes(4);
  });
});
