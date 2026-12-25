import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import {
  MemberPluginsBlock,
  type MemberPluginsPort,
} from "./member-plugins-block";
import {
  createMockPluginsPort,
  sampleAgents,
  sampleGithubPlugin,
  sampleTelegramPlugin,
} from "./__testing__/fixtures";
import type { PluginView } from "./types";

describe("MemberPluginsBlock", () => {
  it("Given installed plugins, When toggling a plugin checkbox, Then patchPlugin updates agentSyncIds while preserving other granted agents", async () => {
    const github: PluginView = {
      ...sampleGithubPlugin,
      syncId: "plg-github",
      name: "GitHub",
      agentSyncIds: ["agent-other"],
    };
    const linear: PluginView = {
      ...sampleTelegramPlugin,
      syncId: "plg-linear",
      key: "linear",
      name: "Linear",
      enabled: false,
      agentSyncIds: ["agent-1", "agent-other"],
    };
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [github, linear]),
      listAgents: vi.fn(async () => sampleAgents),
      patchPlugin: vi.fn(async (syncId, patch) => {
        const base = syncId === "plg-github" ? github : linear;
        return { ...base, ...patch };
      }),
    });

    render(<MemberPluginsBlock port={port} agentSyncId="agent-1" />);

    const block = await screen.findByTestId("member-plugins-block");
    const ghCheckbox = await within(block).findByRole("checkbox", {
      name: /GitHub/,
    });
    const linearCheckbox = await within(block).findByRole("checkbox", {
      name: /Linear/,
    });

    expect(ghCheckbox.getAttribute("aria-checked")).toBe("false");
    expect(linearCheckbox.getAttribute("aria-checked")).toBe("true");
    expect(within(block).getByText(/已停用|Disabled/)).toBeDefined();

    // 勾选 GitHub：追加当前 agentSyncId，保留已有其他 agent。
    fireEvent.click(ghCheckbox);
    await waitFor(() => {
      expect(port.patchPlugin).toHaveBeenCalledWith("plg-github", {
        agentSyncIds: ["agent-other", "agent-1"],
      });
    });
    expect(ghCheckbox.getAttribute("aria-checked")).toBe("true");

    // 取消勾选 Linear：只移除当前 agentSyncId。
    fireEvent.click(linearCheckbox);
    await waitFor(() => {
      expect(port.patchPlugin).toHaveBeenCalledWith("plg-linear", {
        agentSyncIds: ["agent-other"],
      });
    });
    expect(linearCheckbox.getAttribute("aria-checked")).toBe("false");
  });

  it("Given an autoGrant=true plugin, When toggling checkboxes in MemberPluginsBlock, Then patchPlugin updates excludedAgentSyncIds", async () => {
    const autoPlugin: PluginView = {
      ...sampleGithubPlugin,
      syncId: "plg-auto",
      name: "AutoPlugin",
      autoGrant: true,
      agentSyncIds: [],
      excludedAgentSyncIds: ["agent-other"],
    };
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [autoPlugin]),
      listAgents: vi.fn(async () => sampleAgents),
      patchPlugin: vi.fn(async (_syncId, patch) => ({
        ...autoPlugin,
        ...patch,
      })),
    });

    render(<MemberPluginsBlock port={port} agentSyncId="agent-1" />);

    const block = await screen.findByTestId("member-plugins-block");
    const cb = await within(block).findByRole("checkbox", {
      name: /AutoPlugin/,
    });
    expect(cb.getAttribute("aria-checked")).toBe("true");

    // 取消勾选：把 agent-1 加入 excludedAgentSyncIds，保留其他已排除成员。
    fireEvent.click(cb);
    await waitFor(() => {
      expect(port.patchPlugin).toHaveBeenCalledWith("plg-auto", {
        excludedAgentSyncIds: ["agent-other", "agent-1"],
      });
    });
    expect(cb.getAttribute("aria-checked")).toBe("false");

    // 再次勾选：只把 agent-1 移出 excludedAgentSyncIds。
    fireEvent.click(cb);
    await waitFor(() => {
      expect(port.patchPlugin).toHaveBeenCalledWith("plg-auto", {
        excludedAgentSyncIds: ["agent-other"],
      });
    });
    expect(cb.getAttribute("aria-checked")).toBe("true");
  });

  it("Given no installed plugins, When loaded, Then it shows the empty state notice", async () => {
    const port: MemberPluginsPort = {
      listPlugins: vi.fn(async () => []),
      patchPlugin: vi.fn(),
    };

    render(<MemberPluginsBlock port={port} agentSyncId="agent-1" />);

    const block = await screen.findByTestId("member-plugins-block");
    expect(
      await within(block).findByText(
        /还没有安装插件|No plugins installed yet/i,
      ),
    ).toBeDefined();
  });

  it("Given an agent on an unsupported backend via listAgents, When rendered, Then it shows the unsupported notice and disables checkboxes", async () => {
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [sampleGithubPlugin]),
      listAgents: vi.fn(async () => sampleAgents),
    });

    // sampleAgents 中 agent-3 的 backendSupported 为 false。
    render(<MemberPluginsBlock port={port} agentSyncId="agent-3" />);

    const block = await screen.findByTestId("member-plugins-block");
    expect(
      await within(block).findByText(
        /这个后端不支持插件|This backend does not support plugins/i,
      ),
    ).toBeDefined();
    const checkbox = within(block).getByRole("checkbox", { name: /GitHub/ });
    expect((checkbox as HTMLButtonElement).disabled).toBe(true);
  });

  it("Given a minimal port without listAgents and backendSupported=false, When rendered, Then it disables checkboxes", async () => {
    const port: MemberPluginsPort = {
      listPlugins: vi.fn(async () => [sampleGithubPlugin]),
      patchPlugin: vi.fn(),
    };

    render(
      <MemberPluginsBlock
        port={port}
        agentSyncId="agent-1"
        backendSupported={false}
      />,
    );

    const block = await screen.findByTestId("member-plugins-block");
    const checkbox = await within(block).findByRole("checkbox", {
      name: /GitHub/,
    });
    expect((checkbox as HTMLButtonElement).disabled).toBe(true);
  });

  it("Given onOpenPlugin callback, When clicking the open button on a plugin row, Then it calls onOpenPlugin without toggling the checkbox", async () => {
    const onOpenPlugin = vi.fn();
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [sampleGithubPlugin]),
      listAgents: vi.fn(async () => sampleAgents),
    });

    render(
      <MemberPluginsBlock
        port={port}
        agentSyncId="agent-1"
        onOpenPlugin={onOpenPlugin}
      />,
    );

    const block = await screen.findByTestId("member-plugins-block");
    const openBtn = await within(block).findByRole("button", {
      name: /GitHub/,
    });
    fireEvent.click(openBtn);

    expect(onOpenPlugin).toHaveBeenCalledWith("plg-github");
    expect(port.patchPlugin).not.toHaveBeenCalled();
  });

  it("Given overlapping loads triggered by refreshKey, When an older response resolves late, Then stale data is ignored and the list stays mounted", async () => {
    let resolveFirst!: (list: PluginView[]) => void;
    const listPlugins = vi
      .fn<() => Promise<PluginView[]>>()
      .mockImplementationOnce(
        () =>
          new Promise<PluginView[]>((resolve) => {
            resolveFirst = resolve;
          }),
      )
      .mockResolvedValueOnce([
        {
          ...sampleGithubPlugin,
          syncId: "plg-fresh",
          name: "FreshPlugin",
          agentSyncIds: ["agent-1"],
        },
      ]);
    const port: MemberPluginsPort = {
      listPlugins,
      patchPlugin: vi.fn(),
    };

    const { rerender } = render(
      <MemberPluginsBlock port={port} agentSyncId="agent-1" refreshKey={0} />,
    );
    const block = await screen.findByTestId("member-plugins-block");

    // 触发后台刷新，新响应先返回。
    rerender(
      <MemberPluginsBlock port={port} agentSyncId="agent-1" refreshKey={1} />,
    );
    expect(await within(block).findByText("FreshPlugin")).toBeDefined();

    // 旧响应后返回，不能覆盖 FreshPlugin。
    await act(async () => {
      resolveFirst([
        {
          ...sampleGithubPlugin,
          syncId: "plg-stale",
          name: "StalePlugin",
          agentSyncIds: [],
        },
      ]);
    });
    expect(within(block).getByText("FreshPlugin")).toBeDefined();
    expect(within(block).queryByText("StalePlugin")).toBeNull();
  });

  it("Given initial load failure, When user clicks retry, Then it reloads and renders plugins", async () => {
    const listPlugins = vi
      .fn<() => Promise<PluginView[]>>()
      .mockRejectedValueOnce(new Error("network down"))
      .mockResolvedValueOnce([sampleGithubPlugin]);
    const port: MemberPluginsPort = {
      listPlugins,
      patchPlugin: vi.fn(),
    };

    render(<MemberPluginsBlock port={port} agentSyncId="agent-1" />);

    const block = await screen.findByTestId("member-plugins-block");
    expect(
      await within(block).findByText(
        /没能读取插件列表|Couldn't load the plugin list/i,
      ),
    ).toBeDefined();

    fireEvent.click(within(block).getByRole("button", { name: /重试|Retry/i }));
    expect(await within(block).findByText("GitHub")).toBeDefined();
  });

  it("Given patchPlugin fails, When toggling a checkbox, Then it shows a localized alert and preserves the previous checked state", async () => {
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [
        { ...sampleGithubPlugin, agentSyncIds: [] },
      ]),
      listAgents: vi.fn(async () => sampleAgents),
      patchPlugin: vi.fn(async () => {
        const err = new Error("device offline") as Error & { code?: string };
        err.code = "device_offline";
        throw err;
      }),
    });

    render(<MemberPluginsBlock port={port} agentSyncId="agent-1" />);

    const block = await screen.findByTestId("member-plugins-block");
    const checkbox = await within(block).findByRole("checkbox", {
      name: /GitHub/,
    });
    expect(checkbox.getAttribute("aria-checked")).toBe("false");

    fireEvent.click(checkbox);
    const alert = await within(block).findByRole("alert");
    expect(alert.textContent).toBeTruthy();
    expect(checkbox.getAttribute("aria-checked")).toBe("false");
  });

  it("Given a UI-only plugin without skills and a skills+UI plugin without tools, When rendered in MemberPluginsBlock, Then only the skills+UI plugin is listed and can be excluded or re-granted", async () => {
    const uiOnlyPlugin: PluginView = {
      ...sampleGithubPlugin,
      syncId: "plg-ui-only",
      key: "chart-viewer",
      name: "ChartViewer",
      manifest: {
        ui: {
          api: 1,
          supported: true,
          claims: [{ placement: "fence", name: "graph" }],
        },
      },
      devices: [],
      agentSyncIds: [],
    };
    const skillsAndUIPlugin: PluginView = {
      ...sampleGithubPlugin,
      syncId: "plg-skills-ui",
      key: "rich-widgets",
      name: "RichWidgets",
      autoGrant: true,
      agentSyncIds: [],
      excludedAgentSyncIds: [],
      manifest: {
        skills: ["draw-widget"],
        ui: {
          api: 1,
          supported: true,
          claims: [{ placement: "tag", name: "widget" }],
        },
      },
      devices: [],
    };
    const port = createMockPluginsPort({
      listPlugins: vi.fn(async () => [uiOnlyPlugin, skillsAndUIPlugin]),
      listAgents: vi.fn(async () => sampleAgents),
      patchPlugin: vi.fn(async (_syncId, patch) => ({
        ...skillsAndUIPlugin,
        ...patch,
      })),
    });

    render(<MemberPluginsBlock port={port} agentSyncId="agent-1" />);

    const block = await screen.findByTestId("member-plugins-block");
    const widgetCb = await within(block).findByRole("checkbox", {
      name: /RichWidgets/,
    });
    expect(widgetCb.getAttribute("aria-checked")).toBe("true");
    expect(within(block).queryByText("ChartViewer")).toBeNull();

    // 取消勾选：把 agent-1 加入 excludedAgentSyncIds。
    fireEvent.click(widgetCb);
    await waitFor(() => {
      expect(port.patchPlugin).toHaveBeenCalledWith("plg-skills-ui", {
        excludedAgentSyncIds: ["agent-1"],
      });
    });
    expect(widgetCb.getAttribute("aria-checked")).toBe("false");
  });
});
