/**
 * chat-panel-fork-capability.test.tsx — 重新生成 / 编辑按能力门控（spec 2026-12-04 决策 5/6）。
 *
 * 只桩掉 RPC、会话数据与输入框；转录是真的 ChatTranscript（关掉虚拟化，happy-dom
 * 量不出行高），所以 ChatPanel → 转录渲染上下文 → 行页脚图标组整条走生产路径。
 * 能力集由用例逐个声明：ACP / Hermes / OpenClaw 只有 abort 时两个按钮都不该出现。
 */

import { render as rtlRender, screen, waitFor } from "@testing-library/react";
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
  RegenerateChatMessage: vi.fn(),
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
}));
vi.mock("@/hooks/use-chat-session", () => ({
  useChatSession: () => ({
    session: sessionStore.session,
    messages: sessionStore.messages,
    loading: false,
    error: null,
    reload: () => Promise.resolve(),
    setMessages: vi.fn(),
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
    backendType: "hermes",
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

describe("ChatPanel · 重新生成 / 编辑按 fork_session 门控", () => {
  beforeEach(() => {
    capsStore.set = [];
    sessionStore.session = makeSession();
    sessionStore.messages = completedTurn;
  });

  it("Given an ACP/Hermes-like backend that does not advertise fork_session, Then neither regenerate nor edit renders", async () => {
    capsStore.set = ["abort"];

    render(<ChatPanel active sessionId={42} />);

    await waitFor(() => expect(screen.getByText("done")).toBeInTheDocument());
    expect(screen.queryByRole("button", { name: /Regenerate/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Edit$/ })).toBeNull();
  });

  // 「重试这一轮」走的同样是 RegenerateChatMessage:不支持重写一轮的后端点了只会被后端拒掉。
  it("Given a backend without fork_session and a transiently failed turn, Then the error card offers no retry", async () => {
    capsStore.set = ["abort"];
    sessionStore.messages = [
      completedTurn[0],
      { ...completedTurn[1], errorText: "API Error: 529 overloaded" },
    ];

    render(<ChatPanel active sessionId={42} />);

    await waitFor(() =>
      expect(screen.getByTestId("turn-error-card")).toBeInTheDocument(),
    );
    expect(
      screen.queryByRole("button", { name: "Retry this turn" }),
    ).toBeNull();
  });

  it("Given a backend with fork_session and a transiently failed turn, Then the error card offers retry", async () => {
    capsStore.set = ["abort", "fork_session"];
    sessionStore.messages = [
      completedTurn[0],
      { ...completedTurn[1], errorText: "API Error: 529 overloaded" },
    ];

    render(<ChatPanel active sessionId={42} />);

    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "Retry this turn" }),
      ).toBeInTheDocument(),
    );
  });

  it("Given a backend that advertises fork_session, Then regenerate and edit both render", async () => {
    capsStore.set = ["abort", "fork_session"];

    render(<ChatPanel active sessionId={42} />);

    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: /Regenerate/ }),
      ).toBeInTheDocument(),
    );
    expect(screen.getByRole("button", { name: /^Edit$/ })).toBeInTheDocument();
  });
});
