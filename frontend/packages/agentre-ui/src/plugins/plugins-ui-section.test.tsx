import * as React from "react";
import { act, render, screen, waitFor } from "@testing-library/react";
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

function expectQuillTakeover() {
  expect(screen.getByText("这些内容会改由本插件显示")).toBeInTheDocument();
  expect(
    screen
      .getAllByRole("listitem")
      .map((li) => li.textContent)
      .filter((text) => text?.includes("Quill UI")),
  ).toEqual(["<quill>：现在由「Quill UI」显示"]);
  expect(screen.getByText(/原来的插件不会停用/)).toHaveTextContent(
    /停用或卸载本插件后/,
  );
}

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

  it("Given AddPluginDialog inspecting a UI plugin whose content another plugin displays now, Then review lists UI details, says which content moves and from which plugin, and installs without further confirmation", async () => {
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
        takeovers: [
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
    expectQuillTakeover();
    expect(screen.queryByText(/只在这台设备上/)).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "安装" }));

    await waitFor(() => {
      expect(port.addPlugin).toHaveBeenCalledWith({
        type: "git",
        url: "https://github.com/nova/quill",
      });
    });
  });

  it("Given a local folder whose content another plugin displays now, When reviewing the install, Then it says the change applies to this device only", async () => {
    const port = createMockPluginsPort({
      pickDirectory: vi.fn(async () => null),
      inspectPluginSource: vi.fn(async () => ({
        key: "quill-dev",
        name: "Quill Dev",
        version: "0.1.0",
        needsConfig: [],
        permissions: [],
        takeovers: [
          {
            syncId: "plg-quill",
            name: "Quill UI",
            claims: [{ placement: "tag", name: "quill" }],
          },
        ],
        source: { type: "directory" as const, path: "/tmp/quill" },
      })),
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

    await userEvent.click(screen.getByRole("tab", { name: "本地目录" }));
    await userEvent.type(
      screen.getByPlaceholderText("/path/to/plugin"),
      "/tmp/quill",
    );
    await userEvent.click(screen.getByRole("button", { name: "下一步" }));

    expect(await screen.findByText(/只在这台设备上/)).toBeInTheDocument();
    expectQuillTakeover();
    expect(screen.getByRole("button", { name: "安装" })).toBeEnabled();
  });

  it("Given MarketInstallConfirmDialog for a UI item whose content other plugins display now, Then it lists each of them and installs without further confirmation", async () => {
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
      takeovers: [
        {
          syncId: "plg-quill",
          name: "Quill UI",
          claims: [{ placement: "tag", name: "quill" }],
        },
        {
          syncId: "plg-spark",
          name: "Spark Chart",
          claims: [
            { placement: "fence", name: "spark" },
            { placement: "fence", name: "ember" },
          ],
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

    expectQuillTakeover();
    expect(
      screen
        .getAllByRole("listitem")
        .some(
          (li) => li.textContent === "spark, ember：现在由「Spark Chart」显示",
        ),
    ).toBe(true);
    await userEvent.click(screen.getByRole("button", { name: "安装" }));

    await waitFor(() => {
      expect(port.installFromMarket).toHaveBeenCalledWith({ item });
    });
  });

  it("Given a disabled plugin whose content another plugin displays, When enabled, Then it is enabled without asking", async () => {
    const disabledPlugin: PluginView = {
      ...uiOnlyPlugin,
      syncId: "plg-spark-alt",
      key: "spark-alt",
      name: "Spark Alt",
      enabled: false,
    };
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [disabledPlugin, uiOnlyPlugin]),
      patchPlugin: vi.fn(async () => ({ ...disabledPlugin, enabled: true })),
    });

    renderInLanguage(
      "zh-CN",
      <PluginsView port={port} selected="plg-spark-alt" onSelect={vi.fn()} />,
    );

    await screen.findByRole("heading", { name: "Spark Alt" });
    const toggle = screen.getByRole("switch", { name: "启用 Spark Alt" });
    await userEvent.click(toggle);

    await waitFor(() => expect(toggle).toBeChecked());
    expect(port.patchPlugin).toHaveBeenCalledWith("plg-spark-alt", {
      enabled: true,
    });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("Given some of an enabled plugin's content is displayed by another, When 改由本插件显示 is clicked, Then the plugin is enabled again and the note goes away", async () => {
    let current: PluginView = {
      ...uiOnlyPlugin,
      manifest: {
        ui: {
          api: 1,
          supported: true,
          claims: [
            { placement: "fence", name: "spark" },
            { placement: "tag", name: "ember" },
            { placement: "tag", name: "ash" },
          ],
        },
      },
      shownByOthers: [
        {
          syncId: "plg-quill",
          name: "Quill UI",
          claims: [{ placement: "fence", name: "spark" }],
        },
        {
          syncId: "plg-ash",
          name: "Ash UI",
          claims: [{ placement: "tag", name: "ash" }],
        },
      ],
    };
    let finish!: () => void;
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [current]),
      patchPlugin: vi.fn(
        () =>
          new Promise<PluginView>((resolve) => {
            finish = () => {
              current = { ...current, shownByOthers: undefined };
              resolve(current);
            };
          }),
      ),
    });
    renderInLanguage(
      "zh-CN",
      <PluginsView port={port} selected="plg-spark" onSelect={vi.fn()} />,
    );

    const row = (await screen.findByText("现由「Quill UI」显示")).closest("li");
    expect(row).toHaveTextContent("显示 spark 代码块");
    expect(
      screen.getByText("现由「Ash UI」显示").closest("li"),
    ).toHaveTextContent("<ash>");
    // 一次拿回全部，所以只有一个按钮。
    const button = screen.getByRole("button", { name: "改由本插件显示" });

    await userEvent.click(button);
    expect(button).toBeDisabled();
    expect(port.patchPlugin).toHaveBeenCalledWith("plg-spark", {
      enabled: true,
    });

    await act(async () => finish());
    await waitFor(() =>
      expect(screen.queryByText(/现由/)).not.toBeInTheDocument(),
    );
    expect(
      screen.queryByRole("button", { name: "改由本插件显示" }),
    ).not.toBeInTheDocument();
  });

  it("Given 改由本插件显示 fails, Then the reason is shown and the button can be used again", async () => {
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [
        {
          ...uiOnlyPlugin,
          shownByOthers: [
            {
              syncId: "plg-quill",
              name: "Quill UI",
              claims: [{ placement: "fence", name: "spark" }],
            },
          ],
        },
      ]),
      patchPlugin: vi.fn(async () => {
        throw Object.assign(new Error("dial tcp"), {
          code: "account_server_unreachable",
        });
      }),
    });
    renderInLanguage(
      "zh-CN",
      <PluginsView port={port} selected="plg-spark" onSelect={vi.fn()} />,
    );

    await userEvent.click(
      await screen.findByRole("button", { name: "改由本插件显示" }),
    );
    expect(await screen.findByRole("alert")).toHaveTextContent(
      /连不上账号服务器/,
    );
    expect(
      screen.getByRole("button", { name: "改由本插件显示" }),
    ).toBeEnabled();
  });

  it("Given the content is displayed by a plugin installed from a local folder, Then it is named as this device only, without a button that could not work", async () => {
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [
        {
          ...uiOnlyPlugin,
          shownByOthers: [
            {
              syncId: "plg-dev",
              name: "Spark Dev",
              claims: [{ placement: "fence", name: "spark" }],
              localOnly: true,
            },
          ],
        },
      ]),
    });
    renderInLanguage(
      "zh-CN",
      <PluginsView port={port} selected="plg-spark" onSelect={vi.fn()} />,
    );

    expect(
      await screen.findByText("现由「Spark Dev」显示（仅此设备）"),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "改由本插件显示" }),
    ).not.toBeInTheDocument();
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

  it("Given a disabled plugin, Then the page does not say who displays its content, nor offers a retry the host does not have", async () => {
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [
        {
          ...uiOnlyPlugin,
          enabled: false,
          shownByOthers: [
            {
              syncId: "plg-quill",
              name: "Quill UI",
              claims: [{ placement: "fence", name: "spark" }],
            },
          ],
        },
      ]),
    });
    renderInLanguage(
      "zh-CN",
      <PluginsView port={port} selected="plg-spark" onSelect={vi.fn()} />,
    );

    await screen.findByRole("heading", { name: "Spark Chart" });
    expect(screen.queryByText(/Quill UI/)).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "改由本插件显示" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "重试" }),
    ).not.toBeInTheDocument();
  });

  it("Given UpdatePluginDiffDialog with claim and action changes that moves content from another plugin, Then it renders claim & action labels, names that plugin, and updates without further confirmation", async () => {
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
          takeovers: [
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
    expect(screen.getByText(/现在由「Old Quill」显示/)).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "确认更新" }));
    await waitFor(() => {
      expect(port.updatePlugin).toHaveBeenCalledWith("plg-quill");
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
          }}
          port={port}
        />
      );
    }
    renderInLanguage("zh-CN", <Host />);
    await userEvent.click(screen.getByRole("button", { name: "确认更新" }));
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
