import * as React from "react";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { PluginLinkTab } from "./plugin-link-tab";
import { PluginSetupTab } from "./plugin-setup-tab";
import { PluginsView } from "./plugins-view";
import type { PluginView } from "./types";
import {
  createMockPluginsPort,
  sampleAgents,
  sampleDevices,
  sampleGithubPlugin,
  sampleLinearPlugin,
  sampleTelegramPlugin,
} from "./__testing__/fixtures";

describe("PluginsView", () => {
  it("Given loading plugins, Then skeleton placeholders are shown", () => {
    const port = createMockPluginsPort({
      listPlugins: vi.fn(() => new Promise<never>(() => {})),
    });
    render(<PluginsView port={port} selected={null} onSelect={vi.fn()} />);

    expect(
      document.querySelectorAll('[aria-busy="true"]').length,
    ).toBeGreaterThan(0);
  });

  it("Given listPlugins fails, When user clicks Retry, Then it reloads and shows plugins", async () => {
    const listPlugins = vi
      .fn()
      .mockRejectedValueOnce(new Error("dial tcp: connection refused"))
      .mockResolvedValueOnce([sampleGithubPlugin]);
    const port = createMockPluginsPort({ listPlugins });

    render(
      <PluginsView port={port} selected="plg-github" onSelect={vi.fn()} />,
    );

    const alert = await screen.findByRole("alert");
    const retryBtn = within(alert).getByRole("button", { name: /Retry/i });
    await userEvent.click(retryBtn);

    expect(
      await screen.findByRole("heading", { name: "GitHub" }),
    ).toBeInTheDocument();
  });

  it("Given no installed plugins, Then empty state shows Browse market and Add manually actions", async () => {
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => []),
    });
    const onSelect = vi.fn();

    render(<PluginsView port={port} selected={null} onSelect={onSelect} />);

    const browseBtn = await screen.findByRole("button", {
      name: /Browse market/i,
    });
    expect(
      screen.getByRole("button", { name: /Add manually/i }),
    ).toBeInTheDocument();

    await userEvent.click(browseBtn);
    expect(onSelect).toHaveBeenCalledWith("market");
  });

  it("Given installed plugins, Then Market is first in sidebar, search filters list, selection is controlled, and Back returns to list", async () => {
    const port = createMockPluginsPort();
    const onSelect = vi.fn();

    render(
      <PluginsView port={port} selected="plg-github" onSelect={onSelect} />,
    );

    await screen.findByRole("heading", { name: "GitHub" });

    const nav = screen.getByRole("navigation", { name: /Plugins/i });
    const buttons = within(nav).getAllByRole("button");
    expect(buttons[0]).toHaveTextContent(/Market/i);

    const search = screen.getByRole("searchbox", { name: /Search plugins/i });
    await userEvent.type(search, "Tele");
    expect(within(nav).getByText("Telegram")).toBeInTheDocument();
    expect(within(nav).queryByText("Linear")).not.toBeInTheDocument();

    await userEvent.click(within(nav).getByText("Telegram"));
    expect(onSelect).toHaveBeenCalledWith("plg-telegram");

    await userEvent.click(
      screen.getByRole("button", { name: /Back to plugins/i }),
    );
    expect(onSelect).toHaveBeenCalledWith(null);
  });

  it("Given GitHub plugin detail Setup tab, Then device states, missing config, secret device list (no values), and placement controls render accurately", async () => {
    const port = createMockPluginsPort();
    render(
      <PluginsView port={port} selected="plg-github" onSelect={vi.fn()} />,
    );

    await screen.findByRole("heading", { name: "GitHub" });

    // 通知与回复 tab is hidden for non-event/callback plugins
    expect(
      screen.queryByRole("tab", { name: /Notifications & replies/i }),
    ).not.toBeInTheDocument();

    // Missing config names the manifest field title, not the raw env key
    expect(
      screen.getByText(/Missing required fields: Personal Access Token/i),
    ).toBeInTheDocument();
    expect(screen.queryByText(/GITHUB_TOKEN/)).not.toBeInTheDocument();
    // Secret field displays stored devices, never a value
    expect(screen.getByText(/Saved on MacBook Pro/i)).toBeInTheDocument();
    // Regular plugin allows both Follow session and Pin to device
    expect(
      screen.getByRole("tab", { name: /Follow session/i }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("tab", { name: /Pin to device/i }),
    ).toBeInTheDocument();

    // Non-secret config edit & save
    const orgInput = screen.getByLabelText("Default Organization");
    await userEvent.clear(orgInput);
    await userEvent.type(orgInput, "my-org");
    await userEvent.click(screen.getByRole("button", { name: /Save config/i }));

    await waitFor(() => {
      expect(port.patchPlugin).toHaveBeenCalledWith("plg-github", {
        config: { DEFAULT_ORG: "my-org" },
      });
    });
  });

  it("Given Linear plugin with needs_login, missing_runtime and failed devices, Then sign in, re-check, retry and expandable raw error all work", async () => {
    const port = createMockPluginsPort();
    render(
      <PluginsView port={port} selected="plg-linear" onSelect={vi.fn()} />,
    );

    await screen.findByRole("heading", { name: "Linear" });

    // needs_login -> Sign in
    await userEvent.click(screen.getByRole("button", { name: /Sign in/i }));
    expect(port.startOAuth).toHaveBeenCalledWith("plg-linear", "dev-mac");

    // missing_runtime names command and Re-check calls retryDevice
    expect(screen.getByText(/node/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /Re-check/i }));
    expect(port.retryDevice).toHaveBeenCalledWith("plg-linear", "dev-build");

    // failed shows friendly text + expandable raw + Retry
    await userEvent.click(
      screen.getByRole("button", { name: /Show details/i }),
    );
    expect(screen.getByText(/dial tcp 127\.0\.0\.1:8888/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /^Retry$/i }));
    expect(port.retryDevice).toHaveBeenCalledWith("plg-linear", "dev-gpu");
  });

  it("Given Tools and Grants tabs, Then hidden tools are omitted, tools group by read-only, group bulk mode works, and unsupported backends are marked disabled", async () => {
    const port = createMockPluginsPort();
    render(
      <PluginsView port={port} selected="plg-github" onSelect={vi.fn()} />,
    );

    await screen.findByRole("heading", { name: "GitHub" });

    // Keyboard navigation from Setup -> Tools
    const setupTab = screen.getByRole("tab", { name: /Settings/i });
    setupTab.focus();
    await userEvent.keyboard("{ArrowRight}");
    expect(screen.getByRole("tab", { name: /Tools/i })).toHaveAttribute(
      "aria-selected",
      "true",
    );

    expect(screen.getByText("list_issues")).toBeInTheDocument();
    expect(screen.getByText("create_pr")).toBeInTheDocument();
    expect(screen.queryByText("internal_sync")).not.toBeInTheDocument();
    expect(screen.getByText(/Read-only/i)).toBeInTheDocument();
    expect(screen.getByText(/Modifies content/i)).toBeInTheDocument();

    // Bulk group mode change ("Set all to..." -> "Off")
    const setAllButtons = screen.getAllByRole("button", {
      name: /Set all to/i,
    });
    await userEvent.click(setAllButtons[1]);
    await userEvent.click(
      await screen.findByRole("menuitem", { name: /^Off$/i }),
    );
    await waitFor(() => {
      expect(port.patchPlugin).toHaveBeenCalledWith("plg-github", {
        toolModes: { list_issues: "allow", create_pr: "off" },
      });
    });

    // Switch to Grants tab
    await userEvent.click(screen.getByRole("tab", { name: /Access/i }));
    const legacyCheckbox = screen.getByRole("checkbox", {
      name: /Legacy Bot/i,
    });
    expect(legacyCheckbox).toBeDisabled();
    expect(
      screen.getByText(/This backend does not support plugins/i),
    ).toBeInTheDocument();

    const reviewerCheckbox = screen.getByRole("checkbox", {
      name: /Code Reviewer/i,
    });
    await userEvent.click(reviewerCheckbox);
    await waitFor(() => {
      expect(port.patchPlugin).toHaveBeenCalledWith("plg-github", {
        agentSyncIds: ["agent-1", "agent-2"],
      });
    });
  });

  it("Given Telegram event/callback plugin, Then placement is device-only, Notifications & replies tab enforces required default agent when create is enabled, and unbind works", async () => {
    const port = createMockPluginsPort();
    render(
      <PluginsView port={port} selected="plg-telegram" onSelect={vi.fn()} />,
    );

    await screen.findByRole("heading", { name: "Telegram" });

    // Setup tab must NOT offer Follow session for events/callback plugins
    expect(
      screen.queryByRole("tab", { name: /Follow session/i }),
    ).not.toBeInTheDocument();

    // Open Notifications & replies tab
    await userEvent.click(
      screen.getByRole("tab", { name: /Notifications & replies/i }),
    );

    // Unbind existing person
    expect(screen.getByText("Lin")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /Unbind/i }));
    await waitFor(() => {
      expect(port.unbindPerson).toHaveBeenCalledWith("plg-telegram", "@lin");
    });

    // Enable "Start new sessions" -> requires picking at least one agent + default agent
    const createSwitch = screen.getByRole("switch", {
      name: /Start new sessions/i,
    });
    await userEvent.click(createSwitch);

    // Since no agent is checked yet, saving is blocked and prompts for agent + default agent
    expect(screen.getByText(/Select at least one agent/i)).toBeInTheDocument();

    const backendCheckbox = screen.getByRole("checkbox", {
      name: /Backend Engineer/i,
    });
    await userEvent.click(backendCheckbox);

    // Default agent auto-populates to the first checked agent and Save sends valid link
    await userEvent.click(
      screen.getByRole("button", { name: /Save session creation/i }),
    );
    await waitFor(() => {
      expect(port.patchPlugin).toHaveBeenCalledWith(
        "plg-telegram",
        expect.objectContaining({
          link: expect.objectContaining({
            can: expect.objectContaining({ create: true }),
            createAgentSyncIds: ["agent-1"],
            defaultAgentSyncId: "agent-1",
          }),
        }),
      );
    });
  });

  it("Given header Enable switch, When toggled off, Then patchPlugin enabled=false is called and live region announces state change", async () => {
    const port = createMockPluginsPort();
    render(
      <PluginsView port={port} selected="plg-github" onSelect={vi.fn()} />,
    );

    await screen.findByRole("heading", { name: "GitHub" });
    const toggle = screen.getByRole("switch", { name: /Enable GitHub/i });
    await userEvent.click(toggle);

    await waitFor(() => {
      expect(port.patchPlugin).toHaveBeenCalledWith("plg-github", {
        enabled: false,
      });
    });
    expect(screen.getByRole("status")).toHaveTextContent(/disabled/i);
  });

  it("Given a loaded plugin on Tools tab, When refreshKey bumps, Then skeleton is NOT shown, tab stays on Tools, and new data replaces old data", async () => {
    let resolveSecond!: (list: PluginView[]) => void;
    const secondPromise = new Promise<PluginView[]>((resolve) => {
      resolveSecond = resolve;
    });
    const updatedGithub: PluginView = {
      ...sampleGithubPlugin,
      version: "2.0.9",
    };
    const listPlugins = vi
      .fn()
      .mockResolvedValueOnce([sampleGithubPlugin])
      .mockReturnValueOnce(secondPromise);
    const port = createMockPluginsPort({ listPlugins });

    const { rerender } = render(
      <PluginsView
        port={port}
        selected="plg-github"
        onSelect={vi.fn()}
        refreshKey={0}
      />,
    );

    await screen.findByRole("heading", { name: "GitHub" });
    await userEvent.click(screen.getByRole("tab", { name: /Tools/i }));
    expect(screen.getByRole("tab", { name: /Tools/i })).toHaveAttribute(
      "aria-selected",
      "true",
    );

    // Bump refreshKey -> background refresh must NOT mount skeletons or reset tab
    rerender(
      <PluginsView
        port={port}
        selected="plg-github"
        onSelect={vi.fn()}
        refreshKey={1}
      />,
    );

    expect(document.querySelectorAll('[aria-busy="true"]').length).toBe(0);
    expect(screen.getByRole("tab", { name: /Tools/i })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(screen.getByText("list_issues")).toBeInTheDocument();

    resolveSecond([updatedGithub]);
    expect(await screen.findByText("v2.0.9")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /Tools/i })).toHaveAttribute(
      "aria-selected",
      "true",
    );
  });

  it("Given overlapping background refreshes, When an older request resolves after a newer one, Then the older result is ignored", async () => {
    let resolveFirstBg!: (list: PluginView[]) => void;
    let resolveSecondBg!: (list: PluginView[]) => void;
    const firstBg = new Promise<PluginView[]>((r) => {
      resolveFirstBg = r;
    });
    const secondBg = new Promise<PluginView[]>((r) => {
      resolveSecondBg = r;
    });

    const listPlugins = vi
      .fn()
      .mockResolvedValueOnce([sampleGithubPlugin])
      .mockReturnValueOnce(firstBg)
      .mockReturnValueOnce(secondBg);
    const port = createMockPluginsPort({ listPlugins });

    const { rerender } = render(
      <PluginsView
        port={port}
        selected="plg-github"
        onSelect={vi.fn()}
        refreshKey={0}
      />,
    );
    await screen.findByText("v2.0.0");

    rerender(
      <PluginsView
        port={port}
        selected="plg-github"
        onSelect={vi.fn()}
        refreshKey={1}
      />,
    );
    rerender(
      <PluginsView
        port={port}
        selected="plg-github"
        onSelect={vi.fn()}
        refreshKey={2}
      />,
    );

    // Newer finishes first with v2.2.0
    resolveSecondBg([{ ...sampleGithubPlugin, version: "2.2.0" }]);
    expect(await screen.findByText("v2.2.0")).toBeInTheDocument();

    // Older finishes later with stale v2.1.0 -> must be ignored
    resolveFirstBg([{ ...sampleGithubPlugin, version: "2.1.0" }]);
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.getByText("v2.2.0")).toBeInTheDocument();
    expect(screen.queryByText("v2.1.0")).not.toBeInTheDocument();
  });

  it("Given a loaded view, When a background refresh fails, Then loaded content stays visible with an inline retry notice", async () => {
    const listPlugins = vi
      .fn()
      .mockResolvedValueOnce([sampleGithubPlugin])
      .mockRejectedValueOnce(new Error("dial tcp: connection refused"))
      .mockResolvedValueOnce([{ ...sampleGithubPlugin, version: "2.3.0" }]);
    const port = createMockPluginsPort({ listPlugins });

    const { rerender } = render(
      <PluginsView
        port={port}
        selected="plg-github"
        onSelect={vi.fn()}
        refreshKey={0}
      />,
    );
    await screen.findByRole("heading", { name: "GitHub" });

    rerender(
      <PluginsView
        port={port}
        selected="plg-github"
        onSelect={vi.fn()}
        refreshKey={1}
      />,
    );

    const alert = await screen.findByRole("alert");
    // Detail content is still mounted alongside the inline notice
    expect(screen.getByRole("heading", { name: "GitHub" })).toBeInTheDocument();
    const retryBtn = within(alert).getByRole("button", { name: /Retry/i });
    await userEvent.click(retryBtn);

    expect(await screen.findByText("v2.3.0")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  describe("没有任何 Agent 能用的插件", () => {
    const readyOnly = (overrides: Partial<PluginView>): PluginView => ({
      ...sampleGithubPlugin,
      devices: [sampleGithubPlugin.devices[0]],
      updateAvailable: undefined,
      ...overrides,
    });
    const renderPlugin = async (plugin: PluginView) => {
      const port = createMockPluginsPort({
        listPlugins: vi.fn(async () => [plugin]),
      });
      render(
        <PluginsView port={port} selected={plugin.syncId} onSelect={vi.fn()} />,
      );
      await screen.findByRole("heading", { name: plugin.name });
    };
    const notice = () =>
      screen.queryByRole("button", { name: "No agent can use it yet" });

    it("Given a ready plugin granted to nobody, When the status is clicked, Then the Access tab opens and its pending dot explains why", async () => {
      await renderPlugin(readyOnly({ agentSyncIds: [] }));

      const access = screen.getByRole("tab", { name: /^Access/ });
      expect(access).toHaveAccessibleName("Access No agent can use it yet");
      expect(screen.queryByText("Ready")).not.toBeInTheDocument();

      await userEvent.click(notice()!);
      expect(access).toHaveAttribute("aria-selected", "true");
      expect(access).toHaveFocus();
    });

    it("Given the only granted agent runs a backend without plugin support, Then it still counts as nobody", async () => {
      await renderPlugin(readyOnly({ agentSyncIds: ["agent-3"] }));
      expect(notice()).toBeInTheDocument();
    });

    it.each([
      ["granted to an agent", readyOnly({})],
      ["disabled by the user", readyOnly({ agentSyncIds: [], enabled: false })],
      // 只收发通知的插件没有工具，不授权也能用。
      ["a notification plugin without tools", sampleTelegramPlugin],
    ])("Given %s, Then nothing is flagged", async (_label, plugin) => {
      await renderPlugin(plugin);
      expect(notice()).not.toBeInTheDocument();
      expect(screen.getByRole("tab", { name: "Access" })).toBeInTheDocument();
    });
  });

  it("Given PluginSetupTab, When user edits a config field and a new plugin object arrives with changed device states, Then typed draft is preserved", async () => {
    const port = createMockPluginsPort();
    const { rerender } = render(
      <PluginSetupTab
        plugin={sampleGithubPlugin}
        devices={sampleDevices}
        port={port}
        onPluginChanged={vi.fn()}
        onReload={vi.fn()}
        onOpenSecrets={vi.fn()}
        onOpenLog={vi.fn()}
      />,
    );

    const orgInput = screen.getByLabelText("Default Organization");
    await userEvent.clear(orgInput);
    await userEvent.type(orgInput, "draft-org");
    expect(orgInput).toHaveValue("draft-org");

    const refreshed: PluginView = {
      ...sampleGithubPlugin,
      config: { ...sampleGithubPlugin.config },
      devices: sampleGithubPlugin.devices.map((d) =>
        d.fingerprint === "dev-build"
          ? { ...d, state: "ready", missingConfig: [] }
          : { ...d },
      ),
    };
    rerender(
      <PluginSetupTab
        plugin={refreshed}
        devices={[...sampleDevices]}
        port={port}
        onPluginChanged={vi.fn()}
        onReload={vi.fn()}
        onOpenSecrets={vi.fn()}
        onOpenLog={vi.fn()}
      />,
    );

    expect(screen.getByLabelText("Default Organization")).toHaveValue(
      "draft-org",
    );
  });

  it("Given PluginLinkTab, When user drafts create agents and a new plugin object arrives with new link array identity, Then draft selection is preserved", async () => {
    const port = createMockPluginsPort();
    const { rerender } = render(
      <PluginLinkTab
        plugin={sampleTelegramPlugin}
        agents={sampleAgents}
        port={port}
        onPluginChanged={vi.fn()}
        onReload={vi.fn()}
        onOpenBind={vi.fn()}
      />,
    );

    await userEvent.click(
      screen.getByRole("switch", { name: /Start new sessions/i }),
    );
    await userEvent.click(
      screen.getByRole("checkbox", { name: /Backend Engineer/i }),
    );
    expect(
      screen.getByRole("checkbox", { name: /Backend Engineer/i }),
    ).toBeChecked();

    const refreshed: PluginView = {
      ...sampleTelegramPlugin,
      link: {
        ...sampleTelegramPlugin.link!,
        createAgentSyncIds: [...sampleTelegramPlugin.link!.createAgentSyncIds],
      },
      devices: sampleTelegramPlugin.devices.map((d) => ({
        ...d,
        reason: "starting",
      })),
    };
    rerender(
      <PluginLinkTab
        plugin={refreshed}
        agents={[...sampleAgents]}
        port={port}
        onPluginChanged={vi.fn()}
        onReload={vi.fn()}
        onOpenBind={vi.fn()}
      />,
    );

    expect(
      screen.getByRole("switch", { name: /Start new sessions/i }),
    ).toBeChecked();
    expect(
      screen.getByRole("checkbox", { name: /Backend Engineer/i }),
    ).toBeChecked();
  });

  it("Given stored valid create agents and default agent with create=false, When toggling Start new sessions on, Then it saves immediately", async () => {
    const port = createMockPluginsPort();
    const preconfigured: PluginView = {
      ...sampleTelegramPlugin,
      link: {
        ...sampleTelegramPlugin.link!,
        can: { reply: true, approve: true, create: false },
        createAgentSyncIds: ["agent-1"],
        defaultAgentSyncId: "agent-1",
      },
    };
    render(
      <PluginLinkTab
        plugin={preconfigured}
        agents={sampleAgents}
        port={port}
        onPluginChanged={vi.fn()}
        onReload={vi.fn()}
        onOpenBind={vi.fn()}
      />,
    );

    await userEvent.click(
      screen.getByRole("switch", { name: /Start new sessions/i }),
    );

    await waitFor(() => {
      expect(port.patchPlugin).toHaveBeenCalledWith(
        "plg-telegram",
        expect.objectContaining({
          link: expect.objectContaining({
            can: expect.objectContaining({ create: true }),
            createAgentSyncIds: ["agent-1"],
            defaultAgentSyncId: "agent-1",
          }),
        }),
      );
    });
  });

  it("Given stopped device states on enabled vs disabled plugins, Then starting shows Connecting, idle shows Not running (both without warning mark), and only disabled plugin shows Disabled", async () => {
    const startingPlugin: PluginView = {
      ...sampleGithubPlugin,
      syncId: "plg-starting",
      key: "starting-demo",
      name: "Starting Demo",
      enabled: true,
      updateAvailable: undefined,
      devices: [
        {
          fingerprint: "dev-mac",
          name: "MacBook Pro",
          online: true,
          state: "stopped",
          reason: "starting",
        },
      ],
    };
    const idlePlugin: PluginView = {
      ...sampleGithubPlugin,
      syncId: "plg-idle",
      key: "idle-demo",
      name: "Idle Demo",
      enabled: true,
      updateAvailable: undefined,
      devices: [
        {
          fingerprint: "dev-mac",
          name: "MacBook Pro",
          online: true,
          state: "stopped",
        },
      ],
    };
    const disabledPlugin: PluginView = {
      ...sampleGithubPlugin,
      syncId: "plg-disabled",
      key: "disabled-demo",
      name: "Disabled Demo",
      enabled: false,
      updateAvailable: undefined,
      devices: [
        {
          fingerprint: "dev-mac",
          name: "MacBook Pro",
          online: true,
          state: "stopped",
        },
      ],
    };

    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [
        startingPlugin,
        idlePlugin,
        disabledPlugin,
      ]),
    });

    const { rerender } = render(
      <PluginsView port={port} selected="plg-starting" onSelect={vi.fn()} />,
    );
    await screen.findByRole("heading", { name: "Starting Demo" });

    const nav = screen.getByRole("navigation", { name: /Plugins/i });
    const startingRow = within(nav).getByRole("button", {
      name: /Starting Demo/i,
    });
    expect(startingRow).toHaveTextContent(/Connecting/i);
    expect(startingRow.querySelector('[data-slot="status-mark"]')).toBeNull();
    // Detail row also shows Connecting
    expect(screen.getAllByText(/Connecting/i).length).toBeGreaterThanOrEqual(2);

    const idleRow = within(nav).getByRole("button", { name: /Idle Demo/i });
    expect(idleRow).toHaveTextContent(/Not running/i);
    expect(idleRow.querySelector('[data-slot="status-mark"]')).toBeNull();

    const disabledRow = within(nav).getByRole("button", {
      name: /Disabled Demo/i,
    });
    expect(disabledRow).toHaveTextContent(/Disabled/i);
    expect(
      disabledRow.querySelector('[data-slot="status-mark"]'),
    ).toHaveAttribute("data-state", "stopped");

    // Switch to idle plugin detail -> shows Not running, not Disabled
    rerender(
      <PluginsView port={port} selected="plg-idle" onSelect={vi.fn()} />,
    );
    await screen.findByRole("heading", { name: "Idle Demo" });
    expect(screen.getAllByText(/Not running/i).length).toBeGreaterThanOrEqual(
      2,
    );
  });

  it("Given uninstalling a plugin in StrictMode, Then onSelect is called outside setState updater exactly once", async () => {
    const port = createMockPluginsPort();
    const onSelect = vi.fn();
    render(
      <React.StrictMode>
        <PluginsView port={port} selected="plg-github" onSelect={onSelect} />
      </React.StrictMode>,
    );

    await screen.findByRole("heading", { name: "GitHub" });
    await userEvent.click(
      screen.getByRole("button", { name: /More actions/i }),
    );
    await userEvent.click(
      await screen.findByRole("menuitem", { name: /Uninstall/i }),
    );
    await userEvent.click(
      await screen.findByRole("button", { name: /^Uninstall$/i }),
    );

    await waitFor(() => {
      expect(port.uninstallPlugin).toHaveBeenCalledWith("plg-github");
    });
    expect(onSelect).toHaveBeenCalledTimes(1);
    expect(onSelect).toHaveBeenCalledWith("plg-telegram");
  });

  it("Given copy requirements, Then permissions use human labels, deviceMandatoryHint is absent, appStopped copy is updated, and secret button says Replace only when all target devices have it", async () => {
    const allStoredPlugin: PluginView = {
      ...sampleGithubPlugin,
      manifest: {
        ...sampleGithubPlugin.manifest,
        permissions: ["network", "subprocess", "custom_perm"],
      },
      devices: [
        {
          fingerprint: "dev-mac",
          name: "MacBook Pro",
          online: true,
          state: "ready",
          secretsSet: ["GITHUB_TOKEN"],
        },
      ],
    };

    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [allStoredPlugin, sampleTelegramPlugin]),
    });

    const { rerender } = render(
      <PluginsView port={port} selected="plg-github" onSelect={vi.fn()} />,
    );
    await screen.findByRole("heading", { name: "GitHub" });

    // Permissions human labels + unknown fallback
    expect(
      screen.getByText(/Network access, Run local programs, custom_perm/),
    ).toBeInTheDocument();

    // All target devices have GITHUB_TOKEN -> button says Replace
    expect(
      screen.getByRole("button", { name: /^Replace$/i }),
    ).toBeInTheDocument();

    // Switch to Telegram: no deviceMandatoryHint explanatory text; appStopped label updated
    rerender(
      <PluginsView port={port} selected="plg-telegram" onSelect={vi.fn()} />,
    );
    await screen.findByRole("heading", { name: "Telegram" });
    expect(
      screen.queryByText(/must be pinned to a single device/i),
    ).not.toBeInTheDocument();

    await userEvent.click(
      screen.getByRole("tab", { name: /Notifications & replies/i }),
    );
    expect(
      screen.getByText(/App stopped after repeated crashes/i),
    ).toBeInTheDocument();
  });

  it("Given unknown missing config key, Then it falls back to the raw key", async () => {
    const unknownKeyPlugin: PluginView = {
      ...sampleGithubPlugin,
      devices: [
        {
          fingerprint: "dev-mac",
          name: "MacBook Pro",
          online: true,
          state: "needs_config",
          missingConfig: ["GITHUB_TOKEN", "UNDECLARED_KEY"],
        },
      ],
    };
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [unknownKeyPlugin]),
    });

    render(
      <PluginsView port={port} selected="plg-github" onSelect={vi.fn()} />,
    );
    await screen.findByRole("heading", { name: "GitHub" });
    expect(
      screen.getByText(/Personal Access Token, UNDECLARED_KEY/),
    ).toBeInTheDocument();
  });

  it("Given a device stays ready on old version after an update failure, Then setup tab shows the failure reason and Retry action", async () => {
    const updateFailedPlugin: PluginView = {
      ...sampleGithubPlugin,
      version: "2.0.0",
      devices: [
        {
          fingerprint: "dev-mac",
          name: "MacBook Pro",
          online: true,
          state: "ready",
          version: "1.0.0",
          reason: "download failed: HTTP 502",
          reasonCode: "download_failed",
        },
      ],
    };
    const retryDevice = vi.fn(async () => {});
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [updateFailedPlugin]),
      retryDevice,
    });

    render(
      <PluginsView port={port} selected="plg-github" onSelect={vi.fn()} />,
    );
    await screen.findByRole("heading", { name: "GitHub" });

    expect(
      screen.getByText(/Failed to download plugin files/i),
    ).toBeInTheDocument();
    const retryBtn = screen.getByRole("button", { name: /^Retry$/i });
    await userEvent.click(retryBtn);
    expect(retryDevice).toHaveBeenCalledWith("plg-github", "dev-mac");
  });
});

// Keep imports referenced for clarity
void sampleLinearPlugin;
void sampleTelegramPlugin;
