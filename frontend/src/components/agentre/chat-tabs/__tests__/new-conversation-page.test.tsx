/**
 * 新建对话页（规格 2026-12-23-home-redesign）：真标签页宿主 + 真 ChatPanel + 真输入框，
 * 只替换 Wails 绑定。换 Agent / 项目 / 设备不丢内容，发出后原地变成对话。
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
import { readLastAgentId } from "@/stores/last-agent-persistence";
import { openNewConversation } from "@/stores/open-new-conversation";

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
    PeerRunFresh: call("PeerRunFresh"),
    GetCCUsage: call("GetCCUsage"),
  };
});

const SELF = {
  fingerprint: "sha256:self",
  name: "",
  kind: "desktop",
  isSelf: true,
  eligible: true,
};
const BOX = {
  fingerprint: "sha256:box",
  name: "build-server",
  kind: "agentred",
  isSelf: false,
  eligible: true,
};

type PlanRequest = {
  agentId: number;
  projectId: number;
  engineProfileId: number;
  manualDevice: string;
};

function planFor(req: PlanRequest, over: Record<string, unknown> = {}) {
  const chosen = req.manualDevice || SELF.fingerprint;
  return {
    found: true,
    chosen,
    chosenBy: req.manualDevice ? "manual" : "account_order",
    manualUnavailable: false,
    engine: { id: req.agentId, name: "Std", runtime: "claudecode" },
    devices: [SELF, BOX],
    ...over,
  };
}

const AGENTS = [
  { id: 5, name: "Builder", backendType: "claudecode", chattable: true },
  { id: 6, name: "Reviewer", backendType: "claudecode", chattable: true },
  { id: 7, name: "Hermit", backendType: "hermes", chattable: true },
  {
    id: 8,
    name: "Idle",
    backendType: "",
    chattable: false,
    blockReason: "no-backend",
  },
].map((a) => ({ sessions: [], attentionSessions: [], sessionIds: [], ...a }));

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
  useChatAgentsStore.getState().__reset();
  app = {
    ListChatAgents: vi.fn(async () => ({ agents: AGENTS })),
    ProjectListTree: vi.fn(async () => TREE),
    ProjectGet: vi.fn(async () => ({
      project: null,
      directMembers: [],
      inheritedMembers: [],
    })),
    ListNewSessionCandidates: vi.fn(async (req: PlanRequest) => planFor(req)),
    GetProjectDefaultDevice: vi.fn(async () => ""),
    GetCCUsage: vi.fn(async () => ({ reason: "" })),
    ListAgentSkillCommands: vi.fn(async () => ({ items: [] })),
    GetBackendCapabilities: vi.fn(
      async ({ backendType }: { backendType: string }) => ({
        capabilities:
          backendType === "claudecode"
            ? ["image_input", "set_permission_mode", "reasoning_effort"]
            : [],
        permissionModeMeta: {
          allowedModes: ["default", "plan"],
          defaultMode: "default",
          switchableDuringTurn: true,
          order: ["default", "plan"],
        },
      }),
    ),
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

function renderHost() {
  return render(
    <MemoryRouter initialEntries={["/chat"]}>
      <TerminalTransportProvider transport={desktopTerminalTransport}>
        <LocalCommandsProvider access={desktopLocalCommandsAccess}>
          <ChatPanelHost />
        </LocalCommandsProvider>
      </TerminalTransportProvider>
    </MemoryRouter>,
  );
}

function editorOf(container: HTMLElement): HTMLElement {
  const editor = container.querySelector<HTMLElement>(".ProseMirror");
  if (!editor) throw new Error("no editor");
  return editor;
}

const sendButton = () => screen.getByRole("button", { name: "Send" });
const lastPlan = () =>
  app.ListNewSessionCandidates.mock.lastCall?.[0] as PlanRequest;

async function pickAgent(
  user: ReturnType<typeof userEvent.setup>,
  name: string,
) {
  await user.click(screen.getByRole("button", { name: /^Agent: / }));
  await user.click(
    await screen.findByRole("option", { name: new RegExp(name) }),
  );
}
async function pickProject(
  user: ReturnType<typeof userEvent.setup>,
  name: string,
) {
  await user.click(screen.getByRole("button", { name: /^Project: / }));
  await user.click(
    await screen.findByRole("option", { name: new RegExp(name) }),
  );
}

async function attachImage() {
  const input = screen
    .getAllByLabelText("Add image")
    .find((el): el is HTMLInputElement => el instanceof HTMLInputElement)!;
  fireEvent.change(input, {
    target: {
      files: [
        new File([new Uint8Array([1, 2])], "shot.png", { type: "image/png" }),
      ],
    },
  });
  await screen.findByAltText("shot.png");
}

describe("新建对话页", () => {
  it("Given a seeded page, When it opens, Then the heading, the three chips and the focused writable editor are there", async () => {
    useChatTabsStore.getState().openNewSession(1, 5, "", { text: "write it" });
    const { container } = renderHost();

    expect(
      await screen.findByRole("heading", { name: "What needs doing?" }),
    ).toBeInTheDocument();
    expect(
      await screen.findByRole("button", { name: "Agent: Builder" }),
    ).toBeInTheDocument();
    expect(
      await screen.findByRole("button", { name: "Project: web" }),
    ).toBeInTheDocument();
    expect(
      await screen.findByRole("button", { name: /This computer/ }),
    ).toBeInTheDocument();
    const editor = editorOf(container);
    expect(editor).toHaveTextContent("write it");
    await waitFor(() => expect(editor).toHaveFocus());
  });

  it("Given a written draft with an image and a hand-picked device, When agent and project change, Then draft, image, editor instance and seed stay, and the device is recomputed with the pick", async () => {
    const user = userEvent.setup();
    const seed = { text: "keep me", issueId: 9 };
    useChatTabsStore.getState().openNewSession(1, 5, "", seed);
    const { container } = renderHost();
    await waitFor(() => expect(sendButton()).toBeEnabled());
    const editor = editorOf(container);
    await attachImage();

    await user.click(screen.getByTestId("new-session-device-chip"));
    await user.click(
      await screen.findByRole("radio", { name: /build-server/ }),
    );
    await pickAgent(user, "Reviewer");
    await pickProject(user, "api");

    await waitFor(() =>
      expect(lastPlan()).toMatchObject({
        agentId: 6,
        projectId: 2,
        manualDevice: BOX.fingerprint,
      }),
    );
    expect(editorOf(container)).toBe(editor);
    expect(editor).toHaveTextContent("keep me");
    expect(screen.getByAltText("shot.png")).toBeInTheDocument();
    const { tabs } = useChatTabsStore.getState();
    expect(tabs).toHaveLength(1);
    expect((tabs[0].meta as { seed?: unknown }).seed).toBe(seed);

    await waitFor(() => expect(sendButton()).toBeEnabled());
    await user.click(sendButton());
    await waitFor(() => expect(app.SendChatMessage).toHaveBeenCalledTimes(1));
    expect(app.SendChatMessage.mock.lastCall?.[0]).toMatchObject({
      agentId: 6,
      projectId: 2,
      execDevice: BOX.fingerprint,
      issueId: 9,
      text: "keep me",
    });
  });

  it("Given an attached image, When switching to an agent that takes no images and back, Then the image is kept, sending is blocked with the reason, and it recovers", async () => {
    const user = userEvent.setup();
    app.ListNewSessionCandidates.mockImplementation(async (req: PlanRequest) =>
      planFor(req, {
        engine: {
          id: req.agentId,
          name: "Std",
          runtime: req.agentId === 7 ? "hermes" : "claudecode",
        },
      }),
    );
    useChatTabsStore.getState().openNewSession(0, 5, "", { text: "see shot" });
    renderHost();
    await waitFor(() => expect(sendButton()).toBeEnabled());
    await attachImage();

    await pickAgent(user, "Hermit");
    expect(
      await screen.findByText(
        "The current engine does not support image input",
      ),
    ).toBeInTheDocument();
    expect(screen.getByAltText("shot.png")).toBeInTheDocument();
    expect(sendButton()).toBeDisabled();

    await pickAgent(user, "Builder");
    await waitFor(() => expect(sendButton()).toBeEnabled());
    expect(screen.getByAltText("shot.png")).toBeInTheDocument();
  });

  it("Given no device can run the agent, When the user writes, Then writing works, sending does not, and the reason is shown below", async () => {
    app.ListNewSessionCandidates.mockImplementation(async (req: PlanRequest) =>
      planFor(req, {
        found: false,
        chosen: "",
        devices: [
          { ...SELF, eligible: false, reason: { code: "not_logged_in" } },
        ],
      }),
    );
    useChatTabsStore
      .getState()
      .openNewSession(0, 5, "", { text: "still here" });
    const { container } = renderHost();
    const user = userEvent.setup();

    expect(
      await screen.findByTestId("new-session-device-problem"),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "No device can run it" }),
    ).toBeInTheDocument();
    const editor = editorOf(container);
    expect(editor).toHaveAttribute("contenteditable", "true");
    fireEvent.keyDown(editor, { key: "Enter" });
    expect(sendButton()).toBeDisabled();
    expect(app.SendChatMessage).not.toHaveBeenCalled();
    expect(editor).toHaveTextContent("still here");

    // 换一个能跑的 Agent 就能发，不用重写。
    app.ListNewSessionCandidates.mockImplementation(async (req: PlanRequest) =>
      planFor(req),
    );
    await pickAgent(user, "Reviewer");
    await waitFor(() => expect(sendButton()).toBeEnabled());
    expect(editor).toHaveTextContent("still here");
  });

  it("Given a send is in flight, When it succeeds, Then the pair is recorded only then, and the same editor becomes the conversation's", async () => {
    const user = userEvent.setup();
    let finish: (v: unknown) => void = () => {};
    app.SendChatMessage.mockImplementation(
      () => new Promise((resolve) => (finish = resolve)),
    );
    useChatTabsStore.getState().openNewSession(2, 6, "", { text: "go" });
    const { container } = renderHost();
    await waitFor(() => expect(sendButton()).toBeEnabled());
    const editor = editorOf(container);
    const tabId = useChatTabsStore.getState().tabs[0].id;

    await user.click(sendButton());
    await waitFor(() => expect(app.SendChatMessage).toHaveBeenCalledTimes(1));
    expect(loadRecentCombos()).toEqual([]);
    // 在途时写下的下一句不会再建一条会话。
    fireEvent.submit(editor.closest("form")!);
    expect(app.SendChatMessage).toHaveBeenCalledTimes(1);

    await act(async () =>
      finish({
        sessionId: 77,
        userMessageId: 1,
        assistantMessageId: 2,
        stream: "chat:stream:77",
      }),
    );
    expect(useChatTabsStore.getState().tabs).toEqual([
      expect.objectContaining({
        id: tabId,
        meta: { kind: "session", sessionId: 77 },
      }),
    ]);
    expect(editorOf(container)).toBe(editor);
    expect(editor).toHaveFocus();
    expect(loadRecentCombos()).toEqual([{ agentId: "6", projectId: "2" }]);
    expect(readLastAgentId()).toBe(6);
    expect(
      screen.queryByRole("heading", { name: "What needs doing?" }),
    ).toBeNull();
    // 会话里没有 Agent / 项目 / 设备那一行。
    expect(screen.queryByRole("button", { name: /^Agent: / })).toBeNull();
  });

  it("Given a failed send, When the agent is changed and Retry is pressed, Then the content is kept, nothing was recorded, and the retry goes to the agent on screen", async () => {
    const user = userEvent.setup();
    app.SendChatMessage.mockRejectedValueOnce(new Error("engine down"));
    useChatTabsStore.getState().openNewSession(0, 5, "", { text: "again" });
    const { container } = renderHost();
    await waitFor(() => expect(sendButton()).toBeEnabled());

    await user.click(sendButton());
    expect(await screen.findByText(/engine down/)).toBeInTheDocument();
    await waitFor(() => expect(editorOf(container)).toHaveTextContent("again"));
    expect(loadRecentCombos()).toEqual([]);
    expect(readLastAgentId()).toBeNull();

    await pickAgent(user, "Reviewer");
    await waitFor(() => expect(sendButton()).toBeEnabled());
    await user.click(screen.getByRole("button", { name: /retry/i }));
    await waitFor(() => expect(app.SendChatMessage).toHaveBeenCalledTimes(2));
    expect(app.SendChatMessage.mock.lastCall?.[0]).toMatchObject({
      agentId: 6,
      text: "again",
    });
  });

  it("Given a failed send to another computer, When the project is changed and Retry is pressed before the device is worked out again, Then it is not sent to the old device", async () => {
    const user = userEvent.setup();
    const LAPTOP = {
      fingerprint: "sha256:laptop",
      name: "laptop",
      kind: "desktop",
      isSelf: false,
      eligible: true,
    };
    app.PeerRunFresh = vi.fn().mockRejectedValue(new Error("peer gone"));
    app.ListNewSessionCandidates.mockImplementation(async (req: PlanRequest) =>
      planFor(req, { chosen: LAPTOP.fingerprint, devices: [LAPTOP] }),
    );
    useChatTabsStore.getState().openNewSession(1, 5, "", { text: "again" });
    renderHost();
    await screen.findByRole("button", { name: /laptop/ });
    await waitFor(() => expect(sendButton()).toBeEnabled());
    await user.click(sendButton());
    expect(await screen.findByText(/peer gone/)).toBeInTheDocument();
    expect(app.PeerRunFresh).toHaveBeenCalledTimes(1);

    app.ListNewSessionCandidates.mockImplementation(
      () => new Promise(() => {}),
    );
    await pickProject(user, "api");
    await waitFor(() => expect(lastPlan()).toMatchObject({ projectId: 2 }));
    await user.click(screen.getByRole("button", { name: /retry/i }));
    await waitFor(() => expect(app.SendChatMessage).toHaveBeenCalledTimes(1));
    expect(app.SendChatMessage.mock.lastCall?.[0]).toMatchObject({
      agentId: 5,
      projectId: 2,
      text: "again",
    });
    expect(app.PeerRunFresh).toHaveBeenCalledTimes(1);
  });

  it("Given two recent pairs, When one is clicked, Then agent and project change together and the draft stays", async () => {
    const user = userEvent.setup();
    recordRecentCombo({ agentId: "6", projectId: "2" });
    recordRecentCombo({ agentId: "5", projectId: "" });
    useChatTabsStore.getState().openNewSession(0, 5, "", { text: "draft" });
    const { container } = renderHost();

    await user.click(
      await screen.findByRole("button", { name: /Reviewer · api/ }),
    );
    expect(useChatTabsStore.getState().tabs[0].meta).toMatchObject({
      agentId: 6,
      projectId: 2,
    });
    expect(
      screen.getByRole("button", { name: "Agent: Reviewer" }),
    ).toBeInTheDocument();
    expect(editorOf(container)).toHaveTextContent("draft");
  });

  it("Given only a project is known, When its members load, Then the first usable member is selected", async () => {
    app.ProjectGet.mockResolvedValue({
      project: null,
      directMembers: [{ agentID: 8 }, { agentID: 6 }],
      inheritedMembers: [],
    });
    useChatTabsStore.getState().openNewSession(1, 0, "");
    renderHost();
    await waitFor(() =>
      expect(useChatTabsStore.getState().tabs[0].meta).toMatchObject({
        agentId: 6,
        projectId: 1,
      }),
    );
  });

  it("Given 'no project' was named before the agents arrived, When they arrive, Then the last used project is not applied over it", async () => {
    recordRecentCombo({ agentId: "6", projectId: "2" });
    openNewConversation({ projectId: 0 });
    renderHost();
    expect(
      await screen.findByRole("button", { name: "Agent: Reviewer" }),
    ).toBeInTheDocument();
    expect(useChatTabsStore.getState().tabs[0].meta).toMatchObject({
      agentId: 6,
      projectId: 0,
    });
  });

  it("Given an agent was named before the projects arrived, When they arrive, Then the last used project is filled in, and only once", async () => {
    const user = userEvent.setup();
    recordRecentCombo({ agentId: "6", projectId: "2" });
    await useChatAgentsStore.getState().reload();
    openNewConversation({ agentId: 5 });
    renderHost();
    expect(
      await screen.findByRole("button", { name: "Project: api" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Agent: Builder" }),
    ).toBeInTheDocument();
    await pickProject(user, "No project");
    await act(async () => {
      await useChatAgentsStore.getState().reload();
    });
    expect(
      screen.getByRole("button", { name: "Project: No project" }),
    ).toBeInTheDocument();
  });

  it("Given the project list cannot be read, When the page picks its start, Then the last used pair is kept instead of being treated as deleted", async () => {
    recordRecentCombo({ agentId: "6", projectId: "2" });
    app.ProjectListTree.mockRejectedValue(new Error("db locked"));
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
    openNewConversation();
    renderHost();
    expect(
      await screen.findByRole("button", { name: "Agent: Reviewer" }),
    ).toBeInTheDocument();
    expect(useChatTabsStore.getState().tabs[0].meta).toMatchObject({
      agentId: 6,
      projectId: 2,
    });
  });

  it("Given the agent list cannot be read, When the page opens, Then it can be written on, says so in the picker, and Retry fills it in", async () => {
    const user = userEvent.setup();
    vi.spyOn(console, "error").mockImplementation(() => {});
    app.ListChatAgents.mockRejectedValue(new Error("db locked"));
    useChatTabsStore.getState().openNewSession(0, 0, "", { text: "typed" });
    const { container } = renderHost();

    const chip = await screen.findByRole("button", { name: "Agent: Agent" });
    await waitFor(() =>
      expect(useChatAgentsStore.getState().error).not.toBeNull(),
    );
    expect(editorOf(container)).toHaveAttribute("contenteditable", "true");
    await waitFor(() => expect(editorOf(container)).toHaveFocus());
    expect(sendButton()).toBeDisabled();
    await user.click(chip);
    const failed = await screen.findByTestId("new-conversation-picker-failed");

    app.ListChatAgents.mockResolvedValue({ agents: AGENTS });
    await user.click(within(failed).getByRole("button", { name: "Retry" }));
    await waitFor(() =>
      expect(useChatTabsStore.getState().tabs[0].meta).toMatchObject({
        agentId: 5,
      }),
    );
    expect(editorOf(container)).toHaveTextContent("typed");
  });

  it("Given an agent that cannot chat, When the picker opens, Then it says why and offers the setup entry", async () => {
    const user = userEvent.setup();
    useChatTabsStore.getState().openNewSession(0, 5, "");
    renderHost();
    await user.click(
      await screen.findByRole("button", { name: "Agent: Builder" }),
    );
    const option = await screen.findByRole("option", { name: /Idle/ });
    expect(option).toHaveAttribute("aria-disabled", "true");
    expect(option).toHaveTextContent("No engine profile yet");
    expect(
      within(option).getByRole("button", { name: "Configure" }),
    ).toBeInTheDocument();
  });

  it("Given a new conversation, When it opens, Then model, effort and permission show their current values without opening anything", async () => {
    useChatTabsStore.getState().openNewSession(0, 5, "");
    const { container } = renderHost();
    expect(
      await screen.findByRole("button", { name: /Permission mode.*Default/ }),
    ).toBeInTheDocument();
    expect(await screen.findByTestId("provider-pill")).toBeInTheDocument();
    const effort = await screen.findByTestId("reasoning-effort-pill");
    expect(effort).toHaveTextContent("Default");

    // 顶行是谁、在哪做；底行是怎么做。
    const editor = editorOf(container);
    const before = (el: Element) =>
      Boolean(
        el.compareDocumentPosition(editor) & Node.DOCUMENT_POSITION_FOLLOWING,
      );
    expect(before(screen.getByRole("button", { name: /^Agent: / }))).toBe(true);
    expect(before(screen.getByRole("button", { name: /^Project: / }))).toBe(
      true,
    );
    expect(before(effort)).toBe(false);
  });

  it("Given a written draft, When effort and permission are each changed with one open and one pick, Then the message is sent with them and the draft was kept", async () => {
    const user = userEvent.setup();
    useChatTabsStore.getState().openNewSession(0, 5, "", { text: "ship it" });
    const { container } = renderHost();
    await waitFor(() => expect(lastPlan()).toMatchObject({ agentId: 5 }));

    await user.click(await screen.findByTestId("reasoning-effort-pill"));
    await user.click(await screen.findByRole("option", { name: /^max/ }));
    await user.click(screen.getByRole("button", { name: /Permission mode/ }));
    await user.click(await screen.findByRole("option", { name: /^Plan/ }));
    expect(screen.getByTestId("reasoning-effort-pill")).toHaveTextContent(
      "max",
    );
    expect(
      screen.getByRole("button", { name: /Permission mode.*Plan/ }),
    ).toBeInTheDocument();
    expect(editorOf(container)).toHaveTextContent("ship it");

    await waitFor(() => expect(sendButton()).toBeEnabled());
    await user.click(sendButton());
    await waitFor(() =>
      expect(app.SendChatMessage).toHaveBeenCalledWith(
        expect.objectContaining({
          text: "ship it",
          reasoningEffort: "max",
          permissionMode: "plan",
        }),
      ),
    );
  });

  it("Given changed settings, When another agent is picked, Then they go back to that agent's defaults", async () => {
    const user = userEvent.setup();
    useChatTabsStore.getState().openNewSession(0, 5, "");
    renderHost();
    await user.click(await screen.findByTestId("reasoning-effort-pill"));
    await user.click(await screen.findByRole("option", { name: /^max/ }));
    await user.click(screen.getByRole("button", { name: /Permission mode/ }));
    await user.click(await screen.findByRole("option", { name: /^Plan/ }));
    await pickAgent(user, "Reviewer");
    await waitFor(() =>
      expect(screen.getByTestId("reasoning-effort-pill")).toHaveTextContent(
        "Default",
      ),
    );
    expect(
      screen.getByRole("button", { name: /Permission mode.*Default/ }),
    ).toBeInTheDocument();
  });

  it("Given an engine without these settings, When it is picked, Then none of the three is shown", async () => {
    const user = userEvent.setup();
    app.ListNewSessionCandidates.mockImplementation(async (req: PlanRequest) =>
      planFor(req, {
        engine: {
          id: req.agentId,
          name: "Std",
          runtime: req.agentId === 7 ? "hermes" : "claudecode",
        },
      }),
    );
    useChatTabsStore.getState().openNewSession(0, 5, "");
    renderHost();
    await screen.findByTestId("reasoning-effort-pill");
    await pickAgent(user, "Hermit");
    await waitFor(() =>
      expect(screen.queryByTestId("reasoning-effort-pill")).toBeNull(),
    );
    expect(screen.queryByTestId("provider-pill")).toBeNull();
    expect(
      screen.queryByRole("button", { name: /Permission mode/ }),
    ).toBeNull();
  });

  it("Given a send is in flight, When the page is read, Then who, where and how can no longer be changed", async () => {
    const user = userEvent.setup();
    app.SendChatMessage.mockImplementation(() => new Promise(() => {}));
    useChatTabsStore.getState().openNewSession(0, 5, "", { text: "go" });
    renderHost();
    await screen.findByTestId("reasoning-effort-pill");
    await waitFor(() => expect(sendButton()).toBeEnabled());
    await user.click(sendButton());
    await waitFor(() =>
      expect(screen.getByRole("button", { name: /^Agent: / })).toBeDisabled(),
    );
    expect(screen.getByTestId("new-session-device-chip")).toBeDisabled();
    expect(screen.getByTestId("provider-pill")).toBeDisabled();
    expect(screen.getByTestId("reasoning-effort-pill")).toBeDisabled();
    expect(
      screen.getByRole("button", { name: /Permission mode/ }),
    ).toBeDisabled();
  });

  it("Given New project is chosen in the project picker, When it is created, Then the page switches to it without submitting the draft", async () => {
    const user = userEvent.setup();
    app.ProjectCreate = vi.fn(async () => ({ id: 3, name: "fresh" }));
    useChatTabsStore.getState().openNewSession(0, 5, "", { text: "draft" });
    const { container } = renderHost();
    await waitFor(() => expect(sendButton()).toBeEnabled());

    await user.click(screen.getByRole("button", { name: /^Project: / }));
    await user.click(
      await screen.findByRole("button", { name: "New project" }),
    );
    app.ProjectListTree.mockResolvedValue([
      ...TREE,
      { project: { id: 3, name: "fresh" }, children: [] },
    ]);
    await user.type(await screen.findByTestId("project-create-name"), "fresh");
    await user.click(screen.getByTestId("project-create-submit"));

    await waitFor(() =>
      expect(useChatTabsStore.getState().tabs[0].meta).toMatchObject({
        projectId: 3,
      }),
    );
    expect(
      await screen.findByRole("button", { name: "Project: fresh" }),
    ).toBeInTheDocument();
    expect(app.SendChatMessage).not.toHaveBeenCalled();
    expect(editorOf(container)).toHaveTextContent("draft");
  });

  describe("选完之后焦点回到输入框，能接着写", () => {
    async function openFocused() {
      const user = userEvent.setup();
      recordRecentCombo({ agentId: "6", projectId: "2" });
      useChatTabsStore.getState().openNewSession(0, 5, "", { text: "draft" });
      const { container } = renderHost();
      await waitFor(() => expect(sendButton()).toBeEnabled());
      const editor = editorOf(container);
      await waitFor(() => expect(editor).toHaveFocus());
      return { user, editor };
    }
    const settledOn = async (editor: HTMLElement) => {
      await waitFor(() =>
        expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
      );
      await waitFor(() => expect(editor).toHaveFocus());
    };

    it("Given the agent or project picker, When one is picked by mouse or keyboard, Then the editor has the focus", async () => {
      const { user, editor } = await openFocused();
      await pickAgent(user, "Reviewer");
      await settledOn(editor);
      await pickProject(user, "api");
      await settledOn(editor);

      await user.click(screen.getByRole("button", { name: /^Agent: / }));
      await user.type(await screen.findByRole("combobox"), "Build{Enter}");
      expect(
        await screen.findByRole("button", { name: "Agent: Builder" }),
      ).toBeInTheDocument();
      await settledOn(editor);
      expect(app.SendChatMessage).not.toHaveBeenCalled();
      expect(editor).toHaveTextContent("draft");
    });

    it("Given the device picker, When a device is picked, Then the editor has the focus", async () => {
      const { user, editor } = await openFocused();
      await user.click(screen.getByTestId("new-session-device-chip"));
      await user.click(
        await screen.findByRole("radio", { name: /build-server/ }),
      );
      await settledOn(editor);
    });

    it("Given a recent pair, When it is clicked, Then the editor has the focus", async () => {
      const { user, editor } = await openFocused();
      await user.click(
        await screen.findByRole("button", { name: /Reviewer · api/ }),
      );
      await settledOn(editor);
    });

    it("Given a project created from the picker, When the dialog closes, Then the editor has the focus", async () => {
      const { user, editor } = await openFocused();
      app.ProjectCreate = vi.fn(async () => ({ id: 3, name: "fresh" }));
      await user.click(screen.getByRole("button", { name: /^Project: / }));
      await user.click(
        await screen.findByRole("button", { name: "New project" }),
      );
      await user.type(
        await screen.findByTestId("project-create-name"),
        "fresh",
      );
      await user.click(screen.getByTestId("project-create-submit"));
      await settledOn(editor);
    });

    it("Given a pick, When another picker is opened right away, Then no late focus closes it", async () => {
      const { user } = await openFocused();
      await user.click(screen.getByRole("button", { name: /^Agent: / }));
      fireEvent.click(await screen.findByRole("option", { name: /Reviewer/ }));
      fireEvent.click(screen.getByRole("button", { name: /^Project: / }));
      await act(() => new Promise((done) => setTimeout(done, 100)));
      expect(screen.getByRole("listbox")).toBeInTheDocument();
    });

    it("Given an open picker, When Escape closes it without a pick, Then the focus returns to its button", async () => {
      const { user } = await openFocused();
      const chip = screen.getByRole("button", { name: /^Agent: / });
      await user.click(chip);
      await screen.findByRole("combobox");
      await user.keyboard("{Escape}");
      await waitFor(() => expect(chip).toHaveFocus());
    });
  });

  it("Given no agent can chat at all, When + opens a page, Then the two-step guide is shown instead of an unusable composer", async () => {
    app.ListChatAgents.mockResolvedValue({ agents: [AGENTS[3]] });
    useChatTabsStore.getState().openNewSession(0, 0, "");
    const { container } = renderHost();
    expect(await screen.findByTestId("setup-step-backend")).toBeInTheDocument();
    expect(container.querySelector(".ProseMirror")).toBeNull();
  });

  it("Given an app entry that named a working directory, When another project is picked, Then the message runs in that project and not in the old directory", async () => {
    const user = userEvent.setup();
    useChatTabsStore
      .getState()
      .openNewSession(0, 5, "", { text: "edit app", cwd: "/apps/timer" });
    renderHost();
    await waitFor(() => expect(sendButton()).toBeEnabled());
    await pickProject(user, "web");
    await waitFor(() => expect(lastPlan()).toMatchObject({ projectId: 1 }));
    await waitFor(() => expect(sendButton()).toBeEnabled());
    await user.click(sendButton());
    await waitFor(() => expect(app.SendChatMessage).toHaveBeenCalledTimes(1));
    const sent = app.SendChatMessage.mock.lastCall?.[0] as { cwd?: string };
    expect(sent).toMatchObject({ projectId: 1, text: "edit app" });
    expect(sent.cwd ?? "").toBe("");
  });

  it("Given an app entry that named a working directory, When it is sent as opened, Then that directory is used", async () => {
    const user = userEvent.setup();
    useChatTabsStore
      .getState()
      .openNewSession(1, 5, "", { text: "edit app", cwd: "/apps/timer" });
    renderHost();
    await waitFor(() => expect(sendButton()).toBeEnabled());
    await user.click(sendButton());
    await waitFor(() => expect(app.SendChatMessage).toHaveBeenCalledTimes(1));
    expect(app.SendChatMessage.mock.lastCall?.[0]).toMatchObject({
      projectId: 1,
      cwd: "/apps/timer",
    });
  });

  it("Given a draft is being written, When its agent is deleted, Then the draft stays and another agent can be picked", async () => {
    const user = userEvent.setup();
    useChatTabsStore.getState().openNewSession(0, 5, "", { text: "keep" });
    const { container } = renderHost();
    await waitFor(() => expect(sendButton()).toBeEnabled());
    const editor = editorOf(container);

    app.ListChatAgents.mockResolvedValue({ agents: [AGENTS[1]] });
    await act(async () => {
      await useChatAgentsStore.getState().reload();
    });
    expect(editorOf(container)).toBe(editor);
    expect(editor).toHaveTextContent("keep");
    expect(sendButton()).toBeDisabled();
    await pickAgent(user, "Reviewer");
    await waitFor(() => expect(sendButton()).toBeEnabled());
  });
});
