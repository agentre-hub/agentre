import * as React from "react";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { describe, expect, it, vi } from "vitest";

import { AGENTRE_UI_NAMESPACE, agentreUiResources } from "../i18n";
import { MarketInstallConfirmDialog } from "../market/market-install-confirm-dialog";
import { AddPluginDialog } from "./add-plugin-dialog";
import { PluginsView } from "./plugins-view";
import { UninstallPluginDialog } from "./uninstall-plugin-dialog";
import { UpdatePluginDiffDialog } from "./update-plugin-diff-dialog";
import type { MarketCatalogItemView, PluginView } from "./types";
import {
  createMockPluginsPort,
  sampleDevices,
  sampleGithubPlugin,
} from "./__testing__/fixtures";

function renderInLanguage(lng: "zh-CN" | "en", ui: React.ReactElement) {
  const instance = createInstance();
  void instance.use(initReactI18next).init({
    lng,
    fallbackLng: lng,
    resources: {
      [lng]: {
        [AGENTRE_UI_NAMESPACE]: agentreUiResources[lng],
      },
    },
    interpolation: { escapeValue: false },
  });
  return render(<I18nextProvider i18n={instance}>{ui}</I18nextProvider>);
}

const uiOnlyPlugin: PluginView = {
  syncId: "plg-spark",
  key: "spark-chart",
  name: "Spark Chart",
  version: "1.0.0",
  description: "Renders spark blocks",
  enabled: true,
  source: {
    type: "git",
    url: "https://github.com/example/spark-chart",
    official: true,
  },
  manifest: {
    displayName: "Spark Chart",
    publisher: "example-labs",
    ui: {
      api: 1,
      supported: true,
      claims: [{ placement: "fence", name: "spark" }],
      actions: ["expand"],
      domains: ["https://cdn.spark.example"],
      unsupportedPlacements: ["sidebar"],
    },
  },
  config: {},
  placement: { mode: "session" },
  toolModes: {},
  agentSyncIds: [],
  devices: [],
};

const uiWithSkillsPlugin: PluginView = {
  syncId: "plg-quill",
  key: "quill-ui",
  name: "Quill UI",
  version: "1.0.0",
  description: "Interactive quill blocks",
  enabled: true,
  source: {
    type: "git",
    url: "https://github.com/example/quill-ui",
    official: true,
  },
  manifest: {
    displayName: "Quill UI",
    publisher: "example-labs",
    skills: ["draw-quill"],
    ui: {
      api: 1,
      supported: true,
      claims: [{ placement: "tag", name: "quill" }],
      actions: ["message", "draft"],
    },
  },
  config: {},
  placement: { mode: "session" },
  toolModes: {},
  agentSyncIds: ["agent-1"],
  devices: [
    {
      fingerprint: "dev-mac",
      name: "MacBook Pro",
      online: true,
      state: "ready",
    },
  ],
};

describe("UI plugins shared views", () => {
  it("Given a UI-only plugin on Settings tab (zh-CN), Then it shows 界面 section with claims, domains, unsupported placement, hides device status / placement / 授权 / 工具 tabs", async () => {
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [uiOnlyPlugin]),
    });

    renderInLanguage(
      "zh-CN",
      <PluginsView port={port} selected="plg-spark" onSelect={vi.fn()} />,
    );

    await screen.findByRole("heading", { name: "Spark Chart" });

    expect(screen.getByRole("heading", { name: "界面" })).toBeInTheDocument();
    expect(screen.getByText("spark")).toBeInTheDocument();
    expect(screen.getByText(/cdn\.spark\.example/)).toBeInTheDocument();
    expect(screen.getByText(/当前版本不支持/)).toBeInTheDocument();
    expect(
      screen.queryByText(/你点按钮时，直接替你发出消息/),
    ).not.toBeInTheDocument();

    // 纯界面插件不显示设备状态、运行位置、工具页签与授权页签。
    expect(
      screen.queryByRole("heading", { name: "在各设备上的状态" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("heading", { name: "运行位置" }),
    ).not.toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: "授权" })).not.toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: "工具" })).not.toBeInTheDocument();
  });

  it("Given a UI + skill plugin without tools (zh-CN), Then it shows 界面 with <tag> & message copy, shows device status and 授权 tab, and hides 工具 tab", async () => {
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [uiWithSkillsPlugin]),
    });

    renderInLanguage(
      "zh-CN",
      <PluginsView port={port} selected="plg-quill" onSelect={vi.fn()} />,
    );

    await screen.findByRole("heading", { name: "Quill UI" });

    expect(screen.getByText("<quill>")).toBeInTheDocument();
    expect(
      screen.getByText(/你点按钮时，直接替你发出消息/),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("heading", { name: "在各设备上的状态" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "授权" })).toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: "工具" })).not.toBeInTheDocument();
  });

  it("Given a UI plugin whose api version is unsupported, Then Settings tab states Agentre needs an upgrade", async () => {
    const futurePlugin: PluginView = {
      ...uiOnlyPlugin,
      syncId: "plg-future",
      name: "Future UI",
      manifest: {
        ...uiOnlyPlugin.manifest,
        ui: {
          api: 99,
          supported: false,
          claims: [{ placement: "tag", name: "quill" }],
        },
      },
    };
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [futurePlugin]),
    });

    renderInLanguage(
      "zh-CN",
      <PluginsView port={port} selected="plg-future" onSelect={vi.fn()} />,
    );

    await screen.findByRole("heading", { name: "Future UI" });
    expect(screen.getByText(/升级 Agentre/)).toBeInTheDocument();
  });

  it("Given AddPluginDialog inspecting a UI plugin that collides with an enabled plugin, Then review lists UI details, names the replaced plugin, uses 安装并替换, and sends replaceSyncIds", async () => {
    const port = createMockPluginsPort({
      inspectPluginSource: vi.fn(async () => ({
        key: "quill-plus",
        name: "Quill Plus",
        version: "0.3.0",
        description: "Enhanced quill",
        publisher: "nova-labs",
        official: false,
        needsConfig: [],
        permissions: [],
        ui: {
          api: 1,
          supported: true,
          claims: [{ placement: "tag", name: "quill" }],
          actions: ["message"],
          domains: ["https://api.nova.example"],
          unsupportedPlacements: ["file-preview"],
        },
        conflicts: [
          {
            syncId: "plg-quill",
            name: "Quill UI",
            claims: [{ placement: "tag", name: "quill" }],
          },
        ],
        source: { type: "git" as const, url: "https://github.com/nova/quill" },
      })),
      addPlugin: vi.fn(async () => uiWithSkillsPlugin),
    });

    renderInLanguage(
      "zh-CN",
      <AddPluginDialog
        open
        onOpenChange={vi.fn()}
        devices={sampleDevices}
        port={port}
        onAdded={vi.fn()}
      />,
    );

    await userEvent.click(screen.getByRole("tab", { name: /Git/i }));
    await userEvent.type(
      screen.getByLabelText(/仓库地址/),
      "https://github.com/nova/quill",
    );
    await userEvent.click(screen.getByRole("button", { name: "下一步" }));

    expect(await screen.findByText(/Quill Plus/)).toBeInTheDocument();
    expect(screen.getAllByText("<quill>").length).toBeGreaterThan(0);
    expect(
      screen.getByText(/你点按钮时，直接替你发出消息/),
    ).toBeInTheDocument();
    expect(screen.getByText(/api\.nova\.example/)).toBeInTheDocument();
    expect(screen.getByText(/当前版本不支持/)).toBeInTheDocument();
    expect(screen.getByText(/会替换「Quill UI」/)).toBeInTheDocument();

    const replaceBtn = screen.getByRole("button", { name: "安装并替换" });
    await userEvent.click(replaceBtn);

    await waitFor(() => {
      expect(port.addPlugin).toHaveBeenCalledWith(
        expect.objectContaining({
          type: "git",
          replaceSyncIds: ["plg-quill"],
        }),
      );
    });
  });

  it("Given MarketInstallConfirmDialog for a colliding UI item, Then it names the replaced plugin and calls installFromMarket with replaceSyncIds", async () => {
    const port = createMockPluginsPort();
    const item: MarketCatalogItemView = {
      id: "cat-quill-plus",
      kind: "plugin",
      key: "quill-plus",
      name: "Quill Plus",
      version: "0.3.0",
      description: "Enhanced quill",
      publisher: "nova-labs",
      categories: ["design"],
      sourceSyncId: "src-team",
      sourceName: "Nova Labs",
      official: false,
      permissions: [],
      ui: {
        api: 1,
        supported: true,
        claims: [{ placement: "tag", name: "quill" }],
        actions: ["message"],
      },
      conflicts: [
        {
          syncId: "plg-quill",
          name: "Quill UI",
          claims: [{ placement: "tag", name: "quill" }],
        },
      ],
      sourceSpec: { type: "git", official: false },
    };

    renderInLanguage(
      "zh-CN",
      <MarketInstallConfirmDialog
        open
        onOpenChange={vi.fn()}
        item={item}
        devices={sampleDevices}
        port={port}
      />,
    );

    expect(screen.getByText(/会替换「Quill UI」/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "安装并替换" }));

    await waitFor(() => {
      expect(port.installFromMarket).toHaveBeenCalledWith(
        expect.objectContaining({
          item,
          replaceSyncIds: ["plg-quill"],
        }),
      );
    });
  });

  it("Given enabling a disabled UI plugin collides, When user confirms replacement, Then patchPlugin is called with replaceSyncIds", async () => {
    const disabledPlugin: PluginView = {
      ...uiOnlyPlugin,
      syncId: "plg-spark-alt",
      key: "spark-alt",
      name: "Spark Alt",
      enabled: false,
    };
    const conflictErr = Object.assign(new Error("claim conflict"), {
      code: "claim_conflict",
      conflicts: [
        {
          syncId: "plg-spark",
          name: "Spark Chart",
          claims: [{ placement: "fence", name: "spark" }],
        },
      ],
    });
    const patchPlugin = vi
      .fn()
      .mockRejectedValueOnce(conflictErr)
      .mockResolvedValueOnce({ ...disabledPlugin, enabled: true });

    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [disabledPlugin, uiOnlyPlugin]),
      patchPlugin,
    });

    renderInLanguage(
      "zh-CN",
      <PluginsView port={port} selected="plg-spark-alt" onSelect={vi.fn()} />,
    );

    await screen.findByRole("heading", { name: "Spark Alt" });
    await userEvent.click(
      screen.getByRole("switch", { name: "启用 Spark Alt" }),
    );

    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByText(/会替换「Spark Chart」/),
    ).toBeInTheDocument();
    await userEvent.click(
      within(dialog).getByRole("button", { name: /启用并替换/ }),
    );

    await waitFor(() => {
      expect(patchPlugin).toHaveBeenLastCalledWith("plg-spark-alt", {
        enabled: true,
        replaceSyncIds: ["plg-spark"],
      });
    });
  });

  it("Given UninstallPluginDialog for a UI plugin, Then it states existing conversation content turns into original text and can be installed again", () => {
    const port = createMockPluginsPort();
    renderInLanguage(
      "zh-CN",
      <UninstallPluginDialog
        open
        onOpenChange={vi.fn()}
        plugin={uiOnlyPlugin}
        port={port}
      />,
    );
    expect(screen.getByText(/原文/)).toBeInTheDocument();
    expect(screen.getByText(/装回|重新安装/)).toBeInTheDocument();
  });

  it("Given a plugin from the market the account server cannot install, Then uninstalling does not mention a local folder", () => {
    renderInLanguage(
      "zh-CN",
      <UninstallPluginDialog
        open
        onOpenChange={vi.fn()}
        plugin={{ ...uiOnlyPlugin, localOnly: true }}
        port={createMockPluginsPort()}
      />,
    );
    expect(screen.queryByText(/原始目录/)).not.toBeInTheDocument();
    expect(screen.getByText(/装回/)).toBeInTheDocument();
  });

  it("Given the account server cannot install a plugin, When Retry succeeds, Then the reason is replaced by the account's copy", async () => {
    const refused: PluginView = {
      ...uiOnlyPlugin,
      localOnly: true,
      source: { ...uiOnlyPlugin.source, localOnly: true },
      deviceOnlyReason: "source_refused",
    };
    let current = refused;
    const retryAccountInstall = vi
      .fn()
      .mockResolvedValueOnce(refused)
      .mockImplementationOnce(async () => (current = uiOnlyPlugin));
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [current]),
      retryAccountInstall,
    });
    renderInLanguage(
      "zh-CN",
      <PluginsView port={port} selected="plg-spark" onSelect={vi.fn()} />,
    );

    const reason = /没有加入账号：账号服务器只能读取公网上的 HTTPS 地址/;
    expect(await screen.findByText(reason)).toBeInTheDocument();
    expect(
      screen.getByText(/github\.com\/example\/spark-chart/),
    ).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "重试" }));
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "重试" })).toBeEnabled(),
    );
    expect(screen.getByText(reason)).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "重试" }));
    await waitFor(() =>
      expect(screen.queryByText(reason)).not.toBeInTheDocument(),
    );
    expect(retryAccountInstall).toHaveBeenLastCalledWith("plg-spark");
  });

  it("Given Retry finds the same plugin already in the account under another id, Then the page follows it", async () => {
    let list = [
      { ...uiOnlyPlugin, localOnly: true, deviceOnlyReason: "unknown_code" },
    ] as PluginView[];
    const inAccount = { ...uiOnlyPlugin, syncId: "plg-account" };
    const onSelect = vi.fn();
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => list),
      retryAccountInstall: vi.fn(async () => {
        list = [inAccount];
        return inAccount;
      }),
    });
    renderInLanguage(
      "zh-CN",
      <PluginsView port={port} selected="plg-spark" onSelect={onSelect} />,
    );

    expect(await screen.findByText(/账号服务器没有接受它/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "重试" }));
    await waitFor(() => expect(onSelect).toHaveBeenCalledWith("plg-account"));
  });

  it("Given Retry cannot reach the server, Then the failure shows next to the unchanged reason", async () => {
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [
        {
          ...uiOnlyPlugin,
          localOnly: true,
          deviceOnlyReason: "source_unavailable",
        },
      ]),
      retryAccountInstall: vi.fn(async () => {
        throw Object.assign(new Error("dial tcp"), {
          code: "account_server_unreachable",
        });
      }),
    });
    renderInLanguage(
      "zh-CN",
      <PluginsView port={port} selected="plg-spark" onSelect={vi.fn()} />,
    );

    await userEvent.click(await screen.findByRole("button", { name: "重试" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      /连不上账号服务器/,
    );
    expect(screen.getByText(/没有加入账号/)).toBeInTheDocument();
  });

  it("Given a plugin turned off because others hold its content, Then their names are shown, without a retry the host does not offer", async () => {
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [
        { ...uiOnlyPlugin, enabled: false, heldBy: ["Quill UI", "Chalk"] },
      ]),
    });
    renderInLanguage(
      "zh-CN",
      <PluginsView port={port} selected="plg-spark" onSelect={vi.fn()} />,
    );

    expect(
      await screen.findByText(/同样的内容已经由「Quill UI \/ Chalk」显示/),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "重试" }),
    ).not.toBeInTheDocument();
  });

  it("Given UpdatePluginDiffDialog with claim and action changes and a conflict, Then it renders claim & action labels and passes replaceSyncIds on confirm", async () => {
    const port = createMockPluginsPort();
    renderInLanguage(
      "zh-CN",
      <UpdatePluginDiffDialog
        open
        onOpenChange={vi.fn()}
        syncId="plg-quill"
        pluginName="Quill UI"
        currentVersion="1.0.0"
        update={{
          version: "2.0.0",
          changes: [
            { kind: "claim", action: "added", label: "tag:quill" },
            { kind: "action", action: "added", label: "message" },
          ],
          conflicts: [
            {
              syncId: "plg-old",
              name: "Old Quill",
              claims: [{ placement: "tag", name: "quill" }],
            },
          ],
        }}
        port={port}
      />,
    );

    expect(screen.getByText(/新增 · 接管内容/)).toBeInTheDocument();
    expect(screen.getByText(/新增 · 界面动作/)).toBeInTheDocument();
    expect(screen.getByText(/会替换「Old Quill」/)).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "更新并替换" }));
    await waitFor(() => {
      expect(port.updatePlugin).toHaveBeenCalledWith("plg-quill", {
        replaceSyncIds: ["plg-old"],
      });
    });
  });

  it("Given an update that failed, When the plugin list reloads behind the dialog, Then the reason stays visible", async () => {
    const port = createMockPluginsPort({
      updatePlugin: vi.fn(async () => {
        throw Object.assign(new Error("full"), { code: "storage_full" });
      }),
    });
    let reload!: () => void;
    function Host() {
      const [, setLoads] = React.useState(0);
      reload = () => setLoads((n) => n + 1);
      return (
        <UpdatePluginDiffDialog
          open
          onOpenChange={vi.fn()}
          syncId="plg-quill"
          pluginName="Quill UI"
          currentVersion="1.0.0"
          update={{
            version: "2.0.0",
            changes: [],
            conflicts: [
              {
                syncId: "plg-old",
                name: "Old Quill",
                claims: [{ placement: "tag", name: "quill" }],
              },
            ],
          }}
          port={port}
        />
      );
    }
    renderInLanguage("zh-CN", <Host />);
    await userEvent.click(screen.getByRole("button", { name: "更新并替换" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/空间已满/);

    act(reload);
    expect(screen.getByRole("alert")).toHaveTextContent(/空间已满/);
  });

  it("Given a plugin with tools (GitHub fixture), Then Tools tab is still rendered", async () => {
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [sampleGithubPlugin]),
    });

    renderInLanguage(
      "en",
      <PluginsView port={port} selected="plg-github" onSelect={vi.fn()} />,
    );

    await screen.findByRole("heading", { name: "GitHub" });
    expect(screen.getByRole("tab", { name: "Tools" })).toBeInTheDocument();
  });
});
