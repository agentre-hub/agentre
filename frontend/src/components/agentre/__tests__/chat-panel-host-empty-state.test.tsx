import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { ChatPanelHost } from "../chat-tabs/chat-panel-host";
import { ShortcutsProvider } from "../shortcuts/shortcuts-provider";
import { useChatAgentsStore } from "@/stores/chat-agents-store";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { useSettingsDialogStore } from "@/stores/settings-dialog-store";

vi.mock("../chat-panel", () => ({
  ChatPanel: () => <div data-testid="chat-panel" />,
  pruneChatPanelScrollState: vi.fn(),
}));

// TerminalPanel 已搬进共享包;只替换那一个导出,其余保持真实实现。
vi.mock("@agentre-hub/agentre-ui", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@agentre-hub/agentre-ui")>()),
  TerminalPanel: () => <div data-testid="terminal-panel" />,
}));

function LocationProbe() {
  const location = useLocation();
  return (
    <>
      <output data-testid="location">{location.pathname}</output>
      <output data-testid="location-state">
        {JSON.stringify(location.state ?? null)}
      </output>
    </>
  );
}

function locationState() {
  return JSON.parse(screen.getByTestId("location-state").textContent ?? "null");
}

type SeedAgent = {
  id: number;
  name: string;
  chattable: boolean;
  blockReason?: string;
};

function seedAgents(agents: SeedAgent[]) {
  useChatAgentsStore.setState({
    agents: agents.map((a) => ({
      id: a.id,
      name: a.name,
      avatarColor: "agent-1",
      backendType: "builtin",
      chattable: a.chattable,
      blockReason: a.blockReason ?? "",
      pinned: false,
      sessions: [],
      attentionSessions: [],
      sessionIds: [],
    })) as never,
    loading: false,
    error: null,
  });
}

// 结构线 = 带颜色的整圈 / 单边 border 与 divide-*；状态圆点上的状态色环不算。
function expectNoStructuralBorders(container: HTMLElement) {
  const offenders = Array.from(container.querySelectorAll("*")).filter((el) =>
    /(^|\s)(border|border-[tblrxy]|divide-[xy])(\s|$)|(^|\s)(border-border|last:border-b-0)(\s|$)/.test(
      el.getAttribute("class") ?? "",
    ),
  );
  expect(offenders.map((el) => el.getAttribute("class"))).toEqual([]);
}

function renderHost() {
  return render(
    <MemoryRouter initialEntries={["/chat"]}>
      <LocationProbe />
      <ChatPanelHost />
    </MemoryRouter>,
  );
}

/**
 * 标题里的步数必须与清单实际行数一致。
 * 这条守卫是有来历的：标题原写死「Two steps…」，清单从两行加到三行后标题没跟着改，
 * 界面上就成了「两步」配三行（真实缺陷）。改成从 steps 数组算之后，这里同时钉住
 * 两件事：文案里的数字、以及它跟渲染出来的行数对得上。
 */
function expectSetupTitleToMatchRows() {
  const rows = screen.getAllByTestId(/^setup-step-/);
  const title = screen.getByText(
    new RegExp(`^${rows.length} steps? to your first conversation$`),
  );
  expect(title).toBeInTheDocument();
}

describe("ChatPanelHost empty chat state — setup checklist (task 5)", () => {
  beforeEach(() => {
    useSettingsDialogStore.setState({ open: false, page: "appearance" });
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
    useChatAgentsStore.getState().__reset();
    vi.spyOn(useChatAgentsStore.getState(), "reload").mockResolvedValue();
  });

  it("1B: with no backend configured, the checklist marks the backend step current and the rest waiting", () => {
    seedAgents([
      { id: 1, name: "CEO", chattable: false, blockReason: "no-backend" },
    ]);
    renderHost();

    expectSetupTitleToMatchRows();

    const backend = screen.getByTestId("setup-step-backend");
    expect(backend).toHaveAttribute("data-status", "current");
    expect(
      within(backend).getByRole("button", { name: "Configure" }),
    ).toBeInTheDocument();

    const provider = screen.getByTestId("setup-step-provider");
    expect(provider).toHaveAttribute("data-status", "waiting");
    expect(
      within(provider).getByRole("button", { name: "Waiting" }),
    ).toBeDisabled();

    const start = screen.getByTestId("setup-step-start");
    expect(start).toHaveAttribute("data-status", "waiting");
    expect(
      within(start).getByRole("button", { name: "Waiting" }),
    ).toBeDisabled();

    // 引导态没有任何标签页，不讲标签快捷键
    expect(screen.queryByText(/Close Tab/)).not.toBeInTheDocument();
    expect(screen.queryByText(/Switch Tab/)).not.toBeInTheDocument();
  });

  it("1B: with a backend but no provider, the backend step is done and the provider step becomes the only primary action", () => {
    seedAgents([
      {
        id: 1,
        name: "CEO",
        chattable: false,
        blockReason: "backend-requires-provider",
      },
    ]);
    renderHost();

    const backend = screen.getByTestId("setup-step-backend");
    expect(backend).toHaveAttribute("data-status", "done");
    expect(
      within(backend).getByRole("button", { name: "View" }),
    ).toBeInTheDocument();

    const provider = screen.getByTestId("setup-step-provider");
    expect(provider).toHaveAttribute("data-status", "current");
    expect(
      within(provider).getByRole("button", { name: "Configure" }),
    ).toBeInTheDocument();

    const start = screen.getByTestId("setup-step-start");
    expect(start).toHaveAttribute("data-status", "waiting");
    expect(
      within(start).getByRole("button", { name: "Waiting" }),
    ).toBeDisabled();
  });

  it("setup state does not render the tab shortcut list", () => {
    seedAgents([]);

    render(
      <MemoryRouter initialEntries={["/chat"]}>
        <ShortcutsProvider platform="darwin">
          <ChatPanelHost />
        </ShortcutsProvider>
      </MemoryRouter>,
    );

    expect(screen.queryByText("⌘1..⌘9")).not.toBeInTheDocument();
    expect(screen.queryByText("⌘W")).not.toBeInTheDocument();
  });

  it("ready state: tab shortcut hints follow the desktop platform", () => {
    seedAgents([{ id: 1, name: "CEO", chattable: true }]);

    render(
      <MemoryRouter initialEntries={["/chat"]}>
        <ShortcutsProvider platform="darwin">
          <ChatPanelHost />
        </ShortcutsProvider>
      </MemoryRouter>,
    );

    expect(screen.getByText("⌘1..⌘9")).toBeInTheDocument();
    expect(screen.getByText("⌘W")).toBeInTheDocument();
    expect(screen.getByText("⌘ Click")).toBeInTheDocument();
  });

  it("ready state: tab shortcut hints use Ctrl on non-macOS platforms", () => {
    seedAgents([{ id: 1, name: "CEO", chattable: true }]);

    render(
      <MemoryRouter initialEntries={["/chat"]}>
        <ShortcutsProvider platform="windows">
          <ChatPanelHost />
        </ShortcutsProvider>
      </MemoryRouter>,
    );

    expect(screen.getByText("Ctrl+1..9")).toBeInTheDocument();
    expect(screen.getByText("Ctrl+W")).toBeInTheDocument();
    expect(screen.getByText("Ctrl+Click")).toBeInTheDocument();
  });

  it("ready state: the empty-state hint names the palette chord for the platform, not a hard-coded ⌘P", () => {
    seedAgents([{ id: 1, name: "CEO", chattable: true }]);

    render(
      <MemoryRouter initialEntries={["/chat"]}>
        <ShortcutsProvider platform="windows">
          <ChatPanelHost />
        </ShortcutsProvider>
      </MemoryRouter>,
    );

    expect(
      screen.getByText(
        "Pick a conversation on the left, or press Ctrl+P to open the command palette",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText(/sidebar/i)).not.toBeInTheDocument();
  });

  it("ready state: the empty-state hint follows the user's palette rebinding", () => {
    localStorage.setItem(
      "agentre.shortcuts",
      JSON.stringify({
        version: 1,
        bindings: { "palette.open": { mod: "primary", key: "K" } },
      }),
    );
    seedAgents([{ id: 1, name: "CEO", chattable: true }]);

    render(
      <MemoryRouter initialEntries={["/chat"]}>
        <ShortcutsProvider platform="darwin">
          <ChatPanelHost />
        </ShortcutsProvider>
      </MemoryRouter>,
    );

    expect(
      screen.getByText(
        "Pick a conversation on the left, or press ⌘K to open the command palette",
      ),
    ).toBeInTheDocument();
    localStorage.removeItem("agentre.shortcuts");
  });

  it("does not show the checklist before the agent snapshot has loaded", () => {
    renderHost();

    expect(screen.queryByTestId("setup-step-backend")).not.toBeInTheDocument();
    expect(
      screen.getByText("Choose an Agent or project session to start"),
    ).toBeInTheDocument();
  });

  it("does not mislabel an agent-list load error as a setup gap", () => {
    useChatAgentsStore.setState({
      agents: [],
      loading: false,
      error: "ListChatAgents failed",
    });
    renderHost();

    expect(screen.queryByTestId("setup-step-backend")).not.toBeInTheDocument();
    expect(
      screen.getByText("Choose an Agent or project session to start"),
    ).toBeInTheDocument();
  });

  it("1B: no Agents at all also shows the checklist with the backend step current", () => {
    seedAgents([]);
    renderHost();

    expectSetupTitleToMatchRows();
    expect(screen.getByTestId("setup-step-backend")).toHaveAttribute(
      "data-status",
      "current",
    );
  });

  it("1B: the backend step action opens the settings dialog on the agent-backend page", () => {
    seedAgents([
      { id: 1, name: "CEO", chattable: false, blockReason: "no-backend" },
    ]);
    renderHost();

    act(() => {
      fireEvent.click(
        within(screen.getByTestId("setup-step-backend")).getByRole("button", {
          name: "Configure",
        }),
      );
    });

    expect(useSettingsDialogStore.getState()).toMatchObject({
      open: true,
      page: "agent-backend",
    });
    expect(screen.getByTestId("location")).toHaveTextContent("/chat");
  });

  it("1B: the provider step action opens the settings dialog on the llm-providers page", () => {
    seedAgents([
      {
        id: 1,
        name: "CEO",
        chattable: false,
        blockReason: "backend-requires-provider",
      },
    ]);
    renderHost();

    act(() => {
      fireEvent.click(
        within(screen.getByTestId("setup-step-provider")).getByRole("button", {
          name: "Configure",
        }),
      );
    });

    expect(useSettingsDialogStore.getState()).toMatchObject({
      open: true,
      page: "llm-providers",
    });
    expect(screen.getByTestId("location")).toHaveTextContent("/chat");
  });

  // 全部就绪 = 存在 chattable 的 agent。按 spec §7 这一档交给 1C 占位, 1B 清单
  // 自行退场 —— 因此第三行「发出第一轮对话」在 1B 里永远停在等待前置。
  it("1B hands off to the ready placeholder once a chattable Agent exists", () => {
    seedAgents([{ id: 1, name: "CEO", chattable: true }]);
    renderHost();

    expect(screen.queryByTestId("setup-step-backend")).not.toBeInTheDocument();
    expect(
      screen.getByText("Choose an Agent or project session to start"),
    ).toBeInTheDocument();
  });

  it("1C: keeps the current placeholder and adds the unconfigured row when some Agents cannot chat", () => {
    seedAgents([
      { id: 1, name: "CEO", chattable: false, blockReason: "no-backend" },
      { id: 2, name: "Eng", chattable: true },
    ]);
    renderHost();

    expect(
      screen.getByText("Choose an Agent or project session to start"),
    ).toBeInTheDocument();
    expect(
      screen.queryByText(/steps? to your first conversation/),
    ).not.toBeInTheDocument();
    expect(
      screen.getByText("1 Agent(s) without an engine profile"),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Go to org chart setup →" }),
    ).toBeInTheDocument();
  });

  it("1C: with a single gap the org link deep-links straight to that Agent", () => {
    seedAgents([
      { id: 1, name: "CEO", chattable: false, blockReason: "no-backend" },
      { id: 2, name: "Eng", chattable: true },
    ]);
    renderHost();

    act(() => {
      fireEvent.click(
        screen.getByRole("button", { name: "Go to org chart setup →" }),
      );
    });

    expect(screen.getByTestId("location")).toHaveTextContent("/org");
    expect(locationState()).toEqual({
      orgSelection: { kind: "agent", id: 1 },
    });
  });

  it("1C: with several gaps the org link lands on /org with the 待配置 filter preselected", () => {
    seedAgents([
      { id: 1, name: "CEO", chattable: false, blockReason: "no-backend" },
      { id: 3, name: "Ops", chattable: false, blockReason: "no-backend" },
      { id: 2, name: "Eng", chattable: true },
    ]);
    renderHost();

    act(() => {
      fireEvent.click(
        screen.getByRole("button", { name: "Go to org chart setup →" }),
      );
    });

    expect(screen.getByTestId("location")).toHaveTextContent("/org");
    expect(locationState()).toEqual({ orgFilter: "needs-setup" });
  });

  it("1C: counts only Agents blocked by a missing backend", () => {
    seedAgents([
      { id: 1, name: "CEO", chattable: false, blockReason: "no-backend" },
      {
        id: 2,
        name: "Remote",
        chattable: false,
        blockReason: "gateway-not-running",
      },
      { id: 3, name: "Eng", chattable: true },
    ]);
    renderHost();

    expect(
      screen.getByText("1 Agent(s) without an engine profile"),
    ).toBeInTheDocument();
    expect(
      screen.queryByText("2 Agent(s) without a backend"),
    ).not.toBeInTheDocument();
  });

  it("1C: no unconfigured row when every Agent can chat", () => {
    seedAgents([
      { id: 1, name: "CEO", chattable: true },
      { id: 2, name: "Eng", chattable: true },
    ]);
    renderHost();

    expect(screen.queryByText(/without a backend/i)).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Go to org chart setup →" }),
    ).not.toBeInTheDocument();
  });

  // 规格「结构线」：空状态不画外框与行间分隔线，靠填充与留白分层。
  it("draws no border or divider lines in the setup checklist empty state", () => {
    seedAgents([
      { id: 1, name: "CEO", chattable: false, blockReason: "no-backend" },
    ]);
    const { container } = renderHost();

    expectNoStructuralBorders(container);
  });

  it("draws no border or divider lines in the ready placeholder", () => {
    seedAgents([
      { id: 1, name: "CEO", chattable: false, blockReason: "no-backend" },
      { id: 2, name: "Eng", chattable: true },
    ]);
    const { container } = renderHost();

    expectNoStructuralBorders(container);
  });

  // 规格目标：工作区是一张浮起的内容页——没有打开的对话时也一样，不能是铺满外框的一块底色。
  it.each([
    [
      "the setup checklist",
      [{ id: 1, name: "CEO", chattable: false, blockReason: "no-backend" }],
    ],
    ["the ready placeholder", [{ id: 2, name: "Eng", chattable: true }]],
  ] as const)(
    "Given no open chat, When %s renders, Then the workspace is the content sheet",
    (_label, agents) => {
      seedAgents([...agents]);
      renderHost();

      const main = screen.getByRole("main");
      expect(main).toHaveClass("content-sheet");
      expect(main).not.toHaveClass("bg-background");
    },
  );
});
