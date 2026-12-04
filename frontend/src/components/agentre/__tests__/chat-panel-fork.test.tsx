/**
 * chat-panel-fork.test.tsx — 桌面端分叉流程（spec 2026-12-04「分叉入口与可见性」
 * 「分叉流程」1-3）。
 *
 * 转录是真的 ChatTranscript（关掉虚拟化，happy-dom 量不出行高），所以
 * ChatPanel → 转录渲染上下文 → 行页脚图标组整条走生产路径。能力集与
 * forkableMessageIds 由用例逐个声明；ForkChatSession 只桩掉 RPC。
 */

import { render as rtlRender, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import * as React from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const appMocks = vi.hoisted(() => ({
  GetCCUsage: vi.fn().mockResolvedValue({ reason: "" }),
  ListSessionProcesses: vi.fn().mockResolvedValue({ items: [] }),
  ListLLMProviders: vi.fn().mockResolvedValue({ items: [] }),
  ListLLMModels: vi.fn().mockResolvedValue({ items: [] }),
  RemoteDeviceFingerprint: vi.fn().mockResolvedValue("sha256:local-desktop"),
  RemoteDeviceList: vi.fn().mockResolvedValue([]),
  RemoteDeviceListProviders: vi.fn().mockResolvedValue([]),
  MarkChatSessionRead: vi.fn().mockResolvedValue({}),
  ForkChatSession: vi.fn(),
  RegenerateChatMessage: vi.fn(),
  EditChatMessage: vi.fn(),
  ResolveLocalCommandScope: vi.fn(),
  SendChatMessage: vi.fn(),
  StopChatMessage: vi.fn(),
  GetSessionGitState: vi.fn().mockResolvedValue({
    state: {
      branch: "",
      worktree: "",
      dirty: 0,
      ahead: 0,
      behind: 0,
      hasUpstream: false,
      notARepo: true,
      updatedAt: 0,
    },
  }),
  WorkspaceFsWorkRoots: vi.fn().mockResolvedValue([]),
  WorkspaceFsGitState: vi.fn().mockResolvedValue({
    branch: "",
    worktree: "",
    dirty: 0,
    ahead: 0,
    behind: 0,
    hasUpstream: false,
    notARepo: true,
    commonDir: "",
  }),
  WorkspaceFsGitChanges: vi.fn().mockResolvedValue({
    notARepo: true,
    baseRef: "",
    truncated: false,
    changes: [],
  }),
  WorkspaceFsListDir: vi.fn().mockResolvedValue({
    path: "",
    entries: [],
    truncated: false,
  }),
  ProjectListTree: vi.fn().mockResolvedValue([]),
}));

vi.mock("../../../../wailsjs/go/app/App", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  ...appMocks,
}));
vi.mock("@/../wailsjs/go/app/App", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  ...appMocks,
}));
vi.mock("../../../../wailsjs/runtime/runtime", () => ({
  BrowserOpenURL: vi.fn(),
  EventsOff: vi.fn(),
  EventsOn: vi.fn(() => vi.fn()),
  OnFileDrop: vi.fn(),
  OnFileDropOff: vi.fn(),
}));

vi.mock("@/hooks/use-project-tree", () => ({
  useProjectTree: () => ({ tree: [], invalidate: () => {}, loaded: true }),
}));

const sessionStore = vi.hoisted(() => ({
  session: null as Record<string, unknown> | null,
  messages: [] as Array<Record<string, unknown>>,
  forkableMessageIds: new Set<number>(),
}));
vi.mock("@/hooks/use-chat-session", () => ({
  useChatSession: () => ({
    session: sessionStore.session,
    messages: sessionStore.messages,
    loading: false,
    error: null,
    reload: () => Promise.resolve(),
    setMessages: vi.fn(),
    forkableMessageIds: sessionStore.forkableMessageIds,
  }),
}));
vi.mock("@/hooks/use-cc-usage", () => ({ useCCUsage: () => undefined }));

// 输入框桩掉；转录换成真的 ChatTranscript，只关掉虚拟化。
vi.mock("../chat", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../chat")>();
  const React = await import("react");
  return {
    ...actual,
    QuotaMeter: () => null,
    ChatComposer: React.forwardRef(() => null),
    ChatTranscript: (
      props: React.ComponentProps<typeof actual.ChatTranscript>,
    ) =>
      React.createElement(actual.ChatTranscript, {
        ...props,
        virtualize: false,
        scrollElement: undefined,
      }),
  };
});
vi.mock("../project-merge-dialog", () => ({ ProjectMergeDialog: () => null }));
vi.mock("../chat-panel/new-session-device-host", () => ({
  NewSessionDeviceHost: () => null,
}));
vi.mock("../task-progress/task-progress-bar", () => ({
  TaskProgressBar: () => null,
}));
vi.mock("../task-progress/derive", () => ({
  deriveTaskProgress: () => ({ total: 0, done: 0 }),
}));

// 能力集按用例声明：has() 只看这个数组，与后端 Capabilities() 的 wire 形态一致。
const capsStore = vi.hoisted(() => ({ set: [] as string[] }));
vi.mock("../capability/use-capabilities", () => {
  const caps = {
    has: (c: string) => capsStore.set.includes(c),
    permissionModeMeta: {
      allowedModes: [],
      defaultMode: "default",
      switchableDuringTurn: true,
      order: [],
    },
  };
  return {
    useSessionCapabilities: () => ({ caps }),
    useBackendCapabilities: () => ({ caps }),
  };
});
vi.mock("../permission-mode", () => ({
  usePermissionMode: () => ({
    mode: "default",
    modes: [],
    setMode: vi.fn(),
    cycleMode: vi.fn(),
    error: null,
    permissionModeAtLaunch: "",
    hasActiveSession: false,
  }),
}));
vi.mock("../chat-panel-context-usage", () => ({
  computeComposerContextUsage: () => ({ max: 0, used: 0 }),
}));

import { ChatPanel } from "../chat-panel";
import {
  LocalCommandsProvider,
  TerminalTransportProvider,
} from "@agentre-hub/agentre-ui";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { desktopLocalCommandsAccess } from "../local-commands-access-desktop";
import { desktopTerminalTransport } from "../terminal/terminal-transport-desktop";

function render(ui: React.ReactElement) {
  return rtlRender(ui, {
    wrapper: ({ children }) => (
      <TerminalTransportProvider transport={desktopTerminalTransport}>
        <LocalCommandsProvider access={desktopLocalCommandsAccess}>
          {children}
        </LocalCommandsProvider>
      </TerminalTransportProvider>
    ),
  });
}

function makeSession(): Record<string, unknown> {
  return {
    agentColor: "agent-1",
    agentIcon: "",
    agentId: 9,
    agentName: "Eng",
    backendType: "claudecode",
    createtime: 0,
    id: 42,
    lastMessageAt: 0,
    lastReadAt: 0,
    needsAttention: false,
    agentStatus: "idle",
    permissionMode: "",
    permissionModeAtLaunch: "",
    contextWindow: 0,
    llmProviderType: "",
    title: "Test session",
    workMode: "",
    worktreeBranch: "",
    projectId: 0,
  };
}

// 一轮已完成：assistant 需要 durationMs > 0 才会画页脚，图标组住在页脚里。
const completedTurn = [
  {
    blocks: [{ type: "text", text: "try it" }],
    cachedTokens: 0,
    cacheCreationTokens: 0,
    completionTokens: 0,
    createtime: 0,
    durationMs: 0,
    errorText: "",
    id: 1,
    model: "",
    promptTokens: 0,
    reasoningTokens: 0,
    role: "user",
    seq: 1,
    sessionId: 42,
  },
  {
    blocks: [{ type: "text", text: "done" }],
    cachedTokens: 0,
    cacheCreationTokens: 0,
    completionTokens: 0,
    createtime: 0,
    durationMs: 1200,
    errorText: "",
    id: 2,
    model: "claude-opus-4",
    promptTokens: 10,
    reasoningTokens: 0,
    role: "assistant",
    seq: 2,
    sessionId: 42,
  },
];

function sessionTabIds(): number[] {
  return useChatTabsStore
    .getState()
    .tabs.filter((t) => t.meta.kind === "session")
    .map((t) => (t.meta.kind === "session" ? t.meta.sessionId : 0));
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((resolvePromise, rejectPromise) => {
    resolve = resolvePromise;
    reject = rejectPromise;
  });
  return { promise, reject, resolve };
}

describe("ChatPanel · 分叉入口与确认框", () => {
  beforeEach(() => {
    capsStore.set = ["abort", "fork_session"];
    sessionStore.session = makeSession();
    sessionStore.messages = completedTurn;
    sessionStore.forkableMessageIds = new Set([2]);
    appMocks.ForkChatSession.mockReset();
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
  });

  it("Given a fork_session backend and a forkable reply, Then the fork icon renders", async () => {
    render(<ChatPanel active sessionId={42} />);

    await waitFor(() => expect(screen.getByText("done")).toBeInTheDocument());
    expect(
      screen.getByRole("button", { name: /Fork to new chat/ }),
    ).toBeInTheDocument();
  });

  it("Given a reply missing from forkableMessageIds, Then no fork icon renders", async () => {
    sessionStore.forkableMessageIds = new Set([1]);

    render(<ChatPanel active sessionId={42} />);

    await waitFor(() => expect(screen.getByText("done")).toBeInTheDocument());
    expect(
      screen.queryByRole("button", { name: /Fork to new chat/ }),
    ).toBeNull();
  });

  it("Given a backend without fork_session, Then no fork icon renders even for a forkable reply", async () => {
    capsStore.set = ["abort"];

    render(<ChatPanel active sessionId={42} />);

    await waitFor(() => expect(screen.getByText("done")).toBeInTheDocument());
    expect(
      screen.queryByRole("button", { name: /Fork to new chat/ }),
    ).toBeNull();
  });

  it("Given the fork icon, When clicked, Then the confirm dialog opens and Cancel forks nothing", async () => {
    const user = userEvent.setup();
    render(<ChatPanel active sessionId={42} />);
    await waitFor(() => expect(screen.getByText("done")).toBeInTheDocument());

    await user.click(screen.getByRole("button", { name: /Fork to new chat/ }));

    expect(await screen.findByText("Fork to a new chat")).toBeInTheDocument();
    expect(appMocks.ForkChatSession).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: "Cancel" }));

    await waitFor(() =>
      expect(screen.queryByText("Fork to a new chat")).toBeNull(),
    );
    expect(appMocks.ForkChatSession).not.toHaveBeenCalled();
  });

  it("Given the fork confirm dialog, When Esc is pressed, Then it closes and forks nothing", async () => {
    const user = userEvent.setup();
    render(<ChatPanel active sessionId={42} />);
    await waitFor(() => expect(screen.getByText("done")).toBeInTheDocument());

    await user.click(screen.getByRole("button", { name: /Fork to new chat/ }));
    expect(await screen.findByText("Fork to a new chat")).toBeInTheDocument();

    await user.keyboard("{Escape}");

    await waitFor(() =>
      expect(screen.queryByText("Fork to a new chat")).toBeNull(),
    );
    expect(appMocks.ForkChatSession).not.toHaveBeenCalled();
  });
});

describe("ChatPanel · 确认分叉后打开新 tab", () => {
  beforeEach(() => {
    capsStore.set = ["abort", "fork_session"];
    sessionStore.session = makeSession();
    sessionStore.messages = completedTurn;
    sessionStore.forkableMessageIds = new Set([2]);
    appMocks.ForkChatSession.mockReset();
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
    useChatTabsStore.getState().openSessionInNewTab(42);
  });

  it("Given a confirmed fork, Then ForkChatSession runs, the new session opens in its own active tab, and the sidebar reloads", async () => {
    const pending = deferred<{ sessionId: number }>();
    appMocks.ForkChatSession.mockReturnValue(pending.promise);
    const onSidebarShouldReload = vi.fn();
    const user = userEvent.setup();

    render(
      <ChatPanel
        active
        sessionId={42}
        onSidebarShouldReload={onSidebarShouldReload}
      />,
    );
    await waitFor(() => expect(screen.getByText("done")).toBeInTheDocument());

    await user.click(screen.getByRole("button", { name: /Fork to new chat/ }));
    await user.click(screen.getByRole("button", { name: "Fork" }));

    await waitFor(() =>
      expect(appMocks.ForkChatSession).toHaveBeenCalledWith({
        sessionId: 42,
        messageId: 2,
      }),
    );
    // 请求在途时确认键禁用，避免重复创建。
    expect(screen.getByRole("button", { name: "Fork" })).toBeDisabled();

    pending.resolve({ sessionId: 77 });

    await waitFor(() => {
      expect(sessionTabIds()).toEqual([42, 77]);
    });
    const forkedTab = useChatTabsStore
      .getState()
      .tabs.find((t) => t.meta.kind === "session" && t.meta.sessionId === 77);
    expect(useChatTabsStore.getState().activeTabId).toBe(forkedTab?.id);
    expect(onSidebarShouldReload).toHaveBeenCalledTimes(1);
    await waitFor(() =>
      expect(screen.queryByText("Fork to a new chat")).toBeNull(),
    );
  });

  // 请求一旦发出,新对话就会在后端建出来:此刻关掉确认框既撤不回分叉,还会让结果回来时
  // 悄悄切到新 tab(或把用户刚为另一条回复打开的确认框一起关掉)。在途时框必须留着。
  it("Given a fork request in flight, When Esc or Cancel is used, Then the dialog stays until the request settles", async () => {
    const pending = deferred<{ sessionId: number }>();
    appMocks.ForkChatSession.mockReturnValue(pending.promise);
    const user = userEvent.setup();

    render(<ChatPanel active sessionId={42} />);
    await waitFor(() => expect(screen.getByText("done")).toBeInTheDocument());

    await user.click(screen.getByRole("button", { name: /Fork to new chat/ }));
    await user.click(screen.getByRole("button", { name: "Fork" }));
    await waitFor(() => expect(appMocks.ForkChatSession).toHaveBeenCalled());

    expect(screen.getByRole("button", { name: "Cancel" })).toBeDisabled();
    await user.keyboard("{Escape}");
    expect(screen.getByText("Fork to a new chat")).toBeInTheDocument();

    pending.resolve({ sessionId: 78 });
    await waitFor(() =>
      expect(screen.queryByText("Fork to a new chat")).toBeNull(),
    );
    expect(sessionTabIds()).toEqual([42, 78]);
  });

  it("Given ForkChatSession rejects, Then the error shows the backend reason and no new tab opens", async () => {
    appMocks.ForkChatSession.mockRejectedValue(
      new Error("fork source session is gone"),
    );
    const user = userEvent.setup();

    render(<ChatPanel active sessionId={42} />);
    await waitFor(() => expect(screen.getByText("done")).toBeInTheDocument());

    await user.click(screen.getByRole("button", { name: /Fork to new chat/ }));
    await user.click(screen.getByRole("button", { name: "Fork" }));

    await waitFor(() =>
      expect(
        screen.getByText(/fork source session is gone/),
      ).toBeInTheDocument(),
    );
    expect(sessionTabIds()).toEqual([42]);
    expect(screen.queryByText("Fork to a new chat")).toBeNull();
  });
});
