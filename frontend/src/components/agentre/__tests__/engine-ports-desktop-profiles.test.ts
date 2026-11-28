import { beforeEach, describe, expect, it, vi } from "vitest";

/**
 * 桌面端把 Wails 的引擎配置 / 设备情况 / 供应商可达绑定接到共享面板的端口：
 * 面板只认端口契约，这里验证每个端口落到哪个绑定、字段怎么映射。
 */
const mocks = vi.hoisted(() => ({
  listEngineProfiles: vi.fn(),
  createEngineProfile: vi.fn(),
  updateEngineProfile: vi.fn(),
  deleteEngineProfile: vi.fn(),
  getEngineProfile: vi.fn(),
  listReferences: vi.fn(),
  setAccountDefault: vi.fn(),
  listDeviceFacts: vi.fn(),
  listProviders: vi.fn(),
  getReach: vi.fn(),
  setReach: vi.fn(),
  testBackend: vi.fn(),
}));

vi.mock("../../../../wailsjs/go/app/App", () => ({
  ListEngineProfiles: mocks.listEngineProfiles,
  CreateEngineProfile: mocks.createEngineProfile,
  UpdateEngineProfile: mocks.updateEngineProfile,
  DeleteEngineProfile: mocks.deleteEngineProfile,
  GetEngineProfile: mocks.getEngineProfile,
  ListEngineProfileReferences: mocks.listReferences,
  SetAccountDefaultEngineProfile: mocks.setAccountDefault,
  ListDeviceFacts: mocks.listDeviceFacts,
  ListLLMProviders: mocks.listProviders,
  GetLLMProviderReach: mocks.getReach,
  SetLLMProviderReach: mocks.setReach,
  TestAgentBackend: mocks.testBackend,
}));

import { createDesktopEngineSettingsPorts } from "../engine-ports-desktop";

function profileItem(over: Record<string, unknown> = {}) {
  return {
    id: 4,
    syncId: "ep-4",
    type: "claudecode",
    name: "Claude Code",
    llmProviderKey: "",
    llmModelKey: "",
    agentCount: 2,
    isAccountDefault: true,
    active: true,
    ...over,
  };
}

beforeEach(() => {
  vi.clearAllMocks();
});

describe("desktop 引擎配置端口", () => {
  it("listBackends 读引擎配置，带账号默认与引用数，行上没有设备", async () => {
    mocks.listEngineProfiles.mockResolvedValue({
      items: [profileItem(), profileItem({ id: 5, isAccountDefault: false })],
    });

    const rows = await createDesktopEngineSettingsPorts().listBackends();

    expect(
      rows.map((row) => [row.id, row.isAccountDefault, row.agentCount]),
    ).toEqual([
      [4, true, 2],
      [5, false, 2],
    ]);
    expect(rows[0].deviceName).toBeUndefined();
    expect(rows[0].deviceId).toBeUndefined();
    expect(rows[0].cliByDevice).toEqual([]);
  });

  it("create / update / delete 落到引擎配置绑定，不带设备与 CLI 路径", async () => {
    mocks.createEngineProfile.mockResolvedValue({ item: profileItem() });
    mocks.updateEngineProfile.mockResolvedValue({
      item: profileItem({ name: "x" }),
    });
    mocks.deleteEngineProfile.mockResolvedValue({ references: {} });
    const ports = createDesktopEngineSettingsPorts();

    await ports.createBackend({
      type: "claudecode",
      name: "Claude Code",
      deviceId: "sha256:dev",
      cliPath: "/opt/claude",
    });
    const created = mocks.createEngineProfile.mock.calls[0][0];
    expect(created.type).toBe("claudecode");
    expect(created).not.toHaveProperty("deviceId");
    expect(created).not.toHaveProperty("cliPath");

    await ports.updateBackend(4, {
      type: "claudecode",
      name: "x",
      deviceId: "d",
    });
    const updated = mocks.updateEngineProfile.mock.calls[0][0];
    expect(updated.id).toBe(4);
    expect(updated.name).toBe("x");
    expect(updated).not.toHaveProperty("deviceId");

    await ports.deleteBackend(4);
    expect(mocks.deleteEngineProfile.mock.calls[0][0]).toMatchObject({ id: 4 });
  });

  it("端口不再暴露 CLI 路径覆盖与自动识别（它们是设备事实）", () => {
    const ports = createDesktopEngineSettingsPorts();
    expect(ports.cliPath).toBeUndefined();
    expect(ports.scanBackends).toBeUndefined();
    expect(ports.scanBackendResults).toBeUndefined();
  });

  it("references 把成员与部门引用映射成视图", async () => {
    mocks.listReferences.mockResolvedValue({
      agents: [{ id: 1, name: "Reviewer" }],
      departments: [{ id: 2, name: "Eng" }],
    });

    const refs =
      await createDesktopEngineSettingsPorts().engineProfiles!.references(5);

    expect(mocks.listReferences.mock.calls[0][0]).toMatchObject({ id: 5 });
    expect(refs).toEqual({
      agents: [{ id: 1, name: "Reviewer" }],
      departments: [{ id: 2, name: "Eng" }],
    });
  });

  it("setAccountDefault 落到绑定", async () => {
    mocks.setAccountDefault.mockResolvedValue({ item: profileItem() });
    await createDesktopEngineSettingsPorts().engineProfiles!.setAccountDefault(
      5,
    );
    expect(mocks.setAccountDefault.mock.calls[0][0]).toMatchObject({ id: 5 });
  });

  it("testBackend 一律按草稿测（引擎配置 id 不是旧后端 id）；行内测试先读出这份配置当草稿", async () => {
    mocks.getEngineProfile.mockResolvedValue({
      item: profileItem({
        type: "codex",
        llmProviderKey: "p",
        llmModelKey: "m",
      }),
    });
    mocks.testBackend.mockResolvedValue({
      ok: true,
      message: "ok",
      latencyMs: 12,
    });
    const ports = createDesktopEngineSettingsPorts();

    await ports.testBackend!({
      id: 4,
      useDraft: false,
      type: "",
      name: "",
    } as never);
    const rowCall = mocks.testBackend.mock.calls[0][0];
    expect(rowCall).toMatchObject({
      id: 0,
      useDraft: true,
      type: "codex",
      llmProviderKey: "p",
      llmModelKey: "m",
    });

    await ports.testBackend!({
      id: 4,
      useDraft: true,
      type: "codex",
      name: "n",
    } as never);
    expect(mocks.testBackend.mock.calls[1][0]).toMatchObject({
      id: 0,
      useDraft: true,
      type: "codex",
    });
    expect(mocks.getEngineProfile).toHaveBeenCalledTimes(1);
  });
});

describe("desktop 各设备上端口", () => {
  const facts = (over: Record<string, unknown>) => ({
    fingerprint: "fp",
    name: "dev",
    kind: "desktop",
    isSelf: false,
    reachable: true,
    facts: { runtimes: [], service_engines: [], collected_at: 0 },
    ...over,
  });

  async function status(profile: Record<string, unknown>, devices: unknown[]) {
    mocks.getEngineProfile.mockResolvedValue({ item: profileItem(profile) });
    mocks.listDeviceFacts.mockResolvedValue(devices);
    mocks.listProviders.mockResolvedValue({
      items: [{ id: 9, providerKey: "p", name: "Anthropic" }],
    });
    mocks.getReach.mockResolvedValue({ mode: "any", devices: [] });
    return createDesktopEngineSettingsPorts().engineProfiles!.deviceStatus(4);
  }

  it("装了且够新的运行时：可运行并带版本", async () => {
    const rows = await status({ type: "claudecode" }, [
      facts({
        fingerprint: "a",
        name: "Mac",
        isSelf: true,
        facts: {
          runtimes: [
            {
              runtime: "claudecode",
              found: true,
              version: "2.1.0",
              native_login: "loggedIn",
            },
          ],
          service_engines: [],
          collected_at: 1,
        },
      }),
    ]);
    expect(rows).toEqual([
      expect.objectContaining({
        fingerprint: "a",
        name: "Mac",
        isSelf: true,
        version: "2.1.0",
        eligible: true,
      }),
    ]);
  });

  it("没找到 / 版本过低 / 未登录 / 只能在桌面端 / 离线各给对应原因码", async () => {
    const rows = await status({ type: "claudecode" }, [
      facts({ fingerprint: "missing", kind: "agentred" }),
      facts({
        fingerprint: "old",
        facts: {
          runtimes: [
            {
              runtime: "claudecode",
              found: true,
              version: "1.0",
              below_minimum: true,
            },
          ],
          service_engines: [],
          collected_at: 1,
        },
      }),
      facts({
        fingerprint: "loggedout",
        facts: {
          runtimes: [
            {
              runtime: "claudecode",
              found: true,
              version: "2",
              native_login: "loggedOut",
            },
          ],
          service_engines: [],
          collected_at: 1,
        },
      }),
      facts({
        fingerprint: "off",
        reachable: false,
        facts: {
          runtimes: [],
          service_engines: [],
          collected_at: 1700000000000,
        },
      }),
    ]);
    const byFp = Object.fromEntries(rows.map((row) => [row.fingerprint, row]));
    expect(byFp.missing.reason).toMatchObject({
      code: "runtime_missing",
      runtime: "claudecode",
    });
    expect(byFp.old.reason).toMatchObject({ code: "runtime_too_old" });
    expect(byFp.loggedout.reason).toMatchObject({ code: "not_logged_in" });
    expect(byFp.off.reason).toMatchObject({
      code: "offline",
      lastSeen: 1700000000000,
    });
    expect(rows.every((row) => !row.eligible)).toBe(true);

    const builtin = await status({ type: "builtin" }, [
      facts({ fingerprint: "r", kind: "agentred" }),
    ]);
    expect(builtin[0].reason).toMatchObject({
      code: "runtime_desktop_only",
      runtime: "builtin",
    });
  });

  it("绑了供应商：原生登录态不挡，供应商可达范围挡", async () => {
    mocks.getReach.mockResolvedValue({ mode: "devices", devices: ["ok"] });
    mocks.getEngineProfile.mockResolvedValue({
      item: profileItem({
        type: "claudecode",
        llmProviderKey: "p",
        llmProviderName: "Anthropic",
      }),
    });
    mocks.listProviders.mockResolvedValue({
      items: [{ id: 9, providerKey: "p", name: "Anthropic" }],
    });
    const runtimes = [
      {
        runtime: "claudecode",
        found: true,
        version: "2",
        native_login: "loggedOut",
      },
    ];
    mocks.listDeviceFacts.mockResolvedValue([
      facts({
        fingerprint: "ok",
        facts: { runtimes, service_engines: [], collected_at: 1 },
      }),
      facts({
        fingerprint: "no",
        facts: { runtimes, service_engines: [], collected_at: 1 },
      }),
    ]);

    const rows =
      await createDesktopEngineSettingsPorts().engineProfiles!.deviceStatus(4);

    expect(mocks.getReach.mock.calls[0][0]).toMatchObject({ id: 9 });
    expect(rows.find((row) => row.fingerprint === "ok")?.eligible).toBe(true);
    expect(rows.find((row) => row.fingerprint === "no")?.reason).toMatchObject({
      code: "provider_unreachable",
      provider: "Anthropic",
    });
  });

  it("Hermes / OpenClaw：设备上没有这份配置的凭据时给 no_credential", async () => {
    const rows = await status(
      { type: "hermes", syncId: "ep-4", name: "My Hermes" },
      [
        facts({
          fingerprint: "has",
          facts: {
            runtimes: [],
            service_engines: [
              {
                engine_sync_id: "ep-4",
                runtime: "hermes",
                credential_present: true,
              },
            ],
            collected_at: 1,
          },
        }),
        facts({ fingerprint: "none" }),
      ],
    );
    expect(rows.find((row) => row.fingerprint === "has")?.eligible).toBe(true);
    expect(
      rows.find((row) => row.fingerprint === "none")?.reason,
    ).toMatchObject({
      code: "no_credential",
      engine: "My Hermes",
    });
  });
});

describe("desktop 供应商「谁能连到」端口", () => {
  it("get / set 映射模式与设备，devices 取参与派发的设备", async () => {
    mocks.getReach.mockResolvedValue({ mode: "devices", devices: ["fp-a"] });
    mocks.setReach.mockResolvedValue({ mode: "any", devices: [] });
    mocks.listDeviceFacts.mockResolvedValue([
      { fingerprint: "fp-a", name: "Mac", kind: "desktop" },
    ]);
    const reach = createDesktopEngineSettingsPorts().providerReach!;

    expect(await reach.get(9)).toEqual({ mode: "devices", devices: ["fp-a"] });
    expect(mocks.getReach.mock.calls[0][0]).toMatchObject({ id: 9 });

    expect(await reach.set(9, { mode: "any", devices: [] })).toEqual({
      mode: "any",
      devices: [],
    });
    expect(mocks.setReach.mock.calls[0][0]).toMatchObject({
      id: 9,
      mode: "any",
      devices: [],
    });

    expect(await reach.devices()).toEqual([
      { fingerprint: "fp-a", name: "Mac", kind: "desktop" },
    ]);
  });
});
