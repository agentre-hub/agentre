import "@testing-library/jest-dom/vitest";

import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, useLocation } from "react-router-dom";
import { beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

const events = vi.hoisted(() => new Map<string, Set<() => void>>());
vi.mock("@/../wailsjs/runtime/runtime", async () => ({
  ...(await vi.importActual("@/../wailsjs/runtime/runtime")),
  EventsOn: (name: string, cb: () => void) => {
    const set = events.get(name) ?? new Set();
    events.set(name, set.add(cb));
    return () => set.delete(cb);
  },
}));
const wails = vi.hoisted(() => ({
  ListApps: vi.fn(),
  ListAppDevices: vi.fn(),
  OpenApp: vi.fn(),
  ControlApp: vi.fn(),
  GetAppSetting: () => Promise.reject(new Error("nf")),
  WorkspaceFsWorkRoots: () => Promise.resolve([]),
  WorkspaceFsGitState: () => Promise.resolve({ notARepo: true }),
  WorkspaceFsGitChanges: () =>
    Promise.resolve({ notARepo: true, changes: [], baseRef: "" }),
  WorkspaceFsListDir: () =>
    Promise.resolve({ path: "/repo", entries: [], truncated: false }),
}));
vi.mock("@/../wailsjs/go/app/App", () => wails);
vi.mock("../../../../../wailsjs/go/app/App", () => wails);

import { KeepAliveProvider } from "@agentre-hub/agentre-ui";

import type { chat_svc } from "../../../../../wailsjs/go/models";
import { ChatContextToolWindows } from "../../chat-context-sidebar";
import {
  showOnly,
  stripButton,
} from "../../chat-context-sidebar/__tests__/tool-window-helpers";
import { desktopAppPanels } from "../desktop-app-panels";

const program = (over: object) => ({
  id: "vnc",
  name: "Remote desktop",
  kind: "program",
  state: "running",
  deviceFingerprint: "fp-mac",
  deviceName: "This Mac",
  deviceOnline: true,
  source: { type: "market", managed: true },
  panel: { defaultSlot: "rightTop", follow: true },
  ...over,
});
const ON_BUILD = { deviceFingerprint: "fp-build", deviceName: "Build box" };

function Where() {
  return <output data-testid="where">{JSON.stringify(useLocation())}</output>;
}
const where = () =>
  JSON.parse(screen.getByTestId("where").textContent!) as ReturnType<
    typeof useLocation
  >;

function page(session: Partial<chat_svc.ChatSessionDetail> | null, id = 1) {
  return (
    <MemoryRouter>
      <Where />
      <KeepAliveProvider>
        <ChatContextToolWindows
          key={id}
          sessionId={id}
          messages={[]}
          activeMessageId={null}
          onJumpToMessage={() => {}}
          projectId={session?.projectId}
          sessionInfo={{ session: session as chat_svc.ChatSessionDetail }}
        />
      </KeepAliveProvider>
    </MemoryRouter>
  );
}
const LOCAL = { deviceID: "", projectId: 7 };
const REMOTE = { deviceID: "fp-build", deviceName: "Build box", projectId: 7 };
const strip = () =>
  within(screen.getByRole("toolbar", { name: "Tool windows" }));

async function addRemoteDesktop() {
  const user = userEvent.setup();
  await user.click(stripButton("Add app"));
  await user.click(
    await screen.findByRole("button", { name: /Remote desktop/ }),
  );
}

beforeAll(() => {
  (
    window as unknown as {
      happyDOM: { settings: { disableIframePageLoading: boolean } };
    }
  ).happyDOM.settings.disableIframePageLoading = true;
});

beforeEach(() => {
  showOnly();
  for (const [scope, entries] of Object.entries(
    desktopAppPanels.getState().entries,
  )) {
    for (const e of entries) desktopAppPanels.remove(scope, e.app);
  }
  wails.ListApps.mockReset().mockResolvedValue([
    program({}),
    program(ON_BUILD),
  ]);
  wails.ListAppDevices.mockReset().mockResolvedValue([
    { fingerprint: "fp-mac", name: "This Mac", online: true, isCurrent: true },
    { fingerprint: "fp-build", name: "Build box", online: true },
  ]);
  wails.OpenApp.mockReset().mockResolvedValue({
    url: "http://a.localhost:1/",
    openId: "o1",
  });
});

describe("app panels in a desktop conversation", () => {
  it("Given a conversation on this computer, When an app is added, Then this computer's copy opens inside; a conversation elsewhere gets that device's copy", async () => {
    const view = render(page(LOCAL));
    await addRemoteDesktop();
    expect(await screen.findByTitle("Remote desktop · This Mac")).toBeVisible();
    expect(wails.OpenApp).toHaveBeenLastCalledWith("vnc", "fp-mac", "embed");

    view.rerender(page(REMOTE, 2));
    expect(
      await screen.findByTitle("Remote desktop · Build box"),
    ).toBeVisible();
    expect(wails.OpenApp).toHaveBeenLastCalledWith("vnc", "fp-build", "embed");
  });

  it("Given an app added in one project, Then another project and conversations without a project do not have it", async () => {
    const view = render(page(LOCAL));
    await addRemoteDesktop();
    expect(stripButton("Remote desktop")).toBeVisible();
    for (const [i, projectId] of [8, 0].entries()) {
      view.rerender(page({ ...LOCAL, projectId }, 10 + i));
      expect(
        strip().queryByRole("button", { name: "Remote desktop" }),
      ).toBeNull();
    }
    view.rerender(page(LOCAL, 20));
    expect(stripButton("Remote desktop")).toBeVisible();
  });

  it("Given a conversation still loading, Then nothing can be added to an unknown place", () => {
    render(page(null));
    expect(strip().queryByRole("button", { name: "Add app" })).toBeNull();
  });

  it("Given missing settings, When Configure is pressed, Then the apps page opens on that app's settings", async () => {
    wails.ListApps.mockResolvedValue([
      program({ ...ON_BUILD, state: "stopped", missingConfig: ["pw"] }),
    ]);
    render(page(REMOTE));
    await addRemoteDesktop();
    await userEvent.click(
      await screen.findByRole("button", { name: "Configure" }),
    );
    expect(decodeURIComponent(where().pathname)).toBe("/apps/fp-build::vnc");
    expect(where().state).toEqual({ appTab: "settings" });
  });

  it("When the market is chosen in the add list, Then it opens on apps", async () => {
    render(page(LOCAL));
    await userEvent.click(stripButton("Add app"));
    await userEvent.click(
      await screen.findByRole("button", { name: /market/i }),
    );
    expect(where().pathname + where().search).toBe(
      "/plugins?view=market&kind=app",
    );
  });

  it.each(["apps:changed", "remote.device.state", "remote.devices.changed"])(
    "Given an open panel, When %s arrives, Then the panel shows the new state",
    async (event) => {
      render(page(REMOTE));
      await addRemoteDesktop();
      await screen.findByTitle("Remote desktop · Build box");
      wails.ListAppDevices.mockResolvedValue([
        { fingerprint: "fp-build", name: "Build box", online: false },
      ]);
      act(() => events.get(event)?.forEach((cb) => cb()));
      await waitFor(() =>
        expect(screen.getByText("Build box is offline")).toBeVisible(),
      );
    },
  );
});
