import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ThemeProvider } from "@agentre-hub/agentre-ui";

import type { chat_svc } from "../../../../../wailsjs/go/models";
import { useChatAgentsStore } from "@/stores/chat-agents-store";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { useCommandPaletteStore } from "@/stores/command-palette-store";
import { useProjectListStore } from "@/stores/project-list-store";
import { useSessionLocateStore } from "@/stores/session-locate-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionReadStore } from "@/stores/session-read-store";
import { useSessionStatusStore } from "@/stores/session-status-store";

const appMocks = vi.hoisted(() => ({
  ListChatAgents: vi.fn(),
  ListChatIndexSessions: vi.fn(),
  ProjectGet: vi.fn(),
  ProjectLocationList: vi.fn(),
  ProjectListTree: vi.fn(),
}));

vi.mock("../../../../../wailsjs/go/app/App", () => appMocks);

import { CommandPalette } from "../../command-palette";
import { ShortcutsProvider } from "../../shortcuts/shortcuts-provider";

type TreeProjectNode = {
  project: {
    id: number;
    parentID: number;
    name: string;
    icon: string;
    color: string;
    description: string;
    path: string;
    isGitRepo: boolean;
    createtime: number;
    updatetime: number;
  };
  children: TreeProjectNode[];
};

function mkProjectNode(
  id: number,
  name: string,
  children: TreeProjectNode[] = [],
  color = "agent-1",
): TreeProjectNode {
  return {
    project: {
      id,
      parentID: 0,
      name,
      icon: "",
      color,
      description: "",
      path: `/repo/${name}`,
      isGitRepo: false,
      createtime: 0,
      updatetime: 0,
    },
    children,
  };
}

function mkSession(
  over: Partial<chat_svc.ChatSessionLite> = {},
): chat_svc.ChatSessionLite {
  return {
    id: 1,
    agentId: 1,
    projectId: 0,
    execDeviceId: 0,
    title: "Session",
    status: "idle",
    needsAttention: false,
    bgRunning: false,
    bgAgents: 0,
    bgCommands: 0,
    lastMessageAt: 1_700_000_000_000,
    lastReadAt: 1_700_000_000_000,
    ...over,
  } as chat_svc.ChatSessionLite;
}

function mkAgent(
  over: Partial<chat_svc.ChatAgentItem> = {},
): chat_svc.ChatAgentItem {
  return {
    id: 1,
    name: "Claude",
    avatarColor: "agent-1",
    avatarIcon: "",
    avatarDataUrl: "",
    backendType: "claudecode",
    chattable: true,
    pinned: false,
    activeCount: 0,
    recentCount: 0,
    totalSessions: 0,
    sessions: [],
    attentionSessions: [],
    ...over,
  } as chat_svc.ChatAgentItem;
}

function LocationProbe() {
  return <output data-testid="location">{useLocation().pathname}</output>;
}

function renderPalette(initialPath = "/chat") {
  return render(
    <MemoryRouter initialEntries={[initialPath]}>
      <LocationProbe />
      <ShortcutsProvider platform="darwin">
        <CommandPalette />
      </ShortcutsProvider>
    </MemoryRouter>,
    { wrapper: ThemeProvider },
  );
}

async function flush() {
  await act(async () => {
    await Promise.resolve();
    await Promise.resolve();
  });
}

async function openFind() {
  await act(async () => {
    useCommandPaletteStore.getState().openMode("find");
  });
  await flush();
}

beforeEach(() => {
  appMocks.ListChatAgents.mockReset();
  appMocks.ListChatIndexSessions.mockReset();
  appMocks.ListChatIndexSessions.mockResolvedValue({
    sessions: [],
    total: 0,
    hasMore: false,
  });
  appMocks.ProjectGet.mockReset();
  appMocks.ProjectLocationList.mockReset();
  appMocks.ProjectListTree.mockReset();
  appMocks.ProjectListTree.mockResolvedValue([]);
  appMocks.ListChatAgents.mockResolvedValue({ agents: [] });

  useChatAgentsStore.getState().__reset();
  useProjectListStore.getState().__reset();
  useSessionMetaStore.getState().__reset();
  useSessionStatusStore.setState({ statuses: new Map() });
  useSessionReadStore.setState({ overrides: new Map() });
  useChatTabsStore.setState({ tabs: [], activeTabId: null, closedTabs: [] });
  useSessionLocateStore.getState().__reset();
  useCommandPaletteStore.setState({
    open: false,
    mode: "find",
    initialQuery: "",
  });
  localStorage.clear();
});

afterEach(() => {
  vi.useRealTimers();
});

describe("CommandPalette find mode — default groups & row layout (BDD)", () => {
  it("Given empty input and no filter, Then sessions split into Needs attention (approval -> error -> unread, each by last activity desc) and Recent (running, bg_running, idle), excluding active tab chat and hiding pages", async () => {
    const now = Date.now();
    appMocks.ProjectListTree.mockResolvedValue([
      mkProjectNode(10, "shop", [mkProjectNode(11, "shop-server")]),
    ]);
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [
        mkAgent({
          id: 1,
          name: "Codex",
          sessions: [
            mkSession({
              id: 100,
              agentId: 1,
              projectId: 11,
              title: "Active tab session",
              status: "waiting",
              needsAttention: true,
              lastMessageAt: now - 1_000,
              lastReadAt: 0,
            }),
            mkSession({
              id: 101,
              agentId: 1,
              projectId: 11,
              title: "Unread newer",
              status: "idle",
              lastMessageAt: now - 2_000,
              lastReadAt: 0,
            }),
            mkSession({
              id: 102,
              agentId: 1,
              projectId: 0,
              title: "Error older",
              status: "error",
              lastMessageAt: now - 5_000,
              lastReadAt: 0,
            }),
            mkSession({
              id: 103,
              agentId: 1,
              projectId: 11,
              title: "Approval oldest",
              status: "waiting",
              needsAttention: true,
              lastMessageAt: now - 10_000,
              lastReadAt: 0,
            }),
            mkSession({
              id: 104,
              agentId: 1,
              projectId: 11,
              title: "Running chat",
              status: "running",
              lastMessageAt: now - 3_000,
              lastReadAt: now - 3_000,
            }),
            mkSession({
              id: 105,
              agentId: 1,
              projectId: 11,
              title: "Bg running chat",
              status: "idle",
              bgRunning: true,
              bgAgents: 1,
              lastMessageAt: now - 4_000,
              lastReadAt: now - 4_000,
            }),
            mkSession({
              id: 106,
              agentId: 1,
              projectId: 0,
              title: "Idle free chat",
              status: "idle",
              lastMessageAt: now - 6_000,
              lastReadAt: now - 6_000,
            }),
          ],
        }),
      ],
    });
    // Active tab is session 100
    useChatTabsStore.setState({
      tabs: [
        {
          id: "t-100",
          meta: { kind: "session", sessionId: 100 },
          isPreview: false,
          isPinned: false,
          pinAt: 0,
          openedAt: now,
        },
      ],
      activeTabId: "t-100",
    });

    renderPalette();
    await openFind();

    // Active tab chat is excluded
    expect(screen.queryByText("Active tab session")).toBeNull();
    // Pages are NOT listed on empty input
    expect(screen.queryByText("Settings")).toBeNull();
    expect(screen.queryByText("Memory")).toBeNull();
    // Empty input asks for the most recent chats overall, not only the loaded ones
    expect(appMocks.ListChatIndexSessions).toHaveBeenCalledTimes(1);
    expect(appMocks.ListChatIndexSessions).toHaveBeenCalledWith(
      expect.objectContaining({ scope: "recent", keyword: "", limit: 50 }),
    );

    // Headings
    const needsHeading = screen.getByText("Needs attention");
    const recentHeading = screen.getByText("Recent");
    expect(
      needsHeading.compareDocumentPosition(recentHeading) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    // Order of items: Approval (103) -> Error (102) -> Unread (101) | Recent: Running (104) -> Bg running (105) -> Idle (106)
    const options = screen.getAllByRole("option");
    const titles = options.map((el) => el.textContent ?? "");
    expect(titles[0]).toContain("Approval oldest");
    expect(titles[1]).toContain("Error older");
    expect(titles[2]).toContain("Unread newer");
    expect(titles[3]).toContain("Running chat");
    expect(titles[4]).toContain("Bg running chat");
    expect(titles[5]).toContain("Idle free chat");

    // Row shows project name (or No project) and agent name, and hides sess-<id>
    expect(options[0].textContent).toContain("shop-server");
    expect(options[0].textContent).toContain("Codex");
    expect(options[0].textContent).not.toContain("sess-103");
    expect(options[5].textContent).toContain("No project");
  });

  it("Given a recent chat that is not among the loaded rows, When ⌘P opens, Then Recent lists it in its place by last activity and the loaded rows show meanwhile", async () => {
    const now = Date.now();
    const idle = (id: number, title: string, age: number) =>
      mkSession({
        id,
        agentId: 1,
        title,
        lastMessageAt: now - age,
        lastReadAt: now - age,
      });
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [
        mkAgent({
          id: 1,
          name: "Codex",
          sessions: [idle(1, "Loaded 1h", 1_000), idle(2, "Loaded 9h", 9_000)],
        }),
      ],
    });
    let resolve!: (value: unknown) => void;
    appMocks.ListChatIndexSessions.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );

    renderPalette();
    await openFind();
    const titles = () =>
      screen.getAllByRole("option").map((el) => el.textContent ?? "");
    expect(titles()).toHaveLength(2);

    await act(async () => {
      resolve({
        sessions: [
          idle(1, "Loaded 1h", 1_000),
          idle(3, "Unloaded 6h", 6_000),
          idle(2, "Loaded 9h", 9_000),
        ],
        total: 3,
        hasMore: false,
      });
    });
    await flush();

    expect(titles()[0]).toContain("Loaded 1h");
    expect(titles()[1]).toContain("Unloaded 6h");
    expect(titles()[2]).toContain("Loaded 9h");
  });

  it("Given the recent request fails, When ⌘P opens, Then loaded rows stay with a retry row that recovers", async () => {
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [
        mkAgent({
          id: 1,
          name: "Claude",
          sessions: [mkSession({ id: 201, title: "Normal chat" })],
        }),
      ],
    });
    appMocks.ListChatIndexSessions.mockRejectedValueOnce(new Error("down"));

    renderPalette();
    await openFind();
    await flush();

    expect(screen.getByText("Normal chat")).toBeInTheDocument();
    expect(screen.getByText("Search failed")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await flush();
    expect(screen.queryByText("Search failed")).toBeNull();
    expect(screen.getByText("Normal chat")).toBeInTheDocument();
  });

  it("Given no pending sessions, Then Needs attention heading is hidden and only Recent heading appears", async () => {
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [
        mkAgent({
          id: 1,
          name: "Claude",
          sessions: [mkSession({ id: 201, title: "Normal chat" })],
        }),
      ],
    });

    renderPalette();
    await openFind();

    expect(screen.queryByText("Needs attention")).toBeNull();
    expect(screen.getByText("Recent")).toBeInTheDocument();
    expect(screen.getByText("Normal chat")).toBeInTheDocument();
  });

  it("Given a sess-<id> or plain numeric query, Then sess-<id> appears in the row metadata", async () => {
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [
        mkAgent({
          id: 1,
          name: "Codex",
          sessions: [mkSession({ id: 5530, title: "Timeout fix" })],
        }),
      ],
    });

    renderPalette();
    await openFind();

    const input = screen.getByPlaceholderText(
      "Search chats, @ for project or agent",
    );
    expect(screen.queryByText(/sess-5530/)).toBeNull();

    fireEvent.change(input, { target: { value: "5530" } });
    await flush();
    expect(screen.getByText(/sess-5530/)).toBeInTheDocument();

    fireEvent.change(input, { target: { value: "sess-5530" } });
    await flush();
    expect(screen.getByText(/sess-5530/)).toBeInTheDocument();

    fireEvent.change(input, { target: { value: "Timeout" } });
    await flush();
    expect(screen.queryByText(/sess-5530/)).toBeNull();
  });
});

describe("CommandPalette find mode — @ filter picker, stacking tags & Backspace (BDD)", () => {
  it("Given empty input, When typing '@', Then Projects (No project + tree order with muted parent names) and Agents (useChatAgents order) appear; picking stacks up to one of each and Backspace/× removes them", async () => {
    appMocks.ProjectListTree.mockResolvedValue([
      mkProjectNode(1, "shop", [mkProjectNode(2, "web")]),
      mkProjectNode(3, "billing", [mkProjectNode(4, "web")]),
    ]);
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [
        mkAgent({ id: 10, name: "Codex" }),
        mkAgent({ id: 20, name: "Claude" }),
      ],
    });

    renderPalette();
    await openFind();

    const input = screen.getByPlaceholderText(
      "Search chats, @ for project or agent",
    ) as HTMLInputElement;
    input.focus();

    // Footer without tags shows @ Project / Agent
    expect(screen.getByText("Project / Agent")).toBeInTheDocument();
    expect(screen.queryByText("Remove filter")).toBeNull();

    // Type '@'
    fireEvent.change(input, { target: { value: "@" } });
    await flush();

    expect(screen.getByText("Projects")).toBeInTheDocument();
    expect(screen.getByText("Agents")).toBeInTheDocument();

    const options = screen.getAllByRole("option");
    // Order: No project, shop, web (shop), billing, web (billing), Codex, Claude
    expect(options).toHaveLength(7);
    expect(options[0].textContent).toContain("No project");
    expect(options[1].textContent).toContain("shop");
    expect(options[2].textContent).toContain("web");
    expect(options[2].textContent).toContain("shop");
    expect(options[3].textContent).toContain("billing");
    expect(options[4].textContent).toContain("web");
    expect(options[4].textContent).toContain("billing");
    expect(options[5].textContent).toContain("Codex");
    expect(options[6].textContent).toContain("Claude");

    // Filter after '@' → matches children 'web' and shows parent names
    fireEvent.change(input, { target: { value: "@web" } });
    await flush();
    // Click second 'web' (under billing) or press Enter on first own match ('web' under 'shop')
    fireEvent.keyDown(input, { key: "Enter" });
    await flush();

    // Input cleared, tag added, placeholder switched to Search titles…
    expect(input.value).toBe("");
    expect(screen.getByPlaceholderText("Search titles…")).toBeInTheDocument();
    expect(screen.getByLabelText("Remove filter web")).toBeInTheDocument();
    expect(screen.getByText("Remove filter")).toBeInTheDocument();
    expect(screen.queryByText("Project / Agent")).toBeNull();
    expect(document.activeElement).toBe(input);

    // With project tag set, '@' lists ONLY Agents
    fireEvent.change(input, { target: { value: "@" } });
    await flush();
    expect(screen.queryByText("Projects")).toBeNull();
    expect(screen.getByText("Agents")).toBeInTheDocument();

    // Pick first agent (Codex) via Tab
    fireEvent.keyDown(input, { key: "Tab" });
    await flush();
    expect(input.value).toBe("");
    expect(screen.getByLabelText("Remove filter Codex")).toBeInTheDocument();
    expect(document.activeElement).toBe(input);

    // With BOTH tags set, '@' is an ordinary character
    fireEvent.change(input, { target: { value: "@" } });
    await flush();
    expect(screen.queryByText("Projects")).toBeNull();
    expect(screen.queryByText("Agents")).toBeNull();
    expect(input.value).toBe("@");

    // Clear input then Backspace removes last tag (Codex)
    fireEvent.change(input, { target: { value: "" } });
    fireEvent.keyDown(input, { key: "Backspace" });
    await flush();
    expect(screen.queryByLabelText("Remove filter Codex")).toBeNull();
    expect(screen.getByLabelText("Remove filter web")).toBeInTheDocument();

    // Clicking × removes remaining tag and keeps focus in input
    fireEvent.click(screen.getByLabelText("Remove filter web"));
    await flush();
    expect(screen.queryByLabelText("Remove filter web")).toBeNull();
    expect(
      screen.getByPlaceholderText("Search chats, @ for project or agent"),
    ).toBeInTheDocument();
    expect(document.activeElement).toBe(input);
  });
});

describe("CommandPalette find mode — Only (只看) group without @ & Tab handling (BDD)", () => {
  it("Given a single-word query matching projects/agents (score >= 60), Then Only group shows up to 2 entries last with Tab hint; Tab picks first without moving focus; Tab is no-op when nothing can be picked", async () => {
    appMocks.ProjectListTree.mockResolvedValue([
      mkProjectNode(1, "shop", [
        mkProjectNode(2, "shop-server"),
        mkProjectNode(3, "shop-web"),
      ]),
    ]);
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [
        mkAgent({
          id: 1,
          name: "Codex",
          sessions: [
            mkSession({
              id: 50,
              agentId: 1,
              projectId: 2,
              title: "shop order fix",
            }),
          ],
        }),
      ],
    });

    renderPalette();
    await openFind();

    const input = screen.getByPlaceholderText(
      "Search chats, @ for project or agent",
    ) as HTMLInputElement;
    input.focus();

    // Nothing to pick on empty input → Tab does nothing and keeps focus in input
    fireEvent.keyDown(input, { key: "Tab" });
    expect(document.activeElement).toBe(input);
    expect(screen.queryByPlaceholderText("Search titles…")).toBeNull();

    // Type single word "shop" → matches 3 projects, Only group caps at 2
    fireEvent.change(input, { target: { value: "shop" } });
    await flush();

    const onlyHeading = screen.getByText("Only");
    const onlyGroup = onlyHeading.closest("[cmdk-group]") as HTMLElement;
    expect(onlyGroup).toBeTruthy();
    const onlyOptions = within(onlyGroup).getAllByRole("option");
    expect(onlyOptions).toHaveLength(2);
    expect(onlyOptions[0].textContent).toContain("shop");
    expect(within(onlyOptions[0]).getByText("Tab")).toBeInTheDocument();

    // Tab picks the first Only item into a tag and clears query
    fireEvent.keyDown(input, { key: "Tab" });
    await flush();

    expect(input.value).toBe("");
    expect(screen.getByLabelText("Remove filter shop")).toBeInTheDocument();
    expect(document.activeElement).toBe(input);
  });
});

describe("CommandPalette find mode — combined ListChatIndexSessions, multi-word match, loading, failure & retry (BDD)", () => {
  it("Given a parent project tag + agent tag + query, Then ListChatIndexSessions receives scope='filtered' with parent + all descendants and agentId after 150ms debounce", async () => {
    vi.useFakeTimers();
    appMocks.ProjectListTree.mockResolvedValue([
      mkProjectNode(1, "shop", [
        mkProjectNode(2, "shop-server", [mkProjectNode(3, "shop-server-v2")]),
      ]),
      mkProjectNode(9, "other"),
    ]);
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [mkAgent({ id: 7, name: "Codex" })],
    });

    renderPalette();
    await openFind();

    const input = screen.getByPlaceholderText(
      "Search chats, @ for project or agent",
    ) as HTMLInputElement;

    // Pick parent project 'shop' via @
    fireEvent.change(input, { target: { value: "@shop" } });
    await flush();
    fireEvent.keyDown(input, { key: "Enter" });
    await flush();

    // The tag search is not sent before the 150ms debounce
    expect(appMocks.ListChatIndexSessions).not.toHaveBeenCalledWith(
      expect.objectContaining({ scope: "filtered" }),
    );

    await act(async () => {
      vi.advanceTimersByTime(150);
      await Promise.resolve();
    });

    expect(appMocks.ListChatIndexSessions).toHaveBeenCalledWith({
      scope: "filtered",
      projectIds: [1, 2, 3],
      keyword: "",
      offset: 0,
      limit: 50,
    });

    // Stack agent tag 'Codex' + type keyword
    appMocks.ListChatIndexSessions.mockClear();
    fireEvent.change(input, { target: { value: "@Codex" } });
    await flush();
    fireEvent.keyDown(input, { key: "Enter" });
    await flush();
    fireEvent.change(input, { target: { value: "timeout" } });
    await flush();

    await act(async () => {
      vi.advanceTimersByTime(150);
      await Promise.resolve();
    });

    expect(appMocks.ListChatIndexSessions).toHaveBeenCalledWith({
      scope: "filtered",
      projectIds: [1, 2, 3],
      agentId: 7,
      keyword: "timeout",
      offset: 0,
      limit: 50,
    });
  });

  it("Given multi-word query, Then local matcher requires every word across title/project/agent/id and single-word pinyin still matches", async () => {
    appMocks.ProjectListTree.mockResolvedValue([
      mkProjectNode(11, "shop-server"),
    ]);
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [
        mkAgent({
          id: 1,
          name: "Codex",
          sessions: [
            mkSession({
              id: 55,
              agentId: 1,
              projectId: 11,
              title: "订单超时排查",
            }),
          ],
        }),
        mkAgent({
          id: 2,
          name: "Claude",
          sessions: [
            mkSession({
              id: 56,
              agentId: 2,
              projectId: 11,
              title: "年度报告",
            }),
          ],
        }),
      ],
    });

    renderPalette();
    await openFind();

    const input = screen.getByPlaceholderText(
      "Search chats, @ for project or agent",
    );
    fireEvent.change(input, { target: { value: "server codex" } });
    await flush();

    expect(screen.getByText("订单超时排查")).toBeInTheDocument();
    expect(screen.queryByText("年度报告")).toBeNull();

    // Pinyin single word still works locally
    fireEvent.change(input, { target: { value: "ndbg" } });
    await flush();
    expect(screen.getByText("年度报告")).toBeInTheDocument();
    expect(screen.queryByText("订单超时排查")).toBeNull();
  });

  it("Given a pending remote request with 0 local hits, Then No matches is NOT shown; when it fails, Search failed + keyboard-reachable Retry appear instead of No matches", async () => {
    vi.useFakeTimers();
    let rejectReq!: (err: Error) => void;
    // The first request is the recent list asked for on opening
    appMocks.ListChatIndexSessions.mockResolvedValueOnce({
      sessions: [],
      total: 0,
      hasMore: false,
    });
    appMocks.ListChatIndexSessions.mockImplementationOnce(
      () =>
        new Promise((_res, rej) => {
          rejectReq = rej;
        }),
    ).mockResolvedValueOnce({
      sessions: [mkSession({ id: 888, agentId: 1, title: "Recovered chat" })],
      total: 1,
      hasMore: false,
    });
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [mkAgent({ id: 1, name: "Codex", sessions: [] })],
    });

    renderPalette();
    await openFind();

    const input = screen.getByPlaceholderText(
      "Search chats, @ for project or agent",
    ) as HTMLInputElement;
    input.focus();
    fireEvent.change(input, { target: { value: "oldtopic" } });
    await flush();

    // Pending during debounce AND in-flight: must NOT show No matches
    expect(screen.queryByText("No matches")).toBeNull();
    await act(async () => {
      vi.advanceTimersByTime(150);
      await Promise.resolve();
    });
    expect(screen.queryByText("No matches")).toBeNull();

    // Reject request → show Search failed + Retry, still never No matches
    await act(async () => {
      rejectReq(new Error("boom"));
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(screen.queryByText("No matches")).toBeNull();
    expect(screen.getByText("Search failed")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();

    // Retry via keyboard (Enter on highlighted Retry item)
    await act(async () => {
      fireEvent.keyDown(input, { key: "Enter" });
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(appMocks.ListChatIndexSessions).toHaveBeenCalledTimes(3);
    expect(screen.getByText("Recovered chat")).toBeInTheDocument();
    expect(screen.queryByText("Search failed")).toBeNull();
  });

  it("Given a tagged project disappears from useProjectList, Then its tag is automatically removed", async () => {
    appMocks.ProjectListTree.mockResolvedValue([mkProjectNode(10, "shop")]);
    appMocks.ListChatAgents.mockResolvedValue({ agents: [] });

    renderPalette();
    await openFind();

    const input = screen.getByPlaceholderText(
      "Search chats, @ for project or agent",
    );
    fireEvent.change(input, { target: { value: "@shop" } });
    await flush();
    fireEvent.keyDown(input, { key: "Enter" });
    await flush();

    expect(screen.getByLabelText("Remove filter shop")).toBeInTheDocument();

    // Simulate project deletion in store
    await act(async () => {
      useProjectListStore.setState({ projects: [], loading: false });
    });
    await flush();

    expect(screen.queryByLabelText("Remove filter shop")).toBeNull();
  });

  it("Given search results from ListChatIndexSessions are on screen, When the project list is reloaded with the same content, Then the results stay, no loading state returns and no second request is issued", async () => {
    vi.useFakeTimers();
    appMocks.ProjectListTree.mockResolvedValue([mkProjectNode(10, "shop")]);
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [mkAgent({ id: 7, name: "Codex" })],
    });
    appMocks.ListChatIndexSessions.mockResolvedValue({
      sessions: [
        mkSession({
          id: 900,
          agentId: 7,
          projectId: 10,
          title: "Archived remote hit",
        }),
      ],
      total: 1,
      hasMore: false,
    });

    renderPalette();
    await openFind();
    appMocks.ListChatIndexSessions.mockClear();

    const input = screen.getByPlaceholderText(
      "Search chats, @ for project or agent",
    );
    fireEvent.change(input, { target: { value: "archived" } });
    await flush();
    await act(async () => {
      vi.advanceTimersByTime(150);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(screen.getByTitle("Archived remote hit")).toBeInTheDocument();
    expect(appMocks.ListChatIndexSessions).toHaveBeenCalledTimes(1);

    // 项目列表 reload：store 落下内容相同的新数组（任何组件挂载 useProjectList 都会触发）
    await act(async () => {
      void useProjectListStore.getState().reload();
      await Promise.resolve();
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(screen.getByTitle("Archived remote hit")).toBeInTheDocument();
    expect(screen.queryByText("Loading...")).toBeNull();
    expect(appMocks.ListChatIndexSessions).toHaveBeenCalledTimes(1);

    await act(async () => {
      vi.advanceTimersByTime(150);
      await Promise.resolve();
    });
    expect(appMocks.ListChatIndexSessions).toHaveBeenCalledTimes(1);
  });
});

describe("CommandPalette find mode — pages with text & passive locate on select (BDD)", () => {
  it("Given text and no tag, Then matching pages appear after sessions; with a tag, pages are hidden; selecting a chat opens it, navigates to /chat, closes palette and requests passive locate", async () => {
    appMocks.ProjectListTree.mockResolvedValue([mkProjectNode(10, "shop")]);
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [
        mkAgent({
          id: 1,
          name: "Codex",
          sessions: [
            mkSession({
              id: 301,
              agentId: 1,
              projectId: 10,
              title: "Memory leak check",
            }),
          ],
        }),
      ],
    });

    renderPalette("/issues");
    await openFind();

    const input = screen.getByPlaceholderText(
      "Search chats, @ for project or agent",
    );
    fireEvent.change(input, { target: { value: "Memory" } });
    await flush();

    const sessionTitle = screen.getByTitle("Memory leak check");
    // Highlight wraps matched word in <mark> inside a non-flex inline span
    const mark = sessionTitle.querySelector("mark");
    expect(mark?.textContent).toBe("Memory");
    expect(mark?.parentElement?.tagName).toBe("SPAN");

    const listbox = screen.getByRole("listbox");
    const navGroup = within(listbox)
      .getByText("Navigate")
      .closest("[cmdk-group]") as HTMLElement;
    const pageRow = within(navGroup).getByText("Memory");
    expect(
      sessionTitle.compareDocumentPosition(pageRow) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    // Selecting the session opens it, navigates to /chat, closes palette, requests passive locate
    fireEvent.click(sessionTitle);
    await flush();

    expect(useCommandPaletteStore.getState().open).toBe(false);
    expect(screen.getByTestId("location")).toHaveTextContent("/chat");
    expect(useChatTabsStore.getState().tabs[0]?.meta).toEqual({
      kind: "session",
      sessionId: 301,
    });
    expect(useSessionLocateStore.getState().request).toMatchObject({
      sessionId: 301,
      clearFilters: false,
    });

    // Reopen, add project tag, search "Memory" → pages must NOT appear
    await openFind();
    const input2 = screen.getByPlaceholderText(
      "Search chats, @ for project or agent",
    );
    fireEvent.change(input2, { target: { value: "@shop" } });
    await flush();
    fireEvent.keyDown(input2, { key: "Enter" });
    await flush();
    fireEvent.change(input2, { target: { value: "Memory" } });
    await flush();

    expect(screen.getByTitle("Memory leak check")).toBeInTheDocument();
    expect(
      within(screen.getByRole("listbox")).queryByText("Navigate"),
    ).toBeNull();
  });

  it("Given No project tag, Then ListChatIndexSessions receives projectIds=[0]; stale late responses are dropped; local hits stay visible on failure", async () => {
    vi.useFakeTimers();
    let resolveFirst!: (v: unknown) => void;
    // The first request is the recent list asked for on opening
    appMocks.ListChatIndexSessions.mockResolvedValueOnce({
      sessions: [],
      total: 0,
      hasMore: false,
    });
    appMocks.ListChatIndexSessions.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveFirst = resolve;
        }),
    ).mockRejectedValueOnce(new Error("network down"));

    appMocks.ListChatAgents.mockResolvedValue({
      agents: [
        mkAgent({
          id: 1,
          name: "Codex",
          sessions: [
            mkSession({
              id: 401,
              agentId: 1,
              projectId: 0,
              title: "Free chat local hit",
            }),
          ],
        }),
      ],
    });

    renderPalette();
    await openFind();

    const input = screen.getByPlaceholderText(
      "Search chats, @ for project or agent",
    );
    // Pick No project (first option in @)
    fireEvent.change(input, { target: { value: "@" } });
    await flush();
    fireEvent.keyDown(input, { key: "Enter" });
    await flush();

    await act(async () => {
      vi.advanceTimersByTime(150);
      await Promise.resolve();
    });
    expect(appMocks.ListChatIndexSessions).toHaveBeenCalledWith({
      scope: "filtered",
      projectIds: [0],
      keyword: "",
      offset: 0,
      limit: 50,
    });

    // Type query before first request resolves → triggers second request which fails
    fireEvent.change(input, { target: { value: "local" } });
    await flush();
    await act(async () => {
      vi.advanceTimersByTime(150);
      await Promise.resolve();
      await Promise.resolve();
    });

    // Late response from first request arrives → must be dropped
    await act(async () => {
      resolveFirst({
        sessions: [
          mkSession({
            id: 999,
            agentId: 1,
            projectId: 0,
            title: "Stale old result",
          }),
        ],
        total: 1,
        hasMore: false,
      });
      await Promise.resolve();
    });

    expect(screen.queryByTitle("Stale old result")).toBeNull();
    // Local hit stays visible alongside Search failed + Retry
    expect(screen.getByTitle("Free chat local hit")).toBeInTheDocument();
    expect(screen.getByText("Search failed")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
  });

  it("Given a tagged agent disappears from useChatAgents, Then its tag is automatically removed", async () => {
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [mkAgent({ id: 7, name: "Codex" })],
    });

    renderPalette();
    await openFind();

    const input = screen.getByPlaceholderText(
      "Search chats, @ for project or agent",
    );
    fireEvent.change(input, { target: { value: "@Codex" } });
    await flush();
    fireEvent.keyDown(input, { key: "Enter" });
    await flush();

    expect(screen.getByLabelText("Remove filter Codex")).toBeInTheDocument();

    await act(async () => {
      useChatAgentsStore.setState({ agents: [], loading: false });
    });
    await flush();

    expect(screen.queryByLabelText("Remove filter Codex")).toBeNull();
  });

  it("Given active filter tags in find mode, When closing and reopening or switching to ⌘K/⌘N and returning to ⌘P, Then filter tags are cleared", async () => {
    appMocks.ProjectListTree.mockResolvedValue([mkProjectNode(10, "shop")]);
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [mkAgent({ id: 7, name: "Codex" })],
    });

    renderPalette();
    await openFind();

    const pickShopTag = async () => {
      const input = screen.getByPlaceholderText(
        "Search chats, @ for project or agent",
      );
      fireEvent.change(input, { target: { value: "@shop" } });
      await flush();
      fireEvent.keyDown(input, { key: "Enter" });
      await flush();
      expect(screen.getByLabelText("Remove filter shop")).toBeInTheDocument();
    };

    // 1. 关闭后重新打开 ⌘P：筛选标签必须清空
    await pickShopTag();
    await act(async () => {
      useCommandPaletteStore.getState().close();
    });
    await flush();
    await openFind();
    expect(screen.queryByLabelText("Remove filter shop")).toBeNull();
    expect(
      screen.getByPlaceholderText("Search chats, @ for project or agent"),
    ).toBeInTheDocument();

    // 2. 切到 ⌘K 再切回 ⌘P：筛选标签必须清空
    await pickShopTag();
    await act(async () => {
      useCommandPaletteStore.getState().toggleMode("commands");
    });
    await flush();
    await act(async () => {
      useCommandPaletteStore.getState().toggleMode("find");
    });
    await flush();
    expect(screen.queryByLabelText("Remove filter shop")).toBeNull();

    // 3. 切到 ⌘N 再切回 ⌘P：筛选标签必须清空
    await pickShopTag();
    await act(async () => {
      useCommandPaletteStore.getState().openWith("> ");
    });
    await flush();
    await act(async () => {
      useCommandPaletteStore.getState().toggle();
    });
    await flush();
    expect(screen.queryByLabelText("Remove filter shop")).toBeNull();
  });
});
