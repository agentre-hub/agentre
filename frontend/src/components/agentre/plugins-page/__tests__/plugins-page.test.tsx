import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

const eventHandlers = vi.hoisted(
  () => new Map<string, Set<(...args: unknown[]) => void>>(),
);

const appMocks = vi.hoisted(() => ({
  ListPlugins: vi.fn(),
  GetPlugin: vi.fn(),
  ListPluginDevices: vi.fn(),
  ListPluginAgents: vi.fn(),
  InspectPluginSource: vi.fn(),
  AddPlugin: vi.fn(),
  InstallFromMarket: vi.fn(),
  UpdatePlugin: vi.fn(),
  UninstallPlugin: vi.fn(),
  PatchPlugin: vi.fn(),
  SetPluginSecrets: vi.fn(),
  StartPluginOAuth: vi.fn(),
  LogoutPluginOAuth: vi.fn(),
  RetryPluginDevice: vi.fn(),
  GetPluginDeviceLog: vi.fn(),
  StartPluginBind: vi.fn(),
  PollPluginBindStatus: vi.fn(),
  UnbindPluginPerson: vi.fn(),
  ListPluginSources: vi.fn(),
  AddPluginSource: vi.fn(),
  RemovePluginSource: vi.fn(),
  GetPluginCatalog: vi.fn(),
  GetPluginCatalogItem: vi.fn(),
  SelectDirectory: vi.fn(),
}));

vi.mock("../../../../../wailsjs/go/app/App", () => appMocks);
vi.mock("../../../../../wailsjs/runtime/runtime", () => ({
  BrowserOpenURL: vi.fn(),
  EventsOn: vi.fn((event: string, cb: (...args: unknown[]) => void) => {
    let set = eventHandlers.get(event);
    if (!set) {
      set = new Set();
      eventHandlers.set(event, set);
    }
    set.add(cb);
    return () => {
      set?.delete(cb);
    };
  }),
  EventsOff: vi.fn(),
}));

import { PluginsPage } from "../plugins-page";

function emitEvent(event: string) {
  for (const cb of eventHandlers.get(event) ?? []) {
    cb();
  }
}

function makePlugin(syncId: string, name: string) {
  return {
    syncId,
    key: syncId.replace(/^plg-/, ""),
    name,
    version: "1.0.0",
    enabled: true,
    source: { type: "index", official: true },
    manifest: { displayName: name },
    config: {},
    placement: { mode: "session" },
    toolModes: {},
    agentSyncIds: [],
    devices: [
      {
        fingerprint: "fp-local",
        name: "This Mac",
        online: true,
        state: "ready",
      },
    ],
  };
}

function LocationProbe() {
  const loc = useLocation();
  return (
    <div data-testid="loc">
      {loc.pathname}
      {loc.search}
    </div>
  );
}

function renderPluginsRoute(initialEntry: string) {
  return render(
    <MemoryRouter initialEntries={[initialEntry]}>
      <LocationProbe />
      <Routes>
        <Route path="/plugins/:pluginSyncId?" element={<PluginsPage />} />
      </Routes>
    </MemoryRouter>,
  );
}

beforeEach(() => {
  eventHandlers.clear();
  for (const fn of Object.values(appMocks)) fn.mockReset();
  appMocks.ListPlugins.mockResolvedValue([makePlugin("plg-linear", "Linear")]);
  appMocks.ListPluginDevices.mockResolvedValue([
    {
      fingerprint: "fp-local",
      name: "This Mac",
      online: true,
      isCurrent: true,
    },
  ]);
  appMocks.ListPluginAgents.mockResolvedValue([]);
  appMocks.ListPluginSources.mockResolvedValue([]);
  appMocks.GetPluginCatalog.mockResolvedValue({ items: [] });
});

describe("PluginsPage", () => {
  it("Given a deep link /plugins/plg-linear, When mounted, Then it selects that plugin directly", async () => {
    renderPluginsRoute("/plugins/plg-linear");

    expect(
      await screen.findByRole("heading", { name: "Linear" }),
    ).toBeInTheDocument();
    expect(screen.getByTestId("loc")).toHaveTextContent("/plugins/plg-linear");
  });

  it("Given a deep link to a missing plugin, When listPlugins finishes without it, Then it redirects to /plugins and shows a dismissible notice", async () => {
    const user = userEvent.setup();
    renderPluginsRoute("/plugins/plg-removed");

    await waitFor(() => {
      expect(screen.getByTestId("loc")).toHaveTextContent("/plugins");
    });
    const alert = await screen.findByRole("alert");
    expect(alert).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /Dismiss|知道了/ }));
    await waitFor(() => {
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    });
  });

  it("Given rapid plugins:changed events while a refresh is in flight, Then refreshes coalesce to at most one queued reload", async () => {
    let resolveSecond!: (v: unknown[]) => void;
    appMocks.ListPlugins.mockResolvedValueOnce([
      makePlugin("plg-linear", "Linear"),
    ])
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveSecond = resolve;
          }),
      )
      .mockResolvedValue([
        makePlugin("plg-linear", "Linear"),
        makePlugin("plg-github", "GitHub"),
      ]);

    renderPluginsRoute("/plugins");
    await screen.findByText("Linear");
    expect(appMocks.ListPlugins).toHaveBeenCalledTimes(1);

    // 触发第一次后台刷新（挂起），在途期间再连续发 4 次 plugins:changed
    act(() => {
      emitEvent("plugins:changed");
      emitEvent("plugins:changed");
      emitEvent("plugins:changed");
      emitEvent("plugins:changed");
      emitEvent("plugins:changed");
    });

    await waitFor(() => {
      expect(appMocks.ListPlugins).toHaveBeenCalledTimes(2);
    });

    // 放行在途刷新后，最多再补拉 1 次（总计 3 次，而非 6 次）
    await act(async () => {
      resolveSecond([makePlugin("plg-linear", "Linear")]);
      await Promise.resolve();
    });

    expect(await screen.findByText("GitHub")).toBeInTheDocument();
    expect(appMocks.ListPlugins).toHaveBeenCalledTimes(3);
  });

  it("Given a stale listPlugins response finishes after a newer response containing the deep-linked plugin, Then the stale response does not trigger a false not-found redirect", async () => {
    let resolveFirst!: (v: unknown[]) => void;
    appMocks.ListPlugins.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveFirst = resolve;
        }),
    ).mockResolvedValueOnce([makePlugin("plg-new", "New Plugin")]);

    renderPluginsRoute("/plugins/plg-new");
    await waitFor(() => {
      expect(appMocks.ListPlugins).toHaveBeenCalledTimes(1);
    });

    // 第一次请求尚未返回，先手动注入一次刷新并让最新响应先到
    act(() => {
      emitEvent("plugins:changed");
    });

    await act(async () => {
      resolveFirst([]);
      await Promise.resolve();
    });

    // 稍后排队刷新把新插件带回来
    expect(
      await screen.findByRole("heading", { name: "New Plugin" }),
    ).toBeInTheDocument();
    expect(screen.getByTestId("loc")).toHaveTextContent("/plugins/plg-new");
  });

  it("Given /plugins?view=market&item=official:github, When mounted, Then MarketView opens that item detail", async () => {
    appMocks.GetPluginCatalog.mockResolvedValue({
      items: [
        {
          id: "official:github",
          kind: "plugin",
          key: "github",
          name: "GitHub MCP",
          version: "1.2.0",
          description: "Manage repos and PRs",
          categories: ["dev"],
          sourceSyncId: "official",
          sourceName: "Official",
          official: true,
          permissions: ["network"],
          sourceSpec: { type: "index", official: true },
        },
      ],
    });

    renderPluginsRoute("/plugins?view=market&item=official%3Agithub");

    expect(
      await screen.findByRole("heading", { name: "GitHub MCP" }),
    ).toBeInTheDocument();
    expect(screen.getByText("Manage repos and PRs")).toBeInTheDocument();
  });

  it("Given a plugin with a starting device (stopped + plugin_starting), When rendered, Then PluginsView displays the connecting status", async () => {
    appMocks.ListPlugins.mockResolvedValue([
      {
        ...makePlugin("plg-boot", "Booting Plugin"),
        devices: [
          {
            fingerprint: "fp-local",
            name: "This Mac",
            online: true,
            state: "stopped",
            reason: "starting",
            reasonCode: "plugin_starting",
          },
        ],
      },
    ]);

    renderPluginsRoute("/plugins/plg-boot");

    expect(
      await screen.findByRole("heading", { name: "Booting Plugin" }),
    ).toBeInTheDocument();
    expect(await screen.findAllByText(/Connecting|正在连接/)).not.toHaveLength(
      0,
    );
  });
});
