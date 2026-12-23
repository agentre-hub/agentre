import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import * as React from "react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ThemeProvider, useTheme } from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";
import { useActiveChatActionsStore } from "@/stores/active-chat-actions-store";
import { useChatAgentsStore } from "@/stores/chat-agents-store";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { useCommandPaletteStore } from "@/stores/command-palette-store";
import { useNewAgentIntentStore } from "@/stores/new-agent-intent-store";
import { useNewProjectIntentStore } from "@/stores/new-project-intent-store";
import {
  mountSessionIndexFilter,
  useSessionIndexFilterStore,
} from "@/stores/session-index-filter-store";
import { useSessionLocateStore } from "@/stores/session-locate-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionReadStore } from "@/stores/session-read-store";
import { useSessionStatusStore } from "@/stores/session-status-store";
import { useSettingsDialogStore } from "@/stores/settings-dialog-store";
import { useSidebarAxisStore } from "@/stores/sidebar-axis-store";
import { useToolWindowLayout } from "@/stores/tool-window-layout-store";

const appMocks = vi.hoisted(() => ({
  ListChatAgents: vi.fn(),
  ListChatIndexSessions: vi.fn(),
  ListChatSessionsByIDs: vi.fn(),
  ProjectGet: vi.fn(),
  ProjectLocationList: vi.fn(),
  ProjectListTree: vi.fn(),
}));

vi.mock("../../../../../wailsjs/go/app/App", () => appMocks);

import { CommandPalette } from "../../command-palette";
import { CMD_NEW_CHAT_ID, SESSION_LOCATE_ID } from "../../shortcuts/registry";
import {
  ShortcutsProvider,
  useShortcutsContext,
} from "../../shortcuts/shortcuts-provider";
import { STORAGE_KEY as SHORTCUTS_STORAGE_KEY } from "../../shortcuts/storage";
import type { KeyChord } from "../../shortcuts/types";

function LocationProbe() {
  return <output data-testid="location">{useLocation().pathname}</output>;
}

function ThemeProbe() {
  const { effectiveTheme, themePreference } = useTheme();
  return (
    <output
      data-testid="theme-probe"
      data-effective={effectiveTheme}
      data-preference={themePreference}
    />
  );
}

// 模拟 /chat 页的 filter 挂载生命周期（离开 /chat 重置，回到 /chat 挂上）。
function ChatRouteLifecycle() {
  React.useEffect(() => mountSessionIndexFilter(), []);
  return <div data-testid="chat-route-marker">chat</div>;
}

function RebindOnce({ id, chord }: { id: string; chord: KeyChord }) {
  const { setBinding } = useShortcutsContext();
  React.useEffect(() => {
    setBinding(id, chord);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  return null;
}

function renderCommandsHarness(opts?: {
  initialPath?: string;
  rebind?: { id: string; chord: KeyChord };
  extra?: React.ReactNode;
}) {
  return render(
    <ThemeProvider storage={null}>
      <MemoryRouter initialEntries={[opts?.initialPath ?? "/chat"]}>
        <LocationProbe />
        <ThemeProbe />
        <ShortcutsProvider platform="darwin">
          {opts?.rebind ? (
            <RebindOnce id={opts.rebind.id} chord={opts.rebind.chord} />
          ) : null}
          <Routes>
            <Route path="/chat" element={<ChatRouteLifecycle />} />
            <Route path="*" element={<div data-testid="other-route" />} />
          </Routes>
          {opts?.extra}
          <CommandPalette />
        </ShortcutsProvider>
      </MemoryRouter>
    </ThemeProvider>,
  );
}

beforeEach(async () => {
  localStorage.clear();
  await i18n.changeLanguage("en");
  appMocks.ListChatAgents.mockReset().mockResolvedValue({ agents: [] });
  appMocks.ListChatIndexSessions.mockReset().mockResolvedValue({
    sessions: [],
    total: 0,
    hasMore: false,
  });
  appMocks.ListChatSessionsByIDs.mockReset().mockResolvedValue({
    sessions: [],
  });
  appMocks.ProjectGet.mockReset().mockResolvedValue({
    project: null,
    directMembers: [],
    inheritedMembers: [],
  });
  appMocks.ProjectLocationList.mockReset().mockResolvedValue([]);
  appMocks.ProjectListTree.mockReset().mockResolvedValue([]);

  useChatAgentsStore.getState().__reset();
  useActiveChatActionsStore.getState().__reset();
  useSessionMetaStore.getState().__reset();
  useSessionStatusStore.setState({ statuses: new Map() });
  useSessionReadStore.setState({ overrides: new Map() });
  useSessionIndexFilterStore.getState().__reset();
  useSessionLocateStore.setState({ request: null });
  useSidebarAxisStore.getState().setAxis("project");
  useToolWindowLayout.setState({ sessionListCollapsed: false });
  useSettingsDialogStore.setState({ open: false, page: "appearance" });
  useNewAgentIntentStore.getState().consume();
  useNewProjectIntentStore.getState().consume();
  useChatTabsStore.setState({
    tabs: [],
    activeTabId: null,
    closedTabs: [],
    pendingComposerFocusSessionId: null,
  });
  useCommandPaletteStore.setState({
    open: false,
    mode: "find",
    initialQuery: "",
  });
});

afterEach(async () => {
  await i18n.changeLanguage("en");
});

describe("CommandPalette — ⌘K commands mode (BDD)", () => {
  it("Given an active local session with full capabilities, When opening commands mode, Then groups appear in the fixed order with no delete command", async () => {
    useChatTabsStore.getState().openSession(42);
    useSessionMetaStore
      .getState()
      .bulkUpsert([[42, { title: "Checkout refactor" }]]);
    useActiveChatActionsStore.getState().register(
      42,
      {
        canGenerateTitle: true,
        titleRegenerating: false,
        canCopyLaunchCommand: true,
        rename: vi.fn(),
        regenerateTitle: vi.fn(),
        copyLaunchCommand: vi.fn(),
      },
      {},
    );

    renderCommandsHarness();
    act(() => useCommandPaletteStore.getState().openMode("commands"));

    const currentHeading = await screen.findByText(
      "Current chat · Checkout refactor",
    );
    const jumpHeading = screen.getByText("Jump");
    const listHeading = screen.getByText("Chat list");
    const newHeading = screen.getByText("New");
    const appearanceHeading = screen.getByText("Appearance");

    expect(
      currentHeading.compareDocumentPosition(jumpHeading) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      jumpHeading.compareDocumentPosition(listHeading) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      listHeading.compareDocumentPosition(newHeading) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      newHeading.compareDocumentPosition(appearanceHeading) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    expect(screen.queryByText(/delete/i)).toBeNull();
  });

  it("Given no active tab, When opening commands mode, Then current-chat group heading is omitted", async () => {
    renderCommandsHarness();
    act(() => useCommandPaletteStore.getState().openMode("commands"));

    await screen.findByText("Jump");
    expect(screen.queryByText(/Current chat/)).toBeNull();
  });

  it("Given shortcuts in provider, When viewing / rebinding / conflicting, Then rows show the current shortcut, follow rebinds, and show nothing when unbound", async () => {
    useChatTabsStore.getState().openSession(42);
    useSessionMetaStore.getState().bulkUpsert([[42, { title: "Refactor" }]]);

    // 冲突：用户把 nav.chat 改绑到 ⇧⌘E → session.locate 让位未绑定
    localStorage.setItem(
      SHORTCUTS_STORAGE_KEY,
      JSON.stringify({
        version: 1,
        bindings: {
          "nav.chat": { mod: "primary-shift", key: "E" },
        },
      }),
    );

    renderCommandsHarness({
      rebind: { id: CMD_NEW_CHAT_ID, chord: { mod: "primary", key: "L" } },
    });
    act(() => useCommandPaletteStore.getState().openMode("commands"));

    const locateRow = (await screen.findByText("Locate in list")).closest(
      "[cmdk-item]",
    )!;
    // 未绑定：不显示快捷键
    expect(within(locateRow as HTMLElement).queryByText("⌘⇧E")).toBeNull();

    const newChatRow = screen.getByText("New chat").closest("[cmdk-item]")!;
    // 跟随改绑后的快捷键
    expect(
      within(newChatRow as HTMLElement).getByText("⌘L"),
    ).toBeInTheDocument();

    const settingsRow = screen.getByText("Settings").closest("[cmdk-item]")!;
    expect(
      within(settingsRow as HTMLElement).getByText("⌘,"),
    ).toBeInTheDocument();

    // 没有快捷键的命令不显示 kbd
    const themeRow = screen
      .getByText("Toggle light / dark")
      .closest("[cmdk-item]")!;
    expect(themeRow.querySelector("kbd")).toBeNull();
  });

  it("Given Chinese locale, When typing pinyin 'zdbq' and pressing Enter, Then 置顶标签 is highlighted as best match and runs", async () => {
    await i18n.changeLanguage("zh-CN");
    useChatTabsStore.getState().openSession(42);
    useSessionMetaStore.getState().bulkUpsert([[42, { title: "结算页" }]]);

    renderCommandsHarness();
    act(() => useCommandPaletteStore.getState().openMode("commands"));

    const input = await screen.findByPlaceholderText("输入命令…");
    await userEvent.type(input, "zdbq");

    const pinItem = (await screen.findByText("置顶标签")).closest(
      "[cmdk-item]",
    )!;
    expect(pinItem).toHaveAttribute("aria-selected", "true");

    await userEvent.keyboard("{Enter}");
    expect(useChatTabsStore.getState().tabs[0]?.isPinned).toBe(true);
    expect(useCommandPaletteStore.getState().open).toBe(false);
  });

  it("Given a stronger match in a later group ('新': 重新生成标题 vs 新建对话), When typing and pressing Enter, Then groups stay in order and Enter runs the best match", async () => {
    await i18n.changeLanguage("zh-CN");
    const regenerateTitle = vi.fn();
    useChatTabsStore.getState().openSession(42);
    useSessionMetaStore.getState().bulkUpsert([[42, { title: "结算页" }]]);
    useActiveChatActionsStore.getState().register(
      42,
      {
        canGenerateTitle: true,
        titleRegenerating: false,
        canCopyLaunchCommand: true,
        rename: vi.fn(),
        regenerateTitle,
        copyLaunchCommand: vi.fn(),
      },
      {},
    );

    renderCommandsHarness();
    act(() => useCommandPaletteStore.getState().openMode("commands"));

    const input = await screen.findByPlaceholderText("输入命令…");
    fireEvent.change(input, { target: { value: "新" } });

    await waitFor(() => {
      const newChatItem = document.querySelector(
        '[cmdk-item][data-value="cmd-new-chat"]',
      );
      expect(newChatItem).toHaveAttribute("aria-selected", "true");
    });

    // 分组顺序保持不变（当前对话仍在新建之前），但高亮与回车落在得分更高的「新建对话」。
    const currentHeading = screen.getByText("当前对话 · 结算页");
    const newHeading = screen.getByText("新建");
    expect(
      currentHeading.compareDocumentPosition(newHeading) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    fireEvent.keyDown(input, { key: "Enter" });
    expect(regenerateTitle).not.toHaveBeenCalled();
    expect(useCommandPaletteStore.getState().open).toBe(true);
    expect(useCommandPaletteStore.getState().mode).toBe("new-chat");
  });

  it("Given two registered ChatPanels, When switching active tab or unmounting the other, Then commands target the active session's panel", async () => {
    const rename1 = vi.fn();
    const rename2 = vi.fn();
    const owner1 = {};
    const owner2 = {};

    useChatTabsStore.getState().openSessionInNewTab(1);
    useChatTabsStore.getState().openSessionInNewTab(2);
    useSessionMetaStore.getState().bulkUpsert([
      [1, { title: "Chat One" }],
      [2, { title: "Chat Two" }],
    ]);
    useActiveChatActionsStore.getState().register(
      1,
      {
        canGenerateTitle: false,
        titleRegenerating: false,
        canCopyLaunchCommand: false,
        rename: rename1,
        regenerateTitle: vi.fn(),
        copyLaunchCommand: vi.fn(),
      },
      owner1,
    );
    useActiveChatActionsStore.getState().register(
      2,
      {
        canGenerateTitle: true,
        titleRegenerating: false,
        canCopyLaunchCommand: true,
        rename: rename2,
        regenerateTitle: vi.fn(),
        copyLaunchCommand: vi.fn(),
      },
      owner2,
    );

    renderCommandsHarness();
    act(() => useCommandPaletteStore.getState().openMode("commands"));

    expect(
      await screen.findByText("Current chat · Chat Two"),
    ).toBeInTheDocument();
    await userEvent.click(screen.getByText("Rename"));
    expect(rename2).toHaveBeenCalledTimes(1);
    expect(rename1).not.toHaveBeenCalled();

    // 卸载 2 号面板不影响 1 号注册；切到 1 号标签后调用 1 号的 rename。
    act(() => {
      useActiveChatActionsStore.getState().unregister(2, owner2);
      const tab1 = useChatTabsStore
        .getState()
        .tabs.find((t) => t.meta.kind === "session" && t.meta.sessionId === 1)!;
      useChatTabsStore.getState().setActive(tab1.id);
      useCommandPaletteStore.getState().openMode("commands");
    });

    expect(
      await screen.findByText("Current chat · Chat One"),
    ).toBeInTheDocument();
    expect(screen.queryByText("Regenerate title")).toBeNull();
    expect(screen.queryByText("Copy launch command")).toBeNull();
    await userEvent.click(screen.getByText("Rename"));
    expect(rename1).toHaveBeenCalledTimes(1);
  });

  it("Given another route (/issues), When running Rename / Regenerate title / Locate, Then it navigates to /chat first and calls the real handler", async () => {
    const rename = vi.fn();
    const regenerateTitle = vi.fn();
    const copyLaunchCommand = vi.fn();
    useChatTabsStore.getState().openSession(42);
    useSessionMetaStore.getState().bulkUpsert([[42, { title: "On chat" }]]);
    useActiveChatActionsStore.getState().register(
      42,
      {
        canGenerateTitle: true,
        titleRegenerating: false,
        canCopyLaunchCommand: true,
        rename,
        regenerateTitle,
        copyLaunchCommand,
      },
      {},
    );

    renderCommandsHarness({ initialPath: "/issues" });
    act(() => useCommandPaletteStore.getState().openMode("commands"));

    await userEvent.click(await screen.findByText("Rename"));
    expect(screen.getByTestId("location")).toHaveTextContent("/chat");
    expect(rename).toHaveBeenCalledTimes(1);

    // 回到 /issues，再测 Locate in list
    act(() => useCommandPaletteStore.getState().openMode("commands"));
    await userEvent.click(await screen.findByText("Board"));
    expect(screen.getByTestId("location")).toHaveTextContent("/issues");

    act(() => useCommandPaletteStore.getState().openMode("commands"));
    await userEvent.click(await screen.findByText("Locate in list"));
    expect(screen.getByTestId("location")).toHaveTextContent("/chat");
    expect(useSessionLocateStore.getState().request).toMatchObject({
      sessionId: 42,
      clearFilters: true,
    });

    // 复制启动命令
    act(() => useCommandPaletteStore.getState().openMode("commands"));
    await userEvent.click(await screen.findByText("Copy launch command"));
    expect(copyLaunchCommand).toHaveBeenCalledTimes(1);

    // 重新生成标题
    act(() => useCommandPaletteStore.getState().openMode("commands"));
    await userEvent.click(await screen.findByText("Regenerate title"));
    expect(regenerateTitle).toHaveBeenCalledTimes(1);
  });

  it("Given an active tab, When running Pin tab and then Unpin tab, Then useChatTabsStore.togglePin updates isPinned", async () => {
    useChatTabsStore.getState().openSession(42);
    renderCommandsHarness();

    act(() => useCommandPaletteStore.getState().openMode("commands"));
    await userEvent.click(await screen.findByText("Pin tab"));
    expect(useChatTabsStore.getState().tabs[0]?.isPinned).toBe(true);

    act(() => useCommandPaletteStore.getState().openMode("commands"));
    await userEvent.click(await screen.findByText("Unpin tab"));
    expect(useChatTabsStore.getState().tabs[0]?.isPinned).toBe(false);
  });

  it("Given a closed session tab, When running Reopen closed tab from /issues, Then it restores the tab and navigates to /chat", async () => {
    appMocks.ListChatSessionsByIDs.mockResolvedValue({
      sessions: [{ id: 55 }],
    });
    useChatTabsStore.getState().openSession(55);
    const tabId = useChatTabsStore.getState().tabs[0]!.id;
    useChatTabsStore.getState().closeTab(tabId);
    expect(useChatTabsStore.getState().tabs).toHaveLength(0);

    renderCommandsHarness({ initialPath: "/issues" });
    act(() => useCommandPaletteStore.getState().openMode("commands"));

    await userEvent.click(await screen.findByText("Reopen closed tab"));

    await waitFor(() => {
      expect(useChatTabsStore.getState().tabs).toHaveLength(1);
      expect(useChatTabsStore.getState().tabs[0]?.meta).toEqual({
        kind: "session",
        sessionId: 55,
      });
      expect(screen.getByTestId("location")).toHaveTextContent("/chat");
    });
  });

  it("Given /issues with collapsed left list, When running Unread only or Group by time, Then it navigates to /chat, expands the list, and keeps the filter/axis applied", async () => {
    useToolWindowLayout.setState({ sessionListCollapsed: true });
    renderCommandsHarness({ initialPath: "/issues" });

    act(() => useCommandPaletteStore.getState().openMode("commands"));
    await userEvent.click(await screen.findByText("Unread only"));

    await waitFor(() => {
      expect(screen.getByTestId("location")).toHaveTextContent("/chat");
      expect(screen.getByTestId("chat-route-marker")).toBeInTheDocument();
    });
    // 等待任何微任务结算后筛选依然保留
    await act(async () => {
      await Promise.resolve();
    });
    expect(useSessionIndexFilterStore.getState().statusFilter).toBe("unread");
    expect(useToolWindowLayout.getState().sessionListCollapsed).toBe(false);

    // 再从 /issues 切回，测按时间分组
    act(() => useCommandPaletteStore.getState().openMode("commands"));
    await userEvent.click(await screen.findByText("Board"));
    await waitFor(() =>
      expect(screen.getByTestId("location")).toHaveTextContent("/issues"),
    );
    useToolWindowLayout.setState({ sessionListCollapsed: true });

    act(() => useCommandPaletteStore.getState().openMode("commands"));
    await userEvent.click(await screen.findByText("Group by time"));

    await waitFor(() =>
      expect(screen.getByTestId("location")).toHaveTextContent("/chat"),
    );
    expect(useSidebarAxisStore.getState().axis).toBe("time");
    expect(useToolWindowLayout.getState().sessionListCollapsed).toBe(false);
  });

  it("Given commands mode, When running New chat, Then it switches directly to new-chat mode without ever closing", async () => {
    renderCommandsHarness();
    act(() => useCommandPaletteStore.getState().openMode("commands"));

    const observedOpens: boolean[] = [];
    const unsub = useCommandPaletteStore.subscribe((s) => {
      observedOpens.push(s.open);
    });

    await userEvent.click(await screen.findByText("New chat"));
    unsub();

    expect(observedOpens).not.toContain(false);
    expect(useCommandPaletteStore.getState().open).toBe(true);
    expect(useCommandPaletteStore.getState().mode).toBe("new-chat");
  });

  it("Given commands mode on /issues with collapsed sidebar, When running New project, Then it closes palette, goes to /chat, emits one-shot intent, and does NOT expand sidebar", async () => {
    useToolWindowLayout.setState({ sessionListCollapsed: true });
    renderCommandsHarness({ initialPath: "/issues" });

    act(() => useCommandPaletteStore.getState().openMode("commands"));
    await userEvent.click(await screen.findByText("New project"));

    expect(useCommandPaletteStore.getState().open).toBe(false);
    expect(screen.getByTestId("location")).toHaveTextContent("/chat");
    expect(useNewProjectIntentStore.getState().consume()).toBe(true);
    expect(useNewProjectIntentStore.getState().consume()).toBe(false);
    expect(useToolWindowLayout.getState().sessionListCollapsed).toBe(true);
  });

  it("Given theme preference is system (resolved light), When running Toggle light / dark twice, Then it toggles dark then light via ThemeProvider", async () => {
    renderCommandsHarness();
    expect(screen.getByTestId("theme-probe")).toHaveAttribute(
      "data-preference",
      "system",
    );
    expect(screen.getByTestId("theme-probe")).toHaveAttribute(
      "data-effective",
      "light",
    );

    act(() => useCommandPaletteStore.getState().openMode("commands"));
    await userEvent.click(await screen.findByText("Toggle light / dark"));
    expect(screen.getByTestId("theme-probe")).toHaveAttribute(
      "data-effective",
      "dark",
    );
    expect(screen.getByTestId("theme-probe")).toHaveAttribute(
      "data-preference",
      "dark",
    );

    act(() => useCommandPaletteStore.getState().openMode("commands"));
    await userEvent.click(await screen.findByText("Toggle light / dark"));
    expect(screen.getByTestId("theme-probe")).toHaveAttribute(
      "data-effective",
      "light",
    );
    expect(screen.getByTestId("theme-probe")).toHaveAttribute(
      "data-preference",
      "light",
    );
  });

  it("Given running Rename opens a dialog with an autofocused input, Then closing the palette does not steal focus away from that input", async () => {
    function RenameDialogHost() {
      const [open, setOpen] = React.useState(false);
      const inputRef = React.useRef<HTMLInputElement>(null);
      React.useEffect(() => {
        const owner = {};
        useActiveChatActionsStore.getState().register(
          42,
          {
            canGenerateTitle: false,
            titleRegenerating: false,
            canCopyLaunchCommand: false,
            rename: () => setOpen(true),
            regenerateTitle: vi.fn(),
            copyLaunchCommand: vi.fn(),
          },
          owner,
        );
        return () => useActiveChatActionsStore.getState().unregister(42, owner);
      }, []);
      React.useEffect(() => {
        if (open) inputRef.current?.focus();
      }, [open]);
      return open ? (
        <div role="dialog" aria-label="Rename dialog">
          <input ref={inputRef} aria-label="Rename input" />
        </div>
      ) : null;
    }

    useChatTabsStore.getState().openSession(42);
    useSessionMetaStore.getState().bulkUpsert([[42, { title: "Focus test" }]]);

    renderCommandsHarness({ extra: <RenameDialogHost /> });
    const trigger = document.createElement("button");
    document.body.appendChild(trigger);
    trigger.focus();

    act(() => useCommandPaletteStore.getState().openMode("commands"));
    const renameBtn = await screen.findByText("Rename");
    fireEvent.click(renameBtn);

    const renameInput = await screen.findByLabelText("Rename input");
    await waitFor(() => {
      expect(document.activeElement).toBe(renameInput);
    });
    trigger.remove();
  });

  it("Given pending session in store, When running Next chat needing attention, Then it opens that session", async () => {
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [
        {
          id: 1,
          name: "Eng",
          avatarColor: "agent-1",
          avatarIcon: "",
          avatarDataUrl: "",
          backendType: "claudecode",
          chattable: true,
          pinned: false,
          activeCount: 0,
          recentCount: 1,
          totalSessions: 1,
          sessions: [
            {
              id: 88,
              agentId: 1,
              projectId: 0,
              title: "Needs approval",
              status: "waiting",
              needsAttention: true,
              lastMessageAt: 2000,
              lastReadAt: 1000,
            },
          ],
          attentionSessions: [],
        },
      ],
    });
    useSessionStatusStore
      .getState()
      .bulkUpsert([[88, { agentStatus: "waiting", needsAttention: true }]]);
    useSessionMetaStore
      .getState()
      .bulkUpsert([
        [
          88,
          { title: "Needs approval", lastMessageAt: 2000, lastReadAt: 1000 },
        ],
      ]);

    renderCommandsHarness({ initialPath: "/issues" });
    await waitFor(() =>
      expect(useChatAgentsStore.getState().agents).toHaveLength(1),
    );
    act(() => useCommandPaletteStore.getState().openMode("commands"));

    await userEvent.click(
      await screen.findByText("Next chat needing attention"),
    );

    expect(screen.getByTestId("location")).toHaveTextContent("/chat");
    expect(useChatTabsStore.getState().tabs[0]?.meta).toEqual({
      kind: "session",
      sessionId: 88,
    });
  });

  it("Given shortcuts provider on darwin, Then SESSION_LOCATE_ID default chord renders on Locate in list", async () => {
    useChatTabsStore.getState().openSession(42);
    useSessionMetaStore.getState().bulkUpsert([[42, { title: "Chat" }]]);

    renderCommandsHarness();
    act(() => useCommandPaletteStore.getState().openMode("commands"));

    const row = (await screen.findByText("Locate in list")).closest(
      "[cmdk-item]",
    )!;
    expect(within(row as HTMLElement).getByText("⌘⇧E")).toBeInTheDocument();
    expect(SESSION_LOCATE_ID).toBe("session.locate");
  });
});
