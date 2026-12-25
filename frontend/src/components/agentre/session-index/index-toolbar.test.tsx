import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import "@/i18n";

import { IndexToolbar } from "./index-toolbar";

describe("IndexToolbar search field", () => {
  // 规格「控件 · 字段」：搜索框静止态无边、相对前景色 5% 填充。会话列表落在外框上，
  // 这颗搜索框若换回某个静止表面色（bg-background），就成了外框上一块白底。
  it("Given the session list on the frame, When the toolbar renders, Then its search box keeps the shared field fill", () => {
    render(
      <IndexToolbar
        query=""
        setQuery={vi.fn()}
        axis="project"
        setAxis={vi.fn()}
        statusFilter={null}
        setStatusFilter={vi.fn()}
        unreadCount={0}
        onNewChat={vi.fn()}
        onCreateProject={vi.fn()}
        onNewAgent={vi.fn()}
      />,
    );

    const search = screen.getByRole("textbox", {
      name: "Search sessions, projects or agents",
    });
    expect(search).toHaveClass("bg-field-fill");
    expect(search).not.toHaveClass("bg-background");
  });
});

describe("IndexToolbar ＋", () => {
  function setup() {
    const props = {
      onNewChat: vi.fn(),
      onCreateProject: vi.fn(),
      onNewAgent: vi.fn(),
    };
    render(
      <IndexToolbar
        query=""
        setQuery={vi.fn()}
        axis="project"
        setAxis={vi.fn()}
        statusFilter={null}
        setStatusFilter={vi.fn()}
        unreadCount={0}
        {...props}
      />,
    );
    return props;
  }

  it("Given the toolbar, When ＋ is clicked, Then the new conversation page is asked for straight away, without a menu", async () => {
    const user = userEvent.setup();
    const props = setup();
    await user.click(screen.getByRole("button", { name: "New chat" }));

    expect(props.onNewChat).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("menu")).toBeNull();
  });

  it("Given the arrow beside ＋, When opened, Then New project and New agent are still reachable and Escape returns focus", async () => {
    const user = userEvent.setup();
    const props = setup();
    const more = screen.getByRole("button", { name: "More to create" });
    await user.click(more);
    await user.click(screen.getByTestId("project-create-trigger"));
    expect(props.onCreateProject).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());

    await user.click(more);
    await user.click(screen.getByTestId("new-agent-item"));
    expect(props.onNewAgent).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());

    await user.click(more);
    await user.keyboard("{Escape}");
    await waitFor(() => expect(more).toHaveFocus());
    expect(props.onNewChat).not.toHaveBeenCalled();
  });
});
