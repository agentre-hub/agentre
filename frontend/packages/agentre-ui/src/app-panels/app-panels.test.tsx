import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
  afterEach,
  beforeAll,
  beforeEach,
  describe,
  expect,
  it,
  vi,
} from "vitest";

import type { AppView } from "../apps/types";
import type { PluginDeviceOption, PluginsPort } from "../plugins/types";
import {
  ToolWindowLayout,
  createToolWindowLayoutStore,
  type ToolWindowLayoutStore,
} from "../tool-window";
import { KeepAliveProvider } from "../tool-window/keep-alive";

import {
  AppPanel,
  AppPanelAddButton,
  AppPanelPicker,
  createAppPanels,
  useAppPanelWindows,
  type AppOpenResult,
  type AppPanelDevice,
  type AppPanels,
  type AppPanelsPort,
} from "./index";

const MAC: PluginDeviceOption = {
  fingerprint: "mac",
  name: "Office Mac",
  online: true,
  isCurrent: true,
};
const BUILD: PluginDeviceOption = {
  fingerprint: "build",
  name: "Build box",
  online: true,
};
const ON_MAC: AppPanelDevice = { fingerprint: "", name: "" };
const ON_BUILD: AppPanelDevice = { fingerprint: "build", name: "Build box" };

function vnc(device: PluginDeviceOption, over: Partial<AppView> = {}): AppView {
  return {
    id: device.isCurrent ? "vnc" : `${device.fingerprint}::vnc`,
    name: "Remote desktop",
    kind: "program",
    state: "running",
    deviceFingerprint: device.fingerprint,
    deviceName: device.name,
    deviceOnline: device.online,
    source: { type: "market", managed: true },
    panel: { defaultSlot: "rightTop", follow: true },
    ...over,
  };
}
const NOTES: AppView = {
  id: "notes-1",
  name: "Notes",
  kind: "web",
  state: "running",
  html: "<p>notes</p>",
  source: { type: "agent" },
};

let apps: AppView[];
let devices: PluginDeviceOption[];
let notifyChanged: () => void;
let port: AppPanelsPort;
let panels: AppPanels;
let layout: ToolWindowLayoutStore;
let opened: number;
const openSettings = vi.fn();

const open = () =>
  createAppPanels({ port, storage: localStorage, storageKey: "panels" });

async function change(next: { apps?: AppView[]; devices?: typeof devices }) {
  apps = next.apps ?? apps;
  devices = next.devices ?? devices;
  await act(async () => notifyChanged());
}

beforeAll(() => {
  // happy-dom 默认真去加载 iframe 的 src：测试不碰网络。
  (
    window as unknown as {
      happyDOM: { settings: { disableIframePageLoading: boolean } };
    }
  ).happyDOM.settings.disableIframePageLoading = true;
});

beforeEach(() => {
  localStorage.clear();
  openSettings.mockClear();
  opened = 0;
  apps = [vnc(MAC), vnc(BUILD), NOTES];
  devices = [MAC, BUILD];
  port = {
    listApps: vi.fn(async () => apps),
    listDevices: vi.fn(async () => devices),
    controlApp: vi.fn(async (id: string) => apps.find((a) => a.id === id)!),
    getAppLog: vi.fn(async () => "log line"),
    openApp: vi.fn(
      async (app): Promise<AppOpenResult> => ({
        kind: "page",
        url: `http://${app.deviceFingerprint}.test/${++opened}`,
      }),
    ),
    openExternal: vi.fn(async () => {}),
    externalTarget: "browser",
    onChanged: (listener) => {
      notifyChanged = listener;
      return () => {};
    },
  };
  panels = open();
  layout = createToolWindowLayoutStore({
    storage: null,
    layoutKey: "layout",
    defaults: { windows: [], shown: {} },
  });
});

function Conversation({
  scope,
  device,
}: {
  scope: string;
  device: AppPanelDevice;
}) {
  const windows = useAppPanelWindows({
    panels,
    scope,
    sessionDevice: device,
    layout,
    renderPanel: (props) => (
      <AppPanel {...props} onOpenSettings={openSettings} />
    ),
  });
  return (
    <ToolWindowLayout
      store={layout}
      windows={windows}
      stripEnd={
        <AppPanelAddButton>
          {(close) => (
            <AppPanelPicker
              panels={panels}
              scope={scope}
              sessionDevice={device}
              onPick={(id) => {
                layout.getState().show(id);
                layout.getState().requestFocus(id);
                close();
              }}
            />
          )}
        </AppPanelAddButton>
      }
    >
      <main>
        <div contentEditable role="textbox" suppressContentEditableWarning />
      </main>
    </ToolWindowLayout>
  );
}

/** 一条对话；换会话就是换 key，与宿主一样整块重挂。 */
function page(scope = "project:1", device = ON_BUILD, session = "s1") {
  return (
    <KeepAliveProvider>
      <Conversation key={session} scope={scope} device={device} />
    </KeepAliveProvider>
  );
}

const strip = () => within(screen.getByRole("toolbar"));
const icon = (name = "Remote desktop") =>
  strip().queryByRole("button", { name });
const frame = (title: string) => screen.queryByTitle<HTMLIFrameElement>(title);
const win = (name = "Remote desktop") => screen.getByRole("region", { name });
const settle = () => act(async () => vi.advanceTimersByTimeAsync(0));
const PROGRAM = "program:vnc";
const VNC_WINDOW = "app:program:vnc";

/** 已经加过远程桌面、窗口开着的一条对话。 */
async function renderPanel(device = ON_BUILD) {
  panels.add("project:1", { app: PROGRAM });
  layout.getState().show(VNC_WINDOW);
  const view = render(page("project:1", device));
  await act(async () => {});
  return view;
}

describe("adding and removing apps", () => {
  const user = () => userEvent.setup();

  it("Given installed apps, When one is chosen from + with the keyboard, Then it opens at once with focus inside, only in this project, and is remembered", async () => {
    const u = user();
    const view = render(page());
    act(() => strip().getByRole("button", { name: "Add app" }).focus());
    await u.keyboard("{Enter}");
    const item = await screen.findByRole("button", {
      name: /Remote desktop.*2 devices/,
    });
    expect(
      screen.getByRole("button", { name: /Notes.*Web app/ }),
    ).toBeVisible();
    await u.keyboard("{ArrowDown}");
    expect(item).toHaveFocus();
    await u.keyboard("{Enter}");
    await waitFor(() => expect(win()).toHaveFocus());
    expect(frame("Remote desktop · Build box")).not.toBeNull();
    expect(icon()).toHaveAttribute("aria-pressed", "true");

    view.rerender(page("free", ON_BUILD, "s2"));
    expect(icon()).toBeNull();
    view.unmount();
    panels = open();
    render(page());
    expect(
      await strip().findByRole("button", { name: "Remote desktop" }),
    ).toBeVisible();
  });

  it("Given an app whose default place is not the right top, When it is chosen, Then it opens there", async () => {
    const u = user();
    apps = [
      {
        ...NOTES,
        panel: { defaultSlot: "rightBottom", follow: true, permissions: [] },
      },
    ];
    render(page());
    await u.click(strip().getByRole("button", { name: "Add app" }));
    await u.click(await screen.findByRole("button", { name: /Notes/ }));
    await waitFor(() => expect(win("Notes")).toHaveFocus());
    expect(layout.getState().shown).toMatchObject({
      rightTop: null,
      rightBottom: "app:web:notes-1",
    });
  });

  it("Given an app already added, When it is chosen again, Then it is marked, shown, and not added twice", async () => {
    const u = user();
    panels.add("project:1", { app: PROGRAM });
    render(page());
    await u.click(strip().getByRole("button", { name: "Add app" }));
    await u.click(
      await screen.findByRole("button", { name: /Remote desktop.*Added/ }),
    );
    expect(win()).toBeVisible();
    expect(
      strip().getAllByRole("button", { name: "Remote desktop" }),
    ).toHaveLength(1);
  });

  it("Given the list, When searching, Then only matches stay; no apps and a failed read say so", async () => {
    const u = user();
    const view = render(page());
    await u.click(strip().getByRole("button", { name: "Add app" }));
    await screen.findByRole("button", { name: /Notes/ });
    await u.keyboard("remote");
    expect(screen.queryByRole("button", { name: /Notes/ })).toBeNull();
    expect(
      screen.getByRole("button", { name: /Remote desktop/ }),
    ).toBeVisible();
    view.unmount();

    apps = [];
    panels = open();
    const empty = render(page());
    await u.click(strip().getByRole("button", { name: "Add app" }));
    expect(await screen.findByText("No apps yet")).toBeVisible();
    empty.unmount();

    port.listApps = vi.fn(async () => {
      throw new Error("dial tcp 10.0.0.1: refused");
    });
    panels = open();
    render(page());
    await u.click(strip().getByRole("button", { name: "Add app" }));
    const alert = await screen.findByRole("alert");
    expect(alert).not.toHaveTextContent("10.0.0.1");
    port.listApps = vi.fn(async () => [NOTES]);
    await u.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("button", { name: /Notes/ })).toBeVisible();
  });

  it("When an app is removed from its icon's menu, Then it is gone from this project only", async () => {
    const u = user();
    panels.add("project:2", { app: PROGRAM });
    const view = await renderPanel();
    fireEvent.contextMenu(icon()!);
    await u.click(screen.getByRole("menuitem", { name: "Remove from side" }));
    expect(icon()).toBeNull();
    expect(screen.queryByRole("region", { name: "Remote desktop" })).toBeNull();
    await waitFor(() =>
      expect(strip().getByRole("button", { name: "Add app" })).toHaveFocus(),
    );
    view.rerender(page("project:2", ON_BUILD, "s2"));
    expect(icon()).not.toBeNull();
  });

  it("Given the app is deleted everywhere, Then its icon goes away; when it is back, so are its place and device", async () => {
    await renderPanel();
    act(() => {
      panels.setSlot("project:1", PROGRAM, "bottomLeft");
      panels.setDevice("project:1", PROGRAM, "mac");
      layout.getState().show(VNC_WINDOW);
    });
    const all = apps;
    await change({ apps: [NOTES] });
    expect(icon()).toBeNull();
    await change({ apps: all });
    expect(
      within(screen.getByRole("group", { name: "Bottom left" })).getByRole(
        "button",
        { name: "Remote desktop" },
      ),
    ).toBeVisible();
    expect(frame("Remote desktop · Office Mac")).not.toBeNull();
  });
});

describe("where an app sits", () => {
  const group = (name: string) => screen.queryByRole("group", { name });

  it("Given a default place in the manifest, Then it is used until the user moves the app; restoring defaults goes back to it", async () => {
    const slot = { defaultSlot: "rightBottom", follow: true } as const;
    apps = [vnc(BUILD, { panel: slot })];
    const view = await renderPanel();
    expect(group("Right bottom")).toContainElement(icon());

    const u = userEvent.setup();
    const menu = async () => {
      fireEvent.contextMenu(icon()!);
      await screen.findByRole("menu");
    };
    await menu();
    await u.click(screen.getByRole("menuitemradio", { name: "Bottom right" }));
    expect(group("Bottom right")).toContainElement(icon());
    act(() => panels.add("project:2", { app: PROGRAM }));
    view.rerender(page("project:2", ON_BUILD, "s2"));
    expect(group("Right bottom")).toContainElement(icon());
    view.rerender(page("project:1", ON_BUILD, "s3"));
    expect(group("Bottom right")).toContainElement(icon());

    await menu();
    await u.click(
      screen.getByRole("menuitem", { name: "Restore default layout" }),
    );
    expect(group("Right bottom")).toContainElement(icon());
  });

  it("Given an app without a manifest panel, Then it sits at the right top and is given no browser permission", async () => {
    apps = [vnc(BUILD, { panel: undefined })];
    await renderPanel();
    expect(group("Right top")).toContainElement(icon());
    expect(frame("Remote desktop · Build box")).not.toHaveAttribute("allow");
  });
});

describe("which device a panel shows", () => {
  beforeEach(() => void vi.useFakeTimers());
  afterEach(() => void vi.useRealTimers());

  it("Given a panel that follows the conversation, When switching to one on another device and back within 5 minutes, Then the first page never reloads; after 5 minutes it starts over", async () => {
    const view = await renderPanel();
    const first = frame("Remote desktop · Build box")!;
    expect(
      within(win()).getByRole("button", { name: /Build box/ }),
    ).toBeVisible();

    view.rerender(page("project:1", ON_MAC, "s2"));
    await settle();
    expect(frame("Remote desktop · Office Mac")).toBeVisible();
    expect(
      within(win()).getByRole("button", { name: /Office Mac/ }),
    ).toBeVisible();
    expect(first).not.toBeVisible();

    act(() => vi.advanceTimersByTime(5 * 60_000 - 1000));
    view.rerender(page("project:1", ON_BUILD, "s3"));
    await settle();
    expect(frame("Remote desktop · Build box")).toBe(first);
    expect(first).toBeVisible();
    expect(port.openApp).toHaveBeenCalledTimes(2);

    view.rerender(page("project:1", ON_MAC, "s4"));
    act(() => vi.advanceTimersByTime(5 * 60_000));
    expect(first.isConnected).toBe(false);
  });

  it("Given two conversations on the same device, When switching between them, Then they share one page", async () => {
    const view = await renderPanel();
    const first = frame("Remote desktop · Build box");
    view.rerender(page("project:1", ON_BUILD, "s2"));
    await settle();
    expect(frame("Remote desktop · Build box")).toBe(first);
    expect(port.openApp).toHaveBeenCalledTimes(1);
  });

  it("Given the user pins a device, Then the panel stays on it whatever the conversation, until it follows again", async () => {
    vi.useRealTimers();
    const u = userEvent.setup();
    const view = await renderPanel();
    await u.click(within(win()).getByRole("button", { name: /Build box/ }));
    expect(
      screen.getByRole("menuitemradio", { name: /Follow conversation/ }),
    ).toBeChecked();
    await u.click(screen.getByRole("menuitemradio", { name: "Office Mac" }));
    const pinned = await screen.findByTitle("Remote desktop · Office Mac");
    view.rerender(page("project:1", ON_BUILD, "s2"));
    await act(async () => {});
    expect(frame("Remote desktop · Office Mac")).toBe(pinned);
    expect(pinned).toBeVisible();

    await u.click(within(win()).getByRole("button", { name: /Office Mac/ }));
    await u.click(
      screen.getByRole("menuitemradio", { name: /Follow conversation/ }),
    );
    await waitFor(() =>
      expect(frame("Remote desktop · Build box")).toBeVisible(),
    );
  });

  it("Given an app that does not follow by default, When it is added, Then it is pinned to a device that has it", async () => {
    vi.useRealTimers();
    const u = userEvent.setup();
    apps = [vnc(MAC, { panel: { defaultSlot: "rightTop", follow: false } })];
    render(page("project:1", ON_BUILD));
    await u.click(strip().getByRole("button", { name: "Add app" }));
    await u.click(
      await screen.findByRole("button", { name: /Remote desktop/ }),
    );
    expect(
      await screen.findByTitle("Remote desktop · Office Mac"),
    ).toBeVisible();
  });

  it("Given a web app, Then it has no device, and works while every device is offline", async () => {
    devices = [
      { ...MAC, online: false },
      { ...BUILD, online: false },
    ];
    panels.add("project:1", { app: "web:notes-1" });
    layout.getState().show("app:web:notes-1");
    const view = render(page());
    await settle();
    const notes = frame("Notes")!;
    expect(notes.getAttribute("srcdoc")).toContain("&lt;p&gt;notes&lt;/p&gt;");
    expect(within(win("Notes")).queryByText("Build box")).toBeNull();
    view.rerender(page("project:1", ON_MAC, "s2"));
    await settle();
    expect(frame("Notes")).toBe(notes);
  });
});

describe("states of a program app", () => {
  /** 面板内容里的按钮（标题栏的不算）。 */
  const actions = () =>
    screen
      .queryAllByRole("button")
      .filter((b) => b.closest("[data-keep-alive-item]"))
      .map((b) => b.textContent);
  const press = (name: string) =>
    act(async () => fireEvent.click(screen.getByRole("button", { name })));
  const body = () => document.querySelector("[data-keep-alive-item]")!;
  const onBuild = (over: Partial<AppView>) => [vnc(MAC), vnc(BUILD, over)];

  beforeEach(() => void vi.useFakeTimers());
  afterEach(() => void vi.useRealTimers());

  const marketWith = (keys: string[]) =>
    ({
      getCatalog: vi.fn(async () => ({
        items: keys.map((key) => ({
          id: `official/${key}`,
          key,
          kind: "app",
          appKind: "program",
          name: "Remote desktop",
          version: "1",
          description: "",
          categories: [],
          sourceSyncId: "s",
          sourceName: "Official",
          official: true,
          permissions: [],
          sourceSpec: { type: "git" },
        })),
      })),
      installFromMarket: vi.fn(async () => ({ appId: "vnc" })),
    }) as unknown as PluginsPort;

  it("Given it is not installed there, When Install is confirmed, Then it is installed on that device", async () => {
    apps = [vnc(MAC)];
    port.market = marketWith(["other", "vnc"]);
    await renderPanel();
    expect(body()).toHaveTextContent(
      "Remote desktop isn't installed on Build box",
    );
    expect(actions()).toEqual(["Install"]);
    expect(port.openApp).not.toHaveBeenCalled();
    await press("Install");
    await act(async () =>
      fireEvent.click(
        within(screen.getByRole("dialog")).getByRole("button", {
          name: "Install",
        }),
      ),
    );
    expect(port.market.installFromMarket).toHaveBeenCalledWith(
      expect.objectContaining({ deviceFingerprint: "build" }),
    );
  });

  it("Given the market no longer has it, When Install is pressed, Then the panel says so", async () => {
    apps = [vnc(MAC)];
    port.market = marketWith([]);
    await renderPanel();
    await press("Install");
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(within(body() as HTMLElement).getByRole("alert")).toHaveTextContent(
      "isn't in the market",
    );
  });

  it("Given it did not come from the market, Then the panel offers the device that has it instead", async () => {
    apps = [vnc(MAC, { source: { type: "directory" } })];
    port.market = marketWith([]);
    await renderPanel();
    expect(actions()).toEqual(["Use Office Mac"]);
    await press("Use Office Mac");
    expect(frame("Remote desktop · Office Mac")).toBeVisible();
  });

  it("Given required settings are missing, Then it names them and goes to the settings", async () => {
    apps = onBuild({
      state: "stopped",
      missingConfig: ["pw"],
      configFields: [
        { key: "pw", title: "VNC password", type: "string", secret: true },
      ],
    });
    await renderPanel();
    expect(body()).toHaveTextContent("VNC password");
    expect(actions()).toEqual(["Configure"]);
    await press("Configure");
    expect(openSettings).toHaveBeenCalledWith(apps[1]);
  });

  it("Given it is stopped, When Start is pressed, Then it starts; the 15 second Retry appears only if it is still starting", async () => {
    apps = onBuild({ state: "stopped" });
    await renderPanel();
    expect(actions()).toEqual(["Start"]);
    vi.mocked(port.controlApp).mockResolvedValue(
      vnc(BUILD, { state: "starting" }),
    );
    await press("Start");
    expect(port.controlApp).toHaveBeenCalledWith("build::vnc", "start");
    expect(screen.getByRole("status")).toHaveTextContent("Starting…");
    expect(actions()).toEqual([]);
    act(() => vi.advanceTimersByTime(14_999));
    expect(actions()).toEqual([]);
    act(() => vi.advanceTimersByTime(1));
    expect(actions()).toEqual(["Retry"]);
    apps = onBuild({ state: "running" });
    await press("Retry");
    expect(frame("Remote desktop · Build box")).toBeVisible();
  });

  it("Given Start fails, Then the reason is in our own words and Start can be pressed again", async () => {
    apps = onBuild({ state: "stopped" });
    await renderPanel();
    vi.mocked(port.controlApp).mockRejectedValue(
      Object.assign(new Error("exec: vncproxy: no such file"), {
        code: "app_start_failed",
      }),
    );
    await press("Start");
    expect(within(body() as HTMLElement).getByRole("alert")).toHaveTextContent(
      "failed to start",
    );
    expect(body()).not.toHaveTextContent("vncproxy");
    expect(actions()).toEqual(["Start"]);
  });

  it("Given it failed, Then Retry restarts it and View log shows its output", async () => {
    apps = onBuild({
      state: "failed",
      reason: "panic: 0xdeadbeef",
      reasonCode: "crash_loop",
    });
    await renderPanel();
    expect(body()).not.toHaveTextContent("0xdeadbeef");
    expect(actions()).toEqual(["Retry", "View log"]);
    await press("View log");
    expect(screen.getByRole("dialog")).toHaveTextContent("log line");
    fireEvent.keyDown(screen.getByRole("dialog"), { key: "Escape" });
    await press("Retry");
    expect(port.controlApp).toHaveBeenCalledWith("build::vnc", "restart");
  });

  it("Given its page is open, When the device goes offline and comes back, Then Retry is offered meanwhile and the same page returns", async () => {
    await renderPanel();
    const page = frame("Remote desktop · Build box")!;
    await change({ devices: [MAC, { ...BUILD, online: false }] });
    expect(body()).toHaveTextContent("Build box is offline");
    expect(actions()).toEqual(["Retry"]);
    expect(page).not.toBeVisible();
    devices = [MAC, BUILD];
    await press("Retry");
    expect(frame("Remote desktop · Build box")).toBe(page);
    expect(page).toBeVisible();
    expect(port.openApp).toHaveBeenCalledTimes(1);
  });

  it("Given the conversation's device is no longer known, Then it is offline under the name the conversation has", async () => {
    await renderPanel({ fingerprint: "gone", name: "Old laptop" });
    expect(body()).toHaveTextContent("Old laptop is offline");
  });

  it("Given it restarts, Then the page is opened again", async () => {
    await renderPanel();
    await change({ apps: onBuild({ state: "starting" }) });
    expect(frame("Remote desktop · Build box")).toBeNull();
    await change({ apps: onBuild({}) });
    expect(frame("Remote desktop · Build box")).toBeVisible();
    expect(port.openApp).toHaveBeenCalledTimes(2);
  });

  it("Given port forwarding is off, Then only someone who can turn it on gets Go to settings", async () => {
    port.hosting = "forwarding_disabled";
    const view = await renderPanel();
    expect(body()).toHaveTextContent("Port forwarding is off");
    expect(actions()).toEqual([]);
    view.unmount();
    port.openForwardingSettings = vi.fn();
    await renderPanel();
    await press("Go to settings");
    expect(port.openForwardingSettings).toHaveBeenCalledOnce();
  });

  it("Given the forwarding domain is on another site, Then nothing is embedded and it opens in a new tab", async () => {
    port.hosting = "cross_site";
    port.externalTarget = "newTab";
    await renderPanel();
    expect(port.openApp).not.toHaveBeenCalled();
    expect(actions()).toEqual(["Open in new tab"]);
    await press("Open in new tab");
    expect(port.openExternal).toHaveBeenCalledWith(apps[1]);
  });

  it("Given a host that cannot tell arrival, When the page has not loaded for 15 seconds, Then Retry appears without hiding it; loading in time shows nothing", async () => {
    await renderPanel();
    const slow = frame("Remote desktop · Build box")!;
    expect(screen.getByRole("status")).toHaveTextContent("Connecting…");
    act(() => vi.advanceTimersByTime(15_000));
    expect(actions()).toEqual(["Retry"]);
    expect(slow).toBeVisible();
    await press("Retry");
    const next = frame("Remote desktop · Build box")!;
    expect(next.src).not.toBe(slow.src);
    fireEvent.load(next);
    act(() => vi.advanceTimersByTime(60_000));
    expect(screen.queryByRole("status")).toBeNull();
    expect(actions()).toEqual([]);
  });

  it("Given a host that reports arrival, When nothing arrives for 10 seconds, Then only Open in browser is offered, and a late arrival restores the same page", async () => {
    let arrive = () => {};
    vi.mocked(port.openApp).mockResolvedValue({
      kind: "page",
      url: "http://a.test/",
      onArrived: (listener) => {
        arrive = listener;
        return () => {};
      },
    });
    await renderPanel();
    const page = frame("Remote desktop · Build box")!;
    fireEvent.load(page);
    act(() => vi.advanceTimersByTime(10_000));
    expect(actions()).toEqual(["Open in browser"]);
    expect(page).not.toBeVisible();
    act(() => arrive());
    expect(actions()).toEqual([]);
    expect(page).toBeVisible();
  });

  it("Given a computer that cannot embed it, Then Open in browser is offered right away", async () => {
    vi.mocked(port.openApp).mockResolvedValue({ kind: "cannot_embed" });
    await renderPanel();
    expect(actions()).toEqual(["Open in browser"]);
  });

  it("Given opening fails, Then the reason is in our own words with Retry", async () => {
    vi.mocked(port.openApp).mockRejectedValueOnce(
      Object.assign(new Error("dial tcp 10.0.0.5:7456"), {
        code: "device_offline",
      }),
    );
    await renderPanel();
    expect(body()).not.toHaveTextContent("10.0.0.5");
    expect(actions()).toEqual(["Retry"]);
    await press("Retry");
    expect(frame("Remote desktop · Build box")).toBeVisible();
  });

  it("When Reload is chosen from the icon's menu, Then a new address is fetched", async () => {
    await renderPanel();
    const before = frame("Remote desktop · Build box")!.src;
    fireEvent.contextMenu(icon()!);
    await act(async () =>
      fireEvent.click(screen.getByRole("menuitem", { name: "Reload" })),
    );
    expect(frame("Remote desktop · Build box")!.src).not.toBe(before);
  });

  it("Given a running app, Then its icon says so to screen readers", async () => {
    await renderPanel();
    expect(icon()).toHaveAccessibleDescription("Running");
    await change({ apps: onBuild({ state: "stopped" }) });
    expect(icon()).not.toHaveAccessibleDescription("Running");
  });
});

describe("what the page is allowed to do", () => {
  it("Given declared permissions, Then exactly those are granted, never to every site", async () => {
    apps = [
      vnc(BUILD, {
        panel: {
          defaultSlot: "rightTop",
          follow: true,
          permissions: ["clipboard-read", "fullscreen", "camera *" as never],
        },
      }),
    ];
    await renderPanel();
    const allow = frame("Remote desktop · Build box")!.getAttribute("allow");
    expect(allow).toBe("clipboard-read; fullscreen");
    expect(allow).not.toContain("*");
  });

  it("Given its address works like a password, Then it is only in the frame's src, and opening outside asks the host again", async () => {
    vi.mocked(port.openApp).mockResolvedValue({
      kind: "page",
      url: "http://5ec12e7.localhost:1/__agentre/open?ticket=t1",
    });
    panels.setSlot("project:1", PROGRAM, "bottomLeft");
    await renderPanel();
    const page = frame("Remote desktop · Build box")!;
    expect(page.src).toContain("5ec12e7");
    page.removeAttribute("src");
    expect(document.documentElement.outerHTML).not.toContain("5ec12e7");
    expect(JSON.stringify({ ...localStorage })).not.toContain("5ec12e7");
    expect(JSON.stringify(panels.getState())).not.toContain("5ec12e7");
  });

  it("Given any app, Then it cannot navigate Agentre away", async () => {
    await renderPanel();
    expect(
      frame("Remote desktop · Build box")!.getAttribute("sandbox"),
    ).not.toContain("top-navigation");
  });
});

describe("messages between Agentre and an app", () => {
  const ORIGIN = "http://build.test";
  const RELEASE = { jsonrpc: "2.0", method: "panel/release-focus" };
  const keyboardMark = () =>
    within(win()).queryByText("Keyboard is in the app");

  /** 换上假的页面窗口，记下发给它的消息。 */
  function pageOf(el: HTMLIFrameElement) {
    const postMessage = vi.fn();
    Object.defineProperty(el, "contentWindow", {
      configurable: true,
      value: { postMessage },
    });
    return {
      received: () => postMessage.mock.calls.map(([m]) => m),
      targets: () => new Set(postMessage.mock.calls.map(([, to]) => to)),
      clear: () => postMessage.mockClear(),
    };
  }
  function say(el: HTMLIFrameElement, data: unknown, origin = ORIGIN) {
    act(() => {
      window.dispatchEvent(
        new MessageEvent("message", { data, origin, source: el.contentWindow }),
      );
    });
  }
  /** 焦点走进内嵌页面：父文档只收到窗口 blur。 */
  function focusInto(el: HTMLIFrameElement) {
    act(() => {
      el.focus();
      window.dispatchEvent(new Event("blur"));
    });
  }
  const conversation = (device: AppPanelDevice, session: string) =>
    page("project:1", device, session);
  const visibility = (visible: boolean) =>
    expect.objectContaining({
      method: "panel/visibility",
      params: { visible },
    });

  it("Given a program app, Then every load tells it theme, language and visibility, only to its own origin and only design tokens", async () => {
    await renderPanel();
    const el = frame("Remote desktop · Build box")!;
    const app = pageOf(el);
    fireEvent.load(el);
    expect(app.received()).toEqual([
      {
        jsonrpc: "2.0",
        method: "ui/notifications/host-context-changed",
        params: {
          theme: "light",
          locale: "en",
          styles: { variables: expect.any(Object) },
          agentreCss: expect.stringContaining("color-scheme:light"),
        },
      },
      visibility(true),
    ]);
    app.clear();
    fireEvent.load(el);
    expect(app.received()).toHaveLength(2);
    expect(app.targets()).toEqual(new Set([ORIGIN]));
  });

  it("When the theme changes, Then the app hears it without reloading", async () => {
    await renderPanel();
    const el = frame("Remote desktop · Build box")!;
    const app = pageOf(el);
    fireEvent.load(el);
    app.clear();
    document.documentElement.classList.add("dark");
    try {
      await waitFor(() =>
        expect(app.received()).toEqual([
          expect.objectContaining({
            params: expect.objectContaining({ theme: "dark" }),
          }),
        ]),
      );
      expect(frame("Remote desktop · Build box")).toBe(el);
    } finally {
      document.documentElement.classList.remove("dark");
    }
  });

  it("When its window closes, its conversation is left, or its device drops, Then it hears it cannot be seen, and hears again when it is back", async () => {
    const view = await renderPanel();
    const el = frame("Remote desktop · Build box")!;
    const app = pageOf(el);
    fireEvent.load(el);
    const heard = () => {
      const got = app.received();
      app.clear();
      return got;
    };
    heard();
    act(() => layout.getState().hide(VNC_WINDOW));
    expect(heard()).toEqual([visibility(false)]);
    act(() => layout.getState().show(VNC_WINDOW));
    expect(heard()).toEqual([visibility(true)]);
    view.rerender(conversation(ON_MAC, "s2"));
    await act(async () => {});
    expect(heard()).toEqual([visibility(false)]);
    view.rerender(conversation(ON_BUILD, "s3"));
    await act(async () => {});
    expect(heard()).toEqual([visibility(true)]);
    await change({ devices: [MAC, { ...BUILD, online: false }] });
    expect(heard()).toEqual([visibility(false)]);
  });

  it("Given a web app, Then it gets the same messages", async () => {
    panels.add("project:1", { app: "web:notes-1" });
    layout.getState().show("app:web:notes-1");
    render(page());
    await act(async () => {});
    const el = frame("Notes")!;
    const notes = pageOf(el);
    fireEvent.load(el);
    act(() => layout.getState().hide("app:web:notes-1"));
    expect(notes.received()).toEqual([
      expect.objectContaining({
        method: "ui/notifications/host-context-changed",
      }),
      visibility(true),
      visibility(false),
    ]);
  });

  it("Given the keyboard is in the app, Then the title bar says so; When the app gives it back, Then the conversation's input has it", async () => {
    await renderPanel();
    const el = frame("Remote desktop · Build box")!;
    pageOf(el);
    expect(keyboardMark()).toBeNull();
    focusInto(el);
    await waitFor(() => expect(keyboardMark()).toBeVisible());
    say(el, RELEASE);
    expect(screen.getByRole("textbox")).toHaveFocus();
    await waitFor(() => expect(keyboardMark()).toBeNull());
  });

  it("Given two apps side by side, When the keyboard goes straight from one page into the other, which fires no event here, Then the mark follows it", async () => {
    panels.add("project:1", { app: "web:notes-1", slot: "rightBottom" });
    await renderPanel();
    act(() => layout.getState().show("app:web:notes-1"));
    focusInto(frame("Remote desktop · Build box")!);
    await waitFor(() => expect(keyboardMark()).toBeVisible());
    vi.spyOn(document, "activeElement", "get").mockReturnValue(frame("Notes"));
    await waitFor(() => expect(keyboardMark()).toBeNull());
    expect(
      within(win("Notes")).getByText("Keyboard is in the app"),
    ).toBeVisible();
    vi.restoreAllMocks();
  });

  it("Given the keyboard is somewhere else, Then an app cannot move it", async () => {
    await renderPanel();
    const el = frame("Remote desktop · Build box")!;
    pageOf(el);
    const elsewhere = strip().getByRole("button", { name: "Add app" });
    act(() => elsewhere.focus());
    say(el, RELEASE);
    expect(elsewhere).toHaveFocus();
  });

  it("Given a message from another origin, or one Agentre does not know, Then nothing happens and nothing is answered", async () => {
    await renderPanel();
    const el = frame("Remote desktop · Build box")!;
    const app = pageOf(el);
    focusInto(el);
    say(el, RELEASE, "http://evil.test");
    for (const method of ["ui/message", "tools/call", "ui/initialize", "x"]) {
      say(el, { jsonrpc: "2.0", id: 1, method, params: { name: "x" } });
    }
    say(el, "panel/release-focus");
    say(el, { type: "agentre:app-session-required" }, "http://evil.test");
    await act(async () => {});
    expect(el).toHaveFocus();
    expect(app.received()).toEqual([]);
    expect(port.openApp).toHaveBeenCalledTimes(1);
  });

  it("Given a web app, Then only declared permissions reach it and it cannot navigate Agentre away", async () => {
    apps = [
      {
        ...NOTES,
        panel: {
          defaultSlot: "rightTop",
          follow: true,
          permissions: ["fullscreen", "camera" as never],
        },
      },
      { ...NOTES, id: "plain", name: "Plain" },
    ];
    panels.add("project:1", { app: "web:notes-1" });
    panels.add("project:1", { app: "web:plain" });
    layout.getState().show("app:web:notes-1");
    render(page());
    await act(async () => {});
    expect(frame("Notes")).toHaveAttribute("allow", "fullscreen");
    expect(frame("Notes")!.outerHTML).not.toContain("top-navigation");
    act(() => layout.getState().show("app:web:plain"));
    expect(frame("Plain")).not.toHaveAttribute("allow");
  });
});

describe("keeping the list fresh", () => {
  it("Given nobody uses app panels, Then the list is not read; many changes at once cause one more read", async () => {
    const view = render(page());
    await act(async () => {});
    expect(port.listApps).not.toHaveBeenCalled();
    view.unmount();

    let finish = () => {};
    port.listApps = vi.fn(
      () => new Promise<AppView[]>((resolve) => (finish = () => resolve(apps))),
    );
    await renderPanel();
    notifyChanged();
    notifyChanged();
    expect(port.listApps).toHaveBeenCalledTimes(1);
    await act(async () => finish());
    expect(port.listApps).toHaveBeenCalledTimes(2);
  });

  it.each([
    "not json",
    '{"project:1":[{"app":3},null,{"app":"program:vnc","slot":"moon"}]}',
  ])(
    "Given a damaged record %s, Then what can be read is kept",
    async (saved) => {
      localStorage.setItem("panels", saved);
      expect(open().getState().entries["project:1"] ?? []).toEqual(
        saved === "not json" ? [] : [{ app: PROGRAM }],
      );
    },
  );
});
