import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { toast } from "sonner";

import { useChatAgentsStore, type AgentSlim } from "@/stores/chat-agents-store";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { useProjectListStore } from "@/stores/project-list-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import {
  clearLastAgentId,
  writeLastAgentId,
} from "@/stores/last-agent-persistence";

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
  GetAppShare: vi.fn(),
  UpdateAppShare: vi.fn(),
  RotateAppShare: vi.fn(),
  RefreshWebAppShare: vi.fn(),
  RegisterDirectoryApp: vi.fn(),
  SelectDirectory: vi.fn(),
}));

const runtimeMocks = vi.hoisted(() => ({
  BrowserOpenURL: vi.fn(),
}));

vi.mock("../../../../../wailsjs/go/app/App", () => wailsMocks);
vi.mock("../../../../../wailsjs/runtime/runtime", () => runtimeMocks);

import { createDesktopAppsPort } from "../apps-port-desktop";
import type { AppView } from "@agentre-hub/agentre-ui";

function makeProgramApp(overrides: Partial<AppView> = {}): AppView {
  return {
    id: "budget-tool",
    name: "Budget Tool",
    kind: "program",
    state: "running",
    deviceFingerprint: "sha256:dev-remote",
    deviceName: "Workstation",
    deviceOnline: true,
    source: {
      type: "directory",
      directory: "/Users/me/apps/budget-tool",
    },
    ...overrides,
  };
}

beforeEach(() => {
  vi.clearAllMocks();
  wailsMocks.ListAppDevices.mockResolvedValue([
    {
      fingerprint: "sha256:dev-local",
      name: "This Mac",
      online: true,
      isCurrent: true,
    },
    {
      fingerprint: "sha256:dev-remote",
      name: "Workstation",
      online: true,
      isCurrent: false,
    },
  ]);
  useChatTabsStore.setState({ tabs: [], activeTabId: null });
  useChatAgentsStore.setState({
    agents: [
      {
        id: 7,
        name: "Coder",
        avatarColor: "#000",
        icon: "",
        avatarDataUrl: "",
        backendType: "claudecode",
        chattable: true,
        sessionIds: [],
        sessionTotal: 0,
      } as unknown as AgentSlim,
      {
        id: 9,
        name: "Planner",
        avatarColor: "#111",
        icon: "",
        avatarDataUrl: "",
        backendType: "codex",
        chattable: true,
        sessionIds: [],
        sessionTotal: 0,
      } as unknown as AgentSlim,
    ],
    loading: false,
    error: null,
  });
  useProjectListStore.setState({
    projects: [
      {
        id: 42,
        name: "Budget",
        path: "/Users/me/apps/budget-tool",
        color: "#000",
        icon: "",
      },
    ],
    loading: false,
    error: null,
  });
  useSessionMetaStore.getState().__reset();
  clearLastAgentId();
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe("createDesktopAppsPort", () => {
  it("Given the same raw app id on local desktop and a remote agentred, When listed and controlled/updated/shared/deleted, Then each row has a distinct id and every Wails call targets its own device", async () => {
    const localApp = makeProgramApp({
      deviceFingerprint: "sha256:dev-local",
      deviceName: "This Mac",
    });
    const remoteApp = makeProgramApp({
      deviceFingerprint: "sha256:dev-remote",
      deviceName: "Workstation",
    });
    const webApp: AppView = {
      id: "web-1",
      name: "Web Calc",
      kind: "web",
      state: "running",
      source: { type: "file" },
    };
    wailsMocks.ListApps.mockResolvedValue([localApp, remoteApp, webApp]);
    wailsMocks.ControlApp.mockImplementation((id: string, fp: string) =>
      Promise.resolve(
        makeProgramApp({
          id,
          deviceFingerprint: fp || "sha256:dev-local",
          state: "stopped",
        }),
      ),
    );
    wailsMocks.UpdateApp.mockImplementation((id: string, fp: string) =>
      Promise.resolve(
        makeProgramApp({
          id,
          deviceFingerprint: fp || "sha256:dev-local",
          autostart: true,
        }),
      ),
    );
    wailsMocks.SetAppSecrets.mockResolvedValue(undefined);
    wailsMocks.GetAppLog.mockResolvedValue("started on :9000");
    wailsMocks.AnswerAppAgentAccess.mockImplementation(
      (id: string, fp: string) =>
        Promise.resolve(
          makeProgramApp({
            id,
            deviceFingerprint: fp || "sha256:dev-local",
          }),
        ),
    );
    wailsMocks.GetAppShare.mockResolvedValue({
      enabled: false,
      hasPassword: false,
      expiry: "7d",
      openCount: 0,
    });
    wailsMocks.UpdateAppShare.mockResolvedValue({
      enabled: true,
      url: "https://share.example/abc",
      hasPassword: true,
      expiry: "7d",
      openCount: 0,
    });
    wailsMocks.RotateAppShare.mockResolvedValue({
      enabled: true,
      url: "https://share.example/def",
      hasPassword: true,
      expiry: "7d",
      openCount: 0,
    });
    wailsMocks.RefreshWebAppShare.mockResolvedValue({
      enabled: true,
      url: "https://share.example/web",
      hasPassword: false,
      expiry: "never",
      openCount: 3,
      contentOutdated: false,
    });
    wailsMocks.DeleteApp.mockResolvedValue(undefined);

    const navigate = vi.fn();
    const port = createDesktopAppsPort({ navigate });

    const apps = await port.listApps();
    expect(apps.map((a) => a.id)).toEqual([
      "budget-tool",
      "sha256:dev-remote::budget-tool",
      "web-1",
    ]);

    const localId = apps[0].id;
    const remoteId = apps[1].id;

    // Control each row -> hits its own device and preserves encoded id on return
    const stoppedLocal = await port.controlApp(localId, "stop");
    expect(wailsMocks.ControlApp).toHaveBeenLastCalledWith(
      "budget-tool",
      "",
      "stop",
    );
    expect(stoppedLocal.id).toBe("budget-tool");

    const stoppedRemote = await port.controlApp(remoteId, "stop");
    expect(wailsMocks.ControlApp).toHaveBeenLastCalledWith(
      "budget-tool",
      "sha256:dev-remote",
      "stop",
    );
    expect(stoppedRemote.id).toBe("sha256:dev-remote::budget-tool");

    // Update each row
    await port.updateApp(localId, { autostart: true });
    expect(wailsMocks.UpdateApp).toHaveBeenLastCalledWith(
      "budget-tool",
      "",
      expect.objectContaining({ autostart: true }),
    );
    const updatedRemote = await port.updateApp(remoteId, { autostart: true });
    expect(wailsMocks.UpdateApp).toHaveBeenLastCalledWith(
      "budget-tool",
      "sha256:dev-remote",
      expect.objectContaining({ autostart: true }),
    );
    expect(updatedRemote.id).toBe("sha256:dev-remote::budget-tool");

    // Secrets, log, agent access
    await port.setAppSecrets(remoteId, { secrets: { API_KEY: "s3cr3t" } });
    expect(wailsMocks.SetAppSecrets).toHaveBeenLastCalledWith(
      "budget-tool",
      "sha256:dev-remote",
      { API_KEY: "s3cr3t" },
      [],
    );

    expect(await port.getAppLog(remoteId)).toBe("started on :9000");
    expect(wailsMocks.GetAppLog).toHaveBeenLastCalledWith(
      "budget-tool",
      "sha256:dev-remote",
    );

    const answeredRemote = await port.answerAgentAccess(remoteId, {
      allow: true,
      agentSyncIds: ["agent-1"],
    });
    expect(wailsMocks.AnswerAppAgentAccess).toHaveBeenLastCalledWith(
      "budget-tool",
      "sha256:dev-remote",
      true,
      ["agent-1"],
    );
    expect(answeredRemote.id).toBe("sha256:dev-remote::budget-tool");

    // Share each row
    await port.getAppShare?.(localId);
    expect(wailsMocks.GetAppShare).toHaveBeenLastCalledWith("budget-tool", "");
    await port.getAppShare?.(remoteId);
    expect(wailsMocks.GetAppShare).toHaveBeenLastCalledWith(
      "budget-tool",
      "sha256:dev-remote",
    );

    await port.updateAppShare(remoteId, {
      enabled: true,
      password: "secret12",
      expiry: "7d",
    });
    expect(wailsMocks.UpdateAppShare).toHaveBeenLastCalledWith(
      "budget-tool",
      "sha256:dev-remote",
      expect.objectContaining({
        enabled: true,
        password: "secret12",
        expiry: "7d",
      }),
    );

    await port.rotateAppShare(remoteId);
    expect(wailsMocks.RotateAppShare).toHaveBeenLastCalledWith(
      "budget-tool",
      "sha256:dev-remote",
    );

    await port.refreshWebAppShare?.("web-1");
    expect(wailsMocks.RefreshWebAppShare).toHaveBeenCalledWith("web-1");

    // Delete each row -> hits its own device
    await port.deleteApp(localId);
    expect(wailsMocks.DeleteApp).toHaveBeenLastCalledWith("budget-tool", "");
    await port.deleteApp(remoteId);
    expect(wailsMocks.DeleteApp).toHaveBeenLastCalledWith(
      "budget-tool",
      "sha256:dev-remote",
    );
  });

  it("Given Wails rejects with an agentre-app error, When port calls fail, Then error is localized with shared code and never leaks raw prefixes", async () => {
    wailsMocks.ControlApp.mockRejectedValue(
      new Error("agentre-app:app_device_offline raw dial tcp 10.0.0.2:7456"),
    );
    const port = createDesktopAppsPort({ navigate: vi.fn() });

    await expect(port.controlApp("x", "start")).rejects.toMatchObject({
      code: "device_offline",
    });
    try {
      await port.controlApp("x", "start");
    } catch (err) {
      expect((err as Error).message).not.toContain("agentre-app:");
      expect((err as Error).message).not.toContain("10.0.0.2");
    }
  });

  it("Given pickDirectory and registerDirectoryApp, When invoked, Then they delegate to SelectDirectory and RegisterDirectoryApp", async () => {
    wailsMocks.SelectDirectory.mockResolvedValueOnce("/tmp/my-app");
    wailsMocks.SelectDirectory.mockResolvedValueOnce("");
    const created = makeProgramApp({
      id: "my-app",
      name: "My App",
      deviceFingerprint: "sha256:dev-local",
    });
    wailsMocks.RegisterDirectoryApp.mockResolvedValue(created);

    const port = createDesktopAppsPort({ navigate: vi.fn() });
    expect(await port.pickDirectory?.()).toBe("/tmp/my-app");
    expect(await port.pickDirectory?.()).toBeNull();

    const res = await port.registerDirectoryApp?.({
      path: "/tmp/my-app",
      deviceFingerprint: "sha256:dev-local",
    });
    expect(res?.id).toBe("my-app");
    expect(wailsMocks.RegisterDirectoryApp).toHaveBeenCalledWith(
      expect.objectContaining({
        path: "/tmp/my-app",
        deviceFingerprint: "sha256:dev-local",
      }),
    );
  });

  it("Given createWithAgent / editWithAgent / fillComposerFromApp, When invoked, Then they open seeded new conversations with draft, working directory, or source badge and navigate to /chat", () => {
    writeLastAgentId(9);
    const navigate = vi.fn();
    const port = createDesktopAppsPort({ navigate });

    port.openMarket?.();
    expect(navigate).toHaveBeenLastCalledWith("/plugins?view=market&kind=app");

    port.createWithAgent?.();
    let tabs = useChatTabsStore.getState().tabs;
    expect(tabs).toHaveLength(1);
    expect(tabs[0].meta).toMatchObject({
      kind: "new",
      projectId: 0,
      agentId: 9,
      seed: { text: expect.any(String) },
    });
    expect(
      tabs[0].meta.kind === "new" ? tabs[0].meta.seed?.text.length : 0,
    ).toBeGreaterThan(0);
    expect(navigate).toHaveBeenLastCalledWith("/chat");

    // Local program app: matches local project path and pins execDevice to this machine's fingerprint
    const localApp = makeProgramApp({
      id: "budget-tool",
      deviceFingerprint: "sha256:dev-local",
      deviceName: "This Mac",
    });
    port.editWithAgent?.(localApp);
    tabs = useChatTabsStore.getState().tabs;
    expect(tabs).toHaveLength(2);
    expect(tabs[1].meta).toMatchObject({
      kind: "new",
      projectId: 42,
      agentId: 9,
      seed: {
        cwd: "/Users/me/apps/budget-tool",
        execDevice: "sha256:dev-local",
      },
    });
    expect(
      tabs[1].meta.kind === "new" ? tabs[1].meta.seed?.text : "",
    ).toContain("Budget Tool");
    expect(navigate).toHaveBeenLastCalledWith("/chat");

    // Remote agentred app: must NOT match a local project path even if the directory string is identical
    const remoteApp = makeProgramApp({
      id: "sha256:dev-remote::budget-tool",
      deviceFingerprint: "sha256:dev-remote",
      deviceName: "Workstation",
    });
    port.editWithAgent?.(remoteApp);
    tabs = useChatTabsStore.getState().tabs;
    expect(tabs).toHaveLength(3);
    expect(tabs[2].meta).toMatchObject({
      kind: "new",
      projectId: 0,
      agentId: 9,
      seed: {
        cwd: "/Users/me/apps/budget-tool",
        execDevice: "sha256:dev-remote",
      },
    });
    expect(navigate).toHaveBeenLastCalledWith("/chat");

    port.fillComposerFromApp?.({
      appId: "web-calc",
      appName: "Loan Calculator",
      text: "Monthly payment is $2,400",
    });
    tabs = useChatTabsStore.getState().tabs;
    expect(tabs).toHaveLength(4);
    expect(tabs[3].meta).toMatchObject({
      kind: "new",
      projectId: 0,
      agentId: 9,
      seed: {
        text: "Monthly payment is $2,400",
        source: "Loan Calculator",
      },
    });
    expect(navigate).toHaveBeenLastCalledWith("/chat");
  });

  it("Given no chattable agent exists, When createWithAgent runs, Then it notifies the user via toast and does not open a broken tab", () => {
    useChatAgentsStore.setState({ agents: [] });
    const toastError = vi.spyOn(toast, "error").mockImplementation(() => "");
    const navigate = vi.fn();
    const port = createDesktopAppsPort({ navigate });

    port.createWithAgent?.();
    expect(toastError).toHaveBeenCalledTimes(1);
    expect(useChatTabsStore.getState().tabs).toHaveLength(0);
    expect(navigate).not.toHaveBeenCalled();
  });

  it("Given openSession(conversationId), When resolved from listAppSessions or session-meta-store, Then it opens the chat tab and navigates to /chat", async () => {
    wailsMocks.ListAppSessions.mockResolvedValue([
      {
        conversationId: "conv-local-1",
        sessionId: 108,
        title: "Daily summary",
        state: "done",
      },
    ]);
    useSessionMetaStore.getState().setMeta(205, {
      agentId: 7,
      agentName: "Coder",
      agentColor: "#000",
      title: "Cached session",
      conversationId: "conv-cached-2",
    });

    const navigate = vi.fn();
    const port = createDesktopAppsPort({ navigate });

    await port.listAppSessions?.("budget-tool");
    port.openSession?.("conv-local-1");
    expect(useChatTabsStore.getState().tabs[0].meta).toEqual({
      kind: "session",
      sessionId: 108,
    });
    expect(navigate).toHaveBeenLastCalledWith("/chat");

    // Remote app started session: decodes composite id for ListAppSessions and opens a peer tab
    wailsMocks.ListAppSessions.mockResolvedValueOnce([
      {
        conversationId: "conv-remote-9",
        title: "Remote run",
        state: "running",
      },
    ]);
    await port.listAppSessions?.("sha256:dev-remote::budget-tool");
    expect(wailsMocks.ListAppSessions).toHaveBeenLastCalledWith(
      "budget-tool",
      "sha256:dev-remote",
    );
    port.openSession?.("conv-remote-9");
    let state = useChatTabsStore.getState();
    let activeTab = state.tabs.find((tab) => tab.id === state.activeTabId);
    expect(activeTab?.meta).toMatchObject({
      kind: "peer",
      fingerprint: "sha256:dev-remote",
      conversationId: "conv-remote-9",
    });

    port.openSession?.("conv-cached-2");
    state = useChatTabsStore.getState();
    activeTab = state.tabs.find((tab) => tab.id === state.activeTabId);
    expect(activeTab?.meta).toEqual({
      kind: "session",
      sessionId: 205,
    });
  });

  it("Given openExternalUrl, When given http(s) vs unsafe schemes, Then only http(s) URLs reach BrowserOpenURL", () => {
    const port = createDesktopAppsPort({ navigate: vi.fn() });

    port.openExternalUrl?.("https://example.com/docs");
    expect(runtimeMocks.BrowserOpenURL).toHaveBeenCalledWith(
      "https://example.com/docs",
    );

    port.openExternalUrl?.("javascript:alert(1)");
    port.openExternalUrl?.("file:///etc/passwd");
    expect(runtimeMocks.BrowserOpenURL).toHaveBeenCalledTimes(1);
  });

  it("Given backend AppView.reasonCode values, When normalized via listApps/getApp/controlApp, Then each non-empty reasonCode maps to the shared PluginErrorCode and empty reasonCode stays empty", async () => {
    wailsMocks.ListApps.mockResolvedValue([
      makeProgramApp({
        id: "a-timeout",
        deviceFingerprint: "sha256:dev-local",
        state: "failed",
        reasonCode: "start_timeout",
      }),
      makeProgramApp({
        id: "a-offline",
        deviceFingerprint: "sha256:dev-remote",
        deviceOnline: false,
        reasonCode: "app_device_offline",
      }),
      makeProgramApp({
        id: "a-manifest",
        deviceFingerprint: "sha256:dev-local",
        state: "failed",
        reasonCode: "app_invalid_manifest",
      }),
      makeProgramApp({
        id: "a-ok",
        deviceFingerprint: "sha256:dev-local",
        state: "running",
        reasonCode: "",
      }),
      makeProgramApp({
        id: "a-none",
        deviceFingerprint: "sha256:dev-local",
        state: "running",
      }),
    ]);
    wailsMocks.GetApp.mockResolvedValue(
      makeProgramApp({
        id: "a-failed",
        deviceFingerprint: "sha256:dev-local",
        state: "failed",
        reasonCode: "app_failed",
      }),
    );
    wailsMocks.ControlApp.mockResolvedValue(
      makeProgramApp({
        id: "a-crash",
        deviceFingerprint: "sha256:dev-local",
        state: "failed",
        reasonCode: "crash_loop",
      }),
    );

    const port = createDesktopAppsPort({ navigate: vi.fn() });
    const listed = await port.listApps();
    expect(listed.map((a) => [a.id, a.reasonCode])).toEqual([
      ["a-timeout", "app_start_timeout"],
      ["sha256:dev-remote::a-offline", "device_offline"],
      ["a-manifest", "manifest_invalid"],
      ["a-ok", ""],
      ["a-none", undefined],
    ]);

    const got = await port.getApp?.("a-failed");
    expect(got?.reasonCode).toBe("app_failed");

    const controlled = await port.controlApp("a-crash", "start");
    expect(controlled.reasonCode).toBe("crash_loop");
  });
});
