import { act, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Info, ListTree, Monitor } from "lucide-react";
import { beforeEach, describe, expect, it } from "vitest";

import {
  ToolWindowLayout,
  createToolWindowLayoutStore,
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
});
