import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import {
  createMockPluginsPort,
  sampleAgents,
  sampleGithubPlugin,
} from "./__testing__/fixtures";
import { PluginGrantsTab } from "./plugin-grants-tab";
import {
  isPluginGrantedToAgent,
  lacksAgentAccess,
  type PluginView,
} from "./types";

describe("PluginGrantsTab auto_grant", () => {
  it("Given autoGrant=false with agent-1 granted, When turning the auto-grant switch ON, Then patchPlugin excludes ungranted existing agents without changing existing access", async () => {
    const plugin: PluginView = {
      ...sampleGithubPlugin,
      autoGrant: false,
      agentSyncIds: ["agent-1"],
      excludedAgentSyncIds: [],
    };
    const onPluginChanged = vi.fn();
    const port = createMockPluginsPort({
      patchPlugin: vi.fn(async (_syncId, patch) => ({ ...plugin, ...patch })),
    });

    render(
      <PluginGrantsTab
        plugin={plugin}
        agents={sampleAgents}
        port={port}
        onPluginChanged={onPluginChanged}
      />,
    );

    const autoSwitch = screen.getByRole("switch", {
      name: /New agents can use it automatically|新建的 agent 自动可用/,
    });
    expect(autoSwitch).toHaveAttribute("aria-checked", "false");

    await userEvent.click(autoSwitch);

    await waitFor(() => {
      expect(port.patchPlugin).toHaveBeenCalledWith("plg-github", {
        autoGrant: true,
        agentSyncIds: [],
        excludedAgentSyncIds: ["agent-2", "agent-3"],
      });
    });
    expect(onPluginChanged).toHaveBeenCalledTimes(1);
  });

  it("Given autoGrant=true with agent-2 excluded, When turning the auto-grant switch OFF, Then patchPlugin materialises currently allowed agents into agentSyncIds", async () => {
    const plugin: PluginView = {
      ...sampleGithubPlugin,
      autoGrant: true,
      agentSyncIds: [],
      excludedAgentSyncIds: ["agent-2"],
    };
    const port = createMockPluginsPort({
      patchPlugin: vi.fn(async (_syncId, patch) => ({ ...plugin, ...patch })),
    });

    render(
      <PluginGrantsTab
        plugin={plugin}
        agents={sampleAgents}
        port={port}
        onPluginChanged={vi.fn()}
      />,
    );

    const autoSwitch = screen.getByRole("switch", {
      name: /New agents can use it automatically|新建的 agent 自动可用/,
    });
    expect(autoSwitch).toHaveAttribute("aria-checked", "true");

    // agent-1 已授权（未排除）、agent-2 被排除。
    expect(
      screen.getByRole("checkbox", { name: /Backend Engineer/i }),
    ).toHaveAttribute("aria-checked", "true");
    expect(
      screen.getByRole("checkbox", { name: /Code Reviewer/i }),
    ).toHaveAttribute("aria-checked", "false");

    await userEvent.click(autoSwitch);

    await waitFor(() => {
      expect(port.patchPlugin).toHaveBeenCalledWith("plg-github", {
        autoGrant: false,
        agentSyncIds: ["agent-1", "agent-3"],
        excludedAgentSyncIds: [],
      });
    });
  });

  it("Given autoGrant=true, When unchecking an allowed agent or checking an excluded agent, Then patchPlugin updates excludedAgentSyncIds", async () => {
    const plugin: PluginView = {
      ...sampleGithubPlugin,
      autoGrant: true,
      agentSyncIds: [],
      excludedAgentSyncIds: ["agent-2"],
    };
    const port = createMockPluginsPort({
      patchPlugin: vi.fn(async (_syncId, patch) => ({ ...plugin, ...patch })),
    });

    const { rerender } = render(
      <PluginGrantsTab
        plugin={plugin}
        agents={sampleAgents}
        port={port}
        onPluginChanged={vi.fn()}
      />,
    );

    // 取消勾选 agent-1 → 加入 excludedAgentSyncIds
    await userEvent.click(
      screen.getByRole("checkbox", { name: /Backend Engineer/i }),
    );
    await waitFor(() => {
      expect(port.patchPlugin).toHaveBeenCalledWith("plg-github", {
        excludedAgentSyncIds: ["agent-2", "agent-1"],
      });
    });

    // 勾选被排除的 agent-2 → 从 excludedAgentSyncIds 移除
    rerender(
      <PluginGrantsTab
        plugin={plugin}
        agents={sampleAgents}
        port={port}
        onPluginChanged={vi.fn()}
      />,
    );
    await userEvent.click(
      screen.getByRole("checkbox", { name: /Code Reviewer/i }),
    );
    await waitFor(() => {
      expect(port.patchPlugin).toHaveBeenCalledWith("plg-github", {
        excludedAgentSyncIds: [],
      });
    });
  });

  it("Given isPluginGrantedToAgent and lacksAgentAccess, When autoGrant=true, Then unexcluded supported agents count as having access and excluding all supported agents flags nobody", () => {
    const autoAll: PluginView = {
      ...sampleGithubPlugin,
      autoGrant: true,
      agentSyncIds: [],
      excludedAgentSyncIds: [],
    };
    expect(isPluginGrantedToAgent(autoAll, "agent-brand-new")).toBe(true);
    expect(isPluginGrantedToAgent(autoAll, "")).toBe(false);
    expect(lacksAgentAccess(autoAll, sampleAgents)).toBe(false);

    const allSupportedExcluded: PluginView = {
      ...autoAll,
      excludedAgentSyncIds: ["agent-1", "agent-2"],
    };
    expect(isPluginGrantedToAgent(allSupportedExcluded, "agent-1")).toBe(false);
    expect(lacksAgentAccess(allSupportedExcluded, sampleAgents)).toBe(true);
  });
});
