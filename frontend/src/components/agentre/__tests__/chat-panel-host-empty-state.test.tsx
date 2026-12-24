import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { ChatPanelHost } from "../chat-tabs/chat-panel-host";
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
  return <output data-testid="location">{location.pathname}</output>;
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

    expect(screen.queryByTestId("setup-step-provider")).not.toBeInTheDocument();

    const start = screen.getByTestId("setup-step-start");
    // 前面只有一步，文案不能还说「前两步」。
    expect(start).toHaveTextContent("Available once the step above is done");
    expect(start).toHaveAttribute("data-status", "waiting");
    expect(
      within(start).getByRole("button", { name: "Waiting" }),
    ).toBeDisabled();

    // 引导态不给输入框。
    expect(screen.queryByTestId("chat-panel")).not.toBeInTheDocument();
  });

  it("does not show the checklist before the agent snapshot has loaded", () => {
    renderHost();

    expect(screen.queryByTestId("setup-step-backend")).not.toBeInTheDocument();
    expect(screen.getByTestId("chat-panel")).toBeInTheDocument();
  });

  it("does not mislabel an agent-list load error as a setup gap", () => {
    useChatAgentsStore.setState({
      agents: [],
      loading: false,
      error: "ListChatAgents failed",
    });
    renderHost();

    expect(screen.queryByTestId("setup-step-backend")).not.toBeInTheDocument();
    expect(screen.getByTestId("chat-panel")).toBeInTheDocument();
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

  it("1B: the backend step action opens the settings dialog on the engine-profile page", () => {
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
      page: "engine-profile",
    });
    expect(screen.getByTestId("location")).toHaveTextContent("/chat");
  });

  // 已有能用的 Agent：引导退场，换成新建对话页。旧占位、快捷键说明与「N 个 Agent
  // 未配置」都不再出现（去配置入口在选 Agent 的列表里）。
  it("hands off to the new-conversation page once a chattable Agent exists", () => {
    seedAgents([
      { id: 1, name: "CEO", chattable: false, blockReason: "no-backend" },
      { id: 2, name: "Eng", chattable: true },
    ]);
    const { container } = renderHost();

    expect(screen.queryByTestId("setup-step-backend")).not.toBeInTheDocument();
    expect(screen.getByTestId("chat-panel")).toBeInTheDocument();
    expect(container.querySelector("kbd")).toBeNull();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  // 规格「结构线」：空状态不画外框与行间分隔线，靠填充与留白分层。
  it("draws no border or divider lines in the setup checklist empty state", () => {
    seedAgents([
      { id: 1, name: "CEO", chattable: false, blockReason: "no-backend" },
    ]);
    const { container } = renderHost();

    expectNoStructuralBorders(container);
  });

  // 规格目标：工作区是一张浮起的内容页——没有打开的对话时也一样，不能是铺满外框的一块底色。
  it("Given no open chat, When the setup checklist renders, Then the workspace is the content sheet", () => {
    seedAgents([
      { id: 1, name: "CEO", chattable: false, blockReason: "no-backend" },
    ]);
    renderHost();

    const main = screen.getByRole("main");
    expect(main).toHaveClass("content-sheet");
    expect(main).not.toHaveClass("bg-background");
  });
});
