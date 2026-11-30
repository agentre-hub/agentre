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
// 拖动；展开一行看设备情况与刷新；可编辑标签、按运行时的 CLI 路径与这台电脑的项目路径；
// 未登录账号时只有这台电脑与已配对的 agentred。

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
  SyncStatus: vi.fn().mockResolvedValue({ enabled: false }),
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
  ProjectListTree: vi.fn(),
  ProjectSetLocalPath: vi.fn(),
  ProjectClearLocalPath: vi.fn(),
  ProjectLocationList: vi.fn(),
  ProjectLocationUpsert: vi.fn(),
  ProjectLocationRemove: vi.fn(),
  Info: vi.fn(),
}));

vi.mock("../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: vi.fn(() => vi.fn()),
  BrowserOpenURL: vi.fn(),
  Environment: vi.fn(),
}));

import {
  GetDeviceCLIPath,
  Info,
  ListDeviceFacts,
  ListDevicePrefs,
  ListEngineProfiles,
  PeerListSessions,
  ProjectClearLocalPath,
  ProjectListTree,
  ProjectLocationList,
  ProjectLocationRemove,
  ProjectLocationUpsert,
  ProjectSetLocalPath,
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
import { Environment } from "../../../../wailsjs/runtime/runtime";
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
  order: { fp: string; labels?: string[]; kind?: string }[] = [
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
      kind: o.kind ?? (o.fp === SELF ? "desktop" : "agentred"),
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
    ProjectListTree,
    ProjectSetLocalPath,
    ProjectClearLocalPath,
    ProjectLocationList,
    ProjectLocationUpsert,
    ProjectLocationRemove,
    Info,
    Environment,
  ]) {
    fn(m).mockReset();
  }
  fn(Info).mockResolvedValue({ name: "Agentre", version: "1.4.2" });
  fn(Environment).mockResolvedValue({
    buildType: "production",
    platform: "darwin",
    arch: "arm64",
  });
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
  fn(ProjectListTree).mockResolvedValue([]);
  fn(ProjectSetLocalPath).mockResolvedValue({ id: 5 });
  fn(ProjectClearLocalPath).mockResolvedValue({ id: 5 });
  fn(ProjectLocationList).mockResolvedValue([]);
  fn(ProjectLocationUpsert).mockResolvedValue({});
  fn(ProjectLocationRemove).mockResolvedValue(undefined);
});

function project(id: number, syncId: string, name: string) {
  return { id, syncId, name, parentID: 0, path: "", localPathMissing: false };
}

function selfFacts(localPaths: { project_sync_id: string; path: string }[]) {
  return {
    ...FACTS_A,
    fingerprint: SELF,
    name: "",
    kind: "desktop",
    isSelf: true,
    facts: { ...FACTS_A.facts, local_paths: localPaths },
  };
}

const STUDIO = {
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
};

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

  it("tells same-name agentreds apart from the whole list by their kind and fingerprint", async () => {
    fn(RemoteDeviceList).mockResolvedValue([
      lan(1, "sha256:aaaaaa1111", "box"),
      lan(2, "sha256:bbbbbb2222", "box"),
    ]);
    fn(ListDevicePrefs).mockResolvedValue(
      prefs(true, [
        { fp: SELF },
        { fp: "sha256:aaaaaa1111" },
        { fp: "sha256:bbbbbb2222" },
      ]),
    );
    fn(ListDeviceFacts).mockResolvedValue([]);
    renderPanel();

    await waitFor(() => expect(rowOf("sha256:aaaaaa1111")).toBeInTheDocument());
    expect(rowOf("sha256:aaaaaa1111")).toHaveTextContent(
      "box (agentred · aaaaaa)",
    );
    expect(rowOf("sha256:bbbbbb2222")).toHaveTextContent(
      "box (agentred · bbbbbb)",
    );
    expect(
      within(rowOf("sha256:aaaaaa1111")).getByRole("button", {
        name: "Reorder box (agentred · aaaaaa)",
      }),
    ).toBeInTheDocument();
  });

  // spec「设备页」：每行显示类型与版本、系统。未登录账号时没有账号清单那一行，本机的版本与
  // 系统取自这台桌面端自己（与登录时自报给 server 的同一种写法：GOOS/GOARCH）。
  it("shows this computer's version and OS while logged out", async () => {
    renderPanel();

    await waitFor(() =>
      expect(within(rowOf(SELF)).getByText("1.4.2")).toBeInTheDocument(),
    );
    expect(within(rowOf(SELF)).getByText("darwin/arm64")).toBeInTheDocument();
  });

  // 本机优先开着时页面送的是它**显示**的顺序（本机在最前）；本机在账号顺序里的位置由
  // device_pref_svc.Reorder 保住，不被这台电脑的显示写进所有人的账号顺序。
  it("moving an agentred with its handle sends the shown order, this computer first while it is pinned", async () => {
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

  it("lists other desktops of the account in the account order, draggable, editable and refreshable like the rest, and leaves cli devices out", async () => {
    const user = userEvent.setup();
    fn(ServerGetState).mockResolvedValue(LOGGED_IN);
    fn(ServerListDevices).mockResolvedValue([
      {
        ...STUDIO,
        id: 7,
        name: "this-mac",
        fingerprint: SELF,
        isThisDevice: true,
      },
      STUDIO,
      {
        ...STUDIO,
        id: 9,
        name: "agrctl-laptop",
        kind: "cli",
        fingerprint: "fp-cli",
      },
    ]);
    fn(ListDevicePrefs).mockResolvedValue(
      prefs(true, [
        { fp: SELF },
        { fp: "fp-studio", kind: "desktop", labels: ["win"] },
        { fp: "fp-a" },
        { fp: "fp-b" },
      ]),
    );
    renderPanel();

    await waitFor(() => expect(rowOf("fp-studio")).toBeInTheDocument());
    const order = [
      ...document.querySelectorAll<HTMLElement>("[data-fingerprint]"),
    ].map((el) => el.dataset.fingerprint);
    expect(order).toEqual([SELF, "fp-studio", "fp-a", "fp-b"]);
    expect(within(rowOf(SELF)).getByText("this-mac")).toBeInTheDocument();
    expect(screen.queryByText("agrctl-laptop")).not.toBeInTheDocument();

    const studio = rowOf("fp-studio");
    fireEvent.keyDown(
      within(studio).getByRole("button", { name: "Reorder studio" }),
      { key: "ArrowDown" },
    );
    await waitFor(() =>
      expect(ReorderDevices).toHaveBeenCalledWith([
        SELF,
        "fp-a",
        "fp-studio",
        "fp-b",
      ]),
    );

    await user.click(
      within(rowOf("fp-studio")).getByRole("button", { name: "Expand studio" }),
    );
    const detail = within(rowOf("fp-studio"));
    await user.type(
      detail.getByRole("textbox", { name: "Add label" }),
      "fast{Enter}",
    );
    expect(UpdateDeviceLabels).toHaveBeenCalledWith({
      deviceFingerprint: "fp-studio",
      labels: ["win", "fast"],
    });
    await user.type(
      detail.getByRole("textbox", { name: "Codex CLI path" }),
      "C:/codex.exe",
    );
    await user.tab();
    expect(SetDeviceCLIPath).toHaveBeenCalledWith({
      runtimeType: "codex",
      deviceFingerprint: "fp-studio",
      cliPath: "C:/codex.exe",
    });
    // 规格「设备页」：展开一行有「刷新」——别的桌面端也一样，经账号中继让它立即重探并上报。
    await user.click(detail.getByRole("button", { name: "Refresh" }));
    await waitFor(() =>
      expect(RefreshDeviceFacts).toHaveBeenCalledWith("fp-studio"),
    );
  });

  it("names this computer's project paths and edits them through the project's own local path; empty clears it", async () => {
    const user = userEvent.setup();
    fn(ProjectListTree).mockResolvedValue([
      {
        project: project(4, "p-parent", "Workspace"),
        children: [
          { project: project(5, "p-agentre", "agentre"), children: [] },
        ],
      },
    ]);
    fn(ListDeviceFacts).mockResolvedValue([
      selfFacts([{ project_sync_id: "p-agentre", path: "/work/agentre" }]),
      FACTS_A,
    ]);
    fn(RefreshDeviceFacts).mockResolvedValue(
      selfFacts([{ project_sync_id: "p-agentre", path: "/work/agentre-2" }]),
    );
    renderPanel();

    await waitFor(() => expect(rowOf(SELF)).toBeInTheDocument());
    await user.click(
      within(rowOf(SELF)).getByRole("button", { name: "Expand This device" }),
    );
    const field = await within(rowOf(SELF)).findByRole("textbox", {
      name: "agentre path",
    });
    expect(field).toHaveValue("/work/agentre");

    await user.clear(field);
    await user.type(field, "/work/agentre-2");
    await user.tab();
    expect(ProjectSetLocalPath).toHaveBeenCalledWith({
      id: 5,
      path: "/work/agentre-2",
    });
    // 写完立刻重探本机，让列表显示新路径而不是等下一次 30 秒上报。
    await waitFor(() => expect(RefreshDeviceFacts).toHaveBeenCalledWith(SELF));

    const again = await within(rowOf(SELF)).findByRole("textbox", {
      name: "agentre path",
    });
    await user.clear(again);
    await user.tab();
    expect(ProjectClearLocalPath).toHaveBeenCalledWith(5);
  });

  it("shows another desktop's project paths with project names, read-only", async () => {
    const user = userEvent.setup();
    fn(ServerGetState).mockResolvedValue(LOGGED_IN);
    fn(ServerListDevices).mockResolvedValue([STUDIO]);
    fn(ListDevicePrefs).mockResolvedValue(
      prefs(true, [{ fp: SELF }, { fp: "fp-studio", kind: "desktop" }]),
    );
    fn(ProjectListTree).mockResolvedValue([
      { project: project(5, "p-agentre", "agentre"), children: [] },
    ]);
    fn(ListDeviceFacts).mockResolvedValue([
      {
        ...selfFacts([{ project_sync_id: "p-agentre", path: "D:/agentre" }]),
        fingerprint: "fp-studio",
        isSelf: false,
      },
    ]);
    renderPanel();

    await waitFor(() => expect(rowOf("fp-studio")).toBeInTheDocument());
    await user.click(
      within(rowOf("fp-studio")).getByRole("button", { name: "Expand studio" }),
    );
    const projects = within(rowOf("fp-studio")).getByTestId("device-projects");
    expect(projects).toHaveTextContent("agentre");
    expect(projects).toHaveTextContent("D:/agentre");
    expect(within(projects).queryByRole("textbox")).not.toBeInTheDocument();
  });

  it("Given a paired agentred, When its row is expanded, Then its project paths come from this desktop's project locations (not its report) and are edited, cleared and added through them", async () => {
    const user = userEvent.setup();
    fn(ProjectListTree).mockResolvedValue([
      { project: project(5, "p-agentre", "agentre"), children: [] },
      { project: project(6, "p-docs", "docs"), children: [] },
    ]);
    fn(ProjectLocationList).mockImplementation(async (projectID: number) =>
      projectID === 5
        ? [
            {
              id: 1,
              projectId: 5,
              deviceId: "1",
              deviceFingerprint: "fp-a",
              path: "/srv/agentre",
              deviceName: "box-a",
              online: true,
            },
          ]
        : [],
    );
    renderPanel();

    await waitFor(() => expect(rowOf("fp-a")).toBeInTheDocument());
    await user.click(
      within(rowOf("fp-a")).getByRole("button", { name: "Expand box-a" }),
    );
    const field = await within(rowOf("fp-a")).findByRole("textbox", {
      name: "agentre path",
    });
    expect(field).toHaveValue("/srv/agentre");

    await user.clear(field);
    await user.type(field, "/srv/agentre-2");
    await user.tab();
    expect(ProjectLocationUpsert).toHaveBeenCalledWith(
      5,
      "1",
      "/srv/agentre-2",
    );

    await user.click(
      within(rowOf("fp-a")).getByRole("combobox", {
        name: "Add a project path",
      }),
    );
    await user.click(await screen.findByRole("option", { name: "docs" }));
    const added = await within(rowOf("fp-a")).findByRole("textbox", {
      name: "docs path",
    });
    await user.type(added, "/srv/docs");
    await user.tab();
    expect(ProjectLocationUpsert).toHaveBeenCalledWith(6, "1", "/srv/docs");

    const again = await within(rowOf("fp-a")).findByRole("textbox", {
      name: "agentre path",
    });
    await user.clear(again);
    await user.tab();
    await waitFor(() =>
      expect(ProjectLocationRemove).toHaveBeenCalledWith(5, "1"),
    );
  });

  it("Given two overlapping reloads, When the older reads of facts and project locations land last, Then the page keeps the newer ones", async () => {
    const user = userEvent.setup();
    fn(ProjectListTree).mockResolvedValue([
      { project: project(5, "p-agentre", "agentre"), children: [] },
    ]);
    const loc = (path: string) => [
      {
        id: 1,
        projectId: 5,
        deviceId: "1",
        deviceFingerprint: "fp-a",
        path,
        deviceName: "box-a",
        online: true,
      },
    ];
    const factsWith = (version: string) => ({
      ...FACTS_A,
      facts: {
        ...FACTS_A.facts,
        runtimes: [{ ...FACTS_A.facts.runtimes[0], version }],
      },
    });
    let releaseLocs: () => void = () => {};
    let releaseFacts: () => void = () => {};
    fn(ProjectLocationList).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          releaseLocs = () => resolve(loc("/srv/old"));
        }),
    );
    fn(ListDeviceFacts).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          releaseFacts = () => resolve([factsWith("1.0.0")]);
        }),
    );
    fn(ProjectLocationList).mockResolvedValue(loc("/srv/new"));
    fn(ListDeviceFacts).mockResolvedValue([factsWith("2.1.0")]);
    renderPanel();
    await waitFor(() => expect(ProjectLocationList).toHaveBeenCalledTimes(1));

    fireEvent.focus(window);
    await waitFor(() =>
      expect(fn(ProjectLocationList).mock.calls.length).toBeGreaterThan(1),
    );
    await waitFor(() =>
      expect(fn(ListDeviceFacts).mock.calls.length).toBeGreaterThan(1),
    );
    await user.click(
      await screen.findByRole("button", { name: "Expand box-a" }),
    );
    expect(
      await within(rowOf("fp-a")).findByRole("textbox", {
        name: "agentre path",
      }),
    ).toHaveValue("/srv/new");

    releaseLocs();
    releaseFacts();
    await new Promise((r) => setTimeout(r, 0));
    expect(
      within(rowOf("fp-a")).getByRole("textbox", { name: "agentre path" }),
    ).toHaveValue("/srv/new");
    expect(
      within(rowOf("fp-a")).getByTestId("device-runtime-claudecode"),
    ).toHaveTextContent("2.1.0");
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
