import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

type Status = {
  phase: string;
  step: string;
  error: string;
  displayName: string;
  version: string;
  commit: string;
  platform: string;
  logsDir: string;
  dataDir: string;
  dataDirExists: boolean;
};

const appMocks = vi.hoisted(() => ({
  BootStatus: vi.fn(),
  Info: vi.fn(() => Promise.resolve({ runtimeMode: "headless" })),
  OpenLogsDir: vi.fn(() => Promise.resolve()),
  OpenDataDir: vi.fn(() => Promise.resolve()),
  RestartApp: vi.fn(() => Promise.resolve()),
}));
vi.mock("../../../../wailsjs/go/app/App", () => appMocks);

const runtimeMocks = vi.hoisted(() => ({ Quit: vi.fn() }));
vi.mock("../../../../wailsjs/runtime/runtime", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  Quit: runtimeMocks.Quit,
}));

import { BootGate } from "./boot-gate";

function status(patch: Partial<Status>): Status {
  return {
    phase: "booting",
    step: "",
    error: "",
    displayName: "Agentre Beta",
    version: "0.1.0",
    commit: "ccc1bb4a1",
    platform: "darwin/arm64",
    logsDir: "~/Library/Application Support/agentre-beta/logs",
    dataDir: "~/Library/Application Support/agentre-beta",
    dataDirExists: true,
    ...patch,
  };
}

let current: Status;

beforeEach(() => {
  vi.useFakeTimers();
  current = status({});
  appMocks.BootStatus.mockImplementation(() => Promise.resolve(current));
  for (const fn of Object.values(appMocks)) fn.mockClear();
  runtimeMocks.Quit.mockClear();
  document.getElementById("boot")?.remove();
});

afterEach(() => {
  vi.useRealTimers();
});

// 分段推进：act 结束时 React 才执行 effect（加载页的计时器就设在 effect 里），
// 一整段推进会把「设计时器」推迟到这段时间的末尾。
async function advance(ms: number) {
  for (let left = ms; left >= 0; left -= 100) {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(Math.min(100, left));
    });
    if (left === 0) break;
  }
}

function renderGate(onReady = vi.fn()) {
  render(
    <BootGate onReady={onReady}>
      <div>main app</div>
    </BootGate>,
  );
  return onReady;
}

describe("BootGate while booting", () => {
  it("shows only the logo and spinner while every step is quick", async () => {
    current = status({ step: "database" });
    renderGate();
    await advance(500);

    expect(screen.getByRole("status")).toBeInTheDocument();
    expect(screen.queryByText("Opening local data…")).not.toBeInTheDocument();
    expect(screen.queryByText("main app")).not.toBeInTheDocument();
  });

  it("names a step once it has lasted about a second", async () => {
    current = status({ step: "migrate" });
    renderGate();
    await advance(1300);

    expect(screen.getByText("Upgrading local data…")).toBeInTheDocument();
  });

  it("restarts the one-second wait when the step changes", async () => {
    current = status({ step: "migrate" });
    renderGate();
    await advance(1300);
    expect(screen.getByText("Upgrading local data…")).toBeInTheDocument();

    current = status({ step: "services" });
    await advance(500);
    expect(screen.queryByText("Upgrading local data…")).not.toBeInTheDocument();
    expect(
      screen.queryByText("Setting up your account and remote devices…"),
    ).not.toBeInTheDocument();

    await advance(1000);
    expect(
      screen.getByText("Setting up your account and remote devices…"),
    ).toBeInTheDocument();
  });

  it("removes the inline splash painted by index.html once it takes over", async () => {
    const splash = document.createElement("div");
    splash.id = "boot";
    document.body.appendChild(splash);

    renderGate();
    await advance(0);

    expect(document.getElementById("boot")).toBeNull();
  });
});

describe("BootGate when boot finishes", () => {
  it("mounts the app, runs onReady once and stops polling", async () => {
    const onReady = renderGate();
    await advance(300);
    expect(screen.queryByText("main app")).not.toBeInTheDocument();

    current = status({ phase: "ready", step: "services" });
    await advance(300);
    expect(screen.getByText("main app")).toBeInTheDocument();
    expect(onReady).toHaveBeenCalledTimes(1);

    const calls = appMocks.BootStatus.mock.calls.length;
    await advance(2000);
    expect(appMocks.BootStatus.mock.calls.length).toBe(calls);
    expect(onReady).toHaveBeenCalledTimes(1);
  });
});

describe("BootGate when boot fails", () => {
  const migrateError =
    "run migrations: SQL logic error: table llm_providers already exists (1)";

  async function renderFailed(patch: Partial<Status> = {}) {
    current = status({
      phase: "failed",
      step: "migrate",
      error: migrateError,
      ...patch,
    });
    renderGate();
    await advance(300);
  }

  it("shows the failed step, the raw error and the build", async () => {
    await renderFailed();

    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("Agentre Beta couldn't start");
    expect(alert).toHaveTextContent(
      "Upgrading local data failed. Your data was left unchanged.",
    );
    expect(screen.getByText(migrateError)).toBeInTheDocument();
    expect(
      screen.getByText("Agentre Beta 0.1.0 · ccc1bb4a1 · darwin/arm64"),
    ).toBeInTheDocument();
    expect(screen.queryByText("main app")).not.toBeInTheDocument();
  });

  it("only promises unchanged data for a failed migration", async () => {
    await renderFailed({ step: "keychain", error: "init keychain: denied" });

    expect(screen.getByRole("alert")).toHaveTextContent(
      "Couldn't open the system keychain.",
    );
    expect(screen.queryByText(/left unchanged/)).not.toBeInTheDocument();
  });

  it("shows where the logs and data are and opens them", async () => {
    await renderFailed();

    expect(
      screen.getByText("~/Library/Application Support/agentre-beta/logs"),
    ).toBeInTheDocument();
    expect(
      screen.getByText("~/Library/Application Support/agentre-beta"),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Open Logs" }));
    fireEvent.click(screen.getByRole("button", { name: "Open Data" }));
    expect(appMocks.OpenLogsDir).toHaveBeenCalledTimes(1);
    expect(appMocks.OpenDataDir).toHaveBeenCalledTimes(1);
  });

  it("disables opening a data folder that does not exist", async () => {
    await renderFailed({ dataDirExists: false });

    expect(screen.getByRole("button", { name: "Open Data" })).toBeDisabled();
  });

  it("focuses Try again, which restarts the app; Quit quits", async () => {
    await renderFailed();

    const retry = screen.getByRole("button", { name: "Try again" });
    expect(retry).toHaveFocus();
    fireEvent.click(retry);
    expect(appMocks.RestartApp).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByRole("button", { name: "Quit" }));
    expect(runtimeMocks.Quit).toHaveBeenCalledTimes(1);
  });

  it("stops polling once the failure is shown", async () => {
    await renderFailed();
    const calls = appMocks.BootStatus.mock.calls.length;
    await advance(2000);
    expect(appMocks.BootStatus.mock.calls.length).toBe(calls);
  });
});
