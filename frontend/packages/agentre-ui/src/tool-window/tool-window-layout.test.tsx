import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Info, ListTree, Monitor } from "lucide-react";
import * as React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  ToolWindowLayout,
  createToolWindowLayoutStore,
  type SlotId,
  type ToolWindowDefinition,
  type ToolWindowLayoutProps,
  type ToolWindowLayoutStore,
} from "./index";

const OUTLINE: ToolWindowDefinition = {
  id: "outline",
  label: "Outline",
  icon: ListTree,
  content: <button type="button">outline item</button>,
};
const INFO: ToolWindowDefinition = {
  id: "info",
  label: "Info",
  icon: Info,
  content: <div>info body</div>,
};
const DESKTOP: ToolWindowDefinition = {
  id: "app:vnc",
  label: "Remote desktop",
  icon: Monitor,
  content: <div>remote screen</div>,
};

let store: ToolWindowLayoutStore;

beforeEach(() => {
  store = createToolWindowLayoutStore({
    storage: null,
    layoutKey: "layout",
    defaults: {
      windows: [
        { id: "outline", slot: "rightTop" },
        { id: "info", slot: "rightTop" },
      ],
      shown: { rightTop: "outline" },
    },
  });
});

function layout(props: Partial<ToolWindowLayoutProps> = {}) {
  return (
    <ToolWindowLayout store={store} windows={[OUTLINE, INFO]} {...props}>
      <main>
        <button type="button">editor action</button>
      </main>
    </ToolWindowLayout>
  );
}

const region = (name: string) => screen.queryByRole("region", { name });
const stripButton = (name: string) =>
  within(screen.getByRole("toolbar")).queryByRole("button", { name });

describe("ToolWindowLayout", () => {
  it("Given an app shown at the bottom right, When the host stops listing it and later lists it again, Then it disappears and returns to the same slot", () => {
    act(() => store.getState().moveTo("app:vnc", "bottomRight"));
    const view = render(layout({ windows: [OUTLINE, INFO, DESKTOP] }));
    const bottom = () =>
      screen.queryByRole("complementary", { name: "Bottom tool windows" });
    expect(bottom()).toHaveTextContent("remote screen");

    view.rerender(layout());
    expect(region("Remote desktop")).toBeNull();
    expect(stripButton("Remote desktop")).toBeNull();
    expect(bottom()).toBeNull();

    view.rerender(layout({ windows: [OUTLINE, INFO, DESKTOP] }));
    expect(bottom()).toHaveTextContent("remote screen");
    expect(stripButton("Remote desktop")).toHaveAttribute(
      "aria-pressed",
      "true",
    );
  });

  it("Given a missing app set to auto-hide, When focus moves to the editor, Then its place is kept", () => {
    act(() => {
      store.getState().moveTo("app:vnc", "bottomRight");
      store.getState().setMode("app:vnc", "autoHide");
    });
    render(layout());
    act(() => screen.getByText("editor action").focus());
    expect(store.getState().shown.bottomRight).toBe("app:vnc");
  });

  it("Given windows listed out of order plus an app in the same slot, Then the strip keeps the host's default order and puts the app last", () => {
    render(layout({ windows: [DESKTOP, INFO, OUTLINE] }));
    expect(
      within(screen.getByRole("toolbar"))
        .getAllByRole("button")
        .map((b) => b.getAttribute("aria-label")),
    ).toEqual(["Outline", "Info", "Remote desktop"]);
  });

  it("Given the strip, When a window is opened with the keyboard, Then focus enters it; hiding it from its title bar returns focus to its icon", async () => {
    const user = userEvent.setup();
    render(layout());
    act(() => stripButton("Outline")!.focus());
    await user.keyboard("{ArrowDown}{Enter}");
    expect(region("Info")).toHaveFocus();

    act(() =>
      within(region("Info")!).getByRole("button", { name: "Hide" }).focus(),
    );
    await user.keyboard("{Enter}");
    expect(region("Info")).toBeNull();
    expect(stripButton("Info")).toHaveFocus();
  });

  it("Given a window with a count, an alert and something running, Then each is announced on its icon", () => {
    render(
      layout({
        windows: [{ ...OUTLINE, count: 3, alert: true, running: true }],
      }),
    );
    expect(stripButton("Outline")).toHaveAccessibleDescription(
      "3 Running Needs attention",
    );
  });

  it("Given a host that rebuilds its window list on every render, When only the content changed, Then the icons are left alone and closed menus are not built", async () => {
    const drawn = vi.fn();
    const Icon = () => {
      drawn();
      return <svg />;
    };
    const actionLabel = vi.fn(() => "");
    const shortcuts = {
      matchFocused: () => null,
      toggleLabel: () => "",
      actionLabel,
    };
    const windows = (count: number) => [
      { ...INFO, icon: Icon, count, content: <div>body {Math.random()}</div> },
    ];
    const view = render(layout({ windows: windows(1), shortcuts }));
    expect(actionLabel).not.toHaveBeenCalled();
    drawn.mockClear();

    view.rerender(layout({ windows: windows(1), shortcuts }));
    expect(drawn).not.toHaveBeenCalled();

    view.rerender(layout({ windows: windows(2), shortcuts }));
    expect(stripButton("Info")).toHaveAccessibleDescription("2");
    fireEvent.contextMenu(stripButton("Info")!);
    expect(await screen.findByRole("menu")).toBeInTheDocument();
    expect(actionLabel).toHaveBeenCalled();
  });

  it("Given host shortcuts, When their keys are pressed inside a window, Then the bound action runs; without them the same key does nothing", () => {
    const view = render(layout());
    const press = () =>
      fireEvent.keyDown(screen.getByText("outline item"), { key: "F9" });
    press();
    expect(region("Outline")).not.toBeNull();

    view.rerender(
      layout({
        shortcuts: {
          matchFocused: (e) => (e.key === "F9" ? "hide" : null),
          toggleLabel: () => "",
          actionLabel: () => "",
        },
      }),
    );
    press();
    expect(region("Outline")).toBeNull();
  });

  it("Given a layout that is not on screen, Then its strip does not count as mounted until it is", () => {
    const view = render(layout({ active: false }));
    expect(store.getState().stripMounts).toBe(0);
    view.rerender(layout({ active: true }));
    expect(store.getState().stripMounts).toBe(1);
    view.unmount();
    expect(store.getState().stripMounts).toBe(0);
  });

  describe("a window whose place the host keeps", () => {
    const onMove = vi.fn();
    const placed = (slot: SlotId): ToolWindowDefinition => ({
      ...DESKTOP,
      placement: { slot, onMove },
    });
    const group = (name: string) => screen.queryByRole("group", { name });
    const openMenu = async (user: ReturnType<typeof userEvent.setup>) => {
      act(() =>
        within(region("Remote desktop")!)
          .getByRole("button", { name: "Remote desktop options" })
          .focus(),
      );
      await user.keyboard("{Enter}");
    };

    beforeEach(() => onMove.mockClear());

    it("Given two conversations keep it in different places, When switching between them, Then its icon follows", () => {
      const view = render(layout({ windows: [OUTLINE, placed("bottomLeft")] }));
      expect(group("Bottom left")).toContainElement(
        stripButton("Remote desktop"),
      );
      view.rerender(layout({ windows: [OUTLINE, placed("rightBottom")] }));
      expect(group("Bottom left")).toBeNull();
      expect(group("Right bottom")).toContainElement(
        stripButton("Remote desktop"),
      );
    });

    it("Given a skeleton that is not on screen, Then it does not move the window", () => {
      render(layout({ windows: [placed("bottomLeft")], active: false }));
      expect(store.getState().placements).toEqual({});
    });

    it("When it is moved with the keyboard, Then the host is told and the window is at the new place", async () => {
      const user = userEvent.setup();
      const view = render(
        layout({ windows: [OUTLINE, placed("rightBottom")] }),
      );
      act(() => store.getState().toggle("app:vnc"));
      await openMenu(user);
      await user.click(
        screen.getByRole("menuitemradio", { name: "Bottom left" }),
      );
      expect(onMove).toHaveBeenCalledExactlyOnceWith("bottomLeft");
      view.rerender(layout({ windows: [OUTLINE, placed("bottomLeft")] }));
      expect(
        screen.getByRole("complementary", { name: "Bottom tool windows" }),
      ).toHaveTextContent("remote screen");
    });

    it("When the default layout is restored, Then the host is told to forget where it was moved", async () => {
      const user = userEvent.setup();
      render(layout({ windows: [OUTLINE, placed("rightBottom")] }));
      act(() => store.getState().toggle("app:vnc"));
      await openMenu(user);
      await user.click(
        screen.getByRole("menuitem", { name: "Restore default layout" }),
      );
      expect(onMove).toHaveBeenCalledExactlyOnceWith(null);
    });
  });

  it("Given a window with a title extra, Then it is next to the title and outside the kept-alive content", () => {
    render(
      layout({
        windows: [
          {
            ...OUTLINE,
            titleExtra: <button type="button">build-1</button>,
            keepAlive: { key: "outline" },
          },
        ],
      }),
    );
    const extra = within(region("Outline")!).getByRole("button", {
      name: "build-1",
    });
    expect(extra.closest("[data-tool-window-title-bar]")).not.toBeNull();
    expect(region("Outline")).toHaveAccessibleName("Outline");
  });

  describe("removing a window", () => {
    function Removable() {
      const [windows, setWindows] = React.useState([OUTLINE, DESKTOP]);
      return layout({
        windows: windows.map((w) =>
          w.id === DESKTOP.id
            ? {
                ...w,
                menuItems: [
                  {
                    label: "Remove",
                    onSelect: () => setWindows([OUTLINE]),
                  },
                ],
              }
            : w,
        ),
        stripEnd: <button type="button">Add app</button>,
      });
    }

    it("Given the strip end, Then arrow keys reach it after the last icon", async () => {
      const user = userEvent.setup();
      render(<Removable />);
      act(() => stripButton("Remote desktop")!.focus());
      await user.keyboard("{ArrowDown}");
      expect(stripButton("Add app")).toHaveFocus();
      await user.keyboard("{ArrowDown}");
      expect(stripButton("Outline")).toHaveFocus();
    });

    it("When its icon is right-clicked and Remove is chosen, Then it is gone and focus goes to the strip end", async () => {
      const user = userEvent.setup();
      render(<Removable />);
      fireEvent.contextMenu(stripButton("Remote desktop")!);
      await user.click(screen.getByRole("menuitem", { name: "Remove" }));
      expect(stripButton("Remote desktop")).toBeNull();
      await waitFor(() => expect(stripButton("Add app")).toHaveFocus());
    });

    it("When Remove is chosen from its title bar, Then focus goes to the strip end too", async () => {
      const user = userEvent.setup();
      render(<Removable />);
      act(() => store.getState().toggle(DESKTOP.id));
      act(() =>
        within(region("Remote desktop")!)
          .getByRole("button", { name: "Remote desktop options" })
          .focus(),
      );
      await user.keyboard("{Enter}");
      await user.click(screen.getByRole("menuitem", { name: "Remove" }));
      await waitFor(() => expect(stripButton("Add app")).toHaveFocus());
    });
  });

  describe("long press on an icon", () => {
    const touch = { pointerType: "touch", button: 0, clientX: 5, clientY: 5 };
    beforeEach(() => vi.useFakeTimers());
    afterEach(() => vi.useRealTimers());
    const menu = () => screen.queryByRole("menu");

    it("Given a finger held still, Then the menu opens and lifting it does not toggle the window", () => {
      render(layout());
      const icon = stripButton("Info")!;
      fireEvent.pointerDown(icon, touch);
      act(() => vi.advanceTimersByTime(600));
      expect(menu()).not.toBeNull();
      fireEvent.pointerUp(icon, touch);
      fireEvent.click(icon);
      expect(store.getState().shown.rightTop).toBe("outline");
    });

    it.each([
      ["lifted early", (icon: Element) => fireEvent.pointerUp(icon, touch)],
      [
        "moved",
        (icon: Element) =>
          fireEvent.pointerMove(icon, { ...touch, clientY: 40 }),
      ],
    ])("Given a finger %s, Then no menu opens", (_, release) => {
      render(layout());
      const icon = stripButton("Info")!;
      fireEvent.pointerDown(icon, touch);
      act(() => vi.advanceTimersByTime(200));
      release(icon);
      act(() => vi.advanceTimersByTime(600));
      expect(menu()).toBeNull();
    });
  });
});
