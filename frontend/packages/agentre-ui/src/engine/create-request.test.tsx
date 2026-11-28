import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { AgentBackendsPanel } from "./agent-backends";
import type { BackendView, EngineSettingsPorts } from "./ports";

// 宿主别处的「新建引擎配置」（组织页的引擎选择弹层）打开设置页时要直接落在新建编辑框：
// 面板对 createRequest 的每一个新值开一次新建，挂载时带着的值也算；同一个值不再重开。

function ports(): EngineSettingsPorts {
  const backends = [
    {
      id: 1,
      syncId: "ep-1",
      name: "Claude Code",
      type: "claudecode",
      llmProviderKey: "",
      llmModelKey: "",
      envJson: "{}",
      defaultModel: "",
      modelRoutes: {},
      cliByDevice: [],
      agentCount: 0,
      isAccountDefault: true,
    } as unknown as BackendView,
  ];
  return {
    listBackends: vi.fn().mockResolvedValue(backends),
    listProviders: vi.fn().mockResolvedValue([]),
    listModels: vi.fn().mockResolvedValue([]),
    localDeviceFingerprint: vi.fn().mockResolvedValue("fp-mac"),
    engineProfiles: {
      references: vi.fn().mockResolvedValue({ agents: [], departments: [] }),
      setAccountDefault: vi.fn().mockResolvedValue(undefined),
      deviceStatus: vi.fn().mockResolvedValue([]),
    },
    canEditEnvJSON: true,
  } as unknown as EngineSettingsPorts;
}

describe("AgentBackendsPanel · createRequest", () => {
  it("Given a create request at mount, When the list has loaded, Then the new-profile editor is open", async () => {
    render(<AgentBackendsPanel ports={ports()} createRequest={1} />);

    expect(
      await screen.findByRole("dialog", { name: "New Engine Profile" }),
    ).toBeInTheDocument();
  });

  it("Given the editor was closed, When the host re-renders with the same request, Then it stays closed until a new request arrives", async () => {
    const p = ports();
    const { rerender } = render(
      <AgentBackendsPanel ports={p} createRequest={1} />,
    );
    await screen.findByRole("dialog", { name: "New Engine Profile" });

    await userEvent.keyboard("{Escape}");
    await waitFor(() =>
      expect(
        screen.queryByRole("dialog", { name: "New Engine Profile" }),
      ).toBeNull(),
    );

    rerender(<AgentBackendsPanel ports={p} createRequest={1} />);
    expect(
      screen.queryByRole("dialog", { name: "New Engine Profile" }),
    ).toBeNull();

    rerender(<AgentBackendsPanel ports={p} createRequest={2} />);
    expect(
      await screen.findByRole("dialog", { name: "New Engine Profile" }),
    ).toBeInTheDocument();
  });

  it("Given no create request, When the panel mounts, Then no editor opens", async () => {
    render(<AgentBackendsPanel ports={ports()} />);

    await screen.findByRole("list", { name: "Engine profile list" });
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});
