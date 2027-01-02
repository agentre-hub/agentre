import * as React from "react";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { AppFrame } from "../app-panels/app-frame";
import { useContentVisible } from "../tool-window/keep-alive/frame-slots";
import { TouchProvider } from "../ui/touch";
import { AppsView } from "./apps-view";
import { isShareExpired, type AppView } from "./types";
import {
  createMockAppsPort,
  sampleDirectoryApp,
  sampleFailedApp,
  sampleOfflineApp,
  sampleRunningProgramApp,
  sampleStartingApp,
  sampleWebApp,
} from "./__testing__/fixtures";

describe("AppsView", () => {
  it("Given initial loading, Then skeleton placeholders are shown", () => {
    const port = createMockAppsPort({
      listApps: vi.fn(() => new Promise<never>(() => {})),
    });
    render(<AppsView port={port} selected={null} onSelect={vi.fn()} />);

    expect(
      document.querySelectorAll('[aria-busy="true"]').length,
    ).toBeGreaterThan(0);
  });

  it("Given listApps fails on initial load, When user clicks Retry, Then it recovers and renders apps", async () => {
    const listApps = vi
      .fn()
      .mockRejectedValueOnce(new Error("dial tcp: connection refused"))
      .mockResolvedValueOnce([sampleRunningProgramApp]);
    const port = createMockAppsPort({ listApps });

    render(<AppsView port={port} selected={null} onSelect={vi.fn()} />);

    const alert = await screen.findByRole("alert");
    // 原文收在默认折叠的详情里。
    expect(screen.getByText(/dial tcp/).closest("details")).not.toHaveAttribute(
      "open",
    );
    await userEvent.click(
      within(alert).getByRole("button", { name: /Retry/i }),
    );

    expect(await screen.findByText("Status Board")).toBeInTheDocument();
  });

  it("Given no apps exist, Then empty state shows market, local directory, and agent build actions", async () => {
    const port = createMockAppsPort({
      listApps: vi.fn(async () => []),
    });

    render(<AppsView port={port} selected={null} onSelect={vi.fn()} />);

    await userEvent.click(
      await screen.findByRole("button", { name: /Install from market/i }),
    );
    expect(port.openMarket).toHaveBeenCalledTimes(1);

    await userEvent.click(
      screen.getByRole("button", { name: /Let an agent build one/i }),
    );
    expect(port.createWithAgent).toHaveBeenCalledTimes(1);

    expect(
      screen.getByRole("button", { name: /Register local directory/i }),
    ).toBeInTheDocument();
  });

  it("Given console host omits registerDirectoryApp, Then local directory entry is hidden in Add menu and empty state", async () => {
    const port = createMockAppsPort({
      listApps: vi.fn(async () => []),
      registerDirectoryApp: undefined,
    });

    render(<AppsView port={port} selected={null} onSelect={vi.fn()} />);

    await screen.findByRole("button", { name: /Install from market/i });
    expect(
      screen.queryByRole("button", { name: /Register local directory/i }),
    ).not.toBeInTheDocument();
    expect(screen.queryByText(/local directory/i)).not.toBeInTheDocument();
    expect(
      screen.getByText(
        /Install tools from the market, or let an agent build one\./i,
      ),
    ).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /^Add$/i }));
    expect(
      await screen.findByRole("menuitem", { name: /Install from market/i }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("menuitem", { name: /Register local directory/i }),
    ).not.toBeInTheDocument();
  });

  it("Given a market app with repository URL, Then Settings Origin shows Market and repository link", async () => {
    const marketWithUrl: AppView = {
      ...sampleRunningProgramApp,
      id: "app-market-url",
      name: "Status Panel",
      source: {
        type: "market",
        managed: true,
        url: "https://github.com/agentre-hub/extensions",
      },
    };
    const port = createMockAppsPort({
      listApps: vi.fn(async () => [marketWithUrl]),
    });

    render(
      <AppsView port={port} selected="app-market-url" onSelect={vi.fn()} />,
    );

    await userEvent.click(
      await screen.findByRole("tab", { name: /Settings/i }),
    );

    expect(screen.getByText(/Market/i)).toBeInTheDocument();
    const link = screen.getByRole("link", {
      name: "https://github.com/agentre-hub/extensions",
    });
    expect(link).toHaveAttribute(
      "href",
      "https://github.com/agentre-hub/extensions",
    );
    await userEvent.click(link);
    expect(port.openExternalUrl).toHaveBeenCalledWith(
      "https://github.com/agentre-hub/extensions",
    );
  });

  it("Given an app that cannot be shared but still carries an old share, Then neither the list nor the detail page offers or shows sharing", async () => {
    for (const base of [sampleRunningProgramApp, sampleWebApp]) {
      const port = createMockAppsPort({
        listApps: vi.fn(async () => [{ ...base, shareable: false }]),
      });
      const { unmount } = render(
        <AppsView port={port} selected={null} onSelect={vi.fn()} />,
      );
      expect(await screen.findByText(base.name)).toBeInTheDocument();
      expect(screen.queryByText(/Shared/i)).not.toBeInTheDocument();
      unmount();

      const detail = render(
        <AppsView port={port} selected={base.id} onSelect={vi.fn()} />,
      );
      expect((await screen.findAllByText(base.name)).length).toBeGreaterThan(0);
      expect(
        screen.queryByRole("button", { name: /share/i }),
      ).not.toBeInTheDocument();
      detail.unmount();
    }
  });

  it("Given an app whose manifest allows sharing, Then the detail page keeps the share button", async () => {
    const port = createMockAppsPort({
      listApps: vi.fn(async () => [
        { ...sampleRunningProgramApp, shareable: true },
      ]),
    });
    render(<AppsView port={port} selected="app-status" onSelect={vi.fn()} />);
    expect(
      await screen.findByRole("button", { name: /^Shared$/i }),
    ).toBeInTheDocument();
  });

  it("Given apps in all states, Then list shows name, description, device, status, shared badge, and the single most useful action per state; offline apps cannot be operated", async () => {
    const failedWithoutMissingConfig: AppView = {
      ...sampleFailedApp,
      id: "app-crash-no-missing",
      name: "Crashed Worker",
      missingConfig: [],
    };
    const port = createMockAppsPort({
      listApps: vi.fn(async () => [
        sampleRunningProgramApp,
        sampleDirectoryApp,
        sampleFailedApp,
        failedWithoutMissingConfig,
        sampleStartingApp,
        sampleOfflineApp,
        sampleWebApp,
      ]),
    });
    const onSelect = vi.fn();

    render(<AppsView port={port} selected={null} onSelect={onSelect} />);

    await screen.findByText("Status Board");

    // Running program app -> Open
    const runningCard = screen
      .getByText("Status Board")
      .closest('[data-slot="app-card"]') as HTMLElement;
    expect(within(runningCard).getByText("MacBook Pro")).toBeInTheDocument();
    expect(within(runningCard).getByText(/Shared/i)).toBeInTheDocument();
    await userEvent.click(
      within(runningCard).getByRole("button", { name: /^Open$/i }),
    );
    expect(onSelect).toHaveBeenCalledWith("app-status");

    // Stopped app -> Start
    const stoppedCard = screen
      .getByText("Local Notes")
      .closest('[data-slot="app-card"]') as HTMLElement;
    await userEvent.click(
      within(stoppedCard).getByRole("button", { name: /^Start$/i }),
    );
    expect(port.controlApp).toHaveBeenCalledWith("app-notes", "start");

    // Failed crash-loop app with missingConfig -> Configure + crash loop label
    const failedCard = screen
      .getByText("Broken Cron")
      .closest('[data-slot="app-card"]') as HTMLElement;
    expect(
      within(failedCard).getByText(/Restart stopped/i),
    ).toBeInTheDocument();
    await userEvent.click(
      within(failedCard).getByRole("button", { name: /^Configure$/i }),
    );
    expect(onSelect).toHaveBeenCalledWith("app-crash");

    // Failed crash-loop app without missingConfig -> Restart
    const failedRestartCard = screen
      .getByText("Crashed Worker")
      .closest('[data-slot="app-card"]') as HTMLElement;
    await userEvent.click(
      within(failedRestartCard).getByRole("button", { name: /^Restart$/i }),
    );
    expect(port.controlApp).toHaveBeenCalledWith(
      "app-crash-no-missing",
      "restart",
    );

    // Starting app -> disabled Starting button
    const startingCard = screen
      .getByText("Booting Dashboard")
      .closest('[data-slot="app-card"]') as HTMLElement;
    expect(
      within(startingCard).getByRole("button", { name: /^Starting\.\.\.$/i }),
    ).toBeDisabled();

    // Offline app -> listed, shows Offline, no active operation button
    const offlineCard = screen
      .getByText("Office Printer Queue")
      .closest('[data-slot="app-card"]') as HTMLElement;
    expect(within(offlineCard).getByText("Office iMac")).toBeInTheDocument();
    expect(within(offlineCard).getByText(/Offline/i)).toBeInTheDocument();
    expect(
      within(offlineCard).queryByRole("button", {
        name: /^(Open|Start|Restart)$/i,
      }),
    ).not.toBeInTheDocument();

    // Search filters list
    const search = screen.getByRole("searchbox", { name: /Search apps/i });
    await userEvent.type(search, "Cache");
    expect(screen.getByText("Cache Cost Calculator")).toBeInTheDocument();
    expect(screen.queryByText("Status Board")).not.toBeInTheDocument();
  });

  it("Given a running program app selected, Then View tab delegates to host renderApp, Settings shows autostart, config, secrets (no raw keys/values), agent access & started sessions, and Output loads recent logs", async () => {
    const port = createMockAppsPort();
    const renderApp = vi.fn((app: AppView) => (
      <div data-testid="host-app-frame">Embedded {app.name}</div>
    ));

    render(
      <AppsView
        port={port}
        selected="app-status"
        onSelect={vi.fn()}
        renderApp={renderApp}
      />,
    );

    expect(await screen.findByTestId("host-app-frame")).toHaveTextContent(
      "Embedded Status Board",
    );
    expect(renderApp).toHaveBeenCalled();

    // Market-managed app hides "Let an agent edit"
    await userEvent.click(
      screen.getByRole("button", { name: /More actions/i }),
    );
    expect(
      screen.queryByRole("menuitem", { name: /Let an agent edit/i }),
    ).not.toBeInTheDocument();
    await userEvent.keyboard("{Escape}");

    // Switch to Settings tab
    await userEvent.click(screen.getByRole("tab", { name: /Settings/i }));

    // Autostart toggle
    const autostartSwitch = screen.getByRole("switch", {
      name: /Start automatically/i,
    });
    expect(autostartSwitch).toBeChecked();
    await userEvent.click(autostartSwitch);
    expect(port.updateApp).toHaveBeenCalledWith("app-status", {
      autostart: false,
    });

    // Config & secret fields show manifest title, never raw env keys or secret values
    expect(screen.getByLabelText("Check Interval (seconds)")).toHaveValue(30);
    expect(screen.getByText("Webhook Secret")).toBeInTheDocument();
    expect(screen.queryByText("WEBHOOK_SECRET")).not.toBeInTheDocument();
    expect(screen.queryByText("CHECK_INTERVAL")).not.toBeInTheDocument();
    expect(
      screen.getByText(/Network access, Run local programs/i),
    ).toBeInTheDocument();

    // Agent access section & sessions started by app
    expect(
      await screen.findByText("Investigate API latency spike"),
    ).toBeInTheDocument();
    await userEvent.click(screen.getByText("Investigate API latency spike"));
    expect(port.openSession).toHaveBeenCalledWith("conv-app-1");

    // Switch to Output tab
    await userEvent.click(screen.getByRole("tab", { name: /Output/i }));
    expect(await screen.findByText(/Listening on :41234/)).toBeInTheDocument();
    expect(port.getAppLog).toHaveBeenCalledWith("app-status");
  });

  it("Given a failed program app selected, Then View tab shows summarized reason (expandable raw) + Restart + View output, and clicking View output switches to Output tab", async () => {
    const port = createMockAppsPort();

    render(<AppsView port={port} selected="app-crash" onSelect={vi.fn()} />);

    await screen.findByRole("heading", { name: "Broken Cron" });
    // Raw peer error text is hidden behind toggle
    expect(screen.queryByText(/EADDRINUSE/)).not.toBeInTheDocument();
    expect(screen.getByText(/Monitor API Key/)).toBeInTheDocument();
    expect(screen.queryByText("API_KEY")).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /View output/i }));
    expect(await screen.findByText(/Listening on :41234/)).toBeInTheDocument();
  });

  it("Given a directory program app selected, Then More menu offers Let an agent edit and pending agent access opens AgentAccessDialog", async () => {
    const port = createMockAppsPort();

    render(<AppsView port={port} selected="app-notes" onSelect={vi.fn()} />);

    await screen.findByRole("heading", { name: "Local Notes" });

    await userEvent.click(
      screen.getByRole("button", { name: /More actions/i }),
    );
    await userEvent.click(
      await screen.findByRole("menuitem", { name: /Let an agent edit/i }),
    );
    expect(port.editWithAgent).toHaveBeenCalledWith(
      expect.objectContaining({ id: "app-notes" }),
    );

    // Pending agent request prompt opens AgentAccessDialog
    await userEvent.click(
      screen.getByRole("button", { name: /Review request/i }),
    );
    expect(
      await screen.findByText(/Allow "Local Notes" to use agents\?/i),
    ).toBeInTheDocument();
  });

  it("Given an app on an unauthenticated agentred device, Then agent access section is disabled and explains sign-in is required", async () => {
    const unauthApp: AppView = {
      ...sampleDirectoryApp,
      id: "app-unauth",
      agentAccess: {
        enabled: false,
        agentSyncIds: [],
        deviceUnauthenticated: true,
      },
    };
    const port = createMockAppsPort({
      listApps: vi.fn(async () => [unauthApp]),
    });

    render(<AppsView port={port} selected="app-unauth" onSelect={vi.fn()} />);

    await screen.findByRole("heading", { name: "Local Notes" });
    await userEvent.click(screen.getByRole("tab", { name: /Settings/i }));

    expect(screen.getByText(/device is not signed in/i)).toBeInTheDocument();
    expect(
      screen.getByRole("switch", { name: /Allow this app to use agents/i }),
    ).toBeDisabled();
  });

  it("Given a web app selected, Then it renders in SandboxFrame without program-only Settings/Output tabs", async () => {
    const port = createMockAppsPort();

    render(<AppsView port={port} selected="app-calc" onSelect={vi.fn()} />);

    await screen.findByRole("heading", { name: "Cache Cost Calculator" });

    const iframe = screen.getByTitle("Cache Cost Calculator");
    expect(iframe.tagName).toBe("IFRAME");
    expect(iframe).toHaveAttribute("sandbox", "allow-scripts allow-forms");
    expect(
      screen.queryByRole("tab", { name: /Settings/i }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("tab", { name: /Output/i }),
    ).not.toBeInTheDocument();
  });

  it("Given background refreshes deliver new object identities and overlapping/failed requests, Then detail stays mounted, active tab, open dialog, and typed config drafts are preserved, stale responses are ignored, and failed refresh keeps loaded content", async () => {
    let resolveSlow!: (v: AppView[]) => void;
    let callCount = 0;
    const listApps = vi.fn(() => {
      callCount += 1;
      if (callCount === 1) {
        return Promise.resolve([sampleRunningProgramApp]);
      }
      if (callCount === 2) {
        return new Promise<AppView[]>((r) => {
          resolveSlow = r;
        });
      }
      if (callCount === 3) {
        return Promise.resolve([
          {
            ...sampleRunningProgramApp,
            description: "Fresh description from newer request",
            config: { CHECK_INTERVAL: "30" },
          },
        ]);
      }
      return Promise.reject(new Error("temporary network blip"));
    });

    const port = createMockAppsPort({ listApps });

    const { rerender } = render(
      <AppsView
        port={port}
        selected="app-status"
        onSelect={vi.fn()}
        refreshKey={0}
      />,
    );

    await screen.findByRole("heading", { name: "Status Board" });
    await userEvent.click(screen.getByRole("tab", { name: /Settings/i }));

    const intervalInput = screen.getByLabelText("Check Interval (seconds)");
    await userEvent.clear(intervalInput);
    await userEvent.type(intervalInput, "90");

    // Trigger slow request (#2) then faster newer request (#3)
    rerender(
      <AppsView
        port={port}
        selected="app-status"
        onSelect={vi.fn()}
        refreshKey={1}
      />,
    );
    rerender(
      <AppsView
        port={port}
        selected="app-status"
        onSelect={vi.fn()}
        refreshKey={2}
      />,
    );

    // Wait for #3 to finish; resolve older #2 afterwards with stale data
    await waitFor(() => {
      expect(listApps).toHaveBeenCalledTimes(3);
    });
    resolveSlow([
      {
        ...sampleRunningProgramApp,
        name: "STALE NAME SHOULD BE IGNORED",
      },
    ]);

    // Still on Settings tab, typed draft preserved, stale name ignored, no skeleton
    expect(
      screen.getByRole("heading", { name: "Status Board" }),
    ).toBeInTheDocument();
    expect(
      screen.queryByText("STALE NAME SHOULD BE IGNORED"),
    ).not.toBeInTheDocument();
    expect(intervalInput).toHaveValue(90);
    expect(document.querySelectorAll('[aria-busy="true"]').length).toBe(0);

    // Trigger failing background refresh (#4): loaded content stays visible + banner shown
    rerender(
      <AppsView
        port={port}
        selected="app-status"
        onSelect={vi.fn()}
        refreshKey={3}
      />,
    );

    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(
      screen.getByRole("heading", { name: "Status Board" }),
    ).toBeInTheDocument();
    expect(intervalInput).toHaveValue(90);
  });

  it("Given deleting an app in StrictMode, Then onSelect(null) is called once outside setState updater", async () => {
    const port = createMockAppsPort();
    const onSelect = vi.fn();

    render(
      <React.StrictMode>
        <AppsView port={port} selected="app-status" onSelect={onSelect} />
      </React.StrictMode>,
    );

    await screen.findByRole("heading", { name: "Status Board" });
    await userEvent.click(
      screen.getByRole("button", { name: /More actions/i }),
    );
    await userEvent.click(
      await screen.findByRole("menuitem", { name: /^Delete$/i }),
    );
    await userEvent.click(
      await screen.findByRole("button", { name: /^Delete$/i }),
    );

    await waitFor(() => {
      expect(port.deleteApp).toHaveBeenCalledWith("app-status");
    });
    expect(onSelect).toHaveBeenCalledTimes(1);
    expect(onSelect).toHaveBeenCalledWith(null);
  });

  it("Given Output tab loaded logs and a subsequent refresh fails, Then loaded logs remain visible alongside an alert", async () => {
    const getAppLog = vi
      .fn()
      .mockResolvedValueOnce("line-1 ready\n")
      .mockRejectedValueOnce(new Error("dial tcp: connection refused"));
    const port = createMockAppsPort({ getAppLog });

    render(<AppsView port={port} selected="app-status" onSelect={vi.fn()} />);

    await screen.findByRole("heading", { name: "Status Board" });
    await userEvent.click(screen.getByRole("tab", { name: /Output/i }));
    expect(await screen.findByText(/line-1 ready/)).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /Refresh/i }));
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(screen.getByText(/line-1 ready/)).toBeInTheDocument();
  });

  it("Given ShareDialog is open inside AppDetail, When background refresh runs, Then the dialog stays open", async () => {
    const port = createMockAppsPort();
    const { rerender } = render(
      <AppsView
        port={port}
        selected="app-status"
        onSelect={vi.fn()}
        refreshKey={0}
      />,
    );

    await screen.findByRole("heading", { name: "Status Board" });
    await userEvent.click(screen.getByRole("button", { name: /^Shared$/i }));
    expect(await screen.findByRole("dialog")).toBeInTheDocument();

    rerender(
      <AppsView
        port={port}
        selected="app-status"
        onSelect={vi.fn()}
        refreshKey={1}
      />,
    );

    await waitFor(() => {
      expect(port.listApps).toHaveBeenCalledTimes(2);
    });
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });

  // Defect 1: State preserved on tab switch, lazy output + background refresh, keyed by app.id, stop running switches view
  it("Given AppDetail tab switches, Then config draft and renderApp state stay mounted (hidden attribute), Output loads lazily and refreshes in background keeping old text, and switching app id does not leak state", async () => {
    const getAppLog = vi
      .fn()
      .mockResolvedValueOnce("first log line\n")
      .mockResolvedValueOnce("second log line\n");
    const port = createMockAppsPort({ getAppLog });

    function StatefulAppWidget() {
      const [val, setVal] = React.useState("");
      return (
        <input
          aria-label="Embedded app input"
          value={val}
          onChange={(e) => setVal(e.target.value)}
        />
      );
    }

    const { rerender } = render(
      <AppsView
        port={port}
        selected="app-status"
        onSelect={vi.fn()}
        renderApp={() => <StatefulAppWidget />}
      />,
    );

    // Output tab is lazy: no log fetch before opening Output
    const embeddedInput = await screen.findByLabelText("Embedded app input");
    expect(getAppLog).not.toHaveBeenCalled();

    // Type inside embedded app view
    await userEvent.type(embeddedInput, "hello-iframe");

    // Switch to Settings, type 77 in config field
    await userEvent.click(screen.getByRole("tab", { name: /Settings/i }));
    expect(document.getElementById("app-panel-view")).toHaveAttribute("hidden");
    const intervalInput = screen.getByLabelText("Check Interval (seconds)");
    await userEvent.clear(intervalInput);
    await userEvent.type(intervalInput, "77");

    // Switch to Output -> first log fetch
    await userEvent.click(screen.getByRole("tab", { name: /Output/i }));
    expect(await screen.findByText(/first log line/)).toBeInTheDocument();
    expect(getAppLog).toHaveBeenCalledTimes(1);

    // Back to Settings -> 77 preserved
    await userEvent.click(screen.getByRole("tab", { name: /Settings/i }));
    expect(screen.getByLabelText("Check Interval (seconds)")).toHaveValue(77);

    // Back to View -> embedded app input value preserved (not remounted)
    await userEvent.click(screen.getByRole("tab", { name: /^App$/i }));
    expect(screen.getByLabelText("Embedded app input")).toHaveValue(
      "hello-iframe",
    );

    // Back to Output -> refreshes in background keeping old text until new text resolves
    await userEvent.click(screen.getByRole("tab", { name: /Output/i }));
    await waitFor(() => {
      expect(getAppLog).toHaveBeenCalledTimes(2);
    });
    expect(await screen.findByText(/second log line/)).toBeInTheDocument();

    // Switching to another app id does not leak previous app's tab/state
    rerender(
      <AppsView
        port={port}
        selected="app-notes"
        onSelect={vi.fn()}
        renderApp={() => <StatefulAppWidget />}
      />,
    );
    await screen.findByRole("heading", { name: "Local Notes" });
    expect(screen.getByRole("tab", { name: /^App$/i })).toHaveAttribute(
      "aria-selected",
      "true",
    );
  });

  it("Given a running program app stops while View panel is mounted, Then View panel switches to not-running state", async () => {
    let currentState: AppView["state"] = "running";
    const port = createMockAppsPort({
      listApps: vi.fn(async () => [
        { ...sampleRunningProgramApp, state: currentState },
      ]),
    });

    const { rerender } = render(
      <AppsView
        port={port}
        selected="app-status"
        onSelect={vi.fn()}
        renderApp={() => <div data-testid="live-frame">Live</div>}
        refreshKey={0}
      />,
    );

    expect(await screen.findByTestId("live-frame")).toBeInTheDocument();

    currentState = "stopped";
    rerender(
      <AppsView
        port={port}
        selected="app-status"
        onSelect={vi.fn()}
        renderApp={() => <div data-testid="live-frame">Live</div>}
        refreshKey={1}
      />,
    );

    expect(await screen.findByText(/not running/i)).toBeInTheDocument();
    expect(screen.queryByTestId("live-frame")).not.toBeInTheDocument();
  });

  it("Given a running app's page is behind another tab, Then the page knows it cannot be seen", async () => {
    const Probe = () => (
      <output>{useContentVisible() ? "seen" : "hidden"}</output>
    );
    render(
      <AppsView
        port={createMockAppsPort({
          listApps: vi.fn(async () => [sampleRunningProgramApp]),
        })}
        selected={sampleRunningProgramApp.id}
        onSelect={vi.fn()}
        renderApp={() => <Probe />}
      />,
    );
    expect(await screen.findByText("seen")).toBeVisible();
    await userEvent.click(screen.getByRole("tab", { name: "Settings" }));
    expect(screen.getByText("hidden")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("tab", { name: "App" }));
    expect(screen.getByText("seen")).toBeVisible();
  });

  it.each([
    ["桌面带文字", false],
    ["触屏只留图标", true],
  ])(
    "应用内嵌时，重新加载与外部打开在页签那一行，不另占一行；切到别的页签就收起（%s）",
    async (_name, touch) => {
      const openApp = vi.fn(async () => ({
        kind: "page" as const,
        url: "http://app.example/",
      }));
      const openExternal = vi.fn(async () => {});
      render(
        <TouchProvider touch={touch}>
          <AppsView
            port={createMockAppsPort({
              listApps: vi.fn(async () => [sampleRunningProgramApp]),
            })}
            selected={sampleRunningProgramApp.id}
            onSelect={vi.fn()}
            renderApp={(app) => (
              <AppFrame
                app={app}
                port={{ openApp, openExternal, externalTarget: "newTab" }}
                title="Live page"
                variant="page"
              />
            )}
          />
        </TouchProvider>,
      );

      const frame = await screen.findByTitle("Live page");
      const open = screen.getByRole("button", { name: "Open in new tab" });
      const reload = screen.getByRole("button", { name: "Reload view" });
      const stage = frame.closest('[data-slot="app-live-stage"]')!;
      const row = screen.getByRole("tablist").parentElement!;
      for (const button of [open, reload]) {
        expect(stage.contains(button)).toBe(false);
        expect(row.contains(button)).toBe(true);
      }
      expect(open.textContent).toBe(touch ? "" : "Open in new tab");

      await userEvent.click(open);
      expect(openExternal).toHaveBeenCalledTimes(1);
      await userEvent.click(reload);
      expect(openApp).toHaveBeenCalledTimes(2);

      await userEvent.click(screen.getByRole("tab", { name: "Settings" }));
      expect(
        screen.queryByRole("button", { name: "Open in new tab" }),
      ).toBeNull();
    },
  );

  // Defect 2: Live app uses full width + remaining height; settings/output/not-running keep 920px
  it("Given a running program app with renderApp or a web app, Then live stage is full-width flex-1 min-h-0 outside max-w-[920px], while Settings/Output keep max-w-[920px]", async () => {
    const port = createMockAppsPort();

    const { rerender } = render(
      <AppsView
        port={port}
        selected="app-status"
        onSelect={vi.fn()}
        renderApp={() => <div data-testid="live-child" className="h-full" />}
      />,
    );

    const liveChild = await screen.findByTestId("live-child");
    const liveStage = liveChild.closest(
      '[data-slot="app-live-stage"]',
    ) as HTMLElement;
    expect(liveStage).not.toBeNull();
    expect(liveStage.className).toContain("flex-1");
    expect(liveStage.className).toContain("min-h-0");
    expect(liveStage.closest(".max-w-\\[920px\\]")).toBeNull();

    // Settings panel keeps max-w-[920px]
    await userEvent.click(screen.getByRole("tab", { name: /Settings/i }));
    const settingsPanel = document.getElementById("app-panel-settings")!;
    expect(settingsPanel.querySelector(".max-w-\\[920px\\]")).not.toBeNull();

    // Web app SandboxFrame also uses full-width flex-1 stage
    rerender(<AppsView port={port} selected="app-calc" onSelect={vi.fn()} />);
    const iframe = await screen.findByTitle("Cache Cost Calculator");
    const webStage = iframe.closest(
      '[data-slot="app-live-stage"]',
    ) as HTMLElement;
    expect(webStage).not.toBeNull();
    expect(webStage.closest(".max-w-\\[920px\\]")).toBeNull();
    // 隔离框自身不滚动：比面板长的网页必须由外层滚动，否则下半截看不到。
    expect(webStage.className).toContain("overflow-y-auto");
  });

  // Defect 3: isShareExpired helper + expired share not shown as Shared in list/detail
  it("Given isShareExpired helper and an expired share, Then list hides Shared badge and detail button shows Share expired", async () => {
    const now = 1_760_000_000_000;
    expect(
      isShareExpired(
        {
          enabled: true,
          hasPassword: false,
          expiry: "7d",
          expiresAt: now - 1,
          openCount: 0,
        },
        now,
      ),
    ).toBe(true);
    expect(
      isShareExpired(
        {
          enabled: true,
          hasPassword: false,
          expiry: "7d",
          expiresAt: now + 60_000,
          openCount: 0,
        },
        now,
      ),
    ).toBe(false);
    expect(
      isShareExpired(
        {
          enabled: true,
          hasPassword: false,
          expiry: "never",
          expiresAt: now - 1,
          openCount: 0,
        },
        now,
      ),
    ).toBe(false);
    expect(
      isShareExpired(
        {
          enabled: false,
          hasPassword: false,
          expiry: "7d",
          expiresAt: now - 1,
          openCount: 0,
        },
        now,
      ),
    ).toBe(false);

    const expiredApp: AppView = {
      ...sampleRunningProgramApp,
      id: "app-expired-share",
      name: "Expired Share App",
      share: {
        enabled: true,
        url: "https://apps.example.com/s/old",
        hasPassword: false,
        expiry: "1d",
        expiresAt: Date.now() - 10_000,
        openCount: 2,
      },
    };
    const port = createMockAppsPort({
      listApps: vi.fn(async () => [expiredApp]),
    });

    const { rerender } = render(
      <AppsView port={port} selected={null} onSelect={vi.fn()} />,
    );

    const card = (await screen.findByText("Expired Share App")).closest(
      '[data-slot="app-card"]',
    ) as HTMLElement;
    expect(within(card).queryByText(/^Shared$/i)).not.toBeInTheDocument();

    rerender(
      <AppsView port={port} selected="app-expired-share" onSelect={vi.fn()} />,
    );
    await screen.findByRole("heading", { name: "Expired Share App" });
    expect(
      screen.getByRole("button", { name: /Share expired/i }),
    ).toBeInTheDocument();
  });

  // Defect 5: Missing config offers Configure as primary action in list and not-running detail (opening secret dialog if first missing field is secret)
  it("Given an app with missingConfig, Then list card Configure opens detail on Settings tab, and not-running View offers Configure primary button that switches to Settings and opens secret dialog for secret field", async () => {
    const port = createMockAppsPort();
    function Harness() {
      const [sel, setSel] = React.useState<string | null>(null);
      return <AppsView port={port} selected={sel} onSelect={setSel} />;
    }

    render(<Harness />);
    const card = (await screen.findByText("Broken Cron")).closest(
      '[data-slot="app-card"]',
    ) as HTMLElement;
    await userEvent.click(
      within(card).getByRole("button", { name: /^Configure$/i }),
    );

    // Opened directly on Settings tab
    expect(
      await screen.findByRole("tab", { name: /Settings/i }),
    ).toHaveAttribute("aria-selected", "true");

    // Switch back to View tab -> not-running view has Configure as primary and Restart as secondary
    await userEvent.click(screen.getByRole("tab", { name: /^App$/i }));
    const configureBtn = screen.getByRole("button", { name: /^Configure$/i });
    expect(configureBtn).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /^Restart$/i }),
    ).toBeInTheDocument();

    // Clicking Configure switches to Settings and opens secret dialog because API_KEY is a secret
    await userEvent.click(configureBtn);
    expect(
      await screen.findByRole("dialog", { name: /Monitor API Key/i }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("tab", { name: /Settings/i, hidden: true }),
    ).toHaveAttribute("aria-selected", "true");
  });

  // Defect 6: No duplicate Shared badge on detail header
  it("Given an actively shared app in detail view, Then header has Shared button without a duplicate Shared badge", async () => {
    const port = createMockAppsPort();

    render(<AppsView port={port} selected="app-status" onSelect={vi.fn()} />);

    await screen.findByRole("heading", { name: "Status Board" });
    expect(
      screen.getByRole("button", { name: /^Shared$/i }),
    ).toBeInTheDocument();
    expect(screen.getAllByText(/^Shared$/i)).toHaveLength(1);
  });

  // Defect 7: Web apps show only Web without StatusMark or Running
  it("Given a web app in list and detail, Then it shows only Web without StatusMark or Running text", async () => {
    const port = createMockAppsPort();

    const { rerender } = render(
      <AppsView port={port} selected={null} onSelect={vi.fn()} />,
    );

    const card = (await screen.findByText("Cache Cost Calculator")).closest(
      '[data-slot="app-card"]',
    ) as HTMLElement;
    expect(within(card).getByText(/^Web$/i)).toBeInTheDocument();
    expect(within(card).queryByText(/Running/i)).not.toBeInTheDocument();
    expect(card.querySelector('[data-slot="status-mark"]')).toBeNull();

    rerender(<AppsView port={port} selected="app-calc" onSelect={vi.fn()} />);
    const heading = await screen.findByRole("heading", {
      name: "Cache Cost Calculator",
    });
    const detailHeader = heading.closest(
      '[data-slot="app-detail-header"]',
    ) as HTMLElement;
    expect(detailHeader).not.toBeNull();
    expect(within(detailHeader).getByText(/^Web$/i)).toBeInTheDocument();
    expect(
      within(detailHeader).queryByText(/Running/i),
    ).not.toBeInTheDocument();
    expect(detailHeader.querySelector('[data-slot="status-mark"]')).toBeNull();
  });

  // Defect 8: Phone layout keeps search+Add on one row and Share+More on title row
  it("Given phone layout classes, Then list search+Add share one non-wrapping row and detail Share+More share the title row with icon-only accessible Share button on mobile", async () => {
    const port = createMockAppsPort();

    const { rerender } = render(
      <AppsView port={port} selected={null} onSelect={vi.fn()} />,
    );

    const search = await screen.findByRole("searchbox", {
      name: /Search apps/i,
    });
    const searchWrapper = search.parentElement as HTMLElement;
    const controlsRow = document.querySelector(
      '[data-slot="apps-header-controls"]',
    ) as HTMLElement;
    expect(controlsRow).not.toBeNull();
    expect(controlsRow.className).not.toContain("flex-wrap");
    expect(searchWrapper.className).toContain("flex-1");
    expect(searchWrapper.className).not.toContain("w-full");

    rerender(<AppsView port={port} selected="app-status" onSelect={vi.fn()} />);
    const heading = await screen.findByRole("heading", {
      name: "Status Board",
    });
    const detailHeader = heading.closest(
      '[data-slot="app-detail-header"]',
    ) as HTMLElement;
    expect(detailHeader).not.toBeNull();
    expect(detailHeader.className).not.toContain("flex-col");
    const shareBtn = within(detailHeader).getByRole("button", {
      name: /^Shared$/i,
    });
    expect(shareBtn).toHaveAttribute("aria-label", "Shared");
    const shareLabelSpan = within(shareBtn).getByText(/^Shared$/i);
    expect(shareLabelSpan.className).toContain("hidden");
    expect(shareLabelSpan.className).toContain("sm:inline");
  });

  it("Given an offline program app in detail view, When opening More actions, Then Delete is disabled so offline apps cannot be operated", async () => {
    const port = createMockAppsPort();

    render(<AppsView port={port} selected="app-offline" onSelect={vi.fn()} />);

    await screen.findByRole("heading", { name: "Office Printer Queue" });
    await userEvent.click(
      screen.getByRole("button", { name: /More actions/i }),
    );
    const deleteItem = screen.getByRole("menuitem", { name: /^Delete$/i });
    expect(deleteItem).toHaveAttribute("aria-disabled", "true");
  });

  it("Given 应用在等 Agent 授权 When 看列表 Then 卡片上有「处理授权」，点了才弹窗，答完提示消失", async () => {
    const port = createMockAppsPort();
    const onSelect = vi.fn();
    render(<AppsView port={port} selected={null} onSelect={onSelect} />);

    const card = (await screen.findByText("Local Notes")).closest(
      '[data-slot="app-card"]',
    ) as HTMLElement;
    expect(screen.queryByRole("dialog")).toBeNull();
    await userEvent.click(
      within(card).getByRole("button", { name: "Review request" }),
    );

    const dialog = await screen.findByRole("dialog");
    expect(onSelect).not.toHaveBeenCalled();
    await userEvent.click(
      within(dialog).getByRole("button", { name: /deny/i }),
    );

    expect(port.answerAgentAccess).toHaveBeenCalledWith("app-notes", {
      allow: false,
      agentSyncIds: [],
    });
    await waitFor(() =>
      expect(
        screen.queryByRole("button", { name: "Review request" }),
      ).toBeNull(),
    );
  });

  it("Given 设备离线、未登录或没有请求 Then 卡片上不给「处理授权」", async () => {
    const pending = { enabled: false, agentSyncIds: [], pending: true };
    const port = createMockAppsPort({
      listApps: vi.fn(async () => [
        { ...sampleOfflineApp, agentAccess: pending },
        {
          ...sampleDirectoryApp,
          agentAccess: { ...pending, deviceUnauthenticated: true },
        },
        sampleRunningProgramApp,
      ]),
    });
    render(<AppsView port={port} selected={null} onSelect={vi.fn()} />);

    await screen.findByText("Local Notes");
    expect(screen.queryByRole("button", { name: "Review request" })).toBeNull();
  });
});
