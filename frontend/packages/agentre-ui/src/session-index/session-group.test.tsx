import { act, fireEvent, render, screen, within } from "@testing-library/react";
import * as React from "react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { PopoverContent } from "../ui/popover";
import { writeSidebarExpanded } from "./expanded-state";
import { SessionGroup } from "./session-group";
import type { SessionRowModel } from "./types";

function unreadSession(id: number): SessionRowModel {
  return {
    id: String(id),
    status: "waiting",
    title: `unread-${id}`,
    trailingLabel: "未读",
    attentionRank: "unread",
  };
}

function needsAttentionSession(id: number): SessionRowModel {
  return {
    id: String(id),
    status: "waiting",
    title: `approve-${id}`,
    trailingLabel: "审批",
    attentionRank: "needs_attention",
  };
}

function selectedSession(id: number): SessionRowModel {
  return {
    id: String(id),
    status: "idle",
    title: `selected-${id}`,
    trailingLabel: "1m ago",
    attentionRank: "selected",
  };
}

function ordinarySession(id: number): SessionRowModel {
  return {
    id: String(id),
    status: "idle",
    title: `idle-${id}`,
    trailingLabel: "5m ago",
  };
}

function queryBubble(container: HTMLElement): HTMLElement | null {
  return container.querySelector('[data-slot="agent-attention-bubble"]');
}

describe("SessionGroup attention bubble in expanded state", () => {
  it("keeps unread sessions in the attention bubble when expanded (so they can pick up ⌘N chip)", () => {
    const unread = unreadSession(1);
    const idle = ordinarySession(2);

    const { container } = render(
      <SessionGroup
        defaultExpanded
        sessions={[unread, idle]}
        attentionSessions={[unread]}
        renderHeader={() => <div data-testid="header" />}
      />,
    );

    const bubble = queryBubble(container);
    expect(bubble).not.toBeNull();
    expect(within(bubble!).getByText("unread-1")).toBeTruthy();
    // 下方常规列表通过 attentionIds 去重，所以未读不会同时出现在两处。
    expect(within(bubble!).queryByText("idle-2")).toBeNull();
    // idle 仍然在下方常规列表里出现。
    expect(screen.getByText("idle-2")).toBeTruthy();
  });

  it("still filters selected sessions out of the bubble when expanded (selected stays in the regular list at its natural position)", () => {
    const selected = selectedSession(7);
    const idle = ordinarySession(8);

    const { container } = render(
      <SessionGroup
        defaultExpanded
        sessions={[idle, selected]}
        attentionSessions={[selected]}
        renderHeader={() => <div data-testid="header" />}
      />,
    );

    // 没有任何 BubbleRank 留在 bubble 里 → bubble 元素本身不渲染。
    expect(queryBubble(container)).toBeNull();
    // selected + ordinary 都出现在下方常规列表。
    expect(screen.getByText("selected-7")).toBeTruthy();
    expect(screen.getByText("idle-8")).toBeTruthy();
  });

  it("keeps all BubbleRank entries (including unread + selected) in the bubble when collapsed", () => {
    const unread = unreadSession(1);
    const selected = selectedSession(2);
    const needs = needsAttentionSession(3);

    const { container } = render(
      <SessionGroup
        defaultExpanded={false}
        sessions={[unread, selected, needs]}
        attentionSessions={[needs, unread, selected]}
        renderHeader={() => <div data-testid="header" />}
      />,
    );

    const bubble = queryBubble(container);
    expect(bubble).not.toBeNull();
    expect(within(bubble!).getByText("unread-1")).toBeTruthy();
    expect(within(bubble!).getByText("selected-2")).toBeTruthy();
    expect(within(bubble!).getByText("approve-3")).toBeTruthy();
  });

  it("Given a collapsed group has collapsed-only attention, Then it renders that bubble without affecting expanded state", () => {
    const own = unreadSession(1);
    const child = needsAttentionSession(2);

    const { container } = render(
      <SessionGroup
        defaultExpanded={false}
        sessions={[own]}
        attentionSessions={[own]}
        collapsedAttentionSessions={[own, child]}
        renderHeader={() => <div data-testid="header" />}
      />,
    );

    const bubble = queryBubble(container);
    expect(bubble).not.toBeNull();
    expect(within(bubble!).getByText("unread-1")).toBeTruthy();
    expect(within(bubble!).getByText("approve-2")).toBeTruthy();
  });
});

describe("SessionGroup session row context menu", () => {
  it("renders a right-click context menu on a session row and fires the bound handlers", async () => {
    const onOpenInNewTab = vi.fn();
    const onRenameSession = vi.fn();
    const onDeleteSession = vi.fn();
    const idle = ordinarySession(2);
    const user = userEvent.setup({ pointerEventsCheck: 0 });

    render(
      <SessionGroup
        defaultExpanded
        sessions={[idle]}
        renderHeader={() => <div data-testid="header" />}
        onOpenInNewTab={onOpenInNewTab}
        onRenameSession={onRenameSession}
        onDeleteSession={onDeleteSession}
      />,
    );

    const row = screen.getByRole("button", { name: /idle-2/ });

    await user.pointer({ keys: "[MouseRight]", target: row });
    fireEvent.click(await screen.findByRole("menuitem", { name: "Rename" }));
    expect(onRenameSession).toHaveBeenCalledWith("2", "idle-2");

    await user.pointer({ keys: "[MouseRight]", target: row });
    fireEvent.click(
      await screen.findByRole("menuitem", { name: "Open in new tab" }),
    );
    expect(onOpenInNewTab).toHaveBeenCalledWith("2");

    await user.pointer({ keys: "[MouseRight]", target: row });
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));
    expect(onDeleteSession).toHaveBeenCalledWith("2");
  });

  it("does not render a context menu when no handlers are provided (projects page keeps old behavior)", async () => {
    const idle = ordinarySession(2);
    const user = userEvent.setup({ pointerEventsCheck: 0 });

    render(
      <SessionGroup
        defaultExpanded
        sessions={[idle]}
        renderHeader={() => <div data-testid="header" />}
      />,
    );

    const row = screen.getByRole("button", { name: /idle-2/ });
    await user.pointer({ keys: "[MouseRight]", target: row });
    expect(screen.queryByRole("menuitem", { name: "Rename" })).toBeNull();
  });

  it("Given saved and unsaved rows share a group, When delete capability is checked per session, Then only the saved row exposes a working Delete action with its original string id", async () => {
    const unsaved = { ...ordinarySession(1), id: "draft:local" };
    const saved = {
      ...ordinarySession(2),
      id: "device:3/session:42",
      title: "saved-row",
    };
    const onDeleteSession = vi.fn();
    const canDeleteSession = vi.fn(
      (sessionId: string) => sessionId === saved.id,
    );
    const user = userEvent.setup({ pointerEventsCheck: 0 });

    render(
      <SessionGroup
        defaultExpanded
        sessions={[unsaved, saved]}
        renderHeader={() => <div data-testid="header" />}
        onDeleteSession={onDeleteSession}
        canDeleteSession={canDeleteSession}
      />,
    );

    await user.pointer({
      keys: "[MouseRight]",
      target: screen.getByRole("button", { name: /idle-1/ }),
    });
    expect(screen.queryByRole("menuitem", { name: "Delete" })).toBeNull();

    await user.pointer({
      keys: "[MouseRight]",
      target: screen.getByRole("button", { name: /saved-row/ }),
    });
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));

    expect(canDeleteSession).toHaveBeenCalledWith("draft:local");
    expect(canDeleteSession).toHaveBeenCalledWith("device:3/session:42");
    expect(onDeleteSession).toHaveBeenCalledTimes(1);
    expect(onDeleteSession).toHaveBeenCalledWith("device:3/session:42");
  });

  it("Given a collapsed attention row cannot be deleted, When it is right-clicked, Then the attention-bubble path exposes no Delete menu", async () => {
    const attention = needsAttentionSession(3);
    const user = userEvent.setup({ pointerEventsCheck: 0 });

    render(
      <SessionGroup
        defaultExpanded={false}
        sessions={[attention]}
        attentionSessions={[attention]}
        renderHeader={() => <div data-testid="header" />}
        onDeleteSession={vi.fn()}
        canDeleteSession={() => false}
      />,
    );

    await user.pointer({
      keys: "[MouseRight]",
      target: screen.getByRole("button", { name: /approve-3/ }),
    });
    expect(screen.queryByRole("menuitem", { name: "Delete" })).toBeNull();
  });
});

describe("SessionGroup string row identity", () => {
  const composite: SessionRowModel = {
    id: "device:3/session:42",
    status: "idle",
    title: "composite-row",
    trailingLabel: "5m ago",
  };

  it("Given composite string row ids, When selection and row-menu actions fire, Then every port receives the id verbatim (a number cast corrupts server identities)", async () => {
    const onSessionSelect = vi.fn();
    const onOpenInNewTab = vi.fn();
    const onRenameSession = vi.fn();
    const onDeleteSession = vi.fn();
    const user = userEvent.setup({ pointerEventsCheck: 0 });

    render(
      <SessionGroup
        defaultExpanded
        sessions={[composite]}
        renderHeader={() => <div data-testid="header" />}
        onSessionSelect={onSessionSelect}
        onOpenInNewTab={onOpenInNewTab}
        onRenameSession={onRenameSession}
        onDeleteSession={onDeleteSession}
      />,
    );

    await user.click(screen.getByRole("button", { name: /composite-row/ }));
    expect(onSessionSelect).toHaveBeenCalledWith("device:3/session:42", {
      newTab: false,
    });

    const row = screen.getByRole("button", { name: /composite-row/ });
    await user.pointer({ keys: "[MouseRight]", target: row });
    fireEvent.click(await screen.findByRole("menuitem", { name: "Rename" }));
    expect(onRenameSession).toHaveBeenCalledWith(
      "device:3/session:42",
      "composite-row",
    );

    await user.pointer({ keys: "[MouseRight]", target: row });
    fireEvent.click(
      await screen.findByRole("menuitem", { name: "Open in new tab" }),
    );
    expect(onOpenInNewTab).toHaveBeenCalledWith("device:3/session:42");

    await user.pointer({ keys: "[MouseRight]", target: row });
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));
    expect(onDeleteSession).toHaveBeenCalledWith("device:3/session:42");
  });

  it("Given a collapsed group whose row lives in the attention bubble, When an action fires, Then the bubble path preserves the raw string id too", async () => {
    const attention: SessionRowModel = {
      id: "device:3/session:42",
      status: "waiting",
      title: "composite-attn",
      attentionRank: "needs_attention",
    };
    const onDeleteSession = vi.fn();
    const user = userEvent.setup({ pointerEventsCheck: 0 });

    render(
      <SessionGroup
        defaultExpanded={false}
        sessions={[attention]}
        attentionSessions={[attention]}
        renderHeader={() => <div data-testid="header" />}
        onDeleteSession={onDeleteSession}
      />,
    );

    await user.pointer({
      keys: "[MouseRight]",
      target: screen.getByRole("button", { name: /composite-attn/ }),
    });
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));
    expect(onDeleteSession).toHaveBeenCalledWith("device:3/session:42");
  });

  it("Given href rows with a host link renderer, When the group renders, Then every row's link props carry that row's raw string id", () => {
    const renderLink = vi.fn(({ href, className, children }) => (
      <a data-testid={`link-${href}`} href={href} className={className}>
        {children}
      </a>
    ));

    render(
      <SessionGroup
        defaultExpanded
        sessions={[
          { ...ordinarySession(1), href: "/s/1" },
          { ...composite, href: "/s/42" },
        ]}
        renderLink={renderLink}
        renderHeader={() => <div data-testid="header" />}
      />,
    );

    expect(renderLink).toHaveBeenCalledWith(
      expect.objectContaining({ sessionId: "1", href: "/s/1" }),
    );
    expect(renderLink).toHaveBeenCalledWith(
      expect.objectContaining({
        sessionId: "device:3/session:42",
        href: "/s/42",
      }),
    );
    expect(screen.getByTestId("link-/s/1")).toBeTruthy();
    expect(screen.getByTestId("link-/s/42")).toBeTruthy();
  });

  it("Given an href row without a host renderer, When it renders, Then the raw identity stays out of the DOM (it is host routing data, not a host convention)", () => {
    render(
      <SessionGroup
        defaultExpanded
        sessions={[{ ...composite, href: "/s/42" }]}
        renderHeader={() => <div data-testid="header" />}
      />,
    );

    const link = screen.getByRole("link", { name: /composite-row/ });
    expect(link.hasAttribute("sessionid")).toBe(false);
  });
});

describe("SessionGroup pending content", () => {
  it("Given pending content, When the group renders, Then it replaces the in-group empty state (a skeleton must not stand next to a claim that there are no sessions)", () => {
    render(
      <SessionGroup
        defaultExpanded
        sessions={[]}
        pending={<div data-testid="pending-rows" />}
        renderHeader={() => <div data-testid="header" />}
      />,
    );

    expect(screen.getByTestId("pending-rows")).toBeTruthy();
    expect(screen.queryByText("No sessions")).toBeNull();
  });

  it("Given no sessions and no pending content, When the group renders, Then the empty state stays", () => {
    render(
      <SessionGroup
        defaultExpanded
        sessions={[]}
        renderHeader={() => <div data-testid="header" />}
      />,
    );

    expect(screen.getByText("No sessions")).toBeTruthy();
  });

  it("Given a host that passes a falsy conditional pending node, When the fetch has settled, Then the empty state comes back instead of being swallowed", () => {
    render(
      <SessionGroup
        defaultExpanded
        sessions={[]}
        pending={false}
        renderHeader={() => <div data-testid="header" />}
      />,
    );

    expect(screen.getByText("No sessions")).toBeTruthy();
  });

  it("Given a group with rows and an overflow trigger, When it renders, Then the trigger follows the rows it extends", () => {
    render(
      <SessionGroup
        defaultExpanded
        sessions={[ordinarySession(1)]}
        totalSessions={12}
        renderSessionsPopover={() => null}
        renderHeader={() => <div data-testid="header" />}
      />,
    );

    const row = screen.getByText("idle-1");
    const trigger = screen.getByRole("button", { name: /View all/ });
    expect(
      row.compareDocumentPosition(trigger) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("Given an overflow trigger flush inside the group's clipped body, When it takes keyboard focus, Then the ring is drawn inward like the rows above it", () => {
    // 「查看全部 N」和会话行躺在同一个 overflow-hidden 的折叠容器里，同样撑满整行：
    // 向外的环左右两边（它排最后时连下边）都落在裁剪线外，只剩顶上一条线。
    render(
      <SessionGroup
        defaultExpanded
        sessions={[ordinarySession(1)]}
        totalSessions={12}
        renderSessionsPopover={() => null}
        renderHeader={() => <div data-testid="header" />}
      />,
    );

    const trigger = screen.getByRole("button", { name: /View all/ });
    expect(trigger).toHaveClass("focus-visible:focus-outline-inset");
    expect(trigger).not.toHaveClass("focus-visible:focus-outline");
  });
});

describe("SessionGroup expansion persistence namespace", () => {
  it("Given a persistence key, When the group is toggled, Then the write stays under the historical agentre.agentExpanded namespace", async () => {
    const user = userEvent.setup();
    render(
      <SessionGroup
        persistenceKey="project:7"
        defaultExpanded
        sessions={[]}
        renderHeader={({ toggle }) => (
          <button type="button" onClick={toggle}>
            header
          </button>
        )}
      />,
    );

    await user.click(screen.getByRole("button", { name: "header" }));

    expect(localStorage.getItem("agentre.agentExpanded.project:7")).toBe("0");
  });
});

/**
 * 展开态不能只在挂载那一刻读一次 localStorage、之后全归组件自己的 state —— 宿主
 * 想把某一组打开（「刚在它下面建了个子项目，得让人看见」）就没有任何入口，只能等
 * 用户自己去点 chevron。
 */
describe("SessionGroup expansion driven from outside", () => {
  function header({ expanded }: { expanded: boolean }) {
    return <span data-testid="state">{expanded ? "open" : "closed"}</span>;
  }

  it("Given a mounted collapsed group, When its key is written expanded elsewhere, Then it opens without a click", () => {
    localStorage.setItem("agentre.agentExpanded.project:7", "0");
    render(
      <SessionGroup
        persistenceKey="project:7"
        defaultExpanded
        sessions={[]}
        renderHeader={header}
      />,
    );
    expect(screen.getByTestId("state")).toHaveTextContent("closed");

    act(() => writeSidebarExpanded("project:7", true));

    expect(screen.getByTestId("state")).toHaveTextContent("open");
  });

  it("Given two groups, When one key is written, Then the other group keeps its own state", () => {
    localStorage.setItem("agentre.agentExpanded.project:7", "0");
    localStorage.setItem("agentre.agentExpanded.project:8", "0");
    render(
      <>
        <SessionGroup
          persistenceKey="project:7"
          sessions={[]}
          renderHeader={header}
        />
        <SessionGroup
          persistenceKey="project:8"
          sessions={[]}
          renderHeader={({ expanded }) => (
            <span data-testid="other">{expanded ? "open" : "closed"}</span>
          )}
        />
      </>,
    );

    act(() => writeSidebarExpanded("project:7", true));

    expect(screen.getByTestId("state")).toHaveTextContent("open");
    expect(screen.getByTestId("other")).toHaveTextContent("closed");
  });

  it("Given a group without a persistence key, When it is toggled, Then it still opens and closes on its own state", async () => {
    const user = userEvent.setup();
    render(
      <SessionGroup
        sessions={[]}
        renderHeader={({ expanded, toggle }) => (
          <button type="button" onClick={toggle}>
            {expanded ? "open" : "closed"}
          </button>
        )}
      />,
    );

    await user.click(screen.getByRole("button", { name: "closed" }));
    expect(screen.getByRole("button", { name: "open" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "open" }));
    expect(screen.getByRole("button", { name: "closed" })).toBeInTheDocument();
  });
});

describe("SessionGroup 「查看全部 N」溢出弹层", () => {
  function OverflowProbe({ onMount }: { onMount: () => void }) {
    // 弹层内容（桌面端是 SessionsPopover）在挂载时拉取会话列表：
    // 挂载次数 = 拉取次数。
    React.useEffect(() => {
      onMount();
    }, [onMount]);
    return <PopoverContent>overflow</PopoverContent>;
  }

  function renderGroup(onMount: () => void) {
    return render(
      <SessionGroup
        defaultExpanded
        sessions={[ordinarySession(1)]}
        totalSessions={12}
        renderSessionsPopover={() => <OverflowProbe onMount={onMount} />}
        renderHeader={({ toggle }) => (
          <button type="button" onClick={toggle}>
            header
          </button>
        )}
      />,
    );
  }

  function viewAllTrigger(): HTMLElement {
    return screen.getByRole("button", { name: /View all|查看全部/ });
  }

  it("Given 一个带「查看全部 N」的组, When 还没点开溢出入口, Then 弹层内容不该挂载（挂载即拉取，会把列表钉死在组渲染的那一刻）", () => {
    const mounted = vi.fn();
    renderGroup(mounted);

    expect(mounted).not.toHaveBeenCalled();
  });

  it("Given a group is collapsed, When its overflow trigger is hidden, Then it leaves keyboard navigation until the group expands again", async () => {
    const user = userEvent.setup();
    render(
      <SessionGroup
        defaultExpanded={false}
        sessions={[ordinarySession(1)]}
        totalSessions={12}
        renderSessionsPopover={() => null}
        renderHeader={({ toggle }) => (
          <button type="button" onClick={toggle}>
            header
          </button>
        )}
      />,
    );

    const trigger = screen.getByText(/View all|查看全部/).closest("button");
    expect(trigger).not.toBeNull();
    expect(trigger).toBeDisabled();
    expect(trigger).toHaveAttribute("tabindex", "-1");

    await user.click(screen.getByRole("button", { name: "header" }));
    expect(trigger).toBeEnabled();
    expect(trigger).not.toHaveAttribute("tabindex", "-1");
  });

  it("Given an overflow renderer needs host geometry, When the trigger opens, Then it receives the actual trigger button as its second argument", async () => {
    const user = userEvent.setup();
    const renderSessionsPopover = vi.fn(
      (_close: () => void, _trigger?: HTMLButtonElement | null) => null,
    );

    render(
      <SessionGroup
        defaultExpanded
        sessions={[ordinarySession(1)]}
        totalSessions={12}
        renderSessionsPopover={renderSessionsPopover}
        renderHeader={() => <div data-testid="header" />}
      />,
    );

    const trigger = viewAllTrigger();
    await user.click(trigger);

    expect(renderSessionsPopover).toHaveBeenCalledWith(
      expect.any(Function),
      trigger,
    );
  });

  it("Given 弹层已经开过一次, When 关掉再打开, Then 内容重新挂载（每次打开都拿最新的一页，而不是复用上次那份）", async () => {
    const user = userEvent.setup();
    const mounted = vi.fn();
    renderGroup(mounted);

    await user.click(viewAllTrigger());
    expect(mounted).toHaveBeenCalledTimes(1);

    await user.keyboard("{Escape}");
    await user.click(viewAllTrigger());
    expect(mounted).toHaveBeenCalledTimes(2);
  });
});
