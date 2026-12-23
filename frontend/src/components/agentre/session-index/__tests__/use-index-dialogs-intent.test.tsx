import { act, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { useNewProjectIntentStore } from "@/stores/new-project-intent-store";
import { useToolWindowLayout } from "@/stores/tool-window-layout-store";

import { SessionListSidebar } from "../session-list-sidebar";
import { useIndexDialogs } from "../use-index-dialogs";

function DialogsHarness() {
  const dialogs = useIndexDialogs({
    invalidate: vi.fn(),
    projectByID: new Map(),
    loaded: true,
  });

  return (
    <>
      <div
        data-testid="new-project-dialog-state"
        data-open={String(dialogs.newDialogOpen)}
        data-parent={String(dialogs.newDialogParent)}
      />
      <SessionListSidebar persistenceKey="chat" ariaLabel="Session index">
        <div>sidebar</div>
      </SessionListSidebar>
    </>
  );
}

describe("useIndexDialogs — new project intent", () => {
  beforeEach(() => {
    useNewProjectIntentStore.getState().consume();
    useToolWindowLayout.setState({ sessionListCollapsed: false });
  });

  it("Given a pending intent before mount (late/lazy mount), When useIndexDialogs mounts, Then it opens the create-project dialog once without expanding a collapsed sidebar", () => {
    useToolWindowLayout.setState({ sessionListCollapsed: true });
    useNewProjectIntentStore.getState().request();

    const { unmount } = render(
      <MemoryRouter initialEntries={["/chat"]}>
        <DialogsHarness />
      </MemoryRouter>,
    );

    const state = screen.getByTestId("new-project-dialog-state");
    expect(state).toHaveAttribute("data-open", "true");
    expect(state).toHaveAttribute("data-parent", "0");
    expect(useNewProjectIntentStore.getState().consume()).toBe(false);
    expect(useToolWindowLayout.getState().sessionListCollapsed).toBe(true);

    // 卸载再重新挂载不会重复弹出（一次性消费）。
    unmount();
    render(
      <MemoryRouter initialEntries={["/chat"]}>
        <DialogsHarness />
      </MemoryRouter>,
    );
    expect(screen.getByTestId("new-project-dialog-state")).toHaveAttribute(
      "data-open",
      "false",
    );
  });

  it("Given useIndexDialogs is already mounted with sidebar collapsed, When a new-project intent arrives, Then it opens the dialog once and keeps the sidebar collapsed", () => {
    useToolWindowLayout.setState({ sessionListCollapsed: true });
    render(
      <MemoryRouter initialEntries={["/chat"]}>
        <DialogsHarness />
      </MemoryRouter>,
    );

    expect(screen.getByTestId("new-project-dialog-state")).toHaveAttribute(
      "data-open",
      "false",
    );

    act(() => {
      useNewProjectIntentStore.getState().request();
    });

    expect(screen.getByTestId("new-project-dialog-state")).toHaveAttribute(
      "data-open",
      "true",
    );
    expect(useNewProjectIntentStore.getState().consume()).toBe(false);
    expect(useToolWindowLayout.getState().sessionListCollapsed).toBe(true);
  });
});
