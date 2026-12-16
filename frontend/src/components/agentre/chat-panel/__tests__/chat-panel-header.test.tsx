import "@testing-library/jest-dom/vitest";

import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { TooltipProvider } from "@agentre-hub/agentre-ui";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { ChatSessionDetail } from "@/hooks/use-chat-session";
import { useChatTabsStore } from "@/stores/chat-tabs-store";

import { ChatPanelHeader } from "../chat-panel-header";

const SOURCE_ID = 9;
const BRANCH_ID = 7;
const SOURCE_TITLE = "Dark mode settings";

function session(extra: Partial<ChatSessionDetail> = {}): ChatSessionDetail {
  return {
    id: BRANCH_ID,
    title: "Dark mode settings · branch",
    agentId: 1,
    agentName: "Claude Code",
    agentColor: "agent-1",
    backendType: "claudecode",
    cwd: "",
    deviceID: "",
    deviceName: "",
    execTargetCount: 1,
    lastMessageAt: 0,
    forkedFromSessionId: 0,
    forkedFromTitle: "",
    forkedFromDeleted: false,
    ...extra,
  } as unknown as ChatSessionDetail;
}

function branch(extra: Partial<ChatSessionDetail> = {}): ChatSessionDetail {
  return session({
    forkedFromSessionId: SOURCE_ID,
    forkedFromTitle: SOURCE_TITLE,
    ...extra,
  });
}

function renderHeader(
  detail: ChatSessionDetail = session(),
  topline: React.ReactNode = null,
  metaTail = "",
) {
  return render(
    <TooltipProvider>
      <ChatPanelHeader
        session={detail}
        showNewSessionPrompt={false}
        title={detail.title}
        status="idle"
        topline={topline}
        agentName="Claude Code"
        metaTail={metaTail}
        backgroundTasks={[]}
        onClearCompletedTasks={() => {}}
        canStop={false}
        onStop={() => {}}
        onRename={() => {}}
        onCopyLaunchCommand={() => {}}
        onDelete={() => {}}
      />
    </TooltipProvider>,
  );
}

const forkOrigin = () => screen.getByTestId("chat-header-fork-origin");

function metaParts(): (string | null)[] {
  return Array.from(
    screen.getByTestId("chat-header-meta").querySelectorAll("[data-part]"),
  ).map((node) => node.getAttribute("data-part"));
}

beforeEach(() => {
  useChatTabsStore.setState({ tabs: [], activeTabId: null });
});

describe("对话头部 · 分叉自", () => {
  // Given 一条从别的对话分出来的对话, Then meta 行紧跟在会话编号之后多出
  // 分叉图标 +「分叉自」+ 来源标题这一段。
  it("shows the fork origin right after the session topline", () => {
    renderHeader(branch(), <span>sess-7</span>);

    expect(metaParts().slice(0, 2)).toEqual(["topline", "fork-origin"]);
    const part = forkOrigin();
    expect(within(part).getByText("Forked from")).toBeInTheDocument();
    expect(within(part).getByText(SOURCE_TITLE)).toBeInTheDocument();
    expect(part.querySelector("svg")).not.toBeNull();
  });

  // Given 不是分支的对话, Then 没有这一段。
  it("shows no segment for a chat that is not a branch", () => {
    renderHeader(session(), <span>sess-7</span>);

    expect(screen.queryByTestId("chat-header-fork-origin")).toBeNull();
    expect(metaParts()).toEqual(["topline", "agent"]);
  });

  // Given 来源对话的 tab 开着但不在前台, When 点这一段, Then 切到来源 tab，
  // 分支自己的 tab 仍然留着。
  it("activates the source tab that is already open and keeps the branch tab", async () => {
    const user = userEvent.setup();
    const tabs = useChatTabsStore.getState();
    tabs.openSessionInNewTab(SOURCE_ID);
    const sourceTabId = useChatTabsStore.getState().activeTabId;
    tabs.openSessionInNewTab(BRANCH_ID);
    const branchTabId = useChatTabsStore.getState().activeTabId;

    renderHeader(branch());
    await user.click(within(forkOrigin()).getByRole("button"));

    expect(useChatTabsStore.getState().activeTabId).toBe(sourceTabId);
    const tabIds = useChatTabsStore.getState().tabs.map((tab) => tab.id);
    expect(tabIds).toContain(branchTabId);
    expect(tabIds).toContain(sourceTabId);
  });

  // Given 来源对话没开着, When 点这一段, Then 为它开一个新的 tab 并切过去。
  it("opens the source chat in a tab of its own when it is not open", async () => {
    const user = userEvent.setup();
    useChatTabsStore.getState().openSessionInNewTab(BRANCH_ID);
    const branchTabId = useChatTabsStore.getState().activeTabId;

    renderHeader(branch());
    await user.click(within(forkOrigin()).getByRole("button"));

    const state = useChatTabsStore.getState();
    const opened = state.tabs.find(
      (tab) => tab.meta.kind === "session" && tab.meta.sessionId === SOURCE_ID,
    );
    expect(opened).toBeDefined();
    expect(state.activeTabId).toBe(opened?.id);
    expect(state.tabs.map((tab) => tab.id)).toContain(branchTabId);
  });

  // Given 来源对话已被删除, Then 仍显示「分叉自」+ 删除时的标题，但不是按钮，
  // 点了什么也不发生。
  it("renders the saved title as plain text when the source is gone", async () => {
    const user = userEvent.setup();
    useChatTabsStore.getState().openSessionInNewTab(BRANCH_ID);

    renderHeader(branch({ forkedFromDeleted: true }));

    const part = forkOrigin();
    expect(within(part).queryByRole("button")).toBeNull();
    expect(part).toHaveTextContent(/Forked from/);
    expect(part).toHaveTextContent(SOURCE_TITLE);

    await user.click(part);
    expect(useChatTabsStore.getState().tabs).toHaveLength(1);
  });

  // Given 头部变窄, Then 标签与标题同一套 640px 收起规则让位给图标，
  // 整段用原生 tooltip 说全「分叉自 <标题>」。
  it("hides the label and the title on a narrow header and keeps the full text as a tooltip", () => {
    renderHeader(branch());

    const part = forkOrigin();
    expect(within(part).getByText("Forked from")).toHaveClass(
      "@max-[640px]/header:hidden",
    );
    expect(within(part).getByText(SOURCE_TITLE)).toHaveClass(
      "@max-[640px]/header:hidden",
    );
    expect(within(part).getByText(SOURCE_TITLE)).toHaveClass(
      "min-w-0",
      "truncate",
    );
    expect(
      within(part).getByTitle(`Forked from ${SOURCE_TITLE}`),
    ).toBeVisible();
  });

  // Given 头部宽度不够放下整行 meta, Then 只有「分叉自」这一段可以变窄，
  // 由它自己的来源标题先收成省略号；其余各段不被压到内容宽以下。
  // （实机 1440×900、右工具窗开着时，每一段都被压低到内容宽以下，里面
  //  `shrink-0` 的内容照旧画出去：分叉图标压在 sess-N 的尾巴上、时间「now」
  //  压在 Agent 名上。盒不被压低，才谈得上「先截断、再按 hideAt 收起」。）
  it("lets only the source title shrink, so the other segments cannot be painted over", () => {
    renderHeader(branch(), <span>sess-7</span>, "now");

    const part = (key: string) => {
      const node = screen
        .getByTestId("chat-header-meta")
        .querySelector<HTMLElement>(`[data-part="${key}"]`);
      expect(node, key).not.toBeNull();
      return node as HTMLElement;
    };

    // 来源标题是这一段里唯一允许收缩的一格。
    expect(part("fork-origin")).toHaveClass("min-w-0");
    expect(part("fork-origin")).not.toHaveClass("shrink-0");
    expect(within(forkOrigin()).getByText(SOURCE_TITLE)).toHaveClass(
      "truncate",
      "min-w-0",
    );
    expect(within(forkOrigin()).getByText("Forked from")).toHaveClass(
      "shrink-0",
    );

    // 会话编号、Agent 名与活动时间都不伸缩：它们的盒宽就是内容宽。
    for (const key of ["topline", "agent", "tail"]) {
      expect(part(key)).toHaveClass("shrink-0");
      expect(part(key)).not.toHaveClass("min-w-0");
    }
  });

  // Given 来源已删除, Then 那段纯文本同样带着完整的 tooltip。
  it("keeps the full text tooltip on the deleted-source segment", () => {
    renderHeader(branch({ forkedFromDeleted: true }));

    expect(
      within(forkOrigin()).getByTitle(`Forked from ${SOURCE_TITLE}`),
    ).toBeVisible();
  });

  // 窄头部把标签与标题都收起、图标又 aria-hidden 时,读屏只剩这段的可访问名:来源已删的
  // 纯文本段与可点的那段一样,自己带着「分叉自 <标题>」,而不是靠读屏不一定念的 title。
  it("names the deleted-source segment for assistive technology", () => {
    renderHeader(branch({ forkedFromDeleted: true }));

    expect(
      within(forkOrigin()).getByRole("note", {
        name: `Forked from ${SOURCE_TITLE}`,
      }),
    ).toBeInTheDocument();
  });

  it("clamps multi-kilobyte session titles before rendering them into the header DOM", () => {
    const huge = "译".repeat(3000);
    renderHeader(session({ title: huge }));

    const header = screen.getByTestId("chat-header");
    expect(header.textContent?.length ?? 0).toBeLessThan(500);
    expect(header.textContent).toContain("译".repeat(200) + "…");
  });
});

describe("对话头部 · 双击改名与重新生成标题", () => {
  it("双击标题直接触发 onRename", async () => {
    const user = userEvent.setup();
    const detail = session({ title: "双击改名测试" });
    const onRename = vi.fn();

    render(
      <TooltipProvider>
        <ChatPanelHeader
          session={detail}
          showNewSessionPrompt={false}
          title={detail.title}
          status="idle"
          topline={null}
          agentName="Claude Code"
          metaTail=""
          backgroundTasks={[]}
          onClearCompletedTasks={() => {}}
          canStop={false}
          onStop={() => {}}
          onRename={onRename}
          onCopyLaunchCommand={() => {}}
          onDelete={() => {}}
        />
      </TooltipProvider>,
    );

    await user.dblClick(screen.getByRole("heading", { level: 2 }));
    expect(onRename).toHaveBeenCalledTimes(1);
    expect(onRename).toHaveBeenCalledWith(detail);
  });

  it("仅在 canGenerateTitle 为真时在菜单展示重新生成标题，生成中显示小旋转指示器", async () => {
    const user = userEvent.setup();
    const detail = session({ title: "会话标题" });
    const onRegenerateTitle = vi.fn();

    const { rerender } = render(
      <TooltipProvider>
        <ChatPanelHeader
          session={detail}
          showNewSessionPrompt={false}
          title={detail.title}
          status="idle"
          topline={null}
          agentName="Claude Code"
          metaTail=""
          backgroundTasks={[]}
          onClearCompletedTasks={() => {}}
          canStop={false}
          onStop={() => {}}
          onRename={() => {}}
          canGenerateTitle={false}
          onRegenerateTitle={onRegenerateTitle}
          onCopyLaunchCommand={() => {}}
          onDelete={() => {}}
        />
      </TooltipProvider>,
    );

    await user.click(screen.getByRole("button", { name: /more actions/i }));
    expect(
      screen.queryByRole("menuitem", { name: /regenerate title/i }),
    ).not.toBeInTheDocument();
    await user.keyboard("{Escape}");

    rerender(
      <TooltipProvider>
        <ChatPanelHeader
          session={detail}
          showNewSessionPrompt={false}
          title={detail.title}
          status="idle"
          topline={null}
          agentName="Claude Code"
          metaTail=""
          backgroundTasks={[]}
          onClearCompletedTasks={() => {}}
          canStop={false}
          onStop={() => {}}
          onRename={() => {}}
          canGenerateTitle
          titleRegenerating={false}
          onRegenerateTitle={onRegenerateTitle}
          onCopyLaunchCommand={() => {}}
          onDelete={() => {}}
        />
      </TooltipProvider>,
    );

    await user.click(screen.getByRole("button", { name: /more actions/i }));
    await user.click(
      screen.getByRole("menuitem", { name: /regenerate title/i }),
    );
    expect(onRegenerateTitle).toHaveBeenCalledWith(detail.id);

    rerender(
      <TooltipProvider>
        <ChatPanelHeader
          session={detail}
          showNewSessionPrompt={false}
          title={detail.title}
          status="idle"
          topline={null}
          agentName="Claude Code"
          metaTail=""
          backgroundTasks={[]}
          onClearCompletedTasks={() => {}}
          canStop={false}
          onStop={() => {}}
          onRename={() => {}}
          canGenerateTitle
          titleRegenerating
          onRegenerateTitle={onRegenerateTitle}
          onCopyLaunchCommand={() => {}}
          onDelete={() => {}}
        />
      </TooltipProvider>,
    );
    expect(
      screen.getByTestId("chat-header-title-regenerating"),
    ).toBeInTheDocument();
  });
});
