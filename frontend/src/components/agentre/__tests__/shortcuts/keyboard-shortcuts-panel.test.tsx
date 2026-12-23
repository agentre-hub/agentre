import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Dialog, DialogContent, DialogTitle } from "@agentre-hub/agentre-ui";

import {
  KeyboardShortcutsPanel,
  PALETTE_COMMANDS_ID,
  STORAGE_KEY,
} from "../../shortcuts";
import { ShortcutsProvider } from "../../shortcuts/shortcuts-provider";

beforeEach(() => {
  localStorage.clear();
});

afterEach(() => {
  localStorage.clear();
});

function renderPanel() {
  return render(
    <MemoryRouter>
      <ShortcutsProvider platform="darwin">
        <KeyboardShortcutsPanel />
      </ShortcutsProvider>
    </MemoryRouter>,
  );
}

describe("KeyboardShortcutsPanel", () => {
  it("shows current chat tab shortcuts instead of historical sidebar session copy", () => {
    renderPanel();

    const chatSection = screen
      .getByRole("heading", { name: "Chat Page" })
      .closest("section");

    expect(chatSection).not.toBeNull();
    const scope = within(chatSection!);

    expect(scope.getByText("Switch to Tab N")).toBeInTheDocument();
    expect(
      scope.getByText(
        "⌘1 - ⌘9 · Uses TabStrip order (pinned + normal + preview)",
      ),
    ).toBeInTheDocument();
    expect(scope.getByText("Close Current Tab")).toBeInTheDocument();
    expect(
      scope.getByText("Close the active tab (pinned tabs cannot be closed)"),
    ).toBeInTheDocument();
    expect(scope.queryByText(/attention 会话/)).not.toBeInTheDocument();
    expect(scope.queryByText(/sidebar 自上而下/)).not.toBeInTheDocument();
  });

  it("lists the Ctrl+Tab cycle shortcut as a fixed row", () => {
    renderPanel();

    const chatSection = screen
      .getByRole("heading", { name: "Chat Page" })
      .closest("section");
    const scope = within(chatSection!);

    expect(scope.getByText("Cycle Through Tabs")).toBeInTheDocument();
    // darwin platform → ⌃ (control) glyph for both directions.
    expect(
      scope.getByText("⌃Tab / ⌃⇧Tab · Next / previous tab (wraps around)"),
    ).toBeInTheDocument();
  });

  it("Given a recording hits a system-reserved chord, When the conflict notice shows, Then it is a soft fill without an outline", async () => {
    // 规格「结构线」：提示条去掉外框，只靠危险色软底。
    const user = userEvent.setup();
    renderPanel();

    await user.click(screen.getAllByRole("button", { name: "Record" })[0]!);
    await user.keyboard("{Meta>}q{/Meta}");

    const notice = await screen.findByRole("alert");
    expect(notice.className).not.toMatch(/(^|\s)border(-[a-z]+)?(\s|$)/);
  });

  it("Given the panel sits in a dialog, When Esc is pressed while recording, Then only the recording is cancelled and the dialog stays open", async () => {
    // 设置是对话框：Radix 在 document 捕获阶段听 Esc，比录制的监听早一步。
    // 录制中这一下 Esc 归录制，不能顺带把整个设置关掉。
    const user = userEvent.setup();
    const onOpenChange = vi.fn();
    render(
      <MemoryRouter>
        <ShortcutsProvider platform="darwin">
          <Dialog open onOpenChange={onOpenChange}>
            <DialogContent aria-describedby={undefined}>
              <DialogTitle>Settings</DialogTitle>
              <KeyboardShortcutsPanel />
            </DialogContent>
          </Dialog>
        </ShortcutsProvider>
      </MemoryRouter>,
    );

    await user.click(screen.getAllByRole("button", { name: "Record" })[0]!);
    expect(screen.getByText("Press a new shortcut...")).toBeInTheDocument();

    await user.keyboard("{Escape}");

    expect(onOpenChange).not.toHaveBeenCalled();
    expect(
      screen.queryByText("Press a new shortcut..."),
    ).not.toBeInTheDocument();
    expect(
      screen.getByRole("dialog", { name: "Settings" }),
    ).toBeInTheDocument();
  });

  it("Given nothing is recording, When Esc is pressed, Then the surrounding dialog closes as usual", async () => {
    const user = userEvent.setup();
    const onOpenChange = vi.fn();
    render(
      <MemoryRouter>
        <ShortcutsProvider platform="darwin">
          <Dialog open onOpenChange={onOpenChange}>
            <DialogContent aria-describedby={undefined}>
              <DialogTitle>Settings</DialogTitle>
              <KeyboardShortcutsPanel />
            </DialogContent>
          </Dialog>
        </ShortcutsProvider>
      </MemoryRouter>,
    );

    await user.keyboard("{Escape}");

    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("lists the four new global shortcuts as rebindable rows with distinct Find chat / Open command palette labels", () => {
    renderPanel();

    const globalSection = screen
      .getByRole("heading", { name: "Global Navigation" })
      .closest("section")!;
    const scope = within(globalSection);

    for (const [label, chord] of [
      ["Find chat", "⌘P"],
      ["Open command palette", "⌘K"],
      ["Locate current chat in list", "⌘⇧E"],
      ["Next chat needing attention", "⌘⇧A"],
      ["Reopen closed tab", "⌘⇧T"],
    ]) {
      const row = scope
        .getByText(label)
        .closest<HTMLElement>("[data-slot=shortcut-row]")!;
      expect(within(row).getByText(chord)).toBeInTheDocument();
      expect(
        within(row).getByRole("button", { name: "Record" }),
      ).toBeInTheDocument();
    }
  });

  it("Given a saved override takes ⌘K, When the panel renders, Then Open command palette shows Unbound and can be rebound and persisted", async () => {
    localStorage.setItem(
      STORAGE_KEY,
      JSON.stringify({
        version: 1,
        bindings: { "nav.chat": { mod: "primary", key: "K" } },
      }),
    );

    const user = userEvent.setup();
    renderPanel();

    const rowEl = () =>
      screen
        .getByText("Open command palette")
        .closest<HTMLElement>("[data-slot=shortcut-row]")!;

    expect(within(rowEl()).getByText("Unbound")).toBeInTheDocument();

    // 录制已被占用的 ⌘K 会提示冲突，保持未绑定。
    await user.click(within(rowEl()).getByRole("button", { name: "Record" }));
    await user.keyboard("{Meta>}k{/Meta}");
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Switch to Chat",
    );

    // 录制空闲的 ⌘L 会成功改绑并持久化，且保留原有 nav.chat 的 ⌘K 覆盖。
    await user.keyboard("{Meta>}l{/Meta}");
    expect(within(rowEl()).getByText("⌘L")).toBeInTheDocument();

    const saved = JSON.parse(localStorage.getItem(STORAGE_KEY)!) as {
      bindings: Record<string, unknown>;
    };
    expect(saved.bindings).toEqual({
      "nav.chat": { mod: "primary", key: "K" },
      [PALETTE_COMMANDS_ID]: { mod: "primary", key: "L" },
    });
  });
});
