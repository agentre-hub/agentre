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
  testEngineProfile: vi.fn(),
  cancelTest: vi.fn(),
  listAvailability: vi.fn(),
  listProfileCLIModels: vi.fn(),
  createOpenClawProfile: vi.fn(),
  updateOpenClawProfile: vi.fn(),
  testOpenClawProfile: vi.fn(),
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
  TestEngineProfile: mocks.testEngineProfile,
  CancelTestEngineProfile: mocks.cancelTest,
  ListEngineProfileAvailability: mocks.listAvailability,
  ListEngineProfileCLIModels: mocks.listProfileCLIModels,
  CreateOpenClawEngineProfile: mocks.createOpenClawProfile,
  UpdateOpenClawEngineProfile: mocks.updateOpenClawProfile,
  TestOpenClawEngineProfile: mocks.testOpenClawProfile,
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
  it("listEngineProfiles 读引擎配置，带账号默认与引用数，行上没有设备", async () => {
    mocks.listEngineProfiles.mockResolvedValue({
      items: [profileItem(), profileItem({ id: 5, isAccountDefault: false })],
    });

    const rows = await createDesktopEngineSettingsPorts().listEngineProfiles();

    expect(
      rows.map((row) => [row.id, row.isAccountDefault, row.agentCount]),
    ).toEqual([
      [4, true, 2],
      [5, false, 2],
    ]);
    expect(rows[0]).not.toHaveProperty("deviceName");
    expect(rows[0]).not.toHaveProperty("deviceId");
  });

  it("create / update / delete 落到引擎配置绑定，不带设备与 CLI 路径", async () => {
    mocks.createEngineProfile.mockResolvedValue({ item: profileItem() });
    mocks.updateEngineProfile.mockResolvedValue({
      item: profileItem({ name: "x" }),
    });
    mocks.deleteEngineProfile.mockResolvedValue({ references: {} });
    const ports = createDesktopEngineSettingsPorts();

    await ports.createEngineProfile({
      type: "claudecode",
      name: "Claude Code",
      deviceId: "sha256:dev",
      cliPath: "/opt/claude",
    });
    const created = mocks.createEngineProfile.mock.calls[0][0];
    expect(created.type).toBe("claudecode");
    expect(created).not.toHaveProperty("deviceId");
    expect(created).not.toHaveProperty("cliPath");

    await ports.updateEngineProfile(4, {
      type: "claudecode",
      name: "x",
      deviceId: "d",
    });
    const updated = mocks.updateEngineProfile.mock.calls[0][0];
    expect(updated.id).toBe(4);
    expect(updated.name).toBe("x");
    expect(updated).not.toHaveProperty("deviceId");

    await ports.deleteEngineProfile(4);
    expect(mocks.deleteEngineProfile.mock.calls[0][0]).toMatchObject({ id: 4 });
  });

  it("端口不再暴露 CLI 路径覆盖、自动识别与运行设备目录（它们是设备事实）；宿主自己是一台设备", () => {
    const ports = createDesktopEngineSettingsPorts();
    for (const legacy of [
      "cliPath",
      "scanBackends",
      "scanBackendResults",
      "localDeviceFingerprint",
      "listAccountDevices",
      "listRuntimeDevices",
      "listRuntimeDeviceProviders",
      "onRuntimeDeviceState",
    ]) {
      expect(ports).not.toHaveProperty(legacy);
    }
    expect(ports.hasLocalDevice).toBe(true);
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

  it("testEngineProfile 一律按草稿测（引擎配置 id 不是旧后端 id）；行内测试先读出这份配置当草稿", async () => {
    mocks.getEngineProfile.mockResolvedValue({
      item: profileItem({
        type: "codex",
        llmProviderKey: "p",
        llmModelKey: "m",
      }),
    });
    mocks.testEngineProfile.mockResolvedValue({
      ok: true,
      message: "ok",
      latencyMs: 12,
    });
    const ports = createDesktopEngineSettingsPorts();

    await ports.testEngineProfile!({
      id: 4,
      useDraft: false,
      type: "",
      name: "",
    } as never);
    const rowCall = mocks.testEngineProfile.mock.calls[0][0];
    expect(rowCall).toMatchObject({
      type: "codex",
      llmProviderKey: "p",
      llmModelKey: "m",
    });
    // 探测通道只认草稿：请求里不带 id 与 useDraft。
    expect(rowCall.id).toBeUndefined();
    expect(rowCall.useDraft).toBeUndefined();

    await ports.testEngineProfile!({
      id: 4,
      useDraft: true,
      type: "codex",
      name: "n",
    } as never);
    const draftCall = mocks.testEngineProfile.mock.calls[1][0];
    expect(draftCall).toMatchObject({ type: "codex" });
    expect(draftCall.id).toBeUndefined();
    expect(draftCall.useDraft).toBeUndefined();
    expect(mocks.getEngineProfile).toHaveBeenCalledTimes(1);
  });

  it("Given a row test started with a requestId When it is cancelled Then the probe and the cancel carry the same requestId", async () => {
    mocks.getEngineProfile.mockResolvedValue({
      item: profileItem({ type: "codex" }),
    });
    mocks.testEngineProfile.mockResolvedValue({ ok: true, message: "ok" });
    mocks.cancelTest.mockResolvedValue({ cancelled: true });
    const ports = createDesktopEngineSettingsPorts();

    await ports.testEngineProfile!({
      id: 4,
      useDraft: false,
      type: "",
      name: "",
      requestId: "req-row",
    } as never);
    await ports.cancelEngineProfileTest!("req-row");

    // 行内测试把配置读出来当草稿时，面板生成的 requestId 也要带上：取消按它找在跑的探测。
    expect(mocks.testEngineProfile.mock.calls[0][0].requestId).toBe("req-row");
    expect(mocks.cancelTest.mock.calls[0][0]).toMatchObject({
      requestId: "req-row",
    });
  });
});

describe("desktop 各设备上端口", () => {
  it("deviceStatus 一次调用按引擎配置的派发判定，逐台映射版本、能否运行与原因码", async () => {
    mocks.listAvailability.mockResolvedValue({
      found: true,
      devices: [
        {
          fingerprint: "a",
          name: "Mac",
          kind: "desktop",
          isSelf: true,
          eligible: true,
          chosen: true,
          version: "2.1.0",
          reason: null,
          projectPath: "",
        },
        {
          fingerprint: "b",
          name: "box",
          kind: "agentred",
          isSelf: false,
          eligible: false,
          chosen: false,
          version: "",
          reason: {
            code: "offline",
            lastSeen: 1700000000000,
            runtime: "",
            labels: null,
            project: "",
            provider: "",
            engine: "",
          },
          projectPath: "",
        },
      ],
    });

    const rows =
      await createDesktopEngineSettingsPorts().engineProfiles!.deviceStatus(4);

    expect(mocks.listAvailability).toHaveBeenCalledWith(4);
    expect(rows).toEqual([
      {
        fingerprint: "a",
        name: "Mac",
        kind: "desktop",
        isSelf: true,
        version: "2.1.0",
        eligible: true,
        reason: undefined,
      },
      {
        fingerprint: "b",
        name: "box",
        kind: "agentred",
        isSelf: false,
        version: undefined,
        eligible: false,
        reason: {
          code: "offline",
          lastSeen: 1700000000000,
          runtime: "",
          labels: [],
          project: "",
          provider: "",
          engine: "",
        },
      },
    ]);
    // 判定规则只在 Go 那一份：端口不再自己拼设备情况与可达范围。
    expect(mocks.listDeviceFacts).not.toHaveBeenCalled();
    expect(mocks.getReach).not.toHaveBeenCalled();
  });

  it("deviceStatus：没有参与派发的设备时给空列表", async () => {
    mocks.listAvailability.mockResolvedValue({ found: false, devices: null });
    expect(
      await createDesktopEngineSettingsPorts().engineProfiles!.deviceStatus(4),
    ).toEqual([]);
  });
});

describe("desktop 引擎配置 CLI 自带模型目录端口", () => {
  it("listCLIModels 按配置 id 查本机目录并映射成共享目录契约", async () => {
    mocks.listProfileCLIModels.mockResolvedValue({
      models: [
        {
          value: "sonnet",
          displayName: "Sonnet",
          modelId: "claude-sonnet",
          group: "g",
          legacy: true,
        },
      ],
      effectiveValue: "sonnet",
      effectiveModelId: "claude-sonnet",
      error: "",
    });

    const catalog = await createDesktopEngineSettingsPorts().engineProfiles!
      .listCLIModels!({
      engineProfileId: 4,
      refresh: true,
    });

    expect(mocks.listProfileCLIModels.mock.calls[0][0]).toMatchObject({
      engineProfileId: 4,
      device: "",
      refresh: true,
    });
    expect(catalog).toEqual({
      models: [
        {
          value: "sonnet",
          label: "Sonnet",
          modelId: "claude-sonnet",
          group: "g",
          legacy: true,
        },
      ],
      effectiveValue: "sonnet",
      effectiveModelId: "claude-sonnet",
      error: "",
    });
  });
});

describe("desktop 引擎配置 OpenClaw token 端口", () => {
  it("create / update 走带一次性 token 的引擎配置绑定，token 不进请求模型", async () => {
    mocks.createOpenClawProfile.mockResolvedValue({
      item: profileItem({ type: "openclaw", hasToken: true }),
    });
    mocks.updateOpenClawProfile.mockResolvedValue({
      item: profileItem({ type: "openclaw" }),
    });
    const ports = createDesktopEngineSettingsPorts();

    const created = await ports.createOpenClawEngineProfile!(
      { type: "openclaw", name: "GW", deviceId: "d" },
      "tok-1",
    );
    const [createReq, createToken] = mocks.createOpenClawProfile.mock.calls[0];
    expect(createReq.type).toBe("openclaw");
    expect(createReq).not.toHaveProperty("deviceId");
    expect(JSON.stringify(createReq)).not.toContain("tok-1");
    expect(createToken).toBe("tok-1");
    expect(created.hasToken).toBe(true);

    await ports.updateOpenClawEngineProfile!(
      4,
      { type: "openclaw", name: "GW" },
      "",
      true,
    );
    const [updateReq, updateToken, clear] =
      mocks.updateOpenClawProfile.mock.calls[0];
    expect(updateReq.id).toBe(4);
    expect(updateToken).toBe("");
    expect(clear).toBe(true);
  });

  it("testOpenClawEngineProfile 单独带上配置 id（让留空的 token 用本机存着的那一份），未保存的草稿 id 为 0；草稿本身不带 id", async () => {
    mocks.testOpenClawProfile.mockResolvedValue({ ok: true });
    const ports = createDesktopEngineSettingsPorts();

    await ports.testOpenClawEngineProfile!(
      { id: 4, type: "openclaw", name: "GW" } as never,
      "",
    );
    const [id, draft, token] = mocks.testOpenClawProfile.mock.calls[0];
    expect(id).toBe(4);
    expect(draft).toMatchObject({ type: "openclaw" });
    expect(draft.id).toBeUndefined();
    expect(draft.useDraft).toBeUndefined();
    expect(token).toBe("");

    await ports.testOpenClawEngineProfile!(
      { type: "openclaw", name: "GW" } as never,
      "tok",
    );
    expect(mocks.testOpenClawProfile.mock.calls[1][0]).toBe(0);
    expect(mocks.testOpenClawProfile.mock.calls[1][2]).toBe("tok");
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

  it.each([[""], ["nearby"]])(
    "存的模式是 %j（坏数据）：当作一台设备都没有，不显示成任何设备",
    async (mode) => {
      mocks.getReach.mockResolvedValue({ mode, devices: [] });
      const reach = createDesktopEngineSettingsPorts().providerReach!;

      expect(await reach.get(9)).toEqual({ mode: "devices", devices: [] });
    },
  );
});
