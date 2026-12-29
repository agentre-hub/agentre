import { beforeEach, describe, expect, it, vi } from "vitest";

const appMocks = vi.hoisted(() => ({
  ListPlugins: vi.fn(),
  GetPlugin: vi.fn(),
  ListPluginDevices: vi.fn(),
  ListPluginAgents: vi.fn(),
  InspectPluginSource: vi.fn(),
  AddPlugin: vi.fn(),
  InstallFromMarket: vi.fn(),
  UpdatePlugin: vi.fn(),
  UninstallPlugin: vi.fn(),
  RetryPluginAccountInstall: vi.fn(),
  PatchPlugin: vi.fn(),
  SetPluginSecrets: vi.fn(),
  StartPluginOAuth: vi.fn(),
  LogoutPluginOAuth: vi.fn(),
  RetryPluginDevice: vi.fn(),
  GetPluginDeviceLog: vi.fn(),
  StartPluginBind: vi.fn(),
  PollPluginBindStatus: vi.fn(),
  UnbindPluginPerson: vi.fn(),
  ListPluginSources: vi.fn(),
  AddPluginSource: vi.fn(),
  RemovePluginSource: vi.fn(),
  GetPluginCatalog: vi.fn(),
  GetPluginCatalogItem: vi.fn(),
  SelectDirectory: vi.fn(),
}));

const runtimeMocks = vi.hoisted(() => ({
  BrowserOpenURL: vi.fn(),
}));

const toastMocks = vi.hoisted(() => ({
  warning: vi.fn(),
  error: vi.fn(),
  info: vi.fn(),
  success: vi.fn(),
}));

vi.mock("../../../../../wailsjs/go/app/App", () => appMocks);
vi.mock("../../../../../wailsjs/runtime/runtime", () => runtimeMocks);
vi.mock("sonner", () => ({ toast: toastMocks }));

import type { AppView, MarketCatalogItemView } from "@agentre-hub/agentre-ui";

import { DesktopPluginPortError } from "@/lib/plugin-page-errors";
import { createDesktopPluginsPort } from "../plugins-port-desktop";

beforeEach(() => {
  for (const fn of Object.values(appMocks)) fn.mockReset();
  runtimeMocks.BrowserOpenURL.mockReset();
  for (const fn of Object.values(toastMocks)) fn.mockReset();
});

describe("createDesktopPluginsPort · 市场应用", () => {
  const programItem = {
    id: "official:app:status-panel",
    kind: "app",
    appKind: "program",
    key: "status-panel",
    name: "Status Panel",
  } as unknown as MarketCatalogItemView;
  const app = (fp: string, online = true): AppView => ({
    id: fp === "fp-local" ? "status-panel" : `${fp}::status-panel`,
    name: "Status Panel",
    kind: "program",
    state: "running",
    deviceFingerprint: fp,
    deviceOnline: online,
    source: { type: "market", managed: true },
  });

  it("装到另一台设备后交回能直接打开的应用 id", async () => {
    appMocks.InstallFromMarket.mockResolvedValue({ appId: "status-panel" });
    const port = createDesktopPluginsPort({
      listApps: async () => [app("fp-local"), app("fp-remote")],
    });
    await expect(
      port.installFromMarket({
        item: programItem,
        deviceFingerprint: "fp-remote",
      }),
    ).resolves.toEqual({ appId: "fp-remote::status-panel" });
  });

  it("应用侧的错误按应用的原因码翻译，不落成笼统的插件失败", async () => {
    appMocks.InstallFromMarket.mockRejectedValue(
      new Error("agentre-app:app_invalid_manifest app.json is broken"),
    );
    const port = createDesktopPluginsPort();
    await expect(
      port.installFromMarket({ item: programItem, deviceFingerprint: "x" }),
    ).rejects.toMatchObject({
      code: "manifest_invalid",
      message: "app.json is broken",
    });
  });

  it("只问一台设备时只给它的应用；它离线就说离线，不拿旧上报当实情", async () => {
    const port = createDesktopPluginsPort({
      listApps: async () => [app("fp-local"), app("fp-off", false)],
    });
    await expect(port.listInstalledApps!("fp-local")).resolves.toHaveLength(1);
    await expect(port.listInstalledApps!()).resolves.toHaveLength(2);
    await expect(port.listInstalledApps!("fp-off")).rejects.toMatchObject({
      code: "device_offline",
    });
  });
});

describe("createDesktopPluginsPort", () => {
  it("Given Go PluginView DTOs, When listPlugins maps them, Then Go reason codes normalize to shared PluginErrorCode and plugin_starting matches isDeviceStarting", async () => {
    appMocks.ListPlugins.mockResolvedValue([
      {
        syncId: "plg-gh",
        key: "github",
        name: "GitHub",
        version: "1.0.0",
        enabled: true,
        source: { type: "index", official: true },
        manifest: { displayName: "GitHub" },
        config: {},
        placement: { mode: "session" },
        toolModes: {},
        agentSyncIds: [],
        autoGrant: true,
        excludedAgentSyncIds: ["agent-2"],
        updateAvailable: {
          version: "1.1.0",
          commit: "abcdef1234567",
          confirmToken: "tok-update-1",
          changes: [{ kind: "tool", action: "added", label: "create_issue" }],
        },
        devices: [
          {
            fingerprint: "fp-mac",
            name: "MacBook",
            online: true,
            state: "stopped",
            reason: "starting",
            reasonCode: "plugin_starting",
          },
          {
            fingerprint: "fp-linux",
            name: "Linux Box",
            online: true,
            state: "missing_runtime",
            reason: 'exec: "node": executable file not found',
            reasonCode: "plugin_missing_runtime",
            missingCommand: "node",
          },
          {
            fingerprint: "fp-off",
            name: "NAS",
            online: false,
            state: "offline",
            reasonCode: "plugin_device_offline",
          },
        ],
      },
    ]);

    const port = createDesktopPluginsPort();
    const list = await port.listPlugins();

    expect(list).toHaveLength(1);
    expect(list[0].autoGrant).toBe(true);
    expect(list[0].excludedAgentSyncIds).toEqual(["agent-2"]);
    const [mac, linux, nas] = list[0].devices;
    expect(mac.state).toBe("stopped");
    expect(mac.reasonCode).toBe("starting");
    expect(linux.reasonCode).toBe("missing_runtime");
    expect(linux.missingCommand).toBe("node");
    expect(nas.reasonCode).toBe("device_offline");

    // 确认更新时自动携带之前缓存的 confirmToken
    appMocks.UpdatePlugin.mockResolvedValue({
      ...list[0],
      version: "1.1.0",
      updateAvailable: undefined,
    });
    const updated = await port.updatePlugin("plg-gh");
    expect(appMocks.UpdatePlugin).toHaveBeenCalledWith(
      "plg-gh",
      "tok-update-1",
    );
    expect(updated.version).toBe("1.1.0");
  });

  it("Given a plugin the account server refused, When retried, Then its reason arrives as a shared code and failures as port errors", async () => {
    const port = createDesktopPluginsPort();
    appMocks.RetryPluginAccountInstall.mockResolvedValueOnce({
      syncId: "plg-quill",
      key: "quill",
      name: "Quill",
      version: "1.0.0",
      enabled: false,
      localOnly: true,
      deviceOnlyReason: "plugin_source_refused",
      source: { type: "git", url: "https://git.example/quill" },
      manifest: { displayName: "Quill" },
    });

    const view = await port.retryAccountInstall?.("plg-quill");

    expect(appMocks.RetryPluginAccountInstall).toHaveBeenCalledWith(
      "plg-quill",
    );
    expect(view?.deviceOnlyReason).toBe("source_refused");

    appMocks.RetryPluginAccountInstall.mockRejectedValueOnce(
      new Error("agentre-plugin:account_server_unreachable dial tcp"),
    );
    await expect(port.retryAccountInstall?.("plg-quill")).rejects.toMatchObject(
      { code: "account_server_unreachable" },
    );
  });

  it("Given StartPluginOAuth returns an http(s) authorizeUrl, When startOAuth runs, Then it opens the URL via BrowserOpenURL and ignores unsafe schemes", async () => {
    const port = createDesktopPluginsPort();

    appMocks.StartPluginOAuth.mockResolvedValueOnce({
      authorizeUrl: "https://linear.app/oauth/authorize?state=abc",
      state: "abc",
      expiresAt: 1700000000000,
    });
    const res = await port.startOAuth("plg-linear", "fp-mac");
    expect(runtimeMocks.BrowserOpenURL).toHaveBeenCalledWith(
      "https://linear.app/oauth/authorize?state=abc",
    );
    expect(res).toEqual({
      authorizeUrl: "https://linear.app/oauth/authorize?state=abc",
      state: "abc",
      expiresAt: 1700000000000,
    });

    runtimeMocks.BrowserOpenURL.mockReset();
    appMocks.StartPluginOAuth.mockResolvedValueOnce({
      authorizeUrl: "javascript:alert(1)",
      state: "bad",
    });
    await port.startOAuth("plg-linear", "fp-mac");
    expect(runtimeMocks.BrowserOpenURL).not.toHaveBeenCalled();
  });

  it("Given pickDirectory, When SelectDirectory returns a path or empty string, Then it returns the path or null", async () => {
    const port = createDesktopPluginsPort();
    appMocks.SelectDirectory.mockResolvedValueOnce("/Users/dev/my-plugin");
    expect(await port.pickDirectory?.()).toBe("/Users/dev/my-plugin");

    appMocks.SelectDirectory.mockResolvedValueOnce("");
    expect(await port.pickDirectory?.()).toBeNull();
  });

  it("Given multiple target devices where one fails during setSecrets, When saving secrets, Then it names the failed device in toast and error without leaking secret values", async () => {
    appMocks.ListPluginDevices.mockResolvedValue([
      { fingerprint: "fp-mac", name: "MacBook Pro", online: true },
      { fingerprint: "fp-linux", name: "Build Server", online: true },
    ]);
    appMocks.SetPluginSecrets.mockImplementation(
      (_syncId: string, req: { deviceFingerprints: string[] }) => {
        if (req.deviceFingerprints[0] === "fp-linux") {
          return Promise.reject(
            new Error(
              "agentre-plugin:plugin_device_offline target device is offline",
            ),
          );
        }
        return Promise.resolve();
      },
    );

    const port = createDesktopPluginsPort();
    await port.listDevices();

    const secretToken = "ghp_super_secret_token_99999";
    let caught: unknown;
    try {
      await port.setSecrets("plg-gh", {
        secrets: { GITHUB_TOKEN: secretToken },
        deviceFingerprints: ["fp-mac", "fp-linux"],
      });
    } catch (err) {
      caught = err;
    }

    expect(caught).toBeInstanceOf(DesktopPluginPortError);
    const err = caught as DesktopPluginPortError;
    expect(err.code).toBe("device_offline");
    expect(err.message).toContain("Build Server");
    expect(err.message).not.toContain("MacBook Pro");
    expect(err.message).not.toContain(secretToken);
    expect(toastMocks.warning).toHaveBeenCalledTimes(1);
    expect(String(toastMocks.warning.mock.calls[0][0])).toContain(
      "Build Server",
    );
    expect(String(toastMocks.warning.mock.calls[0][0])).not.toContain(
      secretToken,
    );
  });

  it("Given backend returns agentre-plugin error codes, When any port call fails, Then it throws DesktopPluginPortError with mapped shared PluginErrorCode", async () => {
    const port = createDesktopPluginsPort();
    appMocks.AddPlugin.mockRejectedValueOnce(
      new Error("agentre-plugin:plugin_key_exists plugin key already exists"),
    );

    await expect(
      port.addPlugin({
        type: "remote",
        name: "Linear",
        url: "https://mcp.linear.app",
      }),
    ).rejects.toMatchObject({
      name: "DesktopPluginPortError",
      code: "duplicate_key",
    });

    appMocks.GetPluginCatalog.mockResolvedValueOnce({
      items: [],
      errorCode: "checksum_mismatch",
      error: "sha256 mismatch",
    });
    const catalog = await port.getCatalog({ refresh: true });
    expect(catalog.errorCode).toBe("checksum_mismatch");
  });

  it("Given UI manifest, skills, claim/action diff kinds, and who displays which content, When mapped through desktop port, Then all UI fields round-trip accurately", async () => {
    const port = createDesktopPluginsPort();

    appMocks.ListPlugins.mockResolvedValueOnce([
      {
        syncId: "plg-quill",
        key: "quill-ui",
        name: "Quill UI",
        version: "1.0.0",
        enabled: true,
        source: { type: "git", official: true },
        manifest: {
          displayName: "Quill UI",
          skills: ["draw-quill"],
          ui: {
            api: 1,
            supported: true,
            claims: [{ placement: "tag", name: "quill" }],
            actions: ["message"],
            domains: ["https://api.quill.example"],
            unsupportedPlacements: ["sidebar"],
          },
        },
        config: {},
        placement: { mode: "session" },
        toolModes: {},
        agentSyncIds: [],
        autoGrant: false,
        excludedAgentSyncIds: [],
        shownByOthers: [
          {
            syncId: "plg-dev",
            name: "Quill Dev",
            claims: [{ placement: "tag", name: "quill" }],
            localOnly: true,
          },
        ],
        updateAvailable: {
          version: "2.0.0",
          confirmToken: "tok-ui-2",
          changes: [
            { kind: "claim", action: "added", label: "fence:spark" },
            { kind: "action", action: "added", label: "expand" },
          ],
          takeovers: [
            {
              syncId: "plg-spark",
              name: "Spark Chart",
              claims: [{ placement: "fence", name: "spark" }],
            },
          ],
        },
        devices: [],
      },
    ]);

    const list = await port.listPlugins();
    expect(list[0].manifest.skills).toEqual(["draw-quill"]);
    expect(list[0].manifest.ui).toEqual({
      api: 1,
      supported: true,
      claims: [{ placement: "tag", name: "quill" }],
      actions: ["message"],
      domains: ["https://api.quill.example"],
      unsupportedPlacements: ["sidebar"],
    });
    expect(list[0].updateAvailable?.changes).toEqual([
      { kind: "claim", action: "added", label: "fence:spark" },
      { kind: "action", action: "added", label: "expand" },
    ]);
    expect(list[0].updateAvailable?.takeovers).toEqual([
      {
        syncId: "plg-spark",
        name: "Spark Chart",
        claims: [{ placement: "fence", name: "spark" }],
      },
    ]);
    expect(list[0].shownByOthers).toEqual([
      {
        syncId: "plg-dev",
        name: "Quill Dev",
        claims: [{ placement: "tag", name: "quill" }],
        localOnly: true,
      },
    ]);
  });

  it("Given content other plugins display now, When inspecting a source or reading the market, Then it arrives as takeovers", async () => {
    const port = createDesktopPluginsPort();
    const takeovers = [
      {
        syncId: "plg-spark",
        name: "Spark Chart",
        claims: [{ placement: "fence", name: "spark" }],
      },
    ];
    appMocks.InspectPluginSource.mockResolvedValueOnce({
      key: "spark-plus",
      name: "Spark Plus",
      version: "1.0.0",
      source: { type: "git" },
      takeovers,
    });
    appMocks.GetPluginCatalog.mockResolvedValueOnce({
      items: [
        {
          id: "cat-spark-plus",
          kind: "plugin",
          key: "spark-plus",
          name: "Spark Plus",
          version: "1.0.0",
          sourceSpec: { type: "git" },
          takeovers,
        },
      ],
    });

    const preview = await port.inspectPluginSource?.({
      type: "git",
      url: "https://git.example/spark-plus",
    });
    const catalog = await port.getCatalog();

    expect(preview?.takeovers).toEqual(takeovers);
    expect(catalog.items[0].takeovers).toEqual(takeovers);
  });
});
