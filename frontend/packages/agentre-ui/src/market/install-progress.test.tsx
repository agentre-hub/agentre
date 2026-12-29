import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const toasts = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));
vi.mock("sonner", () => ({ toast: toasts }));

import { createMockAppsPort } from "../apps/__testing__/fixtures";
import { AppsView } from "../apps/apps-view";
import type { AppView } from "../apps/types";
import {
  createMockPluginsPort,
  sampleCatalogItems,
} from "../plugins/__testing__/fixtures";
import { installJobs, type InstallJob } from "./install-jobs";
import { InstallNotices, InstallProgress } from "./install-progress";
import { MarketView } from "./market-view";

const item = sampleCatalogItems.find((entry) => entry.kind === "app")!;
const now = Date.now();
const job = (over: Partial<InstallJob>): InstallJob => ({
  id: "j",
  item,
  deviceFingerprint: "dev-mac",
  deviceName: "MacBook Pro",
  updating: false,
  phase: "downloading",
  startedAt: now,
  phaseStartedAt: now,
  ...over,
});

beforeEach(() => {
  for (const entry of installJobs.getSnapshot()) installJobs.dismiss(entry.id);
  toasts.success.mockReset();
  toasts.error.mockReset();
});
afterEach(() => vi.useRealTimers());

describe("InstallProgress", () => {
  it("shows both steps and how long the current one has taken", () => {
    render(<InstallProgress job={job({ phaseStartedAt: now - 42_000 })} />);
    expect(screen.getByRole("status")).toHaveTextContent(/Downloading/);
    expect(screen.getByText(/^0:4[23]$/)).toBeInTheDocument();
    expect(screen.getByText("Start")).toBeInTheDocument();
  });

  it("says the device is online only when it answered recently", () => {
    const slow = { startedAt: now - 200_000, phaseStartedAt: now - 200_000 };
    const { rerender } = render(
      <InstallProgress job={job({ ...slow, deviceSeenAt: now })} />,
    );
    expect(screen.getByText(/MacBook Pro is still online/)).toBeInTheDocument();
    rerender(
      <InstallProgress job={job({ ...slow, deviceSeenAt: now - 60_000 })} />,
    );
    expect(screen.queryByText(/still online/)).not.toBeInTheDocument();
    expect(screen.getByText(/Taking longer than usual/)).toBeInTheDocument();
  });

  it("explains the wait when the device drops off", () => {
    render(<InstallProgress job={job({ phase: "offline" })} />);
    expect(screen.getByRole("status")).toHaveTextContent(
      "MacBook Pro is offline",
    );
  });

  it("shows a plugin as a single step", () => {
    render(
      <InstallProgress
        job={job({ item: { ...item, kind: "plugin" }, deviceName: undefined })}
      />,
    );
    expect(screen.getByText("Installing")).toBeInTheDocument();
    expect(screen.queryByText("Start")).not.toBeInTheDocument();
  });
});

describe("InstallNotices", () => {
  const start = (install: () => Promise<{ appId?: string }>) =>
    installJobs.start({
      item,
      deviceFingerprint: "dev-mac",
      deviceName: "MacBook Pro",
      port: createMockPluginsPort({ installFromMarket: vi.fn(install) }),
    });

  it("Given nobody is watching, When an install finishes, Then a notice names the device and opens the app", async () => {
    const onOpen = vi.fn();
    render(<InstallNotices onOpen={onOpen} />);
    await act(async () => void start(async () => ({ appId: "a1" })));
    expect(toasts.success).toHaveBeenCalledWith(
      "Status Board is installed on MacBook Pro",
      expect.anything(),
    );
    toasts.success.mock.calls[0][1].action.onClick();
    expect(onOpen).toHaveBeenCalledWith({ appId: "a1" });
    expect(installJobs.getSnapshot()).toHaveLength(0);
  });

  it("Given the dialog is showing it, Then no notice is raised", async () => {
    render(<InstallNotices onOpen={vi.fn()} />);
    let finish: (v: { appId: string }) => void = () => {};
    const { id } = start(() => new Promise((r) => (finish = r)));
    const unwatch = installJobs.watch(id);
    await act(async () => finish({ appId: "a1" }));
    expect(toasts.success).not.toHaveBeenCalled();
    unwatch();
  });

  it("Given it fails, Then the notice says so and the failure stays available", async () => {
    render(<InstallNotices onOpen={vi.fn()} />);
    await act(
      async () =>
        void start(async () => {
          throw new Error("boom");
        }),
    );
    expect(toasts.error).toHaveBeenCalledWith("Couldn't install Status Board");
    expect(installJobs.getSnapshot()[0].phase).toBe("failed");
  });
});

describe("AppsView while installing", () => {
  it("Given an app is being installed, Then it holds a card until the device lists the app", async () => {
    let finish: (v: { appId: string }) => void = () => {};
    let apps: AppView[] = [];
    installJobs.start({
      item,
      deviceFingerprint: "dev-mac",
      deviceName: "MacBook Pro",
      port: createMockPluginsPort({
        installFromMarket: vi.fn(
          () => new Promise<{ appId: string }>((r) => (finish = r)),
        ),
      }),
    });
    const card = () =>
      document.querySelector('[data-slot="installing-app-card"]');
    render(
      <AppsView
        port={createMockAppsPort({ listApps: vi.fn(async () => apps) })}
        selected={null}
        onSelect={vi.fn()}
      />,
    );
    expect(await screen.findByText("Downloading")).toBeInTheDocument();
    expect(card()).toHaveTextContent("Status Board");

    apps = [
      {
        id: item.key,
        name: item.name,
        kind: "program",
        state: "running",
        deviceFingerprint: "dev-mac",
        deviceName: "MacBook Pro",
        deviceOnline: true,
        source: { type: "market", managed: true },
      },
    ];
    await act(async () => finish({ appId: item.key }));
    expect(
      await screen.findByRole("button", { name: "Open" }),
    ).toBeInTheDocument();
    expect(card()).toBeNull();
  });

  it("Given an install failed, Then its card can be retried or closed", async () => {
    installJobs.start({
      item,
      deviceFingerprint: "dev-mac",
      port: createMockPluginsPort({
        installFromMarket: vi.fn(async () => {
          throw new Error("boom");
        }),
      }),
    });
    render(
      <AppsView
        port={createMockAppsPort({ listApps: vi.fn(async () => []) })}
        selected={null}
        onSelect={vi.fn()}
      />,
    );
    expect(
      await screen.findByRole("button", { name: "Retry" }),
    ).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Close" }));
    expect(installJobs.getSnapshot()).toHaveLength(0);
  });
});

describe("MarketView while the device is starting the app", () => {
  it("Given the app is already listed by the device, Then that device is not called installed until the install finishes", async () => {
    const onMac: AppView = {
      id: item.key,
      name: item.name,
      version: item.version,
      kind: "program",
      state: "starting",
      deviceFingerprint: "dev-mac",
      deviceName: "MacBook Pro",
      deviceOnline: true,
      source: { type: "market", managed: true },
    };
    let finish: (v: { appId: string }) => void = () => {};
    const port = createMockPluginsPort({
      installFromMarket: vi.fn(
        () => new Promise<{ appId: string }>((r) => (finish = r)),
      ),
      listInstalledApps: vi.fn(async () => [onMac]),
    });
    installJobs.start({
      item,
      deviceFingerprint: "dev-mac",
      deviceName: "MacBook Pro",
      port,
    });
    render(
      <MarketView
        port={port}
        selectedItemId={item.id}
        onSelectItem={vi.fn()}
      />,
    );
    expect(
      await screen.findByText("Installing on MacBook Pro"),
    ).toBeInTheDocument();
    await act(async () => {});
    expect(screen.queryByText("Installed on")).not.toBeInTheDocument();

    await act(async () => finish({ appId: item.key }));
    expect(await screen.findByText("Installed on")).toBeInTheDocument();
  });
});
