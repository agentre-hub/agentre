import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

const wailsMocks = vi.hoisted(() => ({
  OpenApp: vi.fn(),
}));

vi.mock("../../../../../wailsjs/go/app/App", () => wailsMocks);

import {
  EmbeddedAppFrame,
  PROGRAM_APP_IFRAME_SANDBOX,
} from "../embedded-app-frame";
import type { AppView } from "@agentre-hub/agentre-ui";

function makeApp(overrides: Partial<AppView> = {}): AppView {
  return {
    id: "notes-app",
    name: "Notes App",
    kind: "program",
    state: "running",
    deviceFingerprint: "sha256:local-fp",
    deviceName: "This Mac",
    deviceOnline: true,
    source: { type: "directory", directory: "/Users/me/notes" },
    ...overrides,
  };
}

beforeAll(() => {
  // happy-dom 默认真去加载 iframe 的 src：测试不碰网络。
  const happyDOM = (
    window as unknown as {
      happyDOM?: { settings?: { disableIframePageLoading?: boolean } };
    }
  ).happyDOM;
  if (happyDOM?.settings) {
    happyDOM.settings.disableIframePageLoading = true;
  }
});

beforeEach(() => {
  vi.clearAllMocks();
});

describe("EmbeddedAppFrame", () => {
  it("Given a running program app, When mounted, Then it calls OpenApp and renders a sandboxed iframe to the returned address", async () => {
    wailsMocks.OpenApp.mockResolvedValue({
      kind: "program",
      url: "http://127.0.0.1:43120/app/",
      localPort: 43120,
      isRemote: false,
    });
    const onOpenExternal = vi.fn();

    render(
      <EmbeddedAppFrame app={makeApp()} onOpenExternal={onOpenExternal} />,
    );

    expect(wailsMocks.OpenApp).toHaveBeenCalledWith(
      "notes-app",
      "sha256:local-fp",
    );

    const frame = await screen.findByTitle("Notes App");
    expect(frame.tagName).toBe("IFRAME");
    expect(frame).toHaveAttribute("src", "http://127.0.0.1:43120/app/");
    expect(frame).toHaveAttribute("sandbox", PROGRAM_APP_IFRAME_SANDBOX);
    expect(PROGRAM_APP_IFRAME_SANDBOX).toContain("allow-scripts");
    expect(PROGRAM_APP_IFRAME_SANDBOX).toContain("allow-forms");
    expect(PROGRAM_APP_IFRAME_SANDBOX).toContain("allow-same-origin");
    expect(PROGRAM_APP_IFRAME_SANDBOX).toContain("allow-popups");

    const openBtn = screen.getByRole("button", { name: /浏览器|browser/i });
    await userEvent.click(openBtn);
    expect(onOpenExternal).toHaveBeenCalledWith("http://127.0.0.1:43120/app/");
  });

  it("Given OpenApp fails with an agentre-app error, When rendered, Then it shows a localized message without raw prefix and supports Retry", async () => {
    wailsMocks.OpenApp.mockRejectedValueOnce(
      new Error("agentre-app:app_device_offline dial tcp 10.0.0.5:7456 failed"),
    ).mockResolvedValueOnce({
      kind: "program",
      url: "http://127.0.0.1:52001/",
      isRemote: true,
    });

    render(<EmbeddedAppFrame app={makeApp()} onOpenExternal={vi.fn()} />);

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).not.toContain("agentre-app:");
    expect(alert.textContent).not.toContain("10.0.0.5");

    await userEvent.click(screen.getByRole("button", { name: /重试|retry/i }));
    const frame = await screen.findByTitle("Notes App");
    expect(frame).toHaveAttribute("src", "http://127.0.0.1:52001/");
  });

  it("Given OpenApp returns a non-http(s) URL, When rendered, Then it refuses to mount the iframe and shows an alert", async () => {
    wailsMocks.OpenApp.mockResolvedValue({
      kind: "program",
      url: "javascript:alert(1)",
    });

    render(<EmbeddedAppFrame app={makeApp()} onOpenExternal={vi.fn()} />);

    await screen.findByRole("alert");
    expect(screen.queryByTitle("Notes App")).toBeNull();
  });

  it("Given reload is clicked, When iframe is already loaded, Then OpenApp is re-invoked", async () => {
    wailsMocks.OpenApp.mockResolvedValue({
      kind: "program",
      url: "http://127.0.0.1:43120/",
    });

    render(<EmbeddedAppFrame app={makeApp()} onOpenExternal={vi.fn()} />);
    await screen.findByTitle("Notes App");
    expect(wailsMocks.OpenApp).toHaveBeenCalledTimes(1);

    await userEvent.click(
      screen.getByRole("button", { name: /重新加载|reload/i }),
    );
    await waitFor(() => expect(wailsMocks.OpenApp).toHaveBeenCalledTimes(2));
  });

  it("Given a remote program app with a composite id, When mounted, Then OpenApp receives the decoded raw id and deviceFingerprint", async () => {
    wailsMocks.OpenApp.mockResolvedValue({
      kind: "program",
      url: "http://127.0.0.1:52002/",
      isRemote: true,
    });

    render(
      <EmbeddedAppFrame
        app={makeApp({
          id: "sha256:dev-remote::notes-app",
          deviceFingerprint: "sha256:dev-remote",
        })}
        onOpenExternal={vi.fn()}
      />,
    );

    expect(wailsMocks.OpenApp).toHaveBeenCalledWith(
      "notes-app",
      "sha256:dev-remote",
    );
    expect(await screen.findByTitle("Notes App")).toHaveAttribute(
      "src",
      "http://127.0.0.1:52002/",
    );
  });
});
