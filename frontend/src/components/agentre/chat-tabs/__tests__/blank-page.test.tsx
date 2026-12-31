/**
 * 空白页（规格 2026-12-23-home-redesign「桌面端」）：没有标签页时就是新建对话页，下方是
 * 待处理卡片。真标签页宿主 + 真 ChatPanel + 真输入框 + 真卡片，只替换 Wails 绑定。
 */
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Editor } from "@tiptap/react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import "@/i18n";
import {
  loadRecentCombos,
  LocalCommandsProvider,
  recordRecentCombo,
  TerminalTransportProvider,
} from "@agentre-hub/agentre-ui";
import { __resetProjectTreeForTesting } from "@/hooks/use-project-tree";
import { useChatAgentsStore } from "@/stores/chat-agents-store";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { useSessionStatusStore } from "@/stores/session-status-store";

import { desktopLocalCommandsAccess } from "../../local-commands-access-desktop";
import { desktopTerminalTransport } from "../../terminal/terminal-transport-desktop";
import { ChatPanelHost } from "../chat-panel-host";

vi.mock("../../../../../wailsjs/runtime/runtime", async (importOriginal) => ({
  ...(await importOriginal<
    typeof import("../../../../../wailsjs/runtime/runtime")
  >()),
  EventsOn: vi.fn(() => () => {}),
  OnFileDrop: vi.fn(),
  OnFileDropOff: vi.fn(),
}));

// 公共桩没有这几个绑定：转给本用例挂在 window.go 上的同名函数。
vi.mock("../../../../../wailsjs/go/app/App", async (importOriginal) => {
  const call =
    (name: string) =>
    (...args: unknown[]) =>
      (
        window as unknown as {
          go: { app: { App: Record<string, (...a: unknown[]) => unknown> } };
        }
      ).go.app.App[name](...args);
  return {
    ...(await importOriginal<
      typeof import("../../../../../wailsjs/go/app/App")
    >()),
    SendChatMessage: call("SendChatMessage"),
    GetCCUsage: call("GetCCUsage"),
    ListReviews: call("ListReviews"),
    ReviewLookupConversations: call("ReviewLookupConversations"),
  };
});

const SELF = {
  fingerprint: "sha256:self",
  name: "",
  kind: "desktop",
  isSelf: true,
  eligible: true,
};

const WAITING = {
  id: 41,
  title: "Fix login",
  status: "waiting",
  needsAttention: true,
  agentId: 6,
  projectId: 2,
  execDeviceId: 0,
  lastMessageAt: Date.now() - 60_000,
};

const agent = (over: Record<string, unknown>) => ({
  avatarColor: "agent-1",
  backendType: "claudecode",
  chattable: true,
  sessions: [],
  attentionSessions: [],
  sessionIds: [],
  ...over,
});
const agents = (sessions: unknown[] = []) => [
  agent({ id: 5, name: "Builder" }),
  agent({ id: 6, name: "Reviewer", attentionSessions: sessions }),
];

const TREE = [
  {
    project: { id: 1, name: "web" },
    children: [{ project: { id: 2, name: "api" }, children: [] }],
  },
];

let app: Record<string, ReturnType<typeof vi.fn>>;

beforeEach(() => {
  localStorage.clear();
  __resetProjectTreeForTesting();
  useChatTabsStore.setState({ tabs: [], activeTabId: null });
  useChatTabsStore.getState().resetBlankTab();
  useChatAgentsStore.getState().__reset();
  useSessionStatusStore.getState().__reset();
  app = {
    ListChatAgents: vi.fn(async () => ({ agents: agents() })),
    ProjectListTree: vi.fn(async () => TREE),
    ProjectGet: vi.fn(async () => ({
      project: null,
      directMembers: [],
      inheritedMembers: [],
    })),
    ListNewSessionCandidates: vi.fn(async (req: { agentId: number }) => ({
      found: true,
      chosen: SELF.fingerprint,
      chosenBy: "account_order",
      manualUnavailable: false,
      engine: { id: req.agentId, name: "Std", runtime: "claudecode" },
      devices: [SELF],
    })),
    GetProjectDefaultDevice: vi.fn(async () => ""),
    GetCCUsage: vi.fn(async () => ({ reason: "" })),
    ListAgentSkillCommands: vi.fn(async () => ({ items: [] })),
    ListReviews: vi.fn(async () => ({ items: [] })),
    ReviewLookupConversations: vi.fn(async () => []),
    PendingSessionWaiters: vi.fn(async () => ({
      toolPermissions: [
        { requestId: "r1", toolName: "Bash", toolInput: { command: "ls -la" } },
      ],
      askUserQuestions: [],
    })),
    GetBackendCapabilities: vi.fn(async () => ({ capabilities: [] })),
    SendChatMessage: vi.fn(async () => ({
      sessionId: 77,
      userMessageId: 1,
      assistantMessageId: 2,
      stream: "chat:stream:77",
    })),
  };
  (window as unknown as { go: unknown }).go = { app: { App: app } };
});

afterEach(() => {
  delete (window as unknown as { go?: unknown }).go;
});

function Host({ shown = true }: { shown?: boolean }) {
  return (
    <MemoryRouter initialEntries={["/chat"]}>
      <TerminalTransportProvider transport={desktopTerminalTransport}>
        <LocalCommandsProvider access={desktopLocalCommandsAccess}>
          <ChatPanelHost shown={shown} />
        </LocalCommandsProvider>
      </TerminalTransportProvider>
    </MemoryRouter>
  );
}

function editorOf(container: HTMLElement): HTMLElement {
  const editor = container.querySelector<HTMLElement>(".ProseMirror");
  if (!editor) throw new Error("no editor");
  return editor;
}
/** 往输入框写字：粘贴走编辑器自己的事务，与真打字报同一份草稿。 */
function write(container: HTMLElement, text: string) {
  fireEvent.paste(editorOf(container), {
    clipboardData: {
      getData: (type: string) => (type === "text/plain" ? text : ""),
      types: ["text/plain"],
      files: [],
      items: [],
    },
  });
}
const sendButton = () => screen.getByRole("button", { name: "Send" });
const queueHeading = () => screen.queryByRole("heading", { name: /Needs you/ });

describe("空白页", () => {
  it("Given no tab is open and a recent pair, When the page shows, Then it is the new-conversation page preselected with that pair, focused, and nothing is listed below", async () => {
    recordRecentCombo({ agentId: "6", projectId: "2" });
    const { container } = render(<Host />);
    expect(
      await screen.findByRole("heading", { name: "What needs doing?" }),
    ).toBeInTheDocument();
    expect(
      await screen.findByRole("button", { name: "Agent: Reviewer" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Project: api" }),
    ).toBeInTheDocument();
    await waitFor(() => expect(editorOf(container)).toHaveFocus());
    expect(useChatTabsStore.getState().tabs).toEqual([]);
    expect(queueHeading()).toBeNull();
    expect(app.PendingSessionWaiters).not.toHaveBeenCalled();
    // 底行要等派发与能力问到才画全；等它落定，别让收尾撞上还在路上的读取。
    expect(await screen.findByTestId("provider-pill")).toBeInTheDocument();
    await waitFor(() => expect(app.GetCCUsage).toHaveBeenCalled());
  });

  it("Given a message written on the blank page, When it is sent, Then a tab opens on the conversation with the same editor, still focused, and what was typed meanwhile is kept", async () => {
    const user = userEvent.setup();
    let finish: (v: unknown) => void = () => {};
    app.SendChatMessage.mockImplementation(
      () => new Promise((resolve) => (finish = resolve)),
    );
    const { container } = render(<Host />);
    await screen.findByRole("button", { name: "Agent: Builder" });
    write(container, "go");
    await waitFor(() => expect(sendButton()).toBeEnabled());
    const editor = editorOf(container);

    await user.click(sendButton());
    await waitFor(() => expect(app.SendChatMessage).toHaveBeenCalledTimes(1));
    expect(app.SendChatMessage.mock.lastCall?.[0]).toMatchObject({
      agentId: 5,
      text: "go",
    });
    write(container, "next");
    await act(async () =>
      finish({
        sessionId: 77,
        userMessageId: 1,
        assistantMessageId: 2,
        stream: "chat:stream:77",
      }),
    );
    const { tabs, activeTabId } = useChatTabsStore.getState();
    expect(tabs).toEqual([
      expect.objectContaining({ meta: { kind: "session", sessionId: 77 } }),
    ]);
    expect(activeTabId).toBe(tabs[0].id);
    expect(editorOf(container)).toBe(editor);
    expect(editor).toHaveFocus();
    expect(editor).toHaveTextContent("next");
    expect(loadRecentCombos()).toEqual([{ agentId: "5", projectId: "" }]);
  });

  it("Given a send in flight, When the user opens another conversation before it lands, Then the new conversation still gets its tab", async () => {
    const user = userEvent.setup();
    let finish: (v: unknown) => void = () => {};
    app.SendChatMessage.mockImplementation(
      () => new Promise((resolve) => (finish = resolve)),
    );
    const { container } = render(<Host />);
    await screen.findByRole("button", { name: "Agent: Builder" });
    write(container, "go");
    await waitFor(() => expect(sendButton()).toBeEnabled());
    await user.click(sendButton());
    act(() => useChatTabsStore.getState().openSession(5));
    await act(async () =>
      finish({
        sessionId: 77,
        userMessageId: 1,
        assistantMessageId: 2,
        stream: "chat:stream:77",
      }),
    );
    expect(useChatTabsStore.getState().tabs.map((t) => t.meta)).toEqual([
      { kind: "session", sessionId: 5 },
      { kind: "session", sessionId: 77 },
    ]);
  });

  it("Given a half-written draft, When a conversation is opened and its tab closed again, Then the draft is still there; an untouched page starts over instead", async () => {
    const { container } = render(<Host />);
    await screen.findByRole("button", { name: "Agent: Builder" });
    write(container, "half");
    act(() => useChatTabsStore.getState().openSession(5));
    const tab = useChatTabsStore.getState().tabs[0];
    act(() => useChatTabsStore.getState().closeTab(tab.id));
    expect(editorOf(container)).toHaveTextContent("half");
  });

  it("Given an untouched page, When another conversation was sent from elsewhere meanwhile, Then coming back preselects that newer pair", async () => {
    render(<Host />);
    await screen.findByRole("button", { name: "Agent: Builder" });
    act(() => useChatTabsStore.getState().openSession(5));
    recordRecentCombo({ agentId: "6", projectId: "1" });
    act(() =>
      useChatTabsStore
        .getState()
        .closeTab(useChatTabsStore.getState().tabs[0].id),
    );
    expect(
      await screen.findByRole("button", { name: "Agent: Reviewer" }),
    ).toBeInTheDocument();
  });

  it("Given a waiting conversation, When the blank page is visible, Then it is listed with what it asks, collapses while something is typed and comes back when cleared", async () => {
    app.ListChatAgents.mockResolvedValue({ agents: agents([WAITING]) });
    const { container } = render(<Host />);
    expect(await screen.findByText("ls -la")).toBeInTheDocument();
    expect(queueHeading()).toHaveTextContent("Needs you1");
    expect(
      screen.getByText("Reviewer · api · This device"),
    ).toBeInTheDocument();

    write(container, "typing");
    await waitFor(() => expect(queueHeading()).toBeNull());
    expect(screen.getByText("ls -la")).not.toBeVisible();

    const { editor } = editorOf(container) as unknown as { editor: Editor };
    act(() => void editor.commands.clearContent(true));
    await waitFor(() => expect(queueHeading()).not.toBeNull());
    expect(screen.getByText("ls -la")).toBeVisible();
  });

  it("Given a tab is open or the chat page is not shown, When a conversation waits, Then nothing is read; it is read once the page shows", async () => {
    app.ListChatAgents.mockResolvedValue({ agents: agents([WAITING]) });
    const { rerender } = render(<Host shown={false} />);
    await waitFor(() =>
      expect(useChatAgentsStore.getState().agents).toHaveLength(2),
    );
    expect(app.PendingSessionWaiters).not.toHaveBeenCalled();
    rerender(<Host shown />);
    await waitFor(() =>
      expect(app.PendingSessionWaiters).toHaveBeenCalledWith(41),
    );
    act(() => useChatTabsStore.getState().openSession(5));
    const calls = app.PendingSessionWaiters.mock.calls.length;
    act(() => {
      const { upsert } = useSessionStatusStore.getState();
      upsert(41, { agentStatus: "running", needsAttention: false });
      upsert(41, { agentStatus: "waiting", needsAttention: true });
    });
    expect(app.PendingSessionWaiters).toHaveBeenCalledTimes(calls);
  });

  it("Given the app started on another page, When the user comes to the chat page, Then the composer takes the focus", async () => {
    const { container, rerender } = render(<Host shown={false} />);
    await screen.findByRole("button", { name: "Agent: Builder" });
    // 等挂载时那次抓焦点过去，再把焦点挪开：它不能算作「走进来」的那一次。
    await waitFor(() => expect(editorOf(container)).toHaveFocus());
    await act(() => new Promise((resolve) => setTimeout(resolve, 50)));
    act(() => editorOf(container).blur());
    expect(editorOf(container)).not.toHaveFocus();
    rerender(<Host shown />);
    await waitFor(() => expect(editorOf(container)).toHaveFocus());
  });

  it("Given a listed conversation, When its title is clicked, Then it opens in a tab", async () => {
    const user = userEvent.setup();
    app.ListChatAgents.mockResolvedValue({ agents: agents([WAITING]) });
    render(<Host />);
    const queue = await screen.findByTestId("attention-queue");
    await user.click(
      within(queue).getByRole("button", {
        name: "Open conversation: Fix login",
      }),
    );
    expect(useChatTabsStore.getState().tabs[0].meta).toEqual({
      kind: "session",
      sessionId: 41,
    });
  });

  it("Given no agent can chat, When a conversation waits, Then only the two-step guide is shown", async () => {
    app.ListChatAgents.mockResolvedValue({
      agents: agents([WAITING]).map((a) => ({
        ...a,
        chattable: false,
        blockReason: "no-backend",
      })),
    });
    const { container } = render(<Host />);
    expect(await screen.findByTestId("setup-step-backend")).toBeInTheDocument();
    expect(container.querySelector(".ProseMirror")).toBeNull();
    expect(screen.queryByTestId("attention-queue")).toBeNull();
  });
});
