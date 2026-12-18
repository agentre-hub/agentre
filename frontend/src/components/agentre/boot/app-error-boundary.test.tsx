import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const appMocks = vi.hoisted(() => ({
  BootStatus: vi.fn(() =>
    Promise.resolve({
      phase: "ready",
      step: "services",
      error: "",
      displayName: "Agentre Beta",
      version: "0.1.0",
      commit: "ccc1bb4a1",
      platform: "darwin/arm64",
      logsDir: "~/Library/Application Support/agentre-beta/logs",
      dataDir: "~/Library/Application Support/agentre-beta",
      dataDirExists: true,
    }),
  ),
  LogClient: vi.fn(() => Promise.resolve()),
  OpenLogsDir: vi.fn(() => Promise.resolve()),
  ConfirmQuit: vi.fn(() => Promise.resolve()),
}));
vi.mock("../../../../wailsjs/go/app/App", () => appMocks);

import { AppErrorBoundary } from "./app-error-boundary";

function Boom(): never {
  throw new TypeError("Cannot read properties of undefined (reading 'blocks')");
}

let consoleError: ReturnType<typeof vi.spyOn>;
const reload = vi.fn();

beforeEach(() => {
  for (const fn of Object.values(appMocks)) fn.mockClear();
  reload.mockClear();
  // React 会把被边界接住的错误再打印一遍；用例只关心边界本身。
  consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
});

afterEach(() => {
  consoleError.mockRestore();
});

function renderCrashed() {
  render(
    <AppErrorBoundary reload={reload}>
      <Boom />
    </AppErrorBoundary>,
  );
}

describe("AppErrorBoundary", () => {
  it("renders its children while nothing throws", () => {
    render(
      <AppErrorBoundary reload={reload}>
        <div>main app</div>
      </AppErrorBoundary>,
    );
    expect(screen.getByText("main app")).toBeInTheDocument();
  });

  it("replaces the blank window with the crash page, the error and the build", async () => {
    renderCrashed();

    expect(
      await screen.findByText("Agentre Beta 0.1.0 · ccc1bb4a1 · darwin/arm64"),
    ).toBeInTheDocument();
    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("Agentre Beta hit an interface error");
    expect(alert).toHaveTextContent(
      "Sessions running in the background are not affected",
    );
    expect(
      screen.getByText(
        /TypeError: Cannot read properties of undefined \(reading 'blocks'\)/,
      ),
    ).toBeInTheDocument();
  });

  it("writes the error and component stack to the app log", () => {
    renderCrashed();

    expect(appMocks.LogClient).toHaveBeenCalledTimes(1);
    const [entry] = appMocks.LogClient.mock.calls[0] as unknown as [
      {
        level: string;
        scope: string;
        message: string;
        fields: { componentStack: string };
      },
    ];
    expect(entry.level).toBe("error");
    expect(entry.scope).toBe("app-error-boundary");
    expect(entry.message).toContain("reading 'blocks'");
    expect(entry.fields.componentStack).toContain("Boom");
  });

  it("offers only the log folder, reload and quit", async () => {
    renderCrashed();

    await screen.findByText("~/Library/Application Support/agentre-beta/logs");
    expect(
      screen.queryByRole("button", { name: "Open Data" }),
    ).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Open Logs" }));
    expect(appMocks.OpenLogsDir).toHaveBeenCalledTimes(1);

    const reloadButton = screen.getByRole("button", { name: "Reload" });
    expect(reloadButton).toHaveFocus();
    fireEvent.click(reloadButton);
    expect(reload).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByRole("button", { name: "Quit" }));
    expect(appMocks.ConfirmQuit).toHaveBeenCalledTimes(1);
  });
});
