import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";

// spec 2026-11-25「设置 › 设备页」：这台电脑、其它桌面端与 agentred 同列（不含 cli），列表
// 顺序即账号设备顺序、可拖动；「在这台电脑上，本机始终排第一」开着时本机固定第一、不可
// 拖动；展开一行看设备情况与刷新；可编辑标签与按运行时的 CLI 路径；未登录账号时只有这台
// 电脑与已配对的 agentred。

vi.mock("../../../../wailsjs/go/app/App", () => ({
  RemoteDeviceList: vi.fn(),
  RemoteDeviceAdd: vi.fn(),
  RemoteDeviceRemove: vi.fn(),
  RemoteDeviceUpdateTLS: vi.fn(),
  RemoteDeviceRefresh: vi.fn(),
  RemoteDeviceRename: vi.fn(),
  RemoteDeviceListRemoved: vi.fn(),
  RemoteDeviceRestore: vi.fn(),
  ServerListDevices: vi.fn(),
  ServerGetState: vi.fn(),
  ServerCheckURL: vi.fn(),
  ServerStartLogin: vi.fn(),
  ServerPollLoginToken: vi.fn(),
  ServerCancelLogin: vi.fn(),
  ServerLogout: vi.fn(),
  ServerOffline: vi.fn(),
  PeerListSessions: vi.fn(),
  ListDevicePrefs: vi.fn(),
  ReorderDevices: vi.fn(),
  UpdateDeviceLabels: vi.fn(),
  SetDeviceLocalFirst: vi.fn(),
  GetDeviceCLIPath: vi.fn(),
  SetDeviceCLIPath: vi.fn(),
  ListDeviceFacts: vi.fn(),
  RefreshDeviceFacts: vi.fn(),
  ListEngineProfiles: vi.fn(),
}));

vi.mock("../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: vi.fn(() => vi.fn()),
  BrowserOpenURL: vi.fn(),
}));

import {
  GetDeviceCLIPath,
  ListDeviceFacts,
  ListDevicePrefs,
  ListEngineProfiles,
  PeerListSessions,
  RefreshDeviceFacts,
  RemoteDeviceList,
  RemoteDeviceListRemoved,
  ReorderDevices,
  ServerGetState,
  ServerListDevices,
  ServerOffline,
  SetDeviceCLIPath,
  SetDeviceLocalFirst,
  UpdateDeviceLabels,
} from "../../../../wailsjs/go/app/App";
import { useDeviceFocusStore } from "../settings/device-focus";
import { RemoteDevicesPanel } from "./remote-devices-panel";

const fn = (f: unknown) => f as ReturnType<typeof vi.fn>;

const SELF = "sha256:self";
const NOW = Date.now();

const LOGGED_OUT = {
  ID: 1,
  ServerURL: "",
  DeviceID: 0,
  DeviceFingerprint: "",
  ServerUserID: 0,
  KeychainAccount: "",
  Updatetime: 0,
};
const LOGGED_IN = {
  ...LOGGED_OUT,
  ServerURL: "https://hub.example.com",
  DeviceID: 7,
  DeviceFingerprint: SELF,
  ServerUserID: 42,
};

function lan(id: number, fingerprint: string, name: string) {
  return {
    id,
    name,
    url: `ws://10.0.0.${id}:7456/rpc`,
    daemonFingerprint: fingerprint,
    tlsMode: "default",
    online: true,
    lastSeenAt: NOW,
    lastError: "",
  };
}

function prefs(
  localFirst: boolean,
  order: { fp: string; labels?: string[] }[] = [
    { fp: SELF },
    { fp: "fp-a", labels: ["gpu"] },
    { fp: "fp-b" },
  ],
) {
  return {
    localFirst,
    items: order.map((o) => ({
      fingerprint: o.fp,
      name: "",
      isSelf: o.fp === SELF,
      labels: o.labels ?? [],
    })),
  };
}

const FACTS_A = {
  fingerprint: "fp-a",
  name: "box-a",
  kind: "agentred",
  isSelf: false,
  reachable: true,
  reportedAt: NOW - 60_000,
  facts: {
    collected_at: NOW - 60_000,
    runtimes: [
      {
        runtime: "claudecode",
        found: true,
        version: "2.1.0",
        path: "/usr/bin/claude",
        below_minimum: false,
        native_login: "loggedIn",
      },
    ],
    acp_engines: [],
    service_engines: [
      {
        engine_sync_id: "eng-hermes",
        runtime: "hermes",
        credential_present: true,
        last_connection: "succeeded",
      },
    ],
    skill_packs: [],
    local_paths: [],
  },
};

function rowOf(fingerprint: string): HTMLElement {
  const row = document.querySelector<HTMLElement>(
    `[data-fingerprint="${fingerprint}"]`,
  );
  if (!row) throw new Error(`no row for ${fingerprint}`);
  return row;
}

function renderPanel() {
  return render(
    <MemoryRouter>
      <RemoteDevicesPanel />
    </MemoryRouter>,
  );
}

beforeEach(() => {
  for (const m of [
    RemoteDeviceList,
    RemoteDeviceListRemoved,
    ServerListDevices,
    ServerGetState,
    ServerOffline,
    PeerListSessions,
    ListDevicePrefs,
    ReorderDevices,
    UpdateDeviceLabels,
    SetDeviceLocalFirst,
    GetDeviceCLIPath,
    SetDeviceCLIPath,
    ListDeviceFacts,
    RefreshDeviceFacts,
    ListEngineProfiles,
  ]) {
    fn(m).mockReset();
  }
  useDeviceFocusStore.setState({ fingerprint: null });
  fn(RemoteDeviceList).mockResolvedValue([
    lan(1, "fp-a", "box-a"),
    lan(2, "fp-b", "box-b"),
  ]);
  fn(RemoteDeviceListRemoved).mockResolvedValue([]);
  fn(ServerListDevices).mockRejectedValue(new Error("not logged in"));
  fn(ServerGetState).mockResolvedValue(LOGGED_OUT);
  fn(ServerOffline).mockResolvedValue(false);
  fn(PeerListSessions).mockResolvedValue({ sessions: [] });
  fn(ListDevicePrefs).mockResolvedValue(prefs(true));
  fn(ReorderDevices).mockResolvedValue(undefined);
  fn(UpdateDeviceLabels).mockResolvedValue(undefined);
  fn(SetDeviceLocalFirst).mockResolvedValue(undefined);
  fn(GetDeviceCLIPath).mockResolvedValue("");
  fn(SetDeviceCLIPath).mockResolvedValue(undefined);
  fn(ListDeviceFacts).mockResolvedValue([FACTS_A]);
  fn(RefreshDeviceFacts).mockResolvedValue(FACTS_A);
  fn(ListEngineProfiles).mockResolvedValue({
    items: [{ id: 3, syncId: "eng-hermes", name: "Hermes prod" }],
  });
});

describe("RemoteDevicesPanel device page", () => {
  it("lists this computer and the paired agentreds in account order, with this computer pinned first while local-first is on", async () => {
    renderPanel();

    await waitFor(() => expect(rowOf("fp-b")).toBeInTheDocument());
    const order = [
      ...document.querySelectorAll<HTMLElement>("[data-fingerprint]"),
    ].map((el) => el.dataset.fingerprint);
    expect(order).toEqual([SELF, "fp-a", "fp-b"]);

    expect(
      screen.getByRole("switch", {
        name: "On this computer, always put this computer first",
      }),
    ).toBeChecked();
    const self = rowOf(SELF);
    expect(within(self).getByText("This computer")).toBeInTheDocument();
    expect(within(self).getByLabelText("Pinned first")).toBeInTheDocument();
    expect(
      within(self).queryByRole("button", { name: /^Reorder/ }),
    ).not.toBeInTheDocument();
    expect(
      within(rowOf("fp-a")).getByRole("button", { name: "Reorder box-a" }),
    ).toBeInTheDocument();
    expect(within(rowOf("fp-a")).getByText("gpu")).toBeInTheDocument();
  });

  it("moving an agentred with its handle writes the new account order", async () => {
    renderPanel();

    const handle = await screen.findByRole("button", { name: "Reorder box-a" });
    fireEvent.keyDown(handle, { key: "ArrowDown" });

    await waitFor(() =>
      expect(ReorderDevices).toHaveBeenCalledWith([SELF, "fp-b", "fp-a"]),
    );
  });

  it("does not move a device above the pinned computer", async () => {
    renderPanel();

    const handle = await screen.findByRole("button", { name: "Reorder box-a" });
    fireEvent.keyDown(handle, { key: "ArrowUp" });

    expect(ReorderDevices).not.toHaveBeenCalled();
  });

  it("turning local-first off writes it, and this computer becomes draggable", async () => {
    const user = userEvent.setup();
    renderPanel();

    const sw = await screen.findByRole("switch", {
      name: "On this computer, always put this computer first",
    });
    fn(ListDevicePrefs).mockResolvedValue(prefs(false));
    await user.click(sw);

    expect(SetDeviceLocalFirst).toHaveBeenCalledWith(false);
    expect(
      await within(rowOf(SELF)).findByRole("button", { name: /^Reorder/ }),
    ).toBeInTheDocument();
  });

  it("expanding a row shows what that device reported and Refresh asks it to probe again", async () => {
    const user = userEvent.setup();
    renderPanel();

    await user.click(
      await screen.findByRole("button", { name: "Expand box-a" }),
    );
    const detail = within(rowOf("fp-a")).getByTestId("device-facts-detail");
    expect(
      within(detail).getByTestId("device-runtime-claudecode"),
    ).toHaveTextContent("2.1.0");
    expect(within(detail).getByTestId("device-endpoints")).toHaveTextContent(
      "Hermes prod",
    );

    await user.click(within(detail).getByRole("button", { name: "Refresh" }));
    expect(RefreshDeviceFacts).toHaveBeenCalledWith("fp-a");
  });

  it("adding a label writes the device's whole label set", async () => {
    const user = userEvent.setup();
    renderPanel();

    await user.click(
      await screen.findByRole("button", { name: "Expand box-a" }),
    );
    await user.type(
      within(rowOf("fp-a")).getByRole("textbox", { name: "Add label" }),
      "fast{Enter}",
    );

    expect(UpdateDeviceLabels).toHaveBeenCalledWith({
      deviceFingerprint: "fp-a",
      labels: ["gpu", "fast"],
    });
  });

  it("edits this computer's per-runtime CLI path; empty is auto-detect", async () => {
    const user = userEvent.setup();
    fn(GetDeviceCLIPath).mockImplementation(
      async (req: { runtimeType: string }) =>
        req.runtimeType === "claudecode" ? "/custom/claude" : "",
    );
    renderPanel();

    await waitFor(() => expect(rowOf(SELF)).toBeInTheDocument());
    const self = rowOf(SELF);
    // 未登录账号时本机没有账号里的名字，叫「本机」。
    await user.click(
      within(self).getByRole("button", { name: "Expand This device" }),
    );
    const claude = await within(self).findByRole("textbox", {
      name: "Claude Code CLI path",
    });
    await waitFor(() => expect(claude).toHaveValue("/custom/claude"));
    expect(GetDeviceCLIPath).toHaveBeenCalledWith({
      runtimeType: "claudecode",
      deviceFingerprint: SELF,
    });

    await user.type(
      within(self).getByRole("textbox", { name: "Codex CLI path" }),
      "/opt/codex",
    );
    await user.tab();
    expect(SetDeviceCLIPath).toHaveBeenCalledWith({
      runtimeType: "codex",
      deviceFingerprint: SELF,
      cliPath: "/opt/codex",
    });
  });

  it("lists other desktops of the account after the ordered devices, read-only, and leaves cli devices out", async () => {
    const user = userEvent.setup();
    fn(ServerGetState).mockResolvedValue(LOGGED_IN);
    fn(ServerListDevices).mockResolvedValue([
      {
        id: 7,
        name: "this-mac",
        kind: "desktop",
        platform: "darwin",
        version: "0.9.0",
        fingerprint: SELF,
        lastSeenAt: NOW,
        status: 1,
        online: true,
        isThisDevice: true,
      },
      {
        id: 8,
        name: "studio",
        kind: "desktop",
        platform: "darwin",
        version: "0.9.0",
        fingerprint: "fp-studio",
        lastSeenAt: NOW,
        status: 1,
        online: true,
        isThisDevice: false,
      },
      {
        id: 9,
        name: "agrctl-laptop",
        kind: "cli",
        platform: "darwin",
        version: "0.9.0",
        fingerprint: "fp-cli",
        lastSeenAt: NOW,
        status: 1,
        online: true,
        isThisDevice: false,
      },
    ]);
    renderPanel();

    await waitFor(() => expect(rowOf("fp-studio")).toBeInTheDocument());
    const order = [
      ...document.querySelectorAll<HTMLElement>("[data-fingerprint]"),
    ].map((el) => el.dataset.fingerprint);
    expect(order).toEqual([SELF, "fp-a", "fp-b", "fp-studio"]);
    expect(within(rowOf(SELF)).getByText("this-mac")).toBeInTheDocument();
    expect(screen.queryByText("agrctl-laptop")).not.toBeInTheDocument();

    const studio = rowOf("fp-studio");
    expect(
      within(studio).queryByRole("button", { name: /^Reorder/ }),
    ).not.toBeInTheDocument();
    await user.click(
      within(studio).getByRole("button", { name: "Expand studio" }),
    );
    expect(
      within(studio).queryByRole("textbox", { name: "Add label" }),
    ).not.toBeInTheDocument();
    expect(
      within(studio).queryByRole("button", { name: "Refresh" }),
    ).not.toBeInTheDocument();
  });

  it("opens with the device the engine profile editor asked for expanded", async () => {
    useDeviceFocusStore.getState().request("fp-b");
    renderPanel();

    await waitFor(() =>
      expect(
        within(rowOf("fp-b")).getByTestId("device-facts-detail"),
      ).toBeInTheDocument(),
    );
    expect(
      within(rowOf("fp-a")).queryByTestId("device-facts-detail"),
    ).not.toBeInTheDocument();
    expect(useDeviceFocusStore.getState().fingerprint).toBeNull();
  });
});
