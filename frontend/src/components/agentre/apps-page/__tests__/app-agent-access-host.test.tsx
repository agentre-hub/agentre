import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

const wailsMocks = vi.hoisted(() => ({
  PendingAppAgentAccessRequests: vi.fn(),
  ListAppAgents: vi.fn(),
  AnswerAppAgentAccess: vi.fn(),
  ShowNotification: vi.fn(),
}));

const listeners = vi.hoisted(
  () => new Map<string, Set<(...args: unknown[]) => void>>(),
);

vi.mock("../../../../../wailsjs/go/app/App", () => wailsMocks);
vi.mock("../../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: vi.fn((event: string, cb: (...args: unknown[]) => void) => {
    let set = listeners.get(event);
    if (!set) {
      set = new Set();
      listeners.set(event, set);
    }
    set.add(cb);
    return () => {
      set?.delete(cb);
    };
  }),
}));

import { AppAgentAccessHost } from "../app-agent-access-host";

function emit(event: string, ...args: unknown[]) {
  for (const cb of listeners.get(event) ?? []) {
    cb(...args);
  }
}

beforeEach(() => {
  vi.clearAllMocks();
  listeners.clear();
  wailsMocks.PendingAppAgentAccessRequests.mockResolvedValue([]);
  wailsMocks.ListAppAgents.mockResolvedValue([
    { syncId: "ag-1", name: "Researcher" },
    { syncId: "ag-2", name: "Builder" },
  ]);
  wailsMocks.AnswerAppAgentAccess.mockResolvedValue({});
  wailsMocks.ShowNotification.mockResolvedValue(undefined);
});

describe("AppAgentAccessHost", () => {
  it("Given an apps:agent-access-request event arrives while mounted globally, When user selects an agent and clicks Allow, Then AnswerAppAgentAccess is called with allow=true and dialog closes", async () => {
    render(<AppAgentAccessHost />);

    await waitFor(() =>
      expect(wailsMocks.PendingAppAgentAccessRequests).toHaveBeenCalledTimes(1),
    );
    expect(screen.queryByRole("dialog")).toBeNull();

    act(() => {
      emit("apps:agent-access-request", {
        appId: "digest-app",
        appName: "Daily Digest",
        deviceFingerprint: "sha256:local-fp",
      });
    });

    expect(await screen.findByText(/Daily Digest/)).toBeInTheDocument();
    const builderLabel = await screen.findByText("Builder");
    await userEvent.click(builderLabel);

    const allowBtn = screen.getByRole("button", { name: /^允许$|^Allow$/i });
    await userEvent.click(allowBtn);

    await waitFor(() =>
      expect(wailsMocks.AnswerAppAgentAccess).toHaveBeenCalledWith(
        "digest-app",
        "sha256:local-fp",
        true,
        ["ag-2"],
      ),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("Given multiple pending requests fetched on mount, When user denies the first, Then AnswerAppAgentAccess is called with allow=false and the second prompt appears", async () => {
    wailsMocks.PendingAppAgentAccessRequests.mockResolvedValue([
      { appId: "app-a", appName: "Alpha App", deviceFingerprint: "sha256:a" },
      { appId: "app-b", appName: "Beta App", deviceFingerprint: "sha256:b" },
    ]);

    render(<AppAgentAccessHost />);

    expect(await screen.findByText(/Alpha App/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /不允许|Deny/i }));

    await waitFor(() =>
      expect(wailsMocks.AnswerAppAgentAccess).toHaveBeenCalledWith(
        "app-a",
        "sha256:a",
        false,
        [],
      ),
    );
    expect(await screen.findByText(/Beta App/)).toBeInTheDocument();
  });

  it("Given AnswerAppAgentAccess fails, When user answers, Then dialog stays open and shows a localized error without raw prefix", async () => {
    wailsMocks.PendingAppAgentAccessRequests.mockResolvedValue([
      {
        appId: "app-err",
        appName: "Broken App",
        deviceFingerprint: "sha256:e",
      },
    ]);
    wailsMocks.AnswerAppAgentAccess.mockRejectedValue(
      new Error("agentre-app:app_device_offline raw internal dial err"),
    );

    render(<AppAgentAccessHost />);
    expect(await screen.findByText(/Broken App/)).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /不允许|Deny/i }));

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).not.toContain("agentre-app:");
    expect(alert.textContent).not.toContain("raw internal dial err");
    expect(screen.getByText(/Broken App/)).toBeInTheDocument();
  });

  it("Given apps:changed arrives after the request was answered elsewhere, Then pending queue re-syncs and dismisses the resolved dialog", async () => {
    wailsMocks.PendingAppAgentAccessRequests.mockResolvedValueOnce([
      { appId: "app-sync", appName: "Sync App", deviceFingerprint: "sha256:s" },
    ]).mockResolvedValueOnce([]);

    render(<AppAgentAccessHost />);
    expect(await screen.findByText(/Sync App/)).toBeInTheDocument();

    act(() => {
      emit("apps:changed");
    });

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("Given user closes the dialog without answering, When apps:changed fires while backend still reports it pending, Then it does not re-pop until backend clears it or a new request event arrives", async () => {
    const prompt = {
      appId: "digest-app",
      appName: "Daily Digest",
      deviceFingerprint: "sha256:local-fp",
    };
    wailsMocks.PendingAppAgentAccessRequests.mockResolvedValue([prompt]);

    render(<AppAgentAccessHost />);
    expect(await screen.findByText(/Daily Digest/)).toBeInTheDocument();

    // Dismiss without answering (Escape)
    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(wailsMocks.AnswerAppAgentAccess).not.toHaveBeenCalled();

    // Another app changes state -> apps:changed fires, backend still returns prompt as pending
    act(() => {
      emit("apps:changed");
    });
    await waitFor(() =>
      expect(wailsMocks.PendingAppAgentAccessRequests).toHaveBeenCalledTimes(2),
    );
    expect(screen.queryByRole("dialog")).toBeNull();

    // A new apps:agent-access-request event for the same app re-opens the dialog
    act(() => {
      emit("apps:agent-access-request", prompt);
    });
    expect(await screen.findByText(/Daily Digest/)).toBeInTheDocument();

    // Dismiss again, then backend clears pending, then later reports it pending again -> pops up
    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    wailsMocks.PendingAppAgentAccessRequests.mockResolvedValueOnce([]);
    act(() => {
      emit("apps:changed");
    });
    await waitFor(() =>
      expect(wailsMocks.PendingAppAgentAccessRequests).toHaveBeenCalledTimes(3),
    );

    wailsMocks.PendingAppAgentAccessRequests.mockResolvedValueOnce([prompt]);
    act(() => {
      emit("apps:changed");
    });
    expect(await screen.findByText(/Daily Digest/)).toBeInTheDocument();
  });

  it("Given two devices with the same raw appId both request agent access, Then both prompts remain distinct and each answers its own device", async () => {
    wailsMocks.PendingAppAgentAccessRequests.mockResolvedValue([
      {
        appId: "status-panel",
        appName: "Status Panel (Local)",
        deviceFingerprint: "sha256:local-fp",
      },
      {
        appId: "status-panel",
        appName: "Status Panel (Box)",
        deviceFingerprint: "sha256:remote-fp",
      },
    ]);

    render(<AppAgentAccessHost />);
    expect(
      await screen.findByText(/Status Panel \(Local\)/),
    ).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /不允许|Deny/i }));
    await waitFor(() =>
      expect(wailsMocks.AnswerAppAgentAccess).toHaveBeenCalledWith(
        "status-panel",
        "sha256:local-fp",
        false,
        [],
      ),
    );

    expect(await screen.findByText(/Status Panel \(Box\)/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /不允许|Deny/i }));
    await waitFor(() =>
      expect(wailsMocks.AnswerAppAgentAccess).toHaveBeenCalledWith(
        "status-panel",
        "sha256:remote-fp",
        false,
        [],
      ),
    );
  });
});
