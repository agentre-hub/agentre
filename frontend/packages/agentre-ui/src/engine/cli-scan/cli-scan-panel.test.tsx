import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { EngineProfilesPanel } from "../engine-profiles";
import type {
  CLIScanDeviceView,
  EngineProfileInput,
  EngineProfileView,
  EngineSettingsPorts,
} from "../ports";

// 规格 2026-12-18「手动扫描 CLI」「自动添加」在面板上的样子。

const thisMac: CLIScanDeviceView = {
  name: "mac",
  isLocal: true,
  status: "scanned",
  clis: [
    { type: "claudecode", path: "/opt/homebrew/bin/claude" },
    { type: "codex", path: "/opt/homebrew/bin/codex" },
  ],
};
const devBox: CLIScanDeviceView = {
  name: "dev-box",
  status: "offline",
  clis: [],
};

function profile(over: Partial<EngineProfileView>): EngineProfileView {
  return {
    id: 1,
    syncId: `ep-${over.id ?? 1}`,
    name: "My Codex",
    type: "codex",
    llmProviderKey: "",
    llmModelKey: "",
    agentCount: 0,
    isAccountDefault: true,
    ...over,
  };
}

// 有状态的假宿主：建一份就真的进清单，面板重拉后能看到。
function host(
  initial: EngineProfileView[],
  devices: CLIScanDeviceView[] = [thisMac, devBox],
) {
  const rows = [...initial];
  const create = vi.fn(async (input: EngineProfileInput) => {
    const row = profile({
      id: rows.length + 10,
      name: input.name,
      type: input.type,
      isAccountDefault: rows.length === 0,
    });
    rows.push(row);
    return row;
  });
  const scan = vi.fn(async () => devices);
  const ports = {
    listEngineProfiles: vi.fn(async () => [...rows]),
    listProviders: vi.fn(async () => []),
    listModels: vi.fn(async () => []),
    createEngineProfile: create,
    scanCLIs: scan,
    hasLocalDevice: true,
    engineProfiles: {
      references: vi.fn(async () => ({ agents: [], departments: [] })),
      setAccountDefault: vi.fn(),
      deviceStatus: vi.fn(async () => []),
    },
  } as unknown as EngineSettingsPorts;
  return { ports, create, scan };
}

const withHeader = (actions: React.ReactNode) => <header>{actions}</header>;

async function openScan(ports: EngineSettingsPorts) {
  render(<EngineProfilesPanel ports={ports} renderHeader={withHeader} />);
  await userEvent.click(
    await screen.findByRole("button", { name: "Scan CLIs" }),
  );
  return screen.findByRole("dialog", { name: "Scan CLIs" });
}

describe("Scan CLIs dialog", () => {
  it("Given a new and an existing runtime, When added, Then only the new one is created and the dialog closes", async () => {
    const h = host([profile({})]);
    const dialog = await openScan(h.ports);

    expect(
      await within(dialog).findByText("/opt/homebrew/bin/claude"),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole("checkbox", { name: "Claude Code CLI" }),
    ).toBeChecked();
    expect(
      within(dialog).getByRole("checkbox", { name: "Codex CLI" }),
    ).toBeDisabled();
    expect(
      within(dialog).getByRole("checkbox", { name: "Pi Agent CLI" }),
    ).toBeDisabled();
    expect(within(dialog).getByText(/dev-box is offline/)).toBeInTheDocument();

    await userEvent.click(within(dialog).getByRole("button", { name: "Add" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(h.create).toHaveBeenCalledTimes(1);
    const list = await screen.findByRole("list", {
      name: "Engine profile list",
    });
    expect(within(list).getAllByText("Claude Code CLI").length).toBeGreaterThan(
      0,
    );
  });

  it("Given everything is unticked, Then there is nothing to add", async () => {
    const h = host([profile({})]);
    const dialog = await openScan(h.ports);

    await userEvent.click(
      await within(dialog).findByRole("checkbox", { name: "Claude Code CLI" }),
    );

    expect(within(dialog).getByRole("button", { name: "Add" })).toBeDisabled();
  });

  it("Given the scan fails, When scanned again, Then the dialog stays open and shows the new result", async () => {
    const h = host([profile({})]);
    h.scan.mockRejectedValueOnce(new Error("relay down"));
    const dialog = await openScan(h.ports);

    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "relay down",
    );
    await userEvent.click(
      within(dialog).getByRole("button", { name: "Scan again" }),
    );
    expect(
      await within(dialog).findByRole("checkbox", { name: "Claude Code CLI" }),
    ).toBeChecked();
  });

  it("Given one of two creations fails, When added, Then the dialog keeps the failed runtime with its reason and the other is kept", async () => {
    const h = host([profile({ type: "piagent", name: "Pi" })]);
    h.create.mockRejectedValueOnce(new Error("quota reached"));
    const dialog = await openScan(h.ports);
    await within(dialog).findByRole("checkbox", { name: "Codex CLI" });

    await userEvent.click(within(dialog).getByRole("button", { name: "Add" }));

    expect(
      await within(dialog).findByText(/quota reached/),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole("checkbox", { name: "Claude Code CLI" }),
    ).toBeChecked();
    await waitFor(() =>
      expect(
        within(dialog).getByRole("checkbox", { name: "Codex CLI" }),
      ).toBeDisabled(),
    );
  });

  it("Given the list cannot be read back after a partial failure, When added again, Then the runtime that was created is not created twice", async () => {
    const h = host([profile({ type: "piagent", name: "Pi" })]);
    const dialog = await openScan(h.ports);
    await within(dialog).findByRole("checkbox", { name: "Codex CLI" });
    // 第一份建成后断网：第二份建不出来，清单也重拉不回来。
    const create = h.create.getMockImplementation()!;
    h.create
      .mockImplementationOnce(create)
      .mockRejectedValueOnce(new Error("offline"));
    vi.mocked(h.ports.listEngineProfiles).mockRejectedValueOnce(
      new Error("offline"),
    );
    const add = within(dialog).getByRole("button", { name: "Add" });
    await userEvent.click(add);
    await within(dialog).findByText(/Not added/);

    await userEvent.click(add);

    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect(h.create.mock.calls.map(([input]) => input.type)).toEqual([
      "claudecode",
      "codex",
      "codex",
    ]);
  });

  it("Given no device could be scanned, Then the dialog does not claim the CLIs are missing", async () => {
    const h = host([profile({})], [devBox]);
    const dialog = await openScan(h.ports);

    expect(
      await within(dialog).findByText("No device online to scan"),
    ).toBeInTheDocument();
    expect(within(dialog).queryByRole("checkbox")).toBeNull();
    expect(within(dialog).queryByText("Scan complete")).toBeNull();
  });

  it("Given every online device failed to answer, Then the dialog reports the failure instead of calling the CLIs missing", async () => {
    const h = host(
      [profile({})],
      [{ name: "studio", status: "failed", clis: [] }, devBox],
    );
    const dialog = await openScan(h.ports);

    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "No answer from studio",
    );
    expect(within(dialog).queryByText("Not found")).toBeNull();
    expect(within(dialog).queryByText("Scan complete")).toBeNull();
    expect(
      within(dialog).getByRole("button", { name: "Scan again" }),
    ).toBeEnabled();
  });

  it("Given a host without the scan capability, Then there is no scan button", async () => {
    const h = host([profile({})]);
    render(
      <EngineProfilesPanel
        ports={{ ...h.ports, scanCLIs: undefined }}
        renderHeader={withHeader}
      />,
    );

    await screen.findByRole("button", { name: "New Engine Profile" });
    expect(screen.queryByRole("button", { name: "Scan CLIs" })).toBeNull();
  });
});

describe("scanning from the empty list", () => {
  it("Given an empty list, When a CLI is installed later and scanned from there, Then the added profile replaces the empty state", async () => {
    const h = host([]);
    // 不渲染页头：只剩空态自己的入口。
    render(<EngineProfilesPanel ports={h.ports} renderHeader={() => null} />);

    await userEvent.click(
      await screen.findByRole("button", { name: "Scan CLIs" }),
    );
    const dialog = await screen.findByRole("dialog", { name: "Scan CLIs" });
    await within(dialog).findByText("/opt/homebrew/bin/claude");
    await userEvent.click(
      within(dialog).getByRole("checkbox", { name: "Codex CLI" }),
    );
    await userEvent.click(within(dialog).getByRole("button", { name: "Add" }));

    const list = await screen.findByRole("list");
    expect(within(list).getAllByRole("listitem")).toHaveLength(1);
    expect(list).toHaveTextContent("Claude Code CLI");
    expect(h.create).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("button", { name: "Scan CLIs" })).toBeNull();
  });

  it("Given no device was online, When one comes back, Then scanning again from the empty list finds its CLIs", async () => {
    const h = host([], [devBox]);
    render(
      <EngineProfilesPanel ports={h.ports} renderHeader={() => null} autoAdd />,
    );
    await screen.findByText("No device online to scan");

    h.scan.mockResolvedValue([thisMac]);
    await userEvent.click(screen.getByRole("button", { name: "Scan CLIs" }));

    const dialog = await screen.findByRole("dialog", { name: "Scan CLIs" });
    expect(
      await within(dialog).findByText("/opt/homebrew/bin/claude"),
    ).toBeInTheDocument();
  });

  it("Given a host without the scan capability, Then the empty list offers no scan", async () => {
    const h = host([]);
    delete (h.ports as { scanCLIs?: unknown }).scanCLIs;
    render(<EngineProfilesPanel ports={h.ports} renderHeader={() => null} />);

    expect(await screen.findByText(/No engine profiles/i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Scan CLIs" })).toBeNull();
  });
});

describe("auto add on the panel", () => {
  const online: CLIScanDeviceView = {
    name: "studio",
    status: "scanned",
    clis: [{ type: "claudecode" }],
  };

  it("Given an empty account and an online device, When the page opens, Then the profile appears with a notice that can be dismissed", async () => {
    const h = host([], [online, devBox]);
    render(<EngineProfilesPanel ports={h.ports} autoAdd />);

    const notice = await screen.findByText(
      "Added Claude Code CLI from the scan of studio",
    );
    expect(
      await screen.findByRole("list", { name: "Engine profile list" }),
    ).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Close notice" }));
    expect(notice).not.toBeInTheDocument();
    expect(h.create).toHaveBeenCalledTimes(1);
  });

  it("Given no device is online, When the page opens, Then it says so and offers creating by hand", async () => {
    const h = host([], [devBox]);
    render(<EngineProfilesPanel ports={h.ports} autoAdd />);

    expect(
      await screen.findByText("No device online to scan"),
    ).toBeInTheDocument();
    await userEvent.click(
      screen.getByRole("button", { name: "Create manually" }),
    );
    expect(
      await screen.findByRole("dialog", { name: "New Engine Profile" }),
    ).toBeInTheDocument();
    expect(h.create).not.toHaveBeenCalled();
  });

  it("Given a device is online but has no CLI, When the page opens, Then the usual empty state stays", async () => {
    const h = host([], [{ ...online, clis: [] }]);
    render(<EngineProfilesPanel ports={h.ports} autoAdd />);

    expect(
      await screen.findByText("No engine profiles yet"),
    ).toBeInTheDocument();
  });

  it("Given a host that adds at startup itself, When it hands over the result, Then the panel only shows the notice", async () => {
    const h = host([profile({})]);
    const onDismiss = vi.fn();
    render(
      <EngineProfilesPanel
        ports={h.ports}
        autoAddResult={{ added: ["Codex CLI"], devices: [thisMac] }}
        onAutoAddDismiss={onDismiss}
      />,
    );

    expect(
      await screen.findByText("Added Codex CLI found on this computer"),
    ).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Close notice" }));
    expect(onDismiss).toHaveBeenCalledTimes(1);
    expect(h.scan).not.toHaveBeenCalled();
  });
});
