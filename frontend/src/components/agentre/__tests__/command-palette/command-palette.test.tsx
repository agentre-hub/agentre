import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import React from "react";
import { MemoryRouter, useLocation } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ThemeProvider } from "@agentre-hub/agentre-ui";

import type { AgentSlim } from "@/hooks/use-chat-agents";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { useCommandPaletteStore } from "@/stores/command-palette-store";
import { useNewAgentIntentStore } from "@/stores/new-agent-intent-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionStatusStore } from "@/stores/session-status-store";

// 直接 mock 整个 useChatAgents hook —— 避开 Wails 模块多层 mock 的解析路径风险。
const hookMocks = vi.hoisted(() => ({
  useChatAgents: vi.fn(),
}));

vi.mock("@/hooks/use-chat-agents", () => ({
  useChatAgents: hookMocks.useChatAgents,
}));

import { CommandPalette } from "../../command-palette";
import { CMD_NEW_CHAT_ID, PALETTE_COMMANDS_ID } from "../../shortcuts/registry";
import { STORAGE_KEY as SHORTCUTS_STORAGE_KEY } from "../../shortcuts/storage";
import {
  ShortcutsProvider,
  useShortcutsContext,
} from "../../shortcuts/shortcuts-provider";
import type { KeyChord } from "../../shortcuts/types";

const MOCK_AGENTS = [
  {
    id: 1,
    name: "CEO 助手",
    avatarColor: "agent-1",
    avatarIcon: "",
    avatarDataUrl: "",
    backendType: "",
    chattable: true,
    pinned: true,
    activeCount: 1,
    recentCount: 2,
    totalSessions: 2,
    sessions: [
      {
        id: 101,
        title: "年度报告 v2",
        status: "running",
        needsAttention: false,
        lastMessageAt: Date.now(),
      },
      {
        id: 102,
        title: "周报草稿",
        status: "idle",
        needsAttention: false,
        lastMessageAt: Date.now() - 10000,
      },
    ],
    attentionSessions: [],
  },
] as unknown as AgentSlim[];

beforeEach(() => {
  localStorage.clear();
  useCommandPaletteStore.setState({
    open: false,
    mode: "find",
    initialQuery: "",
  });
  useSessionMetaStore.getState().__reset();
  useSessionStatusStore.setState({ statuses: new Map() });
  useChatTabsStore.setState({ tabs: [], activeTabId: null });
  hookMocks.useChatAgents.mockReturnValue({
    agents: MOCK_AGENTS,
    loading: false,
    error: null,
    reload: vi.fn(),
  });
});

function LocationProbe() {
  return <output data-testid="location">{useLocation().pathname}</output>;
}

function renderPalette() {
  return render(
    <MemoryRouter initialEntries={["/chat"]}>
      <LocationProbe />
      <ShortcutsProvider platform="darwin">
        <CommandPalette />
      </ShortcutsProvider>
    </MemoryRouter>,
    { wrapper: ThemeProvider },
  );
}

describe("CommandPalette", () => {
  it("renders nothing when palette is closed", () => {
    renderPalette();
    expect(
      screen.queryByPlaceholderText("Search chats, @ for project or agent"),
    ).toBeNull();
  });

  it("opens via store and lists sessions", async () => {
    renderPalette();
    act(() => useCommandPaletteStore.getState().setOpen(true));
    await waitFor(() =>
      expect(
        screen.getByPlaceholderText("Search chats, @ for project or agent"),
      ).toBeInTheDocument(),
    );
    expect(await screen.findByText("年度报告 v2")).toBeInTheDocument();
    expect(screen.getByText("周报草稿")).toBeInTheDocument();
  });

  it("Given a finished session nobody has read, Then its row says Unread like the sidebar, not Waiting", async () => {
    useSessionMetaStore.getState().bulkUpsert([
      [101, { title: "年度报告 v2", lastMessageAt: 100, lastReadAt: 100 }],
      [102, { title: "周报草稿", lastMessageAt: 100, lastReadAt: 1 }],
    ]);
    useSessionStatusStore
      .getState()
      .bulkUpsert([[101, { agentStatus: "running", needsAttention: false }]]);
    renderPalette();
    act(() => useCommandPaletteStore.getState().setOpen(true));
    const row = async (title: string) =>
      (await screen.findByText(title)).closest<HTMLElement>("[cmdk-item]")!;

    const unread = await row("周报草稿");
    expect(within(unread).getByText("Unread")).toBeInTheDocument();
    expect(within(unread).queryByText("Waiting")).toBeNull();
    expect(
      (await row("年度报告 v2")).querySelector('[data-slot="status-mark"]'),
    ).toHaveAttribute("data-state", "running");
  });

  it("Given the palette opens in find mode with unread and running sessions, Then it splits into Needs attention and Recent", async () => {
    useSessionMetaStore.getState().bulkUpsert([
      [101, { title: "年度报告 v2", lastMessageAt: 100, lastReadAt: 100 }],
      [102, { title: "周报草稿", lastMessageAt: 100, lastReadAt: 1 }],
    ]);
    useSessionStatusStore
      .getState()
      .bulkUpsert([[101, { agentStatus: "running", needsAttention: false }]]);
    renderPalette();
    act(() => useCommandPaletteStore.getState().setOpen(true));
    await screen.findByText("年度报告 v2");
    expect(screen.getByText("Needs attention")).toBeInTheDocument();
    expect(screen.getByText("Recent")).toBeInTheDocument();

    act(() => useCommandPaletteStore.getState().setOpen(false));
    act(() => useCommandPaletteStore.getState().openWith("> "));
    await screen.findByText("New agent");
    expect(screen.queryByText("Needs attention")).toBeNull();
  });

  it("Given a query nothing matches, Then it says so without claiming only sessions were searched", async () => {
    renderPalette();
    act(() => useCommandPaletteStore.getState().setOpen(true));
    await userEvent.type(
      await screen.findByPlaceholderText(
        "Search chats, @ for project or agent",
      ),
      "zzqqxx",
    );
    expect(await screen.findByText("No matches")).toBeInTheDocument();
  });

  it("filters by pinyin (ndbg → 年度报告)", async () => {
    renderPalette();
    act(() => useCommandPaletteStore.getState().setOpen(true));
    const input = await screen.findByPlaceholderText(
      "Search chats, @ for project or agent",
    );
    await screen.findByText("年度报告 v2");
    await userEvent.type(input, "ndbg");
    await waitFor(() => {
      expect(screen.queryByText("周报草稿")).toBeNull();
    });
    expect(screen.getByText("年度报告 v2")).toBeInTheDocument();
  });

  it("clicking a session opens a session tab and closes palette", async () => {
    renderPalette();
    act(() => useCommandPaletteStore.getState().setOpen(true));
    const row = await screen.findByText("年度报告 v2");
    await userEvent.click(row);
    await waitFor(() => {
      const { tabs, activeTabId } = useChatTabsStore.getState();
      expect(tabs).toHaveLength(1);
      expect(tabs[0].id).toBe(activeTabId);
      expect(tabs[0].meta).toEqual({ kind: "session", sessionId: 101 });
      expect(useCommandPaletteStore.getState().open).toBe(false);
    });
  });

  it("Given the palette, When the Memory page entry is picked, Then it navigates to /memory", async () => {
    renderPalette();
    act(() => useCommandPaletteStore.getState().setOpen(true));
    const input = await screen.findByPlaceholderText(
      "Search chats, @ for project or agent",
    );
    await userEvent.type(input, "Memory");
    await userEvent.click(await screen.findByText("Memory"));
    expect(screen.getByTestId("location")).toHaveTextContent("/memory");
  });

  it("Given the palette, When the Apps page entry is picked, Then it navigates to /apps", async () => {
    renderPalette();
    act(() => useCommandPaletteStore.getState().setOpen(true));
    const input = await screen.findByPlaceholderText(
      "Search chats, @ for project or agent",
    );
    await userEvent.type(input, "Apps");
    await userEvent.click(await screen.findByText("Apps"));
    expect(screen.getByTestId("location")).toHaveTextContent("/apps");
  });

  it("Given commands mode, when New agent is selected, then it navigates to org and requests the dialog", async () => {
    useNewAgentIntentStore.getState().consume();
    renderPalette();
    act(() => useCommandPaletteStore.getState().openMode("commands"));
    const input = await screen.findByPlaceholderText("Type a command...");
    await userEvent.type(input, "New agent");

    await userEvent.click(await screen.findByText("New agent"));

    expect(screen.getByTestId("location")).toHaveTextContent("/org");
    expect(useNewAgentIntentStore.getState().consume()).toBe(true);
  });

  it("Given find mode, When typing '>' as first character, Then it switches to commands mode (not new-chat) and swallows '>'", async () => {
    renderPalette();
    act(() => useCommandPaletteStore.getState().openMode("find"));
    const input = await screen.findByPlaceholderText(
      "Search chats, @ for project or agent",
    );
    await userEvent.type(input, ">");

    const cmdInput = await screen.findByPlaceholderText("Type a command...");
    expect(cmdInput).toHaveValue("");
    expect(useCommandPaletteStore.getState().mode).toBe("commands");
    expect(screen.queryByText("New chat with")).toBeNull();
    expect(screen.getByText("Settings")).toBeInTheDocument();
    expect(screen.getByText("New agent")).toBeInTheDocument();
  });

  it("Given find mode, When pasting '>Memory', Then it switches to commands mode with 'Memory' as query", async () => {
    renderPalette();
    act(() => useCommandPaletteStore.getState().openMode("find"));
    const input = await screen.findByPlaceholderText(
      "Search chats, @ for project or agent",
    );
    await userEvent.click(input);
    await userEvent.paste(">Memory");

    const cmdInput = await screen.findByPlaceholderText("Type a command...");
    expect(cmdInput).toHaveValue("Memory");
    expect(await screen.findByText("Memory")).toBeInTheDocument();
    expect(screen.queryByText("Board")).toBeNull();
  });

  it("Given commands mode, When searching unmatched text, Then it shows 'No matching commands'", async () => {
    renderPalette();
    act(() => useCommandPaletteStore.getState().openMode("commands"));
    const input = await screen.findByPlaceholderText("Type a command...");
    await userEvent.type(input, "zzqqxx");

    expect(await screen.findByText("No matching commands")).toBeInTheDocument();
  });

  it("Given commands mode, When switching to find or new-chat via store, Then the typed text is cleared", async () => {
    renderPalette();
    act(() => useCommandPaletteStore.getState().openMode("commands"));
    const cmdInput = await screen.findByPlaceholderText("Type a command...");
    await userEvent.type(cmdInput, "mem");
    expect(cmdInput).toHaveValue("mem");

    act(() => useCommandPaletteStore.getState().toggle());
    const findInput = await screen.findByPlaceholderText(
      "Search chats, @ for project or agent",
    );
    expect(findInput).toHaveValue("");
    await userEvent.type(findInput, "abc");

    act(() => useCommandPaletteStore.getState().openWith("> "));
    const newChatInput = await screen.findByPlaceholderText("Type an agent…");
    expect(newChatInput).toHaveValue("");
  });
});

describe("CommandPalette — Footer 快捷键提示（快捷键 Provider 集成）", () => {
  function RebindAction({ id, chord }: { id: string; chord: KeyChord }) {
    const { setBinding } = useShortcutsContext();
    React.useEffect(() => {
      setBinding(id, chord);
      // 只挂载时重绑一次：验证 Footer 从同一份绑定数据重新格式化
      // eslint-disable-next-line react-hooks/exhaustive-deps
    }, []);
    return null;
  }

  function renderPaletteWithRebind(id: string, chord: KeyChord) {
    return render(
      <MemoryRouter initialEntries={["/chat"]}>
        <ShortcutsProvider platform="darwin">
          <RebindAction id={id} chord={chord} />
          <CommandPalette />
        </ShortcutsProvider>
      </MemoryRouter>,
      { wrapper: ThemeProvider },
    );
  }

  it("find 模式同时显示 cmd.new-chat (⌘N) 与 palette.commands (⌘K) 默认绑定（macOS）", async () => {
    renderPalette();
    act(() => useCommandPaletteStore.getState().setOpen(true));

    expect(await screen.findByText("New chat")).toBeInTheDocument();
    expect(screen.getByText("⌘N")).toBeInTheDocument();
    expect(screen.getByText("Commands")).toBeInTheDocument();
    expect(screen.getByText("⌘K")).toBeInTheDocument();
  });

  it("重绑 cmd.new-chat 或 palette.commands 后 Footer 立即显示重绑后的按键", async () => {
    renderPaletteWithRebind(CMD_NEW_CHAT_ID, {
      mod: "primary-shift",
      key: "K",
    });
    act(() => useCommandPaletteStore.getState().setOpen(true));

    expect(await screen.findByText("New chat")).toBeInTheDocument();
    expect(await screen.findByText("⌘⇧K")).toBeInTheDocument();
  });

  it("重绑 palette.commands 后 Footer 立即显示重绑后的命令面板按键", async () => {
    renderPaletteWithRebind(PALETTE_COMMANDS_ID, {
      mod: "primary",
      key: "L",
    });
    act(() => useCommandPaletteStore.getState().setOpen(true));

    expect(await screen.findByText("Commands")).toBeInTheDocument();
    expect(await screen.findByText("⌘L")).toBeInTheDocument();
  });

  it("当 palette.commands 因冲突未绑定时，Footer 隐藏命令提示，保留已绑定的新建对话提示", async () => {
    // 用户把 nav.chat 改绑到 ⌘K → 启动读入时 palette.commands 让位而处于未绑定状态
    localStorage.setItem(
      SHORTCUTS_STORAGE_KEY,
      JSON.stringify({
        version: 1,
        bindings: { "nav.chat": { mod: "primary", key: "K" } },
      }),
    );
    renderPalette();
    act(() => useCommandPaletteStore.getState().setOpen(true));

    expect(await screen.findByText("New chat")).toBeInTheDocument();
    expect(screen.getByText("⌘N")).toBeInTheDocument();
    expect(screen.queryByText("Commands")).toBeNull();
    expect(screen.queryByText("⌘K")).toBeNull();
  });

  it("commands 模式 Footer 只显示 ↑↓、↵ Run、Esc，不显示 ⌫ 清上下文或 ⌘N/⌘K", async () => {
    renderPalette();
    act(() => useCommandPaletteStore.getState().openMode("commands"));

    const runLabel = await screen.findByText("Run");
    expect(runLabel).toBeInTheDocument();
    const footer = runLabel.parentElement!.parentElement!;
    expect(within(runLabel.parentElement!).getByText("↵")).toBeInTheDocument();
    expect(within(footer).getByText("↑↓")).toBeInTheDocument();
    expect(within(footer).getByText("Esc")).toBeInTheDocument();
    expect(within(footer).queryByText("Clear context")).toBeNull();
    expect(within(footer).queryByText("⌘N")).toBeNull();
    expect(within(footer).queryByText("⌘K")).toBeNull();
  });
});
