import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

const wailsMocks = vi.hoisted(() => ({
  ListApps: vi.fn(),
  GetApp: vi.fn(),
  ListAppDevices: vi.fn(),
  ListAppAgents: vi.fn(),
  ControlApp: vi.fn(),
  DeleteApp: vi.fn(),
  UpdateApp: vi.fn(),
  SetAppSecrets: vi.fn(),
  GetAppLog: vi.fn(),
  AnswerAppAgentAccess: vi.fn(),
  ListAppSessions: vi.fn(),
  OpenApp: vi.fn(),
  GetAppShare: vi.fn(),
  UpdateAppShare: vi.fn(),
  RotateAppShare: vi.fn(),
  RefreshWebAppShare: vi.fn(),
  RegisterDirectoryApp: vi.fn(),
  SelectDirectory: vi.fn(),
}));

const listeners = vi.hoisted(
  () => new Map<string, Set<(...args: unknown[]) => void>>(),
);

vi.mock("../../../../../wailsjs/go/app/App", () => wailsMocks);
vi.mock("../../../../../wailsjs/runtime/runtime", () => ({
  BrowserOpenURL: vi.fn(),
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

import { AppsPage } from "../apps-page";

function emit(event: string, ...args: unknown[]) {
  for (const cb of listeners.get(event) ?? []) {
    cb(...args);
  }
}

function LocationProbe() {
  const loc = useLocation();
  return <div data-testid="location">{loc.pathname}</div>;
}

function renderAppsPage(
  initialPath: string | { pathname: string; state: unknown } = "/apps",
) {
  return render(
    <MemoryRouter initialEntries={[initialPath]}>
      <LocationProbe />
      <Routes>
        <Route path="/apps" element={<AppsPage />} />
        <Route path="/apps/:appId" element={<AppsPage />} />
        <Route path="/chat" element={<div>chat-page</div>} />
      </Routes>
    </MemoryRouter>,
  );
}

const WEB_APP = {
  id: "web-calc",
  name: "Unit Converter",
  description: "Convert sizes locally",
  kind: "web",
  state: "running",
  html: "<html><body><h1>Converter</h1></body></html>",
  source: { type: "file" },
};

const PROGRAM_APP = {
  id: "prog-dash",
  name: "Team Dashboard",
  description: "Live local metrics",
  kind: "program",
  state: "running",
  deviceFingerprint: "sha256:dev-1",
  deviceName: "Mac Studio",
  deviceOnline: true,
  source: { type: "directory", directory: "/Users/me/dash" },
};

beforeAll(() => {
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
  listeners.clear();
  wailsMocks.ListApps.mockResolvedValue([WEB_APP, PROGRAM_APP]);
  wailsMocks.ListAppDevices.mockResolvedValue([
    {
      fingerprint: "sha256:dev-1",
      name: "Mac Studio",
      online: true,
      isCurrent: true,
    },
  ]);
  wailsMocks.ListAppAgents.mockResolvedValue([
    { syncId: "ag-1", name: "Coder" },
  ]);
  wailsMocks.OpenApp.mockResolvedValue({
    kind: "program",
    url: "http://127.0.0.1:44210/",
  });
  wailsMocks.GetAppShare.mockResolvedValue({
    enabled: false,
    hasPassword: false,
    expiry: "7d",
    openCount: 0,
  });
  wailsMocks.UpdateAppShare.mockResolvedValue({
    enabled: true,
    url: "https://apps.example.com/s/xyz",
    hasPassword: false,
    expiry: "7d",
    openCount: 0,
  });
});

describe("AppsPage", () => {
  it("Given web and program apps, When opened from list, Then web app renders via SandboxFrame and program app renders via embedded iframe", async () => {
    renderAppsPage();

    expect(await screen.findByText("Unit Converter")).toBeInTheDocument();
    expect(screen.getByText("Team Dashboard")).toBeInTheDocument();

    // Open web app -> navigates to /apps/web-calc and mounts SandboxFrame
    await userEvent.click(screen.getByText("Unit Converter"));
    await waitFor(() =>
      expect(screen.getByTestId("location")).toHaveTextContent(
        "/apps/web-calc",
      ),
    );
    const webFrame = await screen.findByTitle("Unit Converter");
    expect(webFrame.tagName).toBe("IFRAME");
    expect(webFrame).toHaveAttribute("sandbox", "allow-scripts allow-forms");
    expect(webFrame.getAttribute("sandbox")).not.toContain("allow-same-origin");

    // Go back and open program app -> navigates to /apps/prog-dash and mounts EmbeddedAppFrame
    await userEvent.click(screen.getByRole("button", { name: /返回|Back/i }));
    await waitFor(() =>
      expect(screen.getByTestId("location")).toHaveTextContent("/apps"),
    );

    await userEvent.click(await screen.findByText("Team Dashboard"));
    await waitFor(() =>
      expect(screen.getByTestId("location")).toHaveTextContent(
        "/apps/prog-dash",
      ),
    );
    const progFrame = await screen.findByTitle("Team Dashboard");
    expect(progFrame.tagName).toBe("IFRAME");
    expect(progFrame).toHaveAttribute("src", "http://127.0.0.1:44210/");
  });

  it("Given AppsPage is open on an app detail, When Share is clicked and enabled, Then ShareDialog calls UpdateAppShare and shows the link", async () => {
    renderAppsPage("/apps/web-calc");

    await screen.findByTitle("Unit Converter");
    await userEvent.click(screen.getByRole("button", { name: /分享|Share/i }));

    const enableBtn = await screen.findByRole("button", {
      name: /开启分享|Enable sharing/i,
    });
    await userEvent.click(enableBtn);

    await waitFor(() =>
      expect(wailsMocks.UpdateAppShare).toHaveBeenCalledWith(
        "web-calc",
        "",
        expect.objectContaining({ enabled: true }),
      ),
    );
    expect(
      await screen.findByDisplayValue("https://apps.example.com/s/xyz"),
    ).toBeInTheDocument();
  });

  it("Given AppsPage is mounted, When apps:changed Wails event arrives, Then AppsView silently refreshes the app list", async () => {
    renderAppsPage();
    await screen.findByText("Unit Converter");
    expect(wailsMocks.ListApps).toHaveBeenCalledTimes(1);

    wailsMocks.ListApps.mockResolvedValue([
      WEB_APP,
      PROGRAM_APP,
      { ...WEB_APP, id: "web-new", name: "Freshly Synced App" },
    ]);

    act(() => {
      emit("apps:changed");
    });

    expect(await screen.findByText("Freshly Synced App")).toBeInTheDocument();
    expect(wailsMocks.ListApps).toHaveBeenCalledTimes(2);
  });

  it("Given a burst of apps:changed events while refresh is in-flight, Then refreshes coalesce to one running plus one queued", async () => {
    renderAppsPage();
    await screen.findByText("Unit Converter");
    expect(wailsMocks.ListApps).toHaveBeenCalledTimes(1);

    let resolveFirst!: (val: unknown[]) => void;
    let resolveSecond!: (val: unknown[]) => void;
    wailsMocks.ListApps.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveFirst = resolve;
        }),
    ).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveSecond = resolve;
        }),
    );

    // Emit 4 rapid events while the first refresh is still in-flight
    act(() => {
      emit("apps:changed");
      emit("apps:changed");
      emit("apps:changed");
      emit("apps:changed");
    });

    await waitFor(() => expect(wailsMocks.ListApps).toHaveBeenCalledTimes(2));

    await act(async () => {
      resolveFirst([WEB_APP, PROGRAM_APP]);
    });

    await waitFor(() => expect(wailsMocks.ListApps).toHaveBeenCalledTimes(3));

    await act(async () => {
      resolveSecond([
        WEB_APP,
        PROGRAM_APP,
        { ...WEB_APP, id: "web-coalesced", name: "Coalesced App" },
      ]);
    });

    expect(await screen.findByText("Coalesced App")).toBeInTheDocument();
    expect(wailsMocks.ListApps).toHaveBeenCalledTimes(3);
  });

  it("Given a deep link to a non-existent app, When apps finish loading, Then it redirects to /apps and displays a dismissible shared not-found notice", async () => {
    renderAppsPage("/apps/nonexistent-app");

    await waitFor(() =>
      expect(screen.getByTestId("location")).toHaveTextContent("/apps"),
    );
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toMatch(/App not found|未找到该应用/i);

    await userEvent.click(
      screen.getByRole("button", { name: /关闭|Dismiss|Close/i }),
    );
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("Given the same raw app id on local and remote devices, Then both render with distinct routes and market deep links resolve cleanly", async () => {
    const remoteSameId = {
      ...PROGRAM_APP,
      name: "Team Dashboard (Remote)",
      deviceFingerprint: "sha256:dev-remote",
      deviceName: "Build Box",
    };
    const remoteOnly = {
      ...PROGRAM_APP,
      id: "remote-only",
      name: "Remote Monitor",
      deviceFingerprint: "sha256:dev-remote",
      deviceName: "Build Box",
    };
    wailsMocks.ListApps.mockResolvedValue([
      WEB_APP,
      PROGRAM_APP,
      remoteSameId,
      remoteOnly,
    ]);
    wailsMocks.ListAppDevices.mockResolvedValue([
      {
        fingerprint: "sha256:dev-1",
        name: "Mac Studio",
        online: true,
        isCurrent: true,
      },
      {
        fingerprint: "sha256:dev-remote",
        name: "Build Box",
        online: true,
        isCurrent: false,
      },
    ]);

    const { unmount } = renderAppsPage();
    expect(
      await screen.findByText("Team Dashboard (Remote)"),
    ).toBeInTheDocument();
    expect(screen.getByText("Team Dashboard")).toBeInTheDocument();

    await userEvent.click(screen.getByText("Team Dashboard (Remote)"));
    await waitFor(() =>
      expect(screen.getByTestId("location")).toHaveTextContent(
        "/apps/sha256%3Adev-remote%3A%3Aprog-dash",
      ),
    );
    await screen.findByTitle("Team Dashboard (Remote)");
    expect(wailsMocks.OpenApp).toHaveBeenCalledWith(
      "prog-dash",
      "sha256:dev-remote",
      "embed",
    );
    unmount();

    // Composite deep link pointing at the local device resolves to the local app
    wailsMocks.OpenApp.mockClear();
    const { unmount: unmount2 } = renderAppsPage(
      "/apps/sha256%3Adev-1%3A%3Aprog-dash",
    );
    await screen.findByTitle("Team Dashboard");
    expect(wailsMocks.OpenApp).toHaveBeenCalledWith(
      "prog-dash",
      "sha256:dev-1",
      "embed",
    );
    unmount2();

    // Raw id deep link that uniquely matches a remote app resolves to that remote app
    wailsMocks.OpenApp.mockClear();
    renderAppsPage("/apps/remote-only");
    await screen.findByTitle("Remote Monitor");
    expect(wailsMocks.OpenApp).toHaveBeenCalledWith(
      "remote-only",
      "sha256:dev-remote",
      "embed",
    );
  });

  it("Given a link that names a tab, When it opens an app, Then that tab is shown; an unknown name is ignored", async () => {
    const link = (appTab: string) => ({
      pathname: "/apps/prog-dash",
      state: { appTab },
    });
    const view = renderAppsPage(link("settings"));
    expect(
      await screen.findByRole("tab", { name: "Settings" }),
    ).toHaveAttribute("aria-selected", "true");
    view.unmount();
    renderAppsPage(link("nowhere"));
    expect(await screen.findByRole("tab", { name: "App" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
  });
});
