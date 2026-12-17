import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { AppSettingsTab } from "./app-settings-tab";
import type { AppStartedSessionView, AppView } from "./types";
import {
  createMockAppsPort,
  sampleAppAgents as sampleAgents,
  sampleRunningProgramApp,
} from "./__testing__/fixtures";

function appWithAgents(): AppView {
  return {
    ...sampleRunningProgramApp,
    usesAgents: true,
    sessions: undefined,
  };
}

describe("AppSettingsTab — started sessions states", () => {
  it("Given listAppSessions is still pending, Then renders loading skeleton without empty sentence or error banner", () => {
    const port = createMockAppsPort({
      listAppSessions: vi.fn(
        () => new Promise<AppStartedSessionView[]>(() => {}),
      ),
    });

    render(
      <AppSettingsTab
        app={appWithAgents()}
        agents={sampleAgents}
        port={port}
        onAppChanged={vi.fn()}
        onOpenSecrets={vi.fn()}
        onOpenAgentAccess={vi.fn()}
      />,
    );

    expect(
      screen.getByText("Sessions started by this app"),
    ).toBeInTheDocument();
    expect(
      document.querySelectorAll('[aria-busy="true"]').length,
    ).toBeGreaterThan(0);
    expect(
      screen.queryByText("No sessions started yet."),
    ).not.toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("Given listAppSessions resolves empty, Then renders the empty sentence", async () => {
    const port = createMockAppsPort({
      listAppSessions: vi.fn(async () => []),
    });

    render(
      <AppSettingsTab
        app={appWithAgents()}
        agents={sampleAgents}
        port={port}
        onAppChanged={vi.fn()}
        onOpenSecrets={vi.fn()}
        onOpenAgentAccess={vi.fn()}
      />,
    );

    expect(
      await screen.findByText("No sessions started yet."),
    ).toBeInTheDocument();
    expect(document.querySelectorAll('[aria-busy="true"]').length).toBe(0);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("Given listAppSessions fails with nothing loaded, Then renders localized failure copy and Retry without raw error text and recovers on Retry", async () => {
    const listAppSessions = vi
      .fn()
      .mockRejectedValueOnce(new Error("ECONNREFUSED 127.0.0.1:7456"))
      .mockResolvedValueOnce([
        {
          conversationId: "conv-1",
          title: "Recovered check",
          agentSyncId: "ag-ops",
          agentName: "Ops Bot",
          state: "done",
        },
      ]);
    const port = createMockAppsPort({ listAppSessions });

    render(
      <AppSettingsTab
        app={appWithAgents()}
        agents={sampleAgents}
        port={port}
        onAppChanged={vi.fn()}
        onOpenSecrets={vi.fn()}
        onOpenAgentAccess={vi.fn()}
      />,
    );

    const alert = await screen.findByRole("alert");
    expect(
      within(alert).getByText("Could not load sessions."),
    ).toBeInTheDocument();
    expect(screen.queryByText(/ECONNREFUSED/)).not.toBeInTheDocument();
    expect(
      screen.queryByText("No sessions started yet."),
    ).not.toBeInTheDocument();

    await userEvent.click(
      within(alert).getByRole("button", { name: /Retry/i }),
    );

    expect(await screen.findByText("Recovered check")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("Given sessions are already loaded, When a refresh fails, Then already loaded rows stay visible without error banner or skeleton flicker", async () => {
    const listAppSessions = vi
      .fn()
      .mockResolvedValueOnce([
        {
          conversationId: "conv-1",
          title: "Nightly check",
          agentSyncId: "ag-ops",
          agentName: "Ops Bot",
          state: "running",
        },
      ])
      .mockRejectedValueOnce(new Error("relay timeout"));
    const port = createMockAppsPort({ listAppSessions });
    const app = appWithAgents();

    const { rerender } = render(
      <AppSettingsTab
        app={app}
        agents={sampleAgents}
        port={port}
        active
        refreshKey={0}
        onAppChanged={vi.fn()}
        onOpenSecrets={vi.fn()}
        onOpenAgentAccess={vi.fn()}
      />,
    );

    expect(await screen.findByText("Nightly check")).toBeInTheDocument();

    rerender(
      <AppSettingsTab
        app={app}
        agents={sampleAgents}
        port={port}
        active
        refreshKey={1}
        onAppChanged={vi.fn()}
        onOpenSecrets={vi.fn()}
        onOpenAgentAccess={vi.fn()}
      />,
    );

    await waitFor(() => {
      expect(listAppSessions).toHaveBeenCalledTimes(2);
    });
    expect(screen.getByText("Nightly check")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(document.querySelectorAll('[aria-busy="true"]').length).toBe(0);
    expect(
      screen.queryByText("No sessions started yet."),
    ).not.toBeInTheDocument();
  });

  it("Given port has no listAppSessions, Then hides the started sessions section", () => {
    const port = createMockAppsPort({ listAppSessions: undefined });

    render(
      <AppSettingsTab
        app={appWithAgents()}
        agents={sampleAgents}
        port={port}
        onAppChanged={vi.fn()}
        onOpenSecrets={vi.fn()}
        onOpenAgentAccess={vi.fn()}
      />,
    );

    expect(
      screen.queryByText("Sessions started by this app"),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByText("No sessions started yet."),
    ).not.toBeInTheDocument();
  });

  it("Given tab is reopened or refreshKey increments, Then refetches without skeleton flicker", async () => {
    let resolveSecond!: (rows: AppStartedSessionView[]) => void;
    const listAppSessions = vi
      .fn()
      .mockResolvedValueOnce([
        {
          conversationId: "conv-1",
          title: "First run",
          state: "done",
        },
      ])
      .mockImplementationOnce(
        () =>
          new Promise<AppStartedSessionView[]>((resolve) => {
            resolveSecond = resolve;
          }),
      )
      .mockResolvedValueOnce([
        {
          conversationId: "conv-3",
          title: "Third run",
          state: "running",
        },
      ]);
    const port = createMockAppsPort({ listAppSessions });
    const app = appWithAgents();

    const { rerender } = render(
      <AppSettingsTab
        app={app}
        agents={sampleAgents}
        port={port}
        active
        refreshKey={0}
        onAppChanged={vi.fn()}
        onOpenSecrets={vi.fn()}
        onOpenAgentAccess={vi.fn()}
      />,
    );

    expect(await screen.findByText("First run")).toBeInTheDocument();
    expect(listAppSessions).toHaveBeenCalledTimes(1);

    // Hide tab -> no refetch
    rerender(
      <AppSettingsTab
        app={app}
        agents={sampleAgents}
        port={port}
        active={false}
        refreshKey={0}
        onAppChanged={vi.fn()}
        onOpenSecrets={vi.fn()}
        onOpenAgentAccess={vi.fn()}
      />,
    );
    expect(listAppSessions).toHaveBeenCalledTimes(1);

    // Reopen tab -> refetches without skeleton flicker
    rerender(
      <AppSettingsTab
        app={app}
        agents={sampleAgents}
        port={port}
        active
        refreshKey={0}
        onAppChanged={vi.fn()}
        onOpenSecrets={vi.fn()}
        onOpenAgentAccess={vi.fn()}
      />,
    );
    await waitFor(() => {
      expect(listAppSessions).toHaveBeenCalledTimes(2);
    });
    expect(screen.getByText("First run")).toBeInTheDocument();
    expect(document.querySelectorAll('[aria-busy="true"]').length).toBe(0);

    resolveSecond([
      {
        conversationId: "conv-2",
        title: "Second run",
        state: "done",
      },
    ]);
    expect(await screen.findByText("Second run")).toBeInTheDocument();

    // Host refreshKey increments -> refetches without flicker
    rerender(
      <AppSettingsTab
        app={app}
        agents={sampleAgents}
        port={port}
        active
        refreshKey={1}
        onAppChanged={vi.fn()}
        onOpenSecrets={vi.fn()}
        onOpenAgentAccess={vi.fn()}
      />,
    );
    expect(await screen.findByText("Third run")).toBeInTheDocument();
    expect(listAppSessions).toHaveBeenCalledTimes(3);
  });
});
