import { describe, expect, it, vi } from "vitest";

import type {
  CLIScanDeviceView,
  EngineProfileView,
  EngineSettingsPorts,
} from "../ports";
import { autoAddEngineProfiles } from "./auto-add";
import { cliScanRows } from "./scan";

// 规格 2026-12-18：汇总各设备结果 → 判断建哪些 → 逐份创建。

const name = (type: string) => `${type} name`;

function profile(over: Partial<EngineProfileView>): EngineProfileView {
  return {
    id: 1,
    syncId: "ep-1",
    name: "Mine",
    type: "claudecode",
    llmProviderKey: "",
    llmModelKey: "",
    agentCount: 0,
    ...over,
  };
}

const studio: CLIScanDeviceView = {
  name: "studio",
  status: "scanned",
  clis: [{ type: "claudecode" }, { type: "codex" }],
};
const build: CLIScanDeviceView = {
  name: "build-01",
  status: "scanned",
  clis: [{ type: "claudecode" }],
};
const laptop: CLIScanDeviceView = {
  name: "laptop",
  status: "offline",
  clis: [],
};

describe("cliScanRows", () => {
  it("Given several devices, When summarised, Then each runtime lists where it was found and what happens to it", () => {
    const rows = cliScanRows(
      [studio, build, laptop],
      [profile({ type: "codex", name: "My Codex" })],
    );

    expect(
      rows.map((r) => [r.type, r.status, r.devices.map((d) => d.name)]),
    ).toEqual([
      ["claudecode", "new", ["studio", "build-01"]],
      ["codex", "existing", ["studio"]],
      ["piagent", "missing", []],
    ]);
    expect(rows[1].existingName).toBe("My Codex");
  });

  it("Given the same runtime bound to a provider, When summarised, Then it does not count as already configured", () => {
    const rows = cliScanRows(
      [studio],
      [profile({ type: "codex", llmProviderKey: "openai" })],
    );

    expect(rows.find((r) => r.type === "codex")?.status).toBe("new");
  });
});

function ports(over: Partial<EngineSettingsPorts> = {}) {
  let id = 0;
  return {
    listEngineProfiles: vi.fn(async () => [] as EngineProfileView[]),
    createEngineProfile: vi.fn(async (input) =>
      profile({ id: ++id, type: input.type, name: input.name }),
    ),
    scanCLIs: vi.fn(async () => [studio, build, laptop]),
    ...over,
  } as unknown as EngineSettingsPorts & {
    listEngineProfiles: ReturnType<typeof vi.fn>;
    createEngineProfile: ReturnType<typeof vi.fn>;
    scanCLIs: ReturnType<typeof vi.fn>;
  };
}

describe("autoAddEngineProfiles", () => {
  it("Given an account with no engine profile, When CLIs are found, Then one profile per CLI is created in order on the CLI's own login with approvals skipped", async () => {
    const p = ports();

    const result = await autoAddEngineProfiles(p, name);

    expect(result?.added).toEqual(["claudecode name", "codex name"]);
    expect(p.createEngineProfile.mock.calls.map(([input]) => input)).toEqual([
      expect.objectContaining({
        type: "claudecode",
        name: "claudecode name",
        llmProviderKey: "",
        defaultPermissionMode: "bypassPermissions",
        envJson: '{"IS_SANDBOX":"1"}',
      }),
      expect.objectContaining({
        type: "codex",
        name: "codex name",
        llmProviderKey: "",
        sandbox: "danger-full-access",
        approval: "never",
        envJson: "{}",
      }),
    ]);
    expect(p.scanCLIs).toHaveBeenCalledWith({ localOnly: true });
  });

  it("Given the account already has any profile, When asked, Then nothing is scanned", async () => {
    const p = ports({
      listEngineProfiles: vi.fn(async () => [profile({ type: "hermes" })]),
    });

    expect(await autoAddEngineProfiles(p, name)).toBeNull();
    expect(p.scanCLIs).not.toHaveBeenCalled();
  });

  it("Given a profile appears while the scan is running, When the scan returns, Then nothing is created", async () => {
    const list = vi
      .fn()
      .mockResolvedValueOnce([])
      .mockResolvedValue([profile({})]);
    const p = ports({ listEngineProfiles: list });

    expect(await autoAddEngineProfiles(p, name)).toBeNull();
    expect(p.createEngineProfile).not.toHaveBeenCalled();
  });

  it("Given one creation fails, When adding, Then the others are still created and the failure is logged", async () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const p = ports();
    p.createEngineProfile.mockRejectedValueOnce(new Error("boom"));

    const result = await autoAddEngineProfiles(p, name);

    expect(result?.added).toEqual(["codex name"]);
    expect(warn).toHaveBeenCalledTimes(1);
    warn.mockRestore();
  });

  it("Given two callers at once, When both ask, Then they share one run", async () => {
    const p = ports();

    const [a, b] = await Promise.all([
      autoAddEngineProfiles(p, name),
      autoAddEngineProfiles(p, name),
    ]);

    expect(a).toBe(b);
    expect(p.createEngineProfile).toHaveBeenCalledTimes(2);
  });

  it("Given a host that cannot scan, When asked, Then it does nothing", async () => {
    const p = ports({ scanCLIs: undefined });

    expect(await autoAddEngineProfiles(p, name)).toBeNull();
    expect(p.listEngineProfiles).not.toHaveBeenCalled();
  });
});
