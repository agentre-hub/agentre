import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { AppView } from "../apps/types";
import type { PluginsPort } from "../plugins/types";
import { installJobs } from "./install-jobs";
import { MarketSourcesDialog } from "./market-sources-dialog";
import { MarketView } from "./market-view";
import {
  createMockPluginsPort,
  sampleCatalogItems,
  sampleDevices,
  sampleSources,
} from "../plugins/__testing__/fixtures";

beforeEach(() => {
  for (const job of installJobs.getSnapshot()) installJobs.dismiss(job.id);
});

describe("MarketView", () => {
  it("Given loading catalog, Then skeleton cards render", () => {
    const port = createMockPluginsPort({
      getCatalog: vi.fn(() => new Promise<never>(() => {})),
    });
    render(<MarketView port={port} />);

    expect(
      document.querySelectorAll('[aria-busy="true"]').length,
    ).toBeGreaterThan(0);
  });

  it("Given catalog fetch fails with empty items, When Retry is clicked, Then catalog reloads", async () => {
    const getCatalog = vi
      .fn()
      .mockResolvedValueOnce({
        items: [],
        error: "fetch failed: ECONNRESET",
        errorCode: "catalog_fetch_failed",
      })
      .mockResolvedValueOnce({
        items: sampleCatalogItems,
        stale: false,
      });
    const port = createMockPluginsPort({ getCatalog });
    render(<MarketView port={port} />);

    const retryBtn = await screen.findByRole("button", { name: /Retry/i });
    await userEvent.click(retryBtn);

    expect(await screen.findByText("Postgres Query")).toBeInTheDocument();
  });

  it("Given stale cache result, Then stale notice shows with Refresh button and unreviewed marker shows on non-official items", async () => {
    const port = createMockPluginsPort({
      getCatalog: vi.fn(async () => ({
        items: sampleCatalogItems,
        stale: true,
        fetchedAt: 1700000000000,
      })),
    });
    render(<MarketView port={port} />);

    const statusNotice = await screen.findByRole("status");
    expect(statusNotice).toHaveTextContent(/cached/i);
    expect(screen.getByText(/Unreviewed/i)).toBeInTheDocument();
    expect(screen.getByText(/Update available/i)).toBeInTheDocument();

    await userEvent.click(
      within(statusNotice).getByRole("button", { name: /^Refresh$/i }),
    );
    expect(port.getCatalog).toHaveBeenCalledWith({ refresh: true });
  });

  it("Given the host asks for apps first, Then the list opens on the Apps tab and shows no plugins", async () => {
    render(<MarketView port={createMockPluginsPort()} initialKind="app" />);

    const appItem = sampleCatalogItems.find((item) => item.kind === "app")!;
    const pluginItem = sampleCatalogItems.find(
      (item) => item.kind === "plugin",
    )!;
    expect(await screen.findByText(appItem.name)).toBeInTheDocument();
    expect(screen.queryByText(pluginItem.name)).not.toBeInTheDocument();
  });

  it("Given type, category, source filters and search, Then cards filter accurately", async () => {
    const port = createMockPluginsPort();
    render(<MarketView port={port} />);

    await screen.findByText("Status Board");

    // Filter by kind: Apps
    await userEvent.click(screen.getByRole("tab", { name: /^Apps$/i }));
    expect(screen.getByText("Status Board")).toBeInTheDocument();
    expect(screen.queryByText("Postgres Query")).not.toBeInTheDocument();

    // Switch back to All and search
    await userEvent.click(screen.getByRole("tab", { name: /^All$/i }));
    const search = screen.getByRole("searchbox", { name: /Search market/i });
    await userEvent.type(search, "Postgres");
    expect(screen.getByText("Postgres Query")).toBeInTheDocument();
    expect(screen.queryByText("Status Board")).not.toBeInTheDocument();
  });

  it("Given an app in market detail, When installing, Then confirm dialog shows usesAgents & subprocess warnings and lets user pick an online device (offline disabled)", async () => {
    const port = createMockPluginsPort();
    const onOpenApp = vi.fn();
    render(<MarketView port={port} onOpenApp={onOpenApp} />);

    await userEvent.click(await screen.findByText("Status Board"));
    expect(screen.getByText(/node server\.mjs/)).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /^Install$/i }));
    expect(await screen.findByText(/without a sandbox/i)).toBeInTheDocument();
    expect(screen.getByText(/use your agents/i)).toBeInTheDocument();

    // Confirm install inside dialog
    const installButtons = screen.getAllByRole("button", {
      name: /^Install$/i,
    });
    await userEvent.click(installButtons[installButtons.length - 1]);

    await waitFor(() => {
      expect(port.installFromMarket).toHaveBeenCalledWith({
        item: expect.objectContaining({ id: "cat-status-app" }),
        deviceFingerprint: "dev-mac",
      });
    });
    // 装好停在弹窗里，点「Open」才走。
    expect(onOpenApp).not.toHaveBeenCalled();
    const dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Open" }));
    expect(onOpenApp).toHaveBeenCalledWith("app-status-board");
  });

  describe("installing apps", () => {
    const appOn = (over: Partial<AppView>): AppView => ({
      id: "dev-build::status-board",
      name: "Status Board",
      kind: "program",
      state: "running",
      version: "1.0.0",
      deviceFingerprint: "dev-build",
      deviceName: "build-server",
      deviceOnline: true,
      source: { type: "market", managed: true },
      ...over,
    });
    const openItem = async (port: PluginsPort, onOpenApp = vi.fn()) => {
      render(<MarketView port={port} onOpenApp={onOpenApp} />);
      await userEvent.click(await screen.findByText("Status Board"));
      return onOpenApp;
    };

    it("Given an install is running, When the dialog is closed, Then the page keeps showing progress and the install goes on", async () => {
      let finish: (v: { appId: string }) => void = () => {};
      let installed: AppView[] = [];
      const port = createMockPluginsPort({
        installFromMarket: vi.fn(
          () => new Promise<{ appId: string }>((r) => (finish = r)),
        ),
        listInstalledApps: vi.fn(async () => installed),
      });
      await openItem(port);
      await userEvent.click(
        await screen.findByRole("button", { name: "Install" }),
      );
      const dialog = await screen.findByRole("dialog");
      await userEvent.click(
        within(dialog).getByRole("button", { name: "Install" }),
      );
      expect(within(dialog).getByText("Downloading")).toBeInTheDocument();
      await userEvent.click(
        within(dialog).getAllByRole("button", { name: "Close" })[0],
      );

      await waitFor(() =>
        expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
      );
      expect(
        screen.getByRole("button", { name: "Installing" }),
      ).toBeInTheDocument();
      expect(screen.getByText("Installing on MacBook Pro")).toBeInTheDocument();

      installed = [
        appOn({
          id: "status-board",
          deviceFingerprint: "dev-mac",
          deviceName: "MacBook Pro",
        }),
      ];
      finish({ appId: "status-board" });
      expect(
        await screen.findByRole("button", { name: "Open" }),
      ).toBeInTheDocument();
      expect(
        screen.queryByRole("button", { name: "Install" }),
      ).not.toBeInTheDocument();
    });

    it("Given the app is installed on one device, Then it offers Open, names the device, and installs elsewhere", async () => {
      const port = createMockPluginsPort({
        listInstalledApps: vi.fn(async () => [appOn({})]),
      });
      const onOpenApp = await openItem(port);
      await userEvent.click(
        await screen.findByRole("button", { name: "Open" }),
      );
      expect(onOpenApp).toHaveBeenCalledWith("dev-build::status-board");
      expect(screen.getByText("build-server")).toBeInTheDocument();

      await userEvent.click(
        screen.getByRole("button", { name: "Install on another device" }),
      );
      const dialog = await screen.findByRole("dialog");
      expect(within(dialog).getByRole("combobox")).toHaveTextContent(
        "MacBook Pro",
      );
    });

    it("Given an older version, Then Update installs onto that same device without asking again", async () => {
      const port = createMockPluginsPort({
        installFromMarket: vi.fn(() => new Promise<never>(() => {})),
        listInstalledApps: vi.fn(async () => [appOn({ version: "0.9.0" })]),
      });
      await openItem(port);
      await userEvent.click(
        await screen.findByRole("button", { name: "Update" }),
      );
      expect(port.installFromMarket).toHaveBeenCalledWith({
        item: expect.objectContaining({ key: "status-board" }),
        deviceFingerprint: "dev-build",
      });
      expect(screen.getByText("Updating on build-server")).toBeInTheDocument();
    });

    it("Given a same-named app registered from a local directory, Then the market still offers Install", async () => {
      const port = createMockPluginsPort({
        listInstalledApps: vi.fn(async () => [
          appOn({ source: { type: "directory", managed: false } }),
        ]),
      });
      await openItem(port);
      expect(
        await screen.findByRole("button", { name: "Install" }),
      ).toBeInTheDocument();
    });

    it("Given it is not known yet what is installed, Then no Install button shows", async () => {
      const port = createMockPluginsPort({
        listInstalledApps: vi.fn(() => new Promise<never>(() => {})),
      });
      await openItem(port);
      expect(
        screen.queryByRole("button", { name: "Install" }),
      ).not.toBeInTheDocument();
    });

    it("Given a plugin install fails, Then the dialog returns to the confirmation with the reason", async () => {
      const port = createMockPluginsPort({
        installFromMarket: vi.fn(async () => {
          throw Object.assign(new Error("boom"), { code: "download_failed" });
        }),
      });
      render(<MarketView port={port} />);
      await userEvent.click(await screen.findByText("Postgres Query"));
      await userEvent.click(screen.getByRole("button", { name: "Install" }));
      const dialog = await screen.findByRole("dialog");
      await userEvent.click(
        within(dialog).getByRole("button", { name: "Install" }),
      );
      expect(await within(dialog).findByRole("alert")).toBeInTheDocument();
      expect(
        within(dialog).getByRole("button", { name: "Install" }),
      ).toBeEnabled();
    });
  });

  it("Given an app install with all devices offline, Then Install button is disabled and explains an online device is needed", async () => {
    const port = createMockPluginsPort({
      listDevices: vi.fn(async () =>
        sampleDevices.map((d) => ({ ...d, online: false })),
      ),
    });
    render(<MarketView port={port} />);

    await userEvent.click(await screen.findByText("Status Board"));
    await userEvent.click(screen.getByRole("button", { name: /^Install$/i }));

    expect(
      await screen.findByText(/No online device is available/i),
    ).toBeInTheDocument();
    const installButtons = screen.getAllByRole("button", {
      name: /^Install$/i,
    });
    expect(installButtons[installButtons.length - 1]).toBeDisabled();
  });

  it("Given refreshKey increments after background catalog refresh, Then MarketView reloads silently without blanking into skeleton", async () => {
    const updatedItems = sampleCatalogItems.map((item) =>
      item.id === "cat-postgres" ? { ...item, version: "2.0.0" } : item,
    );
    const getCatalog = vi
      .fn()
      .mockResolvedValueOnce({ items: sampleCatalogItems, fetchedAt: 1000 })
      .mockResolvedValueOnce({ items: updatedItems, fetchedAt: 2000 });
    const port = createMockPluginsPort({ getCatalog });

    const { rerender } = render(<MarketView port={port} refreshKey={0} />);
    expect(await screen.findByText("Postgres Query")).toBeInTheDocument();
    expect(getCatalog).toHaveBeenCalledTimes(1);

    rerender(<MarketView port={port} refreshKey={1} />);
    await waitFor(() => {
      expect(getCatalog).toHaveBeenCalledTimes(2);
    });
    expect(getCatalog).toHaveBeenLastCalledWith({ refresh: false });
    expect(screen.getByText("Postgres Query")).toBeInTheDocument();
  });
});

describe("MarketSourcesDialog", () => {
  it("Given official and custom sources, Then official source cannot be removed, custom source can be removed and new source can be added", async () => {
    const port = createMockPluginsPort();
    render(
      <MarketSourcesDialog
        open
        onOpenChange={vi.fn()}
        sources={sampleSources}
        port={port}
        onChanged={vi.fn()}
      />,
    );

    expect(screen.getByText("Agentre Official")).toBeInTheDocument();
    expect(screen.getByText("Example Labs")).toBeInTheDocument();

    // Only one Remove button (for custom source; official has none)
    const removeButtons = screen.getAllByRole("button", { name: /Remove/i });
    expect(removeButtons).toHaveLength(1);
    await userEvent.click(removeButtons[0]);
    await waitFor(() => {
      expect(port.removeSource).toHaveBeenCalledWith("src-team");
    });

    // Add a custom HTTPS JSON source
    await userEvent.type(
      screen.getByLabelText(/Source URL/i),
      "https://team.example.com/index.json",
    );
    await userEvent.click(screen.getByRole("button", { name: /Add source/i }));
    await waitFor(() => {
      expect(port.addSource).toHaveBeenCalledWith({
        name: undefined,
        url: "https://team.example.com/index.json",
        ref: undefined,
      });
    });
  });
});
