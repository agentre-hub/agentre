import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
  MemoryRouter,
  Route,
  Routes,
  useLocation,
  useNavigate,
} from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

const runtimeMocks = vi.hoisted(() => {
  const listeners = new Map<string, Set<(payload?: unknown) => void>>();
  return {
    listeners,
    emit(name: string, payload?: unknown) {
      for (const fn of listeners.get(name) ?? []) fn(payload);
    },
    EventsOn: vi.fn((name: string, fn: (payload?: unknown) => void) => {
      let set = listeners.get(name);
      if (!set) {
        set = new Set();
        listeners.set(name, set);
      }
      set.add(fn);
      return () => {
        set?.delete(fn);
      };
    }),
    EventsOff: vi.fn(),
  };
});

vi.mock("../../../../wailsjs/runtime/runtime", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  EventsOn: runtimeMocks.EventsOn,
  EventsOff: runtimeMocks.EventsOff,
}));

const appMocks = vi.hoisted(() => ({
  ListAutomations: vi.fn(),
  GetAutomation: vi.fn(),
  CreateAutomation: vi.fn(),
  UpdateAutomation: vi.fn(),
  DeleteAutomation: vi.fn(),
  SetAutomationEnabled: vi.fn(),
  RunAutomationNow: vi.fn(),
  DryRunAutomation: vi.fn(),
  ListAutomationRuns: vi.fn(),
  ProbeInterpreters: vi.fn(),
  ListAutomationExecDevices: vi.fn(),
  GetAutomationWebhook: vi.fn(),
  RotateAutomationWebhook: vi.fn(),
  SetAutomationWebhookSecret: vi.fn(),
  ListEngineProfiles: vi.fn(),
  ListLLMProviders: vi.fn(),
  ListNewSessionCandidates: vi.fn(),
}));

vi.mock("../../../../wailsjs/go/app/App", () => appMocks);

const sonnerMocks = vi.hoisted(() => ({
  toast: {
    success: vi.fn(),
    info: vi.fn(),
    error: vi.fn(),
  },
}));
vi.mock("sonner", () => sonnerMocks);

const agentsState = vi.hoisted(() => ({
  agents: [
    {
      id: 11,
      name: "Reviewer",
      avatarColor: "agent-3",
      avatarIcon: "",
      avatarDataUrl: "",
      backendType: "claudecode",
      engineProfileId: 5,
      llmProviderKey: "anthropic",
      llmModelKey: "claude-sonnet",
      sessionIds: [],
    },
    {
      id: 12,
      name: "CEO Assistant",
      avatarColor: "agent-1",
      avatarIcon: "",
      avatarDataUrl: "",
      backendType: "codex",
      engineProfileId: 6,
      llmProviderKey: "openai",
      llmModelKey: "gpt-5",
      sessionIds: [],
    },
  ],
}));

vi.mock("@/hooks/use-chat-agents", () => ({
  useChatAgents: () => ({
    agents: agentsState.agents,
    loading: false,
    error: null,
    reload: vi.fn(),
  }),
}));

vi.mock("@/hooks/use-project-list", () => ({
  useProjectList: () => ({
    projects: [
      { id: 3, name: "demo-app", depth: 0, color: "agent-2", icon: "" },
    ],
    loading: false,
  }),
}));

const tabsStoreMocks = vi.hoisted(() => ({
  openSession: vi.fn(),
  openPeerTab: vi.fn(),
}));

vi.mock("@/stores/chat-tabs-store", () => ({
  useChatTabsStore: {
    getState: () => tabsStoreMocks,
  },
}));

const lastAgentMock = vi.hoisted(() => ({
  readLastAgentId: vi.fn<() => number | null>(() => 12),
}));
vi.mock("@/stores/last-agent-persistence", () => lastAgentMock);

import { RouteLeaveGuardProvider } from "@/lib/route-leave-guard";

import { AutomationsPage } from "../automations-page";
import {
  automationToDraft,
  automationToView,
  draftsEqual,
  draftToPreviewView,
  draftToSaveRequest,
  resolveIsCurrentExecDevice,
} from "../automations-page-model";

type AnyRecord = Record<string, unknown>;

const SELF_DEVICE = {
  fingerprint: "fp-self",
  name: "MacBook Pro",
  nameKnown: true,
  online: true,
  isCurrent: true,
};

const OTHER_DEVICE = {
  fingerprint: "fp-other",
  name: "Mac Studio",
  nameKnown: true,
  online: true,
  isCurrent: false,
};

function makeAutomation(over: AnyRecord = {}) {
  return {
    id: 1,
    syncId: "01AUTO1",
    name: "PR Review",
    enabled: true,
    executionDevice: SELF_DEVICE,
    schedule: {
      enabled: true,
      cron: "0 9 * * 1-5",
      timezone: "Asia/Shanghai",
    },
    webhookEnabled: false,
    source: {
      enabled: true,
      interpreter: "python",
      interpreterPath: "",
      script: "print('{\"items\":[]}')",
      env: [
        { key: "GH_TOKEN", value: "********", secret: true, missing: false },
      ],
    },
    action: {
      projectId: 3,
      agentId: 11,
      engineProfileId: 0,
      deviceFingerprint: "",
      llmProviderKey: "",
      llmModelKey: "",
      permissionMode: "",
      prompt: "Review these PRs:\n{{items}}",
    },
    nextRunAt: Date.now() + 3_600_000,
    lastCheckedAt: Date.now() - 60_000,
    lastRun: { status: "completed", at: Date.now() - 120_000 },
    ...over,
  };
}

function makeRun(over: AnyRecord = {}) {
  return {
    id: 101,
    status: "completed",
    trigger: "manual",
    firedAt: Date.now() - 60_000,
    startedAt: Date.now() - 59_000,
    finishedAt: Date.now() - 50_000,
    durationMs: 9000,
    items: [{ title: "PR #42", dedupeKey: "42" }],
    itemCount: 1,
    prompt: "Review these PRs:\n- PR #42",
    reason: "",
    session: {
      id: 77,
      conversationId: "conv-77",
      title: "PR Review · 12-14",
      deviceFingerprint: "fp-self",
      deviceName: "MacBook Pro",
    },
    ...over,
  };
}

function LocationProbe() {
  const loc = useLocation();
  return <span data-testid="loc">{loc.pathname}</span>;
}

function renderPage() {
  return render(
    <MemoryRouter initialEntries={["/automations"]}>
      <LocationProbe />
      <Routes>
        <Route path="/automations" element={<AutomationsPage />} />
        <Route path="/chat" element={<div>chat-destination</div>} />
      </Routes>
    </MemoryRouter>,
  );
}

/** 表单末尾那颗「保存」；有未保存修改时头部还有一颗同名的。 */
function formSaveButton() {
  return screen.getAllByRole("button", { name: "Save" }).at(-1)!;
}

beforeEach(() => {
  vi.clearAllMocks();
  runtimeMocks.listeners.clear();
  lastAgentMock.readLastAgentId.mockReturnValue(12);
  appMocks.ListAutomations.mockResolvedValue([makeAutomation()]);
  appMocks.ListAutomationExecDevices.mockResolvedValue([
    SELF_DEVICE,
    OTHER_DEVICE,
  ]);
  appMocks.ProbeInterpreters.mockResolvedValue([
    { key: "bash", path: "/bin/bash", installed: true },
    { key: "python", path: "/usr/bin/python3", installed: true },
    { key: "pwsh", path: "", installed: false },
  ]);
  appMocks.ListAutomationRuns.mockResolvedValue([makeRun()]);
  appMocks.GetAutomationWebhook.mockResolvedValue({
    url: "https://app.example/v1/automations/hook/tok123",
    hasSecret: false,
  });
  appMocks.RotateAutomationWebhook.mockResolvedValue({
    url: "https://app.example/v1/automations/hook/tok456",
    hasSecret: false,
  });
  appMocks.SetAutomationWebhookSecret.mockImplementation(
    (_id: number, secret: string) =>
      Promise.resolve({
        url: "https://app.example/v1/automations/hook/tok123",
        hasSecret: secret.length > 0,
      }),
  );
  appMocks.CreateAutomation.mockImplementation((req: AnyRecord) =>
    Promise.resolve(
      makeAutomation({
        id: 9,
        syncId: "01AUTO9",
        name: req.name,
        schedule: req.schedule,
        webhookEnabled: req.webhookEnabled,
        source: req.source,
        action: req.action,
        lastRun: null,
      }),
    ),
  );
  appMocks.UpdateAutomation.mockImplementation((req: AnyRecord) =>
    Promise.resolve(
      makeAutomation({
        id: req.id,
        name: req.name,
        enabled: req.enabled,
        schedule: req.schedule,
        webhookEnabled: req.webhookEnabled,
        source: req.source,
        action: req.action,
      }),
    ),
  );
  appMocks.DeleteAutomation.mockResolvedValue(undefined);
  appMocks.SetAutomationEnabled.mockImplementation(
    (id: number, enabled: boolean) =>
      Promise.resolve(makeAutomation({ id, enabled })),
  );
  appMocks.RunAutomationNow.mockResolvedValue({
    outcome: "started",
    runId: 200,
    status: "running",
    reason: "",
  });
  appMocks.DryRunAutomation.mockResolvedValue({
    exitCode: 0,
    durationMs: 120,
    timedOut: false,
    failed: false,
    reason: "",
    stdout: '{"items":[{"title":"PR #99","dedupeKey":"99"}]}',
    stderr: "",
    parseError: "",
    truncated: false,
    items: [{ title: "PR #99", dedupeKey: "99", seen: false }],
    newCount: 1,
    prompt: "Review these PRs:\n- PR #99",
  });
  appMocks.ListEngineProfiles.mockResolvedValue({
    items: [
      {
        id: 5,
        name: "Claude Default",
        type: "claudecode",
        llmProviderKey: "anthropic",
        llmModelKey: "claude-sonnet",
        defaultPermissionMode: "acceptEdits",
        active: true,
      },
    ],
  });
  appMocks.ListLLMProviders.mockResolvedValue({ items: [] });
  appMocks.ListNewSessionCandidates.mockResolvedValue({ devices: [] });
});

describe("AutomationsPage", () => {
  it("Given automations exist, When loaded, Then lists them, shows editor, runs tab, and opens local and remote sessions", async () => {
    const user = userEvent.setup();
    const localRun = makeRun({ id: 101 });
    const remoteRun = makeRun({
      id: 0,
      firedAt: Date.now() - 180_000,
      session: {
        id: 0,
        conversationId: "conv-remote-9",
        title: "Remote PR Review",
        deviceFingerprint: "fp-other",
        deviceName: "Mac Studio",
      },
    });
    appMocks.ListAutomationRuns.mockResolvedValue([localRun, remoteRun]);

    renderPage();

    expect(await screen.findByLabelText("Name")).toHaveValue("PR Review");
    expect(screen.getByLabelText("Execution device")).toBeInTheDocument();

    // Switch to Runs tab and open local session
    await user.click(screen.getByRole("tab", { name: /Runs/i }));
    expect(await screen.findByText("PR Review · 12-14")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Open session" }));
    expect(tabsStoreMocks.openSession).toHaveBeenCalledWith(77);
    expect(screen.getByTestId("loc")).toHaveTextContent("/chat");
  });

  it("Given a run from another execution device (session.id === 0), When Open session is clicked, Then opens a peer tab and navigates to /chat", async () => {
    const user = userEvent.setup();
    appMocks.ListAutomationRuns.mockResolvedValue([
      makeRun({
        id: 0,
        session: {
          id: 0,
          conversationId: "conv-remote-9",
          title: "Remote PR Review",
          deviceFingerprint: "fp-other",
          deviceName: "Mac Studio",
        },
      }),
    ]);

    renderPage();
    await screen.findByLabelText("Name");
    await user.click(screen.getByRole("tab", { name: /Runs/i }));
    await user.click(
      await screen.findByRole("button", { name: "Open session" }),
    );

    expect(tabsStoreMocks.openPeerTab).toHaveBeenCalledWith({
      fingerprint: "fp-other",
      conversationId: "conv-remote-9",
      title: "Remote PR Review",
      deviceName: "Mac Studio",
    });
    expect(screen.getByTestId("loc")).toHaveTextContent("/chat");
  });

  it("Given initial load fails, When user clicks Retry, Then recovers to ready state", async () => {
    const user = userEvent.setup();
    appMocks.ListAutomations.mockRejectedValueOnce(new Error("db busy"));

    renderPage();

    expect(
      await screen.findByText("Failed to load automations"),
    ).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByLabelText("Name")).toHaveValue("PR Review");
  });

  it("Given create is clicked, When draft is edited and saved, Then draft stays out of sidebar until saved and maps backend save errors to fields", async () => {
    const user = userEvent.setup();
    const existing = makeAutomation({ id: 1, name: "Existing Auto" });
    appMocks.ListAutomations.mockResolvedValue([existing]);
    renderPage();
    await screen.findByLabelText("Name");

    // Click create: draft is NOT in the sidebar list yet
    await user.click(screen.getByRole("button", { name: "New automation" }));
    const nameInput = await screen.findByLabelText("Name");
    expect(nameInput).toHaveValue("");
    // Default agent falls back to last-used agent (CEO Assistant, id 12)
    expect(screen.getByText("CEO Assistant")).toBeInTheDocument();
    expect(screen.getAllByText("Existing Auto")).toHaveLength(1);

    // Backend validation error on duplicate name maps to name field error
    appMocks.CreateAutomation.mockRejectedValueOnce(
      new Error("agentre-code:16015 Automation name already exists"),
    );
    await user.type(nameInput, "Existing Auto");
    await user.type(screen.getByLabelText("Prompt"), "Check today");
    await user.click(formSaveButton());

    expect(
      await screen.findByText("Automation name already exists"),
    ).toBeInTheDocument();
    expect(nameInput).toHaveAttribute("aria-invalid", "true");

    // Fix name and save -> created automation appears and is selected
    const created = makeAutomation({
      id: 9,
      name: "Daily Digest",
      action: { ...existing.action, agentId: 12, prompt: "Check today" },
    });
    appMocks.CreateAutomation.mockResolvedValueOnce(created);
    appMocks.ListAutomations.mockResolvedValue([existing, created]);

    await user.clear(nameInput);
    await user.type(nameInput, "Daily Digest");
    await user.click(formSaveButton());

    await waitFor(() => {
      expect(appMocks.CreateAutomation).toHaveBeenCalledTimes(2);
    });
    expect(await screen.findByLabelText("Name")).toHaveValue("Daily Digest");
    // Now in sidebar AND header
    expect(screen.getAllByText("Daily Digest").length).toBeGreaterThanOrEqual(
      2,
    );
  });

  it("Given unsaved edits, When Save in the header is clicked, Then it only saves and never runs", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.type(await screen.findByLabelText("Name"), " v2");

    const saveInHeader = within(
      screen.getByRole("button", { name: "Save & Run" }).parentElement!,
    ).getByRole("button", { name: "Save" });
    await user.click(saveInHeader);

    await waitFor(() => {
      expect(appMocks.UpdateAutomation).toHaveBeenCalledWith(
        expect.objectContaining({ name: "PR Review v2" }),
      );
    });
    expect(appMocks.RunAutomationNow).not.toHaveBeenCalled();
    await waitFor(() => {
      expect(
        screen.queryByRole("button", { name: "Save & Run" }),
      ).not.toBeInTheDocument();
    });
  });

  it("Given unsaved edits, When switching automation or receiving live refresh events, Then dirty guard prompts on leave and refresh does NOT overwrite unsaved edits", async () => {
    const user = userEvent.setup();
    const autoA = makeAutomation({ id: 1, name: "Alpha" });
    const autoB = makeAutomation({ id: 2, name: "Beta" });
    appMocks.ListAutomations.mockResolvedValue([autoA, autoB]);

    renderPage();
    const nameInput = await screen.findByLabelText("Name");
    expect(nameInput).toHaveValue("Alpha");

    await user.clear(nameInput);
    await user.type(nameInput, "Alpha Edited");

    // Live refresh from automation:changed and sync:applied must NOT overwrite draft
    appMocks.ListAutomations.mockResolvedValue([
      makeAutomation({ id: 1, name: "Alpha From Server" }),
      autoB,
    ]);
    await act(async () => {
      runtimeMocks.emit("automation:changed", { automationId: 1 });
      runtimeMocks.emit("sync:applied", ["automation"]);
    });
    await waitFor(() => {
      expect(
        screen.getAllByText("Alpha From Server").length,
      ).toBeGreaterThanOrEqual(1);
    });
    expect(screen.getByLabelText("Name")).toHaveValue("Alpha Edited");

    // Switching to Beta opens discard confirm; Keep editing preserves draft
    await user.click(screen.getByRole("button", { name: /Beta/i }));
    const dialog = await screen.findByRole("dialog");
    await user.click(
      within(dialog).getByRole("button", { name: "Keep editing" }),
    );
    expect(screen.getByLabelText("Name")).toHaveValue("Alpha Edited");

    // Clicking Beta again and confirming Discard switches to Beta
    await user.click(screen.getByRole("button", { name: /Beta/i }));
    const dialog2 = await screen.findByRole("dialog");
    await user.click(within(dialog2).getByRole("button", { name: "Discard" }));
    expect(await screen.findByLabelText("Name")).toHaveValue("Beta");
  });

  it("Given slow runs fetch for automation A, When user switches to B before A resolves, Then stale response for A is dropped", async () => {
    const user = userEvent.setup();
    const autoA = makeAutomation({ id: 1, name: "Alpha" });
    const autoB = makeAutomation({ id: 2, name: "Beta" });
    appMocks.ListAutomations.mockResolvedValue([autoA, autoB]);

    let resolveRunsA!: (runs: unknown[]) => void;
    appMocks.ListAutomationRuns.mockImplementation((id: number) => {
      if (id === 1) {
        return new Promise((res) => {
          resolveRunsA = res;
        });
      }
      return Promise.resolve([
        makeRun({
          id: 202,
          prompt: "Beta Prompt",
          session: {
            id: 88,
            conversationId: "conv-88",
            title: "Beta Session",
            deviceFingerprint: "fp-self",
            deviceName: "MacBook Pro",
          },
        }),
      ]);
    });

    renderPage();
    await screen.findByLabelText("Name");

    // Immediately switch to Beta before Alpha's runs resolve
    await user.click(screen.getByRole("button", { name: /Beta/i }));
    await user.click(screen.getByRole("tab", { name: /Runs/i }));
    expect(await screen.findByText("Beta Session")).toBeInTheDocument();

    // Now resolve stale Alpha runs
    await act(async () => {
      resolveRunsA([
        makeRun({
          id: 101,
          session: {
            id: 77,
            conversationId: "conv-77",
            title: "Stale Alpha Session",
            deviceFingerprint: "fp-self",
            deviceName: "MacBook Pro",
          },
        }),
      ]);
    });

    expect(screen.getByText("Beta Session")).toBeInTheDocument();
    expect(screen.queryByText("Stale Alpha Session")).not.toBeInTheDocument();
  });

  it("Given dirty edits, When Save & Run is clicked, Then saves first, runs, reveals new run, and toasts each outcome appropriately", async () => {
    const user = userEvent.setup();
    renderPage();
    const nameInput = await screen.findByLabelText("Name");
    await user.type(nameInput, " v2");

    // Header button becomes Save & Run
    const runBtn = screen.getByRole("button", { name: "Save & Run" });
    const newRun = makeRun({
      id: 300,
      status: "running",
      session: {
        id: 99,
        conversationId: "conv-99",
        title: "Fresh Run Session",
        deviceFingerprint: "fp-self",
        deviceName: "MacBook Pro",
      },
    });
    appMocks.ListAutomationRuns.mockResolvedValue([newRun]);

    await user.click(runBtn);

    await waitFor(() => {
      expect(appMocks.UpdateAutomation).toHaveBeenCalledTimes(1);
      expect(appMocks.RunAutomationNow).toHaveBeenCalledWith(1);
    });
    expect(sonnerMocks.toast.success).toHaveBeenCalled();

    // New run appears in Runs tab without manual refresh
    await user.click(screen.getByRole("tab", { name: /Runs/i }));
    expect(await screen.findByText("Fresh Run Session")).toBeInTheDocument();
  });

  it.each([
    {
      name: "no_items",
      result: { outcome: "no_items", runId: 0, status: "no_items", reason: "" },
      method: "info" as const,
      expectedText: /no new items/i,
    },
    {
      name: "queued",
      result: { outcome: "queued", runId: 5, status: "queued", reason: "" },
      method: "info" as const,
      expectedText: /queued/i,
    },
    {
      name: "merged",
      result: { outcome: "merged", runId: 5, status: "queued", reason: "" },
      method: "info" as const,
      expectedText: /merged/i,
    },
    {
      name: "sent online",
      result: {
        outcome: "sent",
        runId: 0,
        status: "sent",
        reason: "",
        deviceName: "Mac Studio",
        deviceOnline: true,
      },
      method: "success" as const,
      expectedText: /sent to mac studio/i,
    },
    {
      name: "sent offline",
      result: {
        outcome: "sent",
        runId: 0,
        status: "sent",
        reason: "",
        deviceName: "Mac Studio",
        deviceOnline: false,
      },
      method: "info" as const,
      expectedText: /offline.*24 hours/i,
    },
  ])(
    "Given RunAutomationNow returns $name, When Run now is clicked, Then shows expected toast",
    async ({ result, method, expectedText }) => {
      const user = userEvent.setup();
      appMocks.RunAutomationNow.mockResolvedValueOnce(result);

      renderPage();
      await screen.findByLabelText("Name");
      await user.click(screen.getByRole("button", { name: "Run now" }));

      await waitFor(() => {
        expect(sonnerMocks.toast[method]).toHaveBeenCalledWith(
          expect.stringMatching(expectedText),
        );
      });
    },
  );

  it("Given RunAutomationNow returns script_failed or dispatch_failed, Then shows error toast with action pointing at the run log", async () => {
    const user = userEvent.setup();
    appMocks.RunAutomationNow.mockResolvedValueOnce({
      outcome: "script_failed",
      runId: 12,
      status: "script_failed",
      reason: "exit code 1",
    });

    renderPage();
    await screen.findByLabelText("Name");
    await user.click(screen.getByRole("button", { name: "Run now" }));

    await waitFor(() => {
      expect(sonnerMocks.toast.error).toHaveBeenCalledWith(
        expect.stringMatching(/script failed/i),
        expect.objectContaining({
          description: "exit code 1",
          action: expect.objectContaining({
            label: "View runs",
            onClick: expect.any(Function),
          }),
        }),
      );
    });

    // Clicking the toast action opens the Runs tab
    const [, options] = sonnerMocks.toast.error.mock.calls[0];
    act(() => {
      options.action.onClick();
    });
    expect(await screen.findByText("PR Review · 12-14")).toBeInTheDocument();
  });

  it("Given automation runs on another execution device, Then dry run is disabled with explanation and secrets are readonly", async () => {
    appMocks.ListAutomations.mockResolvedValue([
      makeAutomation({ executionDevice: OTHER_DEVICE }),
    ]);

    renderPage();
    await screen.findByLabelText("Name");

    const dryRunBtn = screen.getByRole("button", { name: "Dry run" });
    expect(dryRunBtn).toBeDisabled();
    expect(
      screen.getByText(
        /only available on the execution device \(Mac Studio\)/i,
      ),
    ).toBeInTheDocument();
    expect(screen.getByText("Stored only on Mac Studio")).toBeInTheDocument();
    expect(screen.queryByText("Not set")).not.toBeInTheDocument();
  });

  it("Given automation runs on this execution device, When Dry run is clicked, Then runs DryRunAutomation and displays items and prompt", async () => {
    const user = userEvent.setup();
    renderPage();
    await screen.findByLabelText("Name");

    await user.click(screen.getByRole("button", { name: "Dry run" }));

    await waitFor(() => {
      expect(appMocks.DryRunAutomation).toHaveBeenCalledTimes(1);
    });
    expect(await screen.findByText("PR #99")).toBeInTheDocument();
  });

  it("Given desktop is logged out (execDevices === null), Then hides execution device dropdown and disables webhook with login reason", async () => {
    appMocks.ListAutomationExecDevices.mockResolvedValue(null);
    appMocks.ListAutomations.mockResolvedValue([
      makeAutomation({ executionDevice: null }),
    ]);

    renderPage();
    await screen.findByLabelText("Name");

    expect(screen.queryByLabelText("Execution device")).not.toBeInTheDocument();
    expect(screen.getByRole("switch", { name: "Webhook" })).toBeDisabled();
    expect(screen.getByText("Sign in to enable Webhook")).toBeInTheDocument();
    // Dry run is still available locally when logged out
    expect(screen.getByRole("button", { name: "Dry run" })).toBeEnabled();
  });

  it("Given the device list read fails after a successful one, Then the previous list stays and no device is called removed", async () => {
    renderPage();
    await screen.findByLabelText("Name");
    expect(screen.getByLabelText("Execution device")).toHaveTextContent(
      "MacBook Pro",
    );

    appMocks.ListAutomationExecDevices.mockRejectedValue(
      new Error("devices boom"),
    );
    await act(async () => {
      runtimeMocks.emit("remote.device.state");
    });
    await waitFor(() =>
      expect(appMocks.ListAutomationExecDevices).toHaveBeenCalledTimes(2),
    );

    // 读不到只是「不知道」：上一次那份还在，下拉与头部都不因此改口。
    expect(screen.getByLabelText("Execution device")).toHaveTextContent(
      "MacBook Pro",
    );
    expect(
      screen.queryByText(
        "The execution device was removed. Choose another one.",
      ),
    ).toBeNull();
  });

  it("Given webhook is enabled while logged in, When viewed, rotated, and secret updated, Then calls webhook bindings", async () => {
    const user = userEvent.setup();
    appMocks.ListAutomations.mockResolvedValue([
      makeAutomation({ webhookEnabled: true }),
    ]);

    renderPage();
    expect(
      await screen.findByText("https://app.example/v1/automations/hook/tok123"),
    ).toBeInTheDocument();

    // Rotate with confirmation
    await user.click(screen.getByRole("button", { name: "Regenerate" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(
      within(dialog).getByRole("button", { name: "Regenerate" }),
    );
    expect(
      await screen.findByText("https://app.example/v1/automations/hook/tok456"),
    ).toBeInTheDocument();

    // Set signing secret
    await user.click(
      screen.getByRole("button", { name: "Set signing secret" }),
    );
    fireEvent.change(screen.getByPlaceholderText("Enter signing secret"), {
      target: { value: "top-secret" },
    });
    await user.click(screen.getByRole("button", { name: "Save secret" }));
    await waitFor(() => {
      expect(appMocks.SetAutomationWebhookSecret).toHaveBeenCalledWith(
        1,
        "top-secret",
      );
    });
  });

  it("Given toggle and delete actions, When invoked, Then updates state cleanly", async () => {
    const user = userEvent.setup();
    renderPage();
    await screen.findByLabelText("Name");

    await user.click(screen.getByRole("button", { name: "Disable" }));
    await waitFor(() => {
      expect(appMocks.SetAutomationEnabled).toHaveBeenCalledWith(1, false);
    });

    appMocks.ListAutomations.mockResolvedValue([]);
    await user.click(screen.getByRole("button", { name: "More actions" }));
    await user.click(await screen.findByRole("menuitem", { name: "Delete" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Delete" }));

    await waitFor(() => {
      expect(appMocks.DeleteAutomation).toHaveBeenCalledWith(1);
    });
    expect(
      (await screen.findAllByText("No automations yet")).length,
    ).toBeGreaterThanOrEqual(1);
  });

  it("Given a dry run is in flight on automation A, When switching to automation B, Then dry run is no longer stuck running and late A result is dropped", async () => {
    const user = userEvent.setup();
    const autoA = makeAutomation({ id: 1, name: "Alpha" });
    const autoB = makeAutomation({ id: 2, name: "Beta" });
    appMocks.ListAutomations.mockResolvedValue([autoA, autoB]);

    let resolveDryRunA!: (res: unknown) => void;
    appMocks.DryRunAutomation.mockImplementationOnce(
      () =>
        new Promise((res) => {
          resolveDryRunA = res;
        }),
    );

    renderPage();
    await screen.findByLabelText("Name");

    // Start dry run on Alpha; button enters disabled/running state
    await user.click(screen.getByRole("button", { name: "Dry run" }));
    expect(screen.getByRole("button", { name: "Dry run" })).toBeDisabled();

    // Switch to Beta while Alpha's dry run is still pending
    await user.click(screen.getByRole("button", { name: /Beta/i }));
    expect(await screen.findByLabelText("Name")).toHaveValue("Beta");
    expect(screen.getByRole("button", { name: "Dry run" })).toBeEnabled();

    // Late resolution of Alpha's dry run must neither re-lock Beta nor show Alpha's items
    await act(async () => {
      resolveDryRunA({
        exitCode: 0,
        durationMs: 90,
        timedOut: false,
        failed: false,
        reason: "",
        stdout: "{}",
        stderr: "",
        parseError: "",
        truncated: false,
        items: [{ title: "Stale Alpha Item", dedupeKey: "a1", seen: false }],
        newCount: 1,
        prompt: "Stale prompt",
      });
    });
    expect(screen.getByRole("button", { name: "Dry run" })).toBeEnabled();
    expect(screen.queryByText("Stale Alpha Item")).not.toBeInTheDocument();
  });

  it("Given unsaved edits on the selected automation, When deleted while automation:changed supersedes the delete refresh, Then moves cleanly to the next automation without keeping the deleted draft", async () => {
    const user = userEvent.setup();
    const autoA = makeAutomation({ id: 1, name: "Alpha" });
    const autoB = makeAutomation({ id: 2, name: "Beta" });
    appMocks.ListAutomations.mockResolvedValueOnce([autoA, autoB]);

    renderPage();
    const nameInput = await screen.findByLabelText("Name");
    await user.type(nameInput, " Unsaved");
    expect(nameInput).toHaveValue("Alpha Unsaved");

    // Control the two concurrent ListAutomations refreshes:
    // 1) handleDelete's refreshList starts first
    // 2) automation:changed arrives immediately after, superseding listReqRef
    let resolveDeleteRefresh!: (items: unknown[]) => void;
    let resolveEventRefresh!: (items: unknown[]) => void;
    let listCall = 0;
    appMocks.ListAutomations.mockImplementation(() => {
      listCall += 1;
      if (listCall === 1) {
        return new Promise((res) => {
          resolveDeleteRefresh = res;
        });
      }
      return new Promise((res) => {
        resolveEventRefresh = res;
      });
    });

    await user.click(screen.getByRole("button", { name: "More actions" }));
    await user.click(await screen.findByRole("menuitem", { name: "Delete" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Delete" }));

    await waitFor(() => {
      expect(listCall).toBe(1);
    });

    // automation:changed fires after handleDelete's refresh started, superseding it
    act(() => {
      runtimeMocks.emit("automation:changed", { automationId: 1 });
    });
    await waitFor(() => {
      expect(listCall).toBe(2);
    });

    await act(async () => {
      resolveEventRefresh([autoB]);
      resolveDeleteRefresh([autoB]);
    });

    expect(await screen.findByLabelText("Name")).toHaveValue("Beta");
    expect(sonnerMocks.toast.info).not.toHaveBeenCalledWith(
      expect.stringMatching(/another device/i),
    );
  });

  it("Given the user is still waiting on the runs load, When a silent background refresh supersedes it and fails, Then the run log ends in the failed state instead of loading forever", async () => {
    const user = userEvent.setup();
    let resolveInitial!: (runs: unknown[]) => void;
    appMocks.ListAutomationRuns.mockImplementationOnce(
      () =>
        new Promise((res) => {
          resolveInitial = res;
        }),
    );

    renderPage();
    await screen.findByLabelText("Name");
    await user.click(screen.getByRole("tab", { name: /Runs/i }));
    expect(await screen.findByText("Loading runs...")).toBeInTheDocument();

    // 后台静默刷新顶掉了用户正在等的那次加载,而且它自己失败了:谁也不能把它丢在加载中。
    appMocks.ListAutomationRuns.mockRejectedValueOnce(new Error("transient"));
    await act(async () => {
      runtimeMocks.emit("automation:changed", { automationId: 1 });
    });

    expect(await screen.findByText("Failed to load runs")).toBeInTheDocument();
    expect(screen.queryByText("Loading runs...")).not.toBeInTheDocument();

    // 迟到的旧响应不能把已经交出的失败态翻回去。
    await act(async () => {
      resolveInitial([makeRun()]);
    });
    expect(screen.getByText("Failed to load runs")).toBeInTheDocument();
  });

  it("Given runs are already displayed, When a silent background refresh fails, Then keeps the existing run log instead of showing the error state", async () => {
    const user = userEvent.setup();
    renderPage();
    await screen.findByLabelText("Name");

    await user.click(screen.getByRole("tab", { name: /Runs/i }));
    expect(await screen.findByText("PR Review · 12-14")).toBeInTheDocument();

    // Background silent refresh rejects
    appMocks.ListAutomationRuns.mockRejectedValueOnce(new Error("transient"));
    await act(async () => {
      runtimeMocks.emit("automation:changed", { automationId: 1 });
    });

    // Existing run log stays visible; no error notice replaces it
    await waitFor(() => {
      expect(appMocks.ListAutomationRuns).toHaveBeenCalledTimes(2);
    });
    expect(screen.getByText("PR Review · 12-14")).toBeInTheDocument();
    expect(screen.queryByText("Failed to load runs")).not.toBeInTheDocument();
  });

  it("Given initial ListAutomations is pending, When automation:changed fires and refresh resolves before initial load, Then leaves loading with newest list, selects first automation, and keeps initial exec devices and interpreters", async () => {
    const staleOld = makeAutomation({ id: 10, name: "Stale Initial" });
    const freshFirst = makeAutomation({ id: 20, name: "Fresh First" });
    const freshSecond = makeAutomation({ id: 21, name: "Fresh Second" });

    let resolveInitial!: (items: unknown[]) => void;
    let resolveRefresh!: (items: unknown[]) => void;
    let listCall = 0;
    appMocks.ListAutomations.mockImplementation(() => {
      listCall += 1;
      if (listCall === 1) {
        return new Promise((res) => {
          resolveInitial = res;
        });
      }
      return new Promise((res) => {
        resolveRefresh = res;
      });
    });

    renderPage();
    expect(
      await screen.findByText("Loading automations..."),
    ).toBeInTheDocument();
    await waitFor(() => {
      expect(listCall).toBe(1);
    });

    // 首次加载未完成前收到推送事件，触发后台刷新并递增 listReqRef。
    act(() => {
      runtimeMocks.emit("automation:changed");
    });
    await waitFor(() => {
      expect(listCall).toBe(2);
    });

    // 先让后台刷新返回最新列表，再让较早的首次请求迟到返回旧列表。
    await act(async () => {
      resolveRefresh([freshFirst, freshSecond]);
    });
    await act(async () => {
      resolveInitial([staleOld]);
    });

    expect(await screen.findByLabelText("Name")).toHaveValue("Fresh First");
    expect(
      screen.queryByText("Loading automations..."),
    ).not.toBeInTheDocument();
    const sidebar = screen.getByRole("complementary");
    expect(
      within(sidebar).getByRole("button", { name: /Fresh First/ }),
    ).toHaveAttribute("aria-current", "true");
    expect(
      within(sidebar).getByRole("button", { name: /Fresh Second/ }),
    ).toBeInTheDocument();
    expect(screen.queryByText("Stale Initial")).not.toBeInTheDocument();

    // 首次加载除列表之外的工作（执行设备清单、解释器探测、首项运行记录）均已生效。
    expect(appMocks.ListAutomationExecDevices).toHaveBeenCalledTimes(1);
    expect(appMocks.ProbeInterpreters).toHaveBeenCalledTimes(1);
    expect(await screen.findByLabelText("Execution device")).toHaveTextContent(
      "MacBook Pro",
    );
    await waitFor(() => {
      expect(appMocks.ListAutomationRuns).toHaveBeenCalledWith(20, 200);
    });
  });

  it("Given initial ListAutomations is pending, When automation:changed fires and initial load resolves before refresh, Then leaves loading with newest list, selects first automation, and keeps initial exec devices and interpreters", async () => {
    const staleOld = makeAutomation({ id: 10, name: "Stale Initial" });
    const freshFirst = makeAutomation({ id: 20, name: "Fresh First" });
    const freshSecond = makeAutomation({ id: 21, name: "Fresh Second" });

    let resolveInitial!: (items: unknown[]) => void;
    let resolveRefresh!: (items: unknown[]) => void;
    let listCall = 0;
    appMocks.ListAutomations.mockImplementation(() => {
      listCall += 1;
      if (listCall === 1) {
        return new Promise((res) => {
          resolveInitial = res;
        });
      }
      return new Promise((res) => {
        resolveRefresh = res;
      });
    });

    renderPage();
    expect(
      await screen.findByText("Loading automations..."),
    ).toBeInTheDocument();
    await waitFor(() => {
      expect(listCall).toBe(1);
    });

    act(() => {
      runtimeMocks.emit("automation:changed");
    });
    await waitFor(() => {
      expect(listCall).toBe(2);
    });

    // 先让已被顶掉的首次请求返回旧列表（不应把旧列表刷到界面），再让较新的刷新返回。
    await act(async () => {
      resolveInitial([staleOld]);
    });
    expect(screen.queryByText("Stale Initial")).not.toBeInTheDocument();

    await act(async () => {
      resolveRefresh([freshFirst, freshSecond]);
    });

    expect(await screen.findByLabelText("Name")).toHaveValue("Fresh First");
    expect(
      screen.queryByText("Loading automations..."),
    ).not.toBeInTheDocument();
    const sidebar = screen.getByRole("complementary");
    expect(
      within(sidebar).getByRole("button", { name: /Fresh First/ }),
    ).toHaveAttribute("aria-current", "true");
    expect(
      within(sidebar).getByRole("button", { name: /Fresh Second/ }),
    ).toBeInTheDocument();
    expect(screen.queryByText("Stale Initial")).not.toBeInTheDocument();

    expect(appMocks.ListAutomationExecDevices).toHaveBeenCalledTimes(1);
    expect(appMocks.ProbeInterpreters).toHaveBeenCalledTimes(1);
    expect(await screen.findByLabelText("Execution device")).toHaveTextContent(
      "MacBook Pro",
    );
    await waitFor(() => {
      expect(appMocks.ListAutomationRuns).toHaveBeenCalledWith(20, 200);
    });
  });

  it("Given initial ListAutomations is pending, When a background refresh supersedes it and rejects, Then shows load failure instead of loading forever and ignores the stale initial response", async () => {
    let resolveInitial!: (items: unknown[]) => void;
    appMocks.ListAutomations.mockImplementationOnce(
      () =>
        new Promise((res) => {
          resolveInitial = res;
        }),
    );

    renderPage();
    expect(
      await screen.findByText("Loading automations..."),
    ).toBeInTheDocument();

    // 后台刷新顶掉了首次加载且自身失败，页面必须给出失败态而不是永久停在加载中。
    appMocks.ListAutomations.mockRejectedValueOnce(new Error("transient"));
    await act(async () => {
      runtimeMocks.emit("automation:changed");
    });

    expect(
      await screen.findByText("Failed to load automations"),
    ).toBeInTheDocument();
    expect(
      screen.queryByText("Loading automations..."),
    ).not.toBeInTheDocument();

    // 迟到的旧首次响应不能把失败态翻回旧列表。
    await act(async () => {
      resolveInitial([makeAutomation({ id: 10, name: "Stale Initial" })]);
    });
    expect(screen.getByText("Failed to load automations")).toBeInTheDocument();
    expect(screen.queryByText("Stale Initial")).not.toBeInTheDocument();
  });

  it("Given automations are already loaded, When a background refresh rejects, Then keeps the existing list without switching to failed state", async () => {
    renderPage();
    expect(await screen.findByLabelText("Name")).toHaveValue("PR Review");

    appMocks.ListAutomations.mockRejectedValueOnce(new Error("transient"));
    await act(async () => {
      runtimeMocks.emit("automation:changed");
    });

    await waitFor(() => {
      expect(appMocks.ListAutomations).toHaveBeenCalledTimes(2);
    });
    expect(screen.getByLabelText("Name")).toHaveValue("PR Review");
    expect(
      screen.queryByText("Failed to load automations"),
    ).not.toBeInTheDocument();
  });

  it("Given the selected automation has unsaved edits, When it is deleted on another device during refresh, Then notifies the user and moves on to the next automation", async () => {
    const user = userEvent.setup();
    const autoA = makeAutomation({ id: 1, name: "Alpha" });
    const autoB = makeAutomation({ id: 2, name: "Beta" });
    appMocks.ListAutomations.mockResolvedValue([autoA, autoB]);

    renderPage();
    const nameInput = await screen.findByLabelText("Name");
    await user.type(nameInput, " Local Edit");
    expect(nameInput).toHaveValue("Alpha Local Edit");

    // Sync arrives without Alpha (deleted on another device)
    appMocks.ListAutomations.mockResolvedValue([autoB]);
    await act(async () => {
      runtimeMocks.emit("sync:applied", ["automation"]);
    });

    await waitFor(() => {
      expect(sonnerMocks.toast.info).toHaveBeenCalledWith(
        expect.stringMatching(/deleted on another device/i),
      );
    });
    expect(await screen.findByLabelText("Name")).toHaveValue("Beta");
  });

  it("Given a data source with script, interpreter, path and secret env, When toggled off and back on, Then all contents are kept and dirty clears", async () => {
    const user = userEvent.setup();
    appMocks.ListAutomations.mockResolvedValue([
      makeAutomation({
        source: {
          enabled: true,
          interpreter: "python",
          interpreterPath: "/opt/bin/python3",
          script: "print('{\"items\":[]}')",
          env: [
            {
              key: "GH_TOKEN",
              value: "********",
              secret: true,
              missing: false,
            },
          ],
        },
      }),
    ]);

    renderPage();
    await screen.findByLabelText("Name");
    expect(screen.getByLabelText("Script")).toHaveValue(
      "print('{\"items\":[]}')",
    );

    const sourceSwitch = screen.getByRole("switch", {
      name: "Data source script",
    });
    await user.click(sourceSwitch);
    expect(screen.queryByLabelText("Script")).not.toBeInTheDocument();
    expect(screen.getByText("Disabled")).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Save & Run" }),
    ).toBeInTheDocument();

    await user.click(sourceSwitch);
    expect(screen.getByLabelText("Script")).toHaveValue(
      "print('{\"items\":[]}')",
    );
    expect(screen.getByLabelText("Binary path")).toHaveValue(
      "/opt/bin/python3",
    );
    expect(screen.getByDisplayValue("GH_TOKEN")).toBeInTheDocument();
    expect(screen.getByDisplayValue("********")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Run now" })).toBeInTheDocument();
  });

  it("Given a data source is turned off and saved, When reloaded and toggled back on, Then script, interpreter, path and secret placeholder survive", async () => {
    const user = userEvent.setup();
    const initial = makeAutomation({
      source: {
        enabled: true,
        interpreter: "python",
        interpreterPath: "/opt/bin/python3",
        script: "print('keep me')",
        env: [
          { key: "GH_TOKEN", value: "********", secret: true, missing: false },
        ],
      },
    });
    let savedItem = initial;
    appMocks.ListAutomations.mockImplementation(() =>
      Promise.resolve([savedItem]),
    );
    appMocks.UpdateAutomation.mockImplementation((req: AnyRecord) => {
      savedItem = makeAutomation({
        ...req,
        executionDevice: SELF_DEVICE,
      });
      return Promise.resolve(savedItem);
    });

    const { unmount } = renderPage();
    await screen.findByLabelText("Name");

    await user.click(
      screen.getByRole("switch", { name: "Data source script" }),
    );
    await user.click(formSaveButton());

    await waitFor(() => {
      expect(appMocks.UpdateAutomation).toHaveBeenCalledTimes(1);
    });
    const sentReq = appMocks.UpdateAutomation.mock.calls[0][0] as {
      source: {
        enabled: boolean;
        interpreter: string;
        interpreterPath: string;
        script: string;
        env: Array<{ key: string; value: string; secret: boolean }>;
      };
    };
    expect(sentReq.source).toEqual({
      enabled: false,
      interpreter: "python",
      interpreterPath: "/opt/bin/python3",
      script: "print('keep me')",
      env: [{ key: "GH_TOKEN", value: "********", secret: true }],
    });
    unmount();

    // Reload the page from the saved switched-off automation and switch the source back on
    renderPage();
    await screen.findByLabelText("Name");
    expect(screen.queryByLabelText("Script")).not.toBeInTheDocument();

    await user.click(
      screen.getByRole("switch", { name: "Data source script" }),
    );
    expect(screen.getByLabelText("Script")).toHaveValue("print('keep me')");
    expect(screen.getByLabelText("Binary path")).toHaveValue(
      "/opt/bin/python3",
    );
    expect(screen.getByDisplayValue("GH_TOKEN")).toBeInTheDocument();
    expect(screen.getByDisplayValue("********")).toBeInTheDocument();
  });

  it("Given an automation loaded with a switched-off source holding a kept script, When saving another field or switching it back on, Then the kept script and env are preserved", async () => {
    const user = userEvent.setup();
    const offWithKeptScript = makeAutomation({
      source: {
        enabled: false,
        interpreter: "python",
        interpreterPath: "/opt/bin/python3",
        script: "print('from agrctl')",
        env: [
          { key: "API_TOKEN", value: "********", secret: true, missing: false },
        ],
      },
    });
    appMocks.ListAutomations.mockResolvedValue([offWithKeptScript]);

    renderPage();
    const nameInput = await screen.findByLabelText("Name");
    expect(screen.queryByLabelText("Script")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "{{items}}" }),
    ).not.toBeInTheDocument();

    await user.type(nameInput, " v2");
    await user.click(formSaveButton());

    await waitFor(() => {
      expect(appMocks.UpdateAutomation).toHaveBeenCalledTimes(1);
    });
    expect(appMocks.UpdateAutomation.mock.calls[0][0].source).toEqual({
      enabled: false,
      interpreter: "python",
      interpreterPath: "/opt/bin/python3",
      script: "print('from agrctl')",
      env: [{ key: "API_TOKEN", value: "********", secret: true }],
    });
  });

  it("Given a switched-off source with an empty script, When saved, Then UpdateAutomation sends enabled=false with empty script", async () => {
    const user = userEvent.setup();
    appMocks.ListAutomations.mockResolvedValue([
      makeAutomation({
        source: {
          enabled: true,
          interpreter: "python",
          interpreterPath: "",
          script: "print('old')",
          env: [],
        },
      }),
    ]);

    renderPage();
    const scriptInput = await screen.findByLabelText("Script");
    await user.clear(scriptInput);
    await user.click(
      screen.getByRole("switch", { name: "Data source script" }),
    );
    await user.click(formSaveButton());

    await waitFor(() => {
      expect(appMocks.UpdateAutomation).toHaveBeenCalledTimes(1);
    });
    expect(appMocks.UpdateAutomation.mock.calls[0][0].source).toEqual({
      enabled: false,
      interpreter: "python",
      interpreterPath: "",
      script: "",
      env: [],
    });
  });

  it("Given switched-off source drafts with different contents or enabled flags, Then draftsEqual and draftToPreviewView reflect enabled and contents accurately", () => {
    const offA = automationToDraft(
      makeAutomation({
        source: {
          enabled: false,
          interpreter: "python",
          interpreterPath: "/opt/py",
          script: "print(1)",
          env: [
            { key: "TOKEN", value: "********", secret: true, missing: false },
          ],
        },
      }) as never,
    );
    const offB = automationToDraft(
      makeAutomation({
        source: {
          enabled: false,
          interpreter: "python",
          interpreterPath: "/opt/py",
          script: "print(2)",
          env: [
            { key: "TOKEN", value: "********", secret: true, missing: false },
          ],
        },
      }) as never,
    );
    const onA = {
      ...offA,
      source: offA.source ? { ...offA.source, enabled: true } : null,
    };

    expect(offA.source).toEqual({
      enabled: false,
      interpreter: "python",
      commandPath: "/opt/py",
      script: "print(1)",
      env: [{ key: "TOKEN", value: "********", secret: true, missing: false }],
    });
    expect(draftsEqual(offA, offB)).toBe(false);
    expect(draftsEqual(offA, onA)).toBe(false);
    expect(
      draftToSaveRequest(offA, { id: 1, enabled: true }).source.enabled,
    ).toBe(false);
    expect(
      draftToPreviewView(offA, { execDevices: null, agentByID: new Map() })
        .source?.enabled,
    ).toBe(false);
  });
});

describe("执行设备：名字未知与已移除", () => {
  it("Given the account device list could not be read, Then the view says nothing about the device while the draft keeps the fingerprint", () => {
    const item = makeAutomation({
      executionDevice: { ...OTHER_DEVICE, name: "", nameKnown: false },
    });

    expect(automationToView(item as never, new Map()).execDevice).toBeNull();
    expect(automationToDraft(item as never).execDeviceFingerprint).toBe(
      "fp-other",
    );
  });

  it("Given the device list was read but no longer has the fingerprint, Then the view carries an empty name (removed)", () => {
    const item = makeAutomation({
      executionDevice: { ...OTHER_DEVICE, name: "", nameKnown: true },
    });

    expect(automationToView(item as never, new Map()).execDevice).toEqual({
      fingerprint: "fp-other",
      name: "",
      online: true,
      isCurrent: false,
    });
  });

  it("Given the device list is unknown, Then this desktop still judges ownership by the automation itself", () => {
    const remote = makeAutomation({
      executionDevice: { ...OTHER_DEVICE, name: "", nameKnown: false },
    });
    const local = makeAutomation({
      executionDevice: { ...SELF_DEVICE, name: "", nameKnown: false },
    });

    // 清单未知时不能把「另一台设备执行」当成本机：试运行 / 密钥 / 立即运行都按它分流。
    expect(
      resolveIsCurrentExecDevice(
        automationToDraft(remote as never),
        remote as never,
        null,
      ),
    ).toBe(false);
    expect(
      resolveIsCurrentExecDevice(
        automationToDraft(local as never),
        local as never,
        null,
      ),
    ).toBe(true);
  });

  it("Given a draft whose fingerprint is not in the loaded device list, Then the preview shows it as removed instead of falling back to this device", () => {
    const draft = {
      ...automationToDraft(
        makeAutomation({ executionDevice: OTHER_DEVICE }) as never,
      ),
      execDeviceFingerprint: "fp-gone",
    };

    expect(
      draftToPreviewView(draft, {
        execDevices: [SELF_DEVICE, OTHER_DEVICE],
        agentByID: new Map(),
      }).execDevice,
    ).toEqual({
      fingerprint: "fp-gone",
      name: "",
      online: false,
      isCurrent: false,
    });
    expect(
      draftToPreviewView(draft, { execDevices: null, agentByID: new Map() })
        .execDevice,
    ).toBeNull();
  });
});

describe("登录态与读不到的设备清单", () => {
  it("Given the first device-list read fails while logged in, Then the page is still logged in and no device is claimed", async () => {
    appMocks.ListAutomationExecDevices.mockRejectedValue(
      new Error("devices boom"),
    );
    appMocks.ListAutomations.mockResolvedValue([
      makeAutomation({ webhookEnabled: true }),
    ]);

    renderPage();
    await screen.findByLabelText("Name");

    // 不知道有哪些设备：设备字段不显示，也不能说这台设备已移除。
    expect(screen.queryByLabelText("Execution device")).toBeNull();
    expect(
      screen.queryByText(
        "The execution device was removed. Choose another one.",
      ),
    ).toBeNull();
    // 但登录态来自自动化条目自身（executionDevice 只在登录时才有），Webhook 照常可用。
    expect(screen.queryByText("Sign in to enable Webhook")).toBeNull();
    expect(
      await screen.findByText("https://app.example/v1/automations/hook/tok123"),
    ).toBeInTheDocument();
  });

  it("Given the first device-list read failed, When the editor opens and a later read succeeds, Then it recovers without a reload", async () => {
    const user = userEvent.setup();
    appMocks.ListAutomationExecDevices.mockRejectedValueOnce(
      new Error("devices boom"),
    ).mockResolvedValue([SELF_DEVICE, OTHER_DEVICE]);

    renderPage();
    await screen.findByLabelText("Name");
    expect(appMocks.ListAutomationExecDevices).toHaveBeenCalledTimes(1);
    expect(screen.queryByLabelText("Execution device")).toBeNull();

    await user.click(screen.getByRole("button", { name: "New automation" }));
    await waitFor(() =>
      expect(appMocks.ListAutomationExecDevices).toHaveBeenCalledTimes(2),
    );
    expect(
      await screen.findByLabelText("Execution device"),
    ).toBeInTheDocument();
  });

  it("Given the device list stays unreadable, When creating and saving, Then this desktop is the execution device", async () => {
    const user = userEvent.setup();
    appMocks.ListAutomationExecDevices.mockRejectedValue(
      new Error("devices boom"),
    );
    appMocks.ListAutomations.mockResolvedValue([makeAutomation()]);
    appMocks.CreateAutomation.mockResolvedValue(
      makeAutomation({ id: 9, name: "Daily Digest" }),
    );

    renderPage();
    await screen.findByLabelText("Name");
    await user.click(screen.getByRole("button", { name: "New automation" }));
    const nameInput = await screen.findByLabelText("Name");
    expect(screen.queryByLabelText("Execution device")).toBeNull();

    await user.type(nameInput, "Daily Digest");
    await user.type(screen.getByLabelText("Prompt"), "Check today");
    await user.click(formSaveButton());

    await waitFor(() =>
      expect(appMocks.CreateAutomation).toHaveBeenCalledTimes(1),
    );
    // 空串 = 本机：后端把它落成本机指纹，创建不会因此落到别的设备上。
    expect(
      appMocks.CreateAutomation.mock.calls[0][0].executionDeviceFingerprint,
    ).toBe("");
  });

  it("Given the user logs out while the page is open, Then the webhook card goes back to logged-out and the list is dropped", async () => {
    appMocks.ListAutomations.mockResolvedValue([
      makeAutomation({ webhookEnabled: true }),
    ]);
    renderPage();
    await screen.findByLabelText("Name");
    expect(
      await screen.findByText("https://app.example/v1/automations/hook/tok123"),
    ).toBeInTheDocument();

    appMocks.ListAutomationExecDevices.mockResolvedValue(null);
    appMocks.ListAutomations.mockResolvedValue([
      makeAutomation({ executionDevice: null }),
    ]);
    await act(async () => {
      runtimeMocks.emit("server.state");
    });

    expect(
      await screen.findByText("Sign in to enable Webhook"),
    ).toBeInTheDocument();
    expect(screen.queryByLabelText("Execution device")).toBeNull();
  });

  it("Given page mounts logged out and relay connects after login, When remote.devices.changed fires, Then execution device dropdown refreshes from offline to online", async () => {
    const user = userEvent.setup();
    appMocks.ListAutomationExecDevices.mockResolvedValueOnce(null);
    appMocks.ListAutomations.mockResolvedValue([
      makeAutomation({ executionDevice: null }),
    ]);

    renderPage();
    await screen.findByLabelText("Name");
    expect(screen.queryByLabelText("Execution device")).toBeNull();

    // 刚登录完成时中继还没建连，服务端先把本机报成离线；随后中继建连触发 remote.devices.changed。
    let resolveStaleLogin!: (v: AnyRecord[]) => void;
    const staleLoginPromise = new Promise<AnyRecord[]>((resolve) => {
      resolveStaleLogin = resolve;
    });
    appMocks.ListAutomationExecDevices.mockReturnValueOnce(staleLoginPromise);
    appMocks.ListAutomations.mockResolvedValue([
      makeAutomation({
        executionDevice: {
          fingerprint: "sha256:self",
          name: "MacBook Pro",
          online: false,
          isCurrent: true,
        },
      }),
    ]);

    await act(async () => {
      runtimeMocks.emit("server.state", { kind: "logged_in" });
    });

    // 中继上线事件到达并快速返回 online: true；即便早先那次 logged_in 查询晚回来，也不能把在线覆盖回离线。
    appMocks.ListAutomationExecDevices.mockResolvedValueOnce([
      {
        fingerprint: "sha256:self",
        name: "MacBook Pro",
        online: true,
        isCurrent: true,
      },
    ]);
    appMocks.ListAutomations.mockResolvedValue([
      makeAutomation({
        executionDevice: {
          fingerprint: "sha256:self",
          name: "MacBook Pro",
          online: true,
          isCurrent: true,
        },
      }),
    ]);

    await act(async () => {
      runtimeMocks.emit("remote.devices.changed");
    });

    const trigger = await screen.findByLabelText("Execution device");
    await waitFor(() => {
      expect(trigger).toHaveTextContent("MacBook Pro");
    });

    // 迟到的旧响应落回来，不得把在线态覆盖成离线。
    await act(async () => {
      resolveStaleLogin([
        {
          fingerprint: "sha256:self",
          name: "MacBook Pro",
          online: false,
          isCurrent: true,
        },
      ]);
      await staleLoginPromise;
    });

    await user.click(trigger);
    const option = await screen.findByRole("option", { name: /MacBook Pro/ });
    expect(option).toHaveTextContent("Online");
    expect(option).not.toHaveTextContent("Offline");
  });

  it("Given a local run with empty session deviceName, When viewing Runs tab, Then displays the localized local-device label", async () => {
    const user = userEvent.setup();
    appMocks.ListAutomationExecDevices.mockResolvedValue(null);
    appMocks.ListAutomations.mockResolvedValue([
      makeAutomation({ executionDevice: null }),
    ]);
    appMocks.ListAutomationRuns.mockResolvedValue([
      makeRun({
        id: 21,
        session: {
          id: 9,
          conversationId: "conv-local",
          title: "Local Task",
          // 未登录时本机也可能已有 keychain 指纹，只是没有账号展示名。
          deviceFingerprint: "sha256:local-keychain",
          deviceName: "",
        },
      }),
    ]);

    renderPage();
    await screen.findByLabelText("Name");
    await user.click(screen.getByRole("tab", { name: /Runs/i }));

    expect(await screen.findByText("Local Task")).toBeInTheDocument();
    expect(screen.getByText("Device")).toBeInTheDocument();
    expect(screen.getByText("This device")).toBeInTheDocument();
  });
});

describe("离开路由守卫（保留 search 与 state、同路径不拦）", () => {
  it("Given a dirty draft inside RouteLeaveGuardProvider, When navigating away with search/hash/state or staying on /automations, Then preserves target location on confirm and ignores same-route navigation", async () => {
    const user = userEvent.setup();

    function RouteHarness() {
      const navigate = useNavigate();
      const loc = useLocation();
      return (
        <>
          <span data-testid="loc-full">
            {`${loc.pathname}${loc.search}${loc.hash}`}
          </span>
          <span data-testid="loc-state">{JSON.stringify(loc.state)}</span>
          <button
            type="button"
            onClick={() => navigate("/automations?view=detail")}
          >
            stay-automations
          </button>
          <button
            type="button"
            onClick={() =>
              navigate("/org?tab=members#agent", {
                state: { orgSelection: { kind: "agent", id: 11 } },
              })
            }
          >
            go-org-with-state
          </button>
          <Routes>
            <Route path="/automations" element={<AutomationsPage />} />
            <Route path="/org" element={<div>org-destination</div>} />
            <Route path="/chat" element={<div>chat-destination</div>} />
          </Routes>
        </>
      );
    }

    render(
      <MemoryRouter initialEntries={["/automations"]}>
        <RouteLeaveGuardProvider>
          <RouteHarness />
        </RouteLeaveGuardProvider>
      </MemoryRouter>,
    );

    const nameInput = await screen.findByLabelText("Name");
    await user.type(nameInput, " edited");

    // 留在 /automations 内的导航（仅改 query）不被拦截
    await user.click(screen.getByRole("button", { name: "stay-automations" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.getByTestId("loc-full")).toHaveTextContent(
      "/automations?view=detail",
    );
    expect(screen.getByLabelText("Name")).toHaveValue("PR Review edited");

    // 带 search / hash / state 离开被拦截；取消后留在原页
    await user.click(screen.getByRole("button", { name: "go-org-with-state" }));
    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByText('Discard changes to "PR Review edited"?'),
    ).toBeInTheDocument();
    await user.click(
      within(dialog).getByRole("button", { name: "Keep editing" }),
    );
    await waitFor(() => {
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    });
    expect(screen.getByTestId("loc-full")).toHaveTextContent(
      "/automations?view=detail",
    );

    // 再次点击并确认放弃：完整执行原导航（含 search / hash / state）
    await user.click(screen.getByRole("button", { name: "go-org-with-state" }));
    const confirmDialog = await screen.findByRole("dialog");
    await user.click(
      within(confirmDialog).getByRole("button", { name: "Discard" }),
    );
    expect(await screen.findByText("org-destination")).toBeInTheDocument();
    expect(screen.getByTestId("loc-full")).toHaveTextContent(
      "/org?tab=members#agent",
    );
    expect(screen.getByTestId("loc-state")).toHaveTextContent(
      JSON.stringify({ orgSelection: { kind: "agent", id: 11 } }),
    );
  });
});
