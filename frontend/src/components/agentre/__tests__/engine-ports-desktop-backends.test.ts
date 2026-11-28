import { describe, expect, it, vi } from "vitest";

/**
 * desktop 端口把 BackendItem 显式挑成 BackendView：漏一个字段不会报错，
 * 只会让编辑弹窗把已经存进 config_json 的值显示成空（写进去读不回）。
 */
const mocks = vi.hoisted(() => ({
  listEngineProfiles: vi.fn(),
  listHermesProviders: vi.fn(),
  loginHermes: vi.fn(),
  logoutHermes: vi.fn(),
  getBackendCredentialStatus: vi.fn(),
}));

vi.mock("../../../wailsjs/go/app/App", () => ({
  ListEngineProfiles: mocks.listEngineProfiles,
  ListHermesAuthProviders: mocks.listHermesProviders,
  LoginHermesBackend: mocks.loginHermes,
  LogoutHermesBackend: mocks.logoutHermes,
  GetBackendCredentialStatus: mocks.getBackendCredentialStatus,
}));

import { createDesktopEngineSettingsPorts } from "../engine-ports-desktop";

describe("desktop 后端的 hermes 字段", () => {
  it("Server URL 要穿过端口映射回到 UI", async () => {
    mocks.listEngineProfiles.mockResolvedValue({
      items: [
        {
          id: 1,
          syncId: "01M2JEDJZ7RDRWHV8DXB8VAZMQ",
          name: "local-hermes",
          type: "hermes",
          hermesUrl: "http://127.0.0.1:9119",
        },
      ],
    });

    const rows = await createDesktopEngineSettingsPorts().listBackends();

    expect(rows[0].hermesUrl).toBe("http://127.0.0.1:9119");
  });

  // 与 hermesUrl 同一族的 write-read 回归：登录成功后写进 config_json 的
  // hermesAuthProvider / hermesUserId 必须能被显式映射读回来。
  it("认证 provider 与 userId 要穿过端口映射回到 UI", async () => {
    mocks.listEngineProfiles.mockResolvedValue({
      items: [
        {
          id: 2,
          syncId: "01M2JEDJZ7RDRWHV8DXB8VAZMR",
          name: "gated-hermes",
          type: "hermes",
          hermesUrl: "http://10.0.0.8:9119",
          hermesAuthProvider: "basic",
          hermesUserId: "user-7",
        },
      ],
    });

    const rows = await createDesktopEngineSettingsPorts().listBackends();

    expect(rows[0].hermesAuthProvider).toBe("basic");
    expect(rows[0].hermesUserId).toBe("user-7");
  });

  it("登录与退出登录走对应绑定", async () => {
    mocks.loginHermes.mockResolvedValue({
      provider: "basic",
      userId: "user-7",
    });
    mocks.logoutHermes.mockResolvedValue({});
    const ports = createDesktopEngineSettingsPorts();

    const result = await ports.loginHermesBackend?.({
      url: "http://10.0.0.8:9119",
      provider: "basic",
      username: "alice",
      password: "secret",
    });
    expect(result).toEqual({ provider: "basic", userId: "user-7" });

    await ports.logoutHermesBackend?.({ url: "http://10.0.0.8:9119" });
    expect(mocks.logoutHermes).toHaveBeenCalledTimes(1);
  });

  it("列出认证 provider 去掉 Wails 包装", async () => {
    mocks.listHermesProviders.mockResolvedValue({
      providers: [
        { name: "basic", displayName: "Basic", supportsPassword: true },
      ],
    });

    const providers =
      await createDesktopEngineSettingsPorts().listHermesAuthProviders?.(
        "http://10.0.0.8:9119",
      );

    expect(providers).toEqual([
      { name: "basic", displayName: "Basic", supportsPassword: true },
    ]);
  });
});

// 引擎配置不属于某台设备，凭据只存在本机上：这几个操作都落在本机（deviceId 为空）。
// 退出一份已保存配置的登录时带上它的引擎配置 id，配置上显示的登录身份才会一并清掉。
describe("desktop 凭据操作落在本机", () => {
  it("列提供方按本机查", async () => {
    mocks.listHermesProviders.mockResolvedValue({ providers: [] });

    await createDesktopEngineSettingsPorts().listHermesAuthProviders?.(
      "http://10.0.0.8:9119",
    );

    expect(mocks.listHermesProviders).toHaveBeenCalledWith(
      expect.objectContaining({ url: "http://10.0.0.8:9119", deviceId: "" }),
    );
  });

  it("登录落在本机", async () => {
    mocks.loginHermes.mockResolvedValue({ provider: "basic", userId: "u" });

    await createDesktopEngineSettingsPorts().loginHermesBackend?.({
      url: "http://10.0.0.8:9119",
      provider: "basic",
      username: "alice",
      password: "secret",
    });

    expect(mocks.loginHermes).toHaveBeenCalledWith(
      expect.objectContaining({ url: "http://10.0.0.8:9119", deviceId: "" }),
    );
  });

  it("登出落在本机，带上已保存配置的引擎配置 id", async () => {
    mocks.logoutHermes.mockResolvedValue({});

    await createDesktopEngineSettingsPorts().logoutHermesBackend?.({
      engineProfileId: 7,
      url: "http://10.0.0.8:9119",
    });

    expect(mocks.logoutHermes.mock.lastCall?.[0]).toEqual(
      expect.objectContaining({
        engineProfileId: 7,
        url: "http://10.0.0.8:9119",
        deviceId: "",
      }),
    );
  });

  it("还没保存的草稿登出只按 URL（引擎配置 id 为 0）", async () => {
    mocks.logoutHermes.mockResolvedValue({});

    await createDesktopEngineSettingsPorts().logoutHermesBackend?.({
      url: "http://10.0.0.8:9119",
    });

    expect(mocks.logoutHermes.mock.lastCall?.[0]).toEqual(
      expect.objectContaining({
        engineProfileId: 0,
        url: "http://10.0.0.8:9119",
      }),
    );
  });

  it("凭据状态查询按 type/syncId/hermesUrl 查本机，并去掉包装", async () => {
    mocks.getBackendCredentialStatus.mockResolvedValue({
      openClawTokenSaved: true,
      hermesLoggedIn: false,
      hermesProvider: "",
      hermesUserId: "",
    });

    const status =
      await createDesktopEngineSettingsPorts().backendCredentialStatus?.({
        type: "openclaw",
        syncId: "sync-1",
      });

    expect(mocks.getBackendCredentialStatus).toHaveBeenCalledWith(
      expect.objectContaining({
        type: "openclaw",
        syncId: "sync-1",
        hermesUrl: "",
        deviceId: "",
      }),
    );
    expect(status).toEqual({
      openClawTokenSaved: true,
      hermesLoggedIn: false,
      hermesProvider: "",
      hermesUserId: "",
    });
  });
});
