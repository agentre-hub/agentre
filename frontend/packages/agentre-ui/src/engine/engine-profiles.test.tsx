import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { EngineProfilesPanel } from "./engine-profiles";
import type {
  EngineProfileView,
  EngineDeviceStatusView,
  EngineSettingsPorts,
} from "./ports";

// 引擎配置面板（规格「引擎配置」）：列表行不带设备名，账号默认带标记且可在行菜单里改设；
// 编辑框去掉「运行设备」「CLI 路径」，末尾补只读的「各设备上」；删除确认列出受影响的
// 成员与部门，账号默认不能删。

function profile(over: Partial<EngineProfileView>): EngineProfileView {
  return {
    id: 1,
    syncId: "ep-1",
    name: "Claude Code",
    type: "claudecode",
    llmProviderKey: "",
    llmModelKey: "",
    envJson: "{}",
    defaultModel: "",
    modelRoutes: {},
    agentCount: 0,
    deviceName: "OLD-BOX",
    ...over,
  } as EngineProfileView;
}

const DEVICES: EngineDeviceStatusView[] = [
  {
    fingerprint: "fp-mac",
    name: "My Mac",
    kind: "desktop",
    isSelf: true,
    version: "2.1.0",
    eligible: true,
  },
  {
    fingerprint: "fp-box",
    name: "gpu-box",
    kind: "agentred",
    eligible: false,
    reason: { code: "runtime_missing", runtime: "claudecode" },
  },
  {
    fingerprint: "fp-off",
    name: "Old laptop",
    kind: "desktop",
    version: "2.0.0",
    eligible: false,
    reason: { code: "offline", lastSeen: Date.parse("2026-11-20T08:00:00Z") },
  },
];

function setup(
  options: {
    backends?: EngineProfileView[];
    devices?: EngineDeviceStatusView[];
    references?: {
      agents: { id: number; name: string }[];
      departments: { id: number; name: string }[];
    };
  } = {},
) {
  const backends = options.backends ?? [
    profile({
      id: 1,
      name: "Claude Code",
      isAccountDefault: true,
      agentCount: 3,
    }),
    profile({
      id: 2,
      syncId: "ep-2",
      name: "Codex",
      type: "codex",
      agentCount: 0,
    }),
  ];
  const engineProfiles = {
    references: vi
      .fn()
      .mockResolvedValue(options.references ?? { agents: [], departments: [] }),
    setAccountDefault: vi.fn().mockResolvedValue(undefined),
    deviceStatus: vi.fn().mockResolvedValue(options.devices ?? DEVICES),
  };
  const deleteEngineProfile = vi.fn().mockResolvedValue(undefined);
  const ports = {
    listEngineProfiles: vi.fn().mockResolvedValue(backends),
    listProviders: vi.fn().mockResolvedValue([]),
    listModels: vi.fn().mockResolvedValue([]),
    hasLocalDevice: true,
    deleteEngineProfile,
    updateEngineProfile: vi.fn().mockResolvedValue(backends[0]),
    engineProfiles,
    canEditEnvJSON: true,
  } as unknown as EngineSettingsPorts;
  return { ports, engineProfiles, deleteEngineProfile };
}

describe("EngineProfilesPanel · engine profile list", () => {
  it("Given engine-profile ports, When the list renders, Then no device name is shown and only the account default carries the mark", async () => {
    const { ports } = setup();
    render(<EngineProfilesPanel ports={ports} />);

    const list = await screen.findByRole("list", {
      name: "Engine profile list",
    });
    const rows = within(list).getAllByRole("listitem");
    expect(rows).toHaveLength(2);
    expect(within(rows[0]).getByText("Account default")).toBeInTheDocument();
    expect(within(rows[1]).queryByText("Account default")).toBeNull();
    expect(screen.queryByText(/OLD-BOX/)).toBeNull();
    expect(within(rows[0]).getByText("3 agents in use")).toBeInTheDocument();
    // 自动识别建的是老后端；设备上有什么由设备情况回答。
    expect(screen.queryByRole("button", { name: /Auto Scan/ })).toBeNull();
  });

  it("Given a non-default row, When its menu's 'Set as account default' is chosen, Then the port is called with that profile and the list reloads", async () => {
    const { ports, engineProfiles } = setup();
    const user = userEvent.setup();
    render(<EngineProfilesPanel ports={ports} />);

    await user.click(
      await screen.findByRole("button", { name: "More actions for Codex" }),
    );
    await user.click(
      await screen.findByRole("menuitem", { name: "Set as account default" }),
    );

    await waitFor(() =>
      expect(engineProfiles.setAccountDefault).toHaveBeenCalledWith(2),
    );
    await waitFor(() =>
      expect(ports.listEngineProfiles).toHaveBeenCalledTimes(2),
    );
  });

  it("Given the account default row, When the row renders, Then it has no row menu (there is nothing to set)", async () => {
    const { ports } = setup();
    render(<EngineProfilesPanel ports={ports} />);

    await screen.findByRole("button", { name: "More actions for Codex" });
    expect(
      screen.queryByRole("button", { name: "More actions for Claude Code" }),
    ).toBeNull();
  });

  it("Given the account default row, When looking at its delete button, Then it is disabled and says why", async () => {
    const { ports } = setup();
    render(<EngineProfilesPanel ports={ports} />);

    const remove = await screen.findByRole("button", {
      name: "Delete Claude Code",
    });
    expect(remove).toBeDisabled();
    expect(remove).toHaveAttribute(
      "title",
      "The account default cannot be deleted. Set another profile as the default first.",
    );
  });
});

describe("EngineProfilesPanel · engine profile delete", () => {
  it("Given a profile referenced by members and departments, When Delete is pressed, Then the confirmation lists them and confirming deletes", async () => {
    const { ports, engineProfiles, deleteEngineProfile } = setup({
      references: {
        agents: [{ id: 5, name: "Reviewer" }],
        departments: [{ id: 9, name: "Engineering" }],
      },
    });
    const user = userEvent.setup();
    render(<EngineProfilesPanel ports={ports} />);

    await user.click(
      await screen.findByRole("button", { name: "Delete Codex" }),
    );
    const dialog = await screen.findByRole("dialog");
    expect(engineProfiles.references).toHaveBeenCalledWith(2);
    expect(await within(dialog).findByText("Reviewer")).toBeInTheDocument();
    expect(within(dialog).getByText("Engineering")).toBeInTheDocument();
    expect(within(dialog).getByText("Members")).toBeInTheDocument();
    expect(within(dialog).getByText("Departments")).toBeInTheDocument();

    await user.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(deleteEngineProfile).toHaveBeenCalledWith(2));
  });

  it("Given a profile nobody references, When Delete is pressed, Then the confirmation lists no one", async () => {
    const { ports } = setup();
    const user = userEvent.setup();
    render(<EngineProfilesPanel ports={ports} />);

    await user.click(
      await screen.findByRole("button", { name: "Delete Codex" }),
    );
    const dialog = await screen.findByRole("dialog");
    await waitFor(() =>
      expect(ports.engineProfiles!.references).toHaveBeenCalled(),
    );
    expect(within(dialog).queryByText("Members")).toBeNull();
    expect(within(dialog).queryByText("Departments")).toBeNull();
  });

  it("Given the references lookup fails, When the dialog opens, Then it says so and still lets the user cancel", async () => {
    const { ports, engineProfiles } = setup();
    engineProfiles.references.mockRejectedValue(new Error("boom"));
    const user = userEvent.setup();
    render(<EngineProfilesPanel ports={ports} />);

    await user.click(
      await screen.findByRole("button", { name: "Delete Codex" }),
    );
    const dialog = await screen.findByRole("dialog");
    expect(
      await within(dialog).findByText(
        "Couldn't check which members and departments use this profile.",
      ),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole("button", { name: "Cancel" }),
    ).toBeEnabled();
  });
});

describe("EngineProfilesPanel · engine profile editor", () => {
  async function openEditor(
    ports: EngineSettingsPorts,
    onOpenDevice = vi.fn(),
    name = "Claude Code",
  ) {
    const user = userEvent.setup();
    render(<EngineProfilesPanel ports={ports} onOpenDevice={onOpenDevice} />);
    await user.click(
      await screen.findByRole("button", { name: `Edit ${name}` }),
    );
    const dialog = await screen.findByRole("dialog");
    return { user, dialog, onOpenDevice };
  }

  it("Given a profile no member references directly, When the editor opens, Then the summary says so", async () => {
    const { ports } = setup();
    const { dialog } = await openEditor(ports, vi.fn(), "Codex");

    const summary = within(dialog).getByTestId("effective-config-summary");
    expect(summary).toHaveTextContent("No members use it directly");
    expect(summary).not.toHaveTextContent("0 agents");
  });

  it("Given a profile with direct references, When the editor opens, Then the summary still shows the count", async () => {
    const { ports } = setup();
    const { dialog } = await openEditor(ports);

    const summary = within(dialog).getByTestId("effective-config-summary");
    expect(summary).toHaveTextContent("3 agents");
    expect(summary).not.toHaveTextContent("No members use it directly");
  });

  it("Given engine-profile ports, When the editor opens, Then there is no Runtime Device or CLI Path field", async () => {
    const { ports } = setup();
    const { dialog } = await openEditor(ports);

    expect(within(dialog).getByText("Edit Engine Profile")).toBeInTheDocument();
    expect(within(dialog).getByDisplayValue("Claude Code")).toBeInTheDocument();
    expect(
      within(dialog).queryByRole("combobox", { name: "Runtime Device" }),
    ).toBeNull();
    expect(within(dialog).queryByText("CLI Path")).toBeNull();
  });

  it("Given per-device facts, When the editor opens, Then 'On each device' lists version and runnable verdict or the reason per device", async () => {
    const { ports, engineProfiles } = setup();
    const { dialog } = await openEditor(ports);

    const section = await within(dialog).findByRole("region", {
      name: "On each device",
    });
    expect(engineProfiles.deviceStatus).toHaveBeenCalledWith(1);
    const rows = within(section).getAllByRole("button");
    expect(rows).toHaveLength(3);
    expect(within(rows[0]).getByText("My Mac")).toBeInTheDocument();
    expect(within(rows[0]).getByText("2.1.0")).toBeInTheDocument();
    expect(
      within(rows[0]).getByText("Runnable · native login"),
    ).toBeInTheDocument();
    expect(within(rows[1]).getByText("gpu-box")).toBeInTheDocument();
    expect(
      within(rows[1]).getByText("Claude Code is not installed"),
    ).toBeInTheDocument();
    expect(
      within(rows[2]).getByText(/^Offline · last seen /),
    ).toBeInTheDocument();
  });

  // 派发结果里本机没有账号名时 name 为空（dispatch_svc.DeviceResult 的约定），界面写「本机」；
  // 有账号名时写名字，另挂「这台电脑」标记，与设备页一致。
  it("Given this computer has no account name, When 'On each device' renders, Then its row reads as this computer instead of a bare icon", async () => {
    const { ports } = setup({
      devices: [
        {
          fingerprint: "fp-self",
          name: "",
          kind: "desktop",
          isSelf: true,
          version: "2.1.332",
          eligible: true,
        },
      ],
    });
    const { dialog } = await openEditor(ports);

    const section = await within(dialog).findByRole("region", {
      name: "On each device",
    });
    const [row] = within(section).getAllByRole("button");
    expect(row).toHaveAccessibleName(/^This computer/);
    expect(within(row).getAllByText("This computer")).toHaveLength(1);
  });

  it("Given this computer carries its account name, When 'On each device' renders, Then the row shows that name plus a this-computer badge", async () => {
    const { ports } = setup();
    const { dialog } = await openEditor(ports);

    const section = await within(dialog).findByRole("region", {
      name: "On each device",
    });
    const rows = within(section).getAllByRole("button");
    expect(within(rows[0]).getByText("My Mac")).toBeInTheDocument();
    expect(within(rows[0]).getByText("This computer")).toBeInTheDocument();
    expect(within(rows[1]).queryByText("This computer")).toBeNull();
  });

  it("Given a profile bound to a provider, When it is runnable on a device, Then the verdict names the provider", async () => {
    const { ports } = setup({
      backends: [
        profile({
          id: 1,
          name: "Claude Code",
          isAccountDefault: true,
          llmProviderKey: "anthropic",
          llmProviderName: "Anthropic",
          llmProviderType: "anthropic",
          llmProviderModel: "claude-sonnet",
          llmProviderActive: true,
        }),
      ],
    });
    const { dialog } = await openEditor(ports);

    expect(
      await within(dialog).findByText("Runnable · via Anthropic"),
    ).toBeInTheDocument();
  });

  it("Given a device row, When it is pressed, Then the host is asked to open that device", async () => {
    const { ports } = setup();
    const { user, dialog, onOpenDevice } = await openEditor(ports);

    const section = await within(dialog).findByRole("region", {
      name: "On each device",
    });
    await user.click(within(section).getByRole("button", { name: /gpu-box/ }));

    expect(onOpenDevice).toHaveBeenCalledWith("fp-box");
  });

  it("Given no participating device, When the editor opens, Then the section says there is none", async () => {
    const { ports } = setup({ devices: [] });
    const { dialog } = await openEditor(ports);

    expect(
      await within(dialog).findByText("No device reports yet"),
    ).toBeInTheDocument();
  });

  it("Given the device lookup fails, When the editor opens, Then the section says it could not load and the editor stays usable", async () => {
    const { ports, engineProfiles } = setup();
    engineProfiles.deviceStatus.mockRejectedValue(new Error("nope"));
    const { dialog } = await openEditor(ports);

    expect(
      await within(dialog).findByText("Couldn't load device status"),
    ).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Save" })).toBeEnabled();
  });

  it("Given creating a profile, When the dialog opens, Then there is no 'On each device' section (nothing to judge yet)", async () => {
    const { ports } = setup({ backends: [] });
    const user = userEvent.setup();
    render(<EngineProfilesPanel ports={ports} />);
    await user.click(
      await screen.findByRole("button", { name: "Add First Profile" }),
    );
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("New Engine Profile")).toBeInTheDocument();
    expect(
      within(dialog).queryByRole("region", { name: "On each device" }),
    ).toBeNull();
  });

  it("Given creating a profile, When the dialog opens without touching the type, Then the name already reads the initial runtime's name", async () => {
    const { ports } = setup({ backends: [] });
    const user = userEvent.setup();
    render(<EngineProfilesPanel ports={ports} />);
    await user.click(
      await screen.findByRole("button", { name: "Add First Profile" }),
    );
    const dialog = await screen.findByRole("dialog");

    // 没开 canCreateBuiltin 的宿主，初始类型是 Claude Code（规格：默认名为运行时名）。
    expect(within(dialog).getByLabelText("Name")).toHaveValue(
      "Claude Code CLI",
    );
  });

  it("Given creating a profile on a host that allows the built-in agent, When the dialog opens, Then the name reads the built-in runtime's name", async () => {
    const { ports } = setup({ backends: [] });
    (ports as { canCreateBuiltin?: boolean }).canCreateBuiltin = true;
    const user = userEvent.setup();
    render(<EngineProfilesPanel ports={ports} />);
    await user.click(
      await screen.findByRole("button", { name: "Add First Profile" }),
    );
    const dialog = await screen.findByRole("dialog");

    expect(within(dialog).getByLabelText("Name")).toHaveValue("Built-in Agent");
  });
});

describe("EngineProfilesPanel · engine profile OpenClaw token and CLI catalog", () => {
  function openClawProfile(): EngineProfileView {
    return profile({
      id: 3,
      syncId: "ep-3",
      name: "Gateway",
      type: "openclaw",
      isAccountDefault: true,
      openClawGatewayUrl: "ws://localhost:18789/",
      openClawAgentId: "main",
      openClawDefaultModel: "anthropic/claude-sonnet-4-6",
      hasToken: false,
    });
  }

  it("Given a host with the OpenClaw token ports, When an OpenClaw profile is edited and a token typed, Then the token field is shown and the save goes through the token port", async () => {
    const { ports } = setup({ backends: [openClawProfile()] });
    const updateOpenClawEngineProfile = vi
      .fn()
      .mockResolvedValue({ ...openClawProfile(), hasToken: true });
    Object.assign(ports, {
      createOpenClawEngineProfile: vi.fn(),
      updateOpenClawEngineProfile,
    });
    const user = userEvent.setup();
    render(<EngineProfilesPanel ports={ports} />);
    await user.click(
      await screen.findByRole("button", { name: "Edit Gateway" }),
    );
    const dialog = await screen.findByRole("dialog");

    await user.type(
      await within(dialog).findByPlaceholderText("Optional token"),
      "tok-1",
    );
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(updateOpenClawEngineProfile).toHaveBeenCalled());
    const [id, , token, clearToken] = updateOpenClawEngineProfile.mock.calls[0];
    expect(id).toBe(3);
    expect(token).toBe("tok-1");
    expect(clearToken).toBe(false);
    expect(ports.updateEngineProfile).not.toHaveBeenCalled();
  });

  it("Given a host without the OpenClaw token ports, When an OpenClaw profile is edited, Then no token field is shown", async () => {
    const { ports } = setup({ backends: [openClawProfile()] });
    const user = userEvent.setup();
    render(<EngineProfilesPanel ports={ports} />);
    await user.click(
      await screen.findByRole("button", { name: "Edit Gateway" }),
    );
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByDisplayValue("Gateway");
    expect(within(dialog).queryByPlaceholderText("Optional token")).toBeNull();
  });

  it("Given the profile CLI catalog port, When a Claude Code profile is edited, Then the catalog is read through it by profile id", async () => {
    const { ports, engineProfiles } = setup();
    const profileCatalog = vi.fn().mockResolvedValue({
      models: [{ value: "sonnet", label: "CLI Sonnet", modelId: "sonnet-id" }],
      effectiveValue: "sonnet",
      effectiveModelId: "sonnet-id",
    });
    Object.assign(engineProfiles, { listCLIModels: profileCatalog });
    const user = userEvent.setup();
    render(<EngineProfilesPanel ports={ports} />);
    await user.click(
      await screen.findByRole("button", { name: "Edit Claude Code" }),
    );

    await waitFor(() =>
      expect(profileCatalog).toHaveBeenCalledWith({
        engineProfileId: 1,
        refresh: false,
      }),
    );
  });
});
