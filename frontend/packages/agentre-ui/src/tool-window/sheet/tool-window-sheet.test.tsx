import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createInstance } from "i18next";
import { GitCompareArrows, ListTree, Monitor } from "lucide-react";
import * as React from "react";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { AGENTRE_UI_NAMESPACE, agentreUiResources } from "../../i18n";
import type { ToolWindowDefinition } from "../types";
import {
  ToolWindowScreen,
  ToolWindowSheet,
  type ToolWindowSheetApp,
  type ToolWindowSheetProps,
} from "./index";

function renderWithLng(ui: React.ReactElement, lng: "zh-CN" | "en" = "en") {
  const instance = createInstance();
  void instance.use(initReactI18next).init({
    lng,
    fallbackLng: "en",
    defaultNS: AGENTRE_UI_NAMESPACE,
    interpolation: { escapeValue: false },
    resources: {
      "zh-CN": { [AGENTRE_UI_NAMESPACE]: agentreUiResources["zh-CN"] },
      en: { [AGENTRE_UI_NAMESPACE]: agentreUiResources.en },
    },
    react: { useSuspense: false },
  });
  return render(ui, {
    wrapper: ({ children }) => (
      <I18nextProvider i18n={instance}>{children}</I18nextProvider>
    ),
  });
}

const CHANGES: ToolWindowDefinition = {
  id: "changes",
  label: "Changes",
  icon: GitCompareArrows,
  count: 3,
  alert: true,
  running: true,
  content: <div>changes body</div>,
};
const OUTLINE: ToolWindowDefinition = {
  id: "outline",
  label: "Outline",
  icon: ListTree,
  content: <div>outline body</div>,
};
const VNC: ToolWindowSheetApp = {
  id: "app:vnc",
  label: "Remote desktop",
  icon: Monitor,
};

function sheet(overrides: Partial<ToolWindowSheetProps> = {}) {
  return (
    <ToolWindowSheet
      open
      onOpenChange={() => {}}
      windows={[CHANGES, OUTLINE]}
      apps={[VNC]}
      onSelect={() => {}}
      {...overrides}
    />
  );
}

const ANIMATION =
  /(?:^|:)(?:animate-(?:in|out)|(?:fade|zoom|slide)-(?:in|out)(?:-\S+)?|slide-(?:in|out)-(?:from|to)-\S+)$/;

function hasUnguardedMotion(el: Element | null): boolean {
  if (!el) return true;
  return [...el.classList].some(
    (cls) =>
      ANIMATION.test(cls) &&
      !cls.includes("motion-safe:") &&
      cls !== "motion-reduce:animate-none",
  );
}

describe("ToolWindowSheet", () => {
  it("Given windows with count, alert and running plus apps, When the sheet opens, Then each is listed with 44px cells and screen-reader text", () => {
    renderWithLng(sheet());

    expect(screen.getByRole("dialog")).toBeInTheDocument();
    const changes = screen.getByRole("button", { name: "Changes" });
    expect(changes).toHaveAccessibleDescription(
      "3 total Running Needs attention",
    );
    expect(changes).toHaveClass("min-h-11", "min-w-11");
    expect(screen.getByRole("button", { name: "Outline" })).toHaveClass(
      "min-h-11",
      "min-w-11",
    );
    expect(screen.getByTestId("tool-window-sheet-badge")).toHaveTextContent(
      "3",
    );
    expect(screen.getByTestId("tool-window-sheet-running")).toBeInTheDocument();
    expect(screen.getByTestId("tool-window-sheet-alert")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Remote desktop" })).toHaveClass(
      "min-h-11",
      "min-w-11",
    );
  });

  it("Given a window with zero count, When the sheet opens, Then no count badge or count announcement appears", () => {
    renderWithLng(sheet({ windows: [{ ...OUTLINE, count: 0 }] }));

    const outline = screen.getByRole("button", { name: "Outline" });
    expect(screen.queryByTestId("tool-window-sheet-badge")).toBeNull();
    expect(outline).not.toHaveAttribute("aria-describedby");
  });

  it("Given the sheet, When a window or app tile is clicked, Then it reports the id and asks to close", () => {
    const onSelect = vi.fn();
    const onOpenChange = vi.fn();
    renderWithLng(sheet({ onSelect, onOpenChange }));

    fireEvent.click(screen.getByRole("button", { name: "Changes" }));
    expect(onSelect).toHaveBeenLastCalledWith("changes");
    expect(onOpenChange).toHaveBeenLastCalledWith(false);

    fireEvent.click(screen.getByRole("button", { name: "Remote desktop" }));
    expect(onSelect).toHaveBeenLastCalledWith("app:vnc");
  });

  it("Given onAddApp, When the sheet opens, Then the add-app entry is shown and calls it; without it the entry is absent", () => {
    const onAddApp = vi.fn();
    const { rerender } = renderWithLng(sheet({ onAddApp }));
    fireEvent.click(screen.getByRole("button", { name: "Add app" }));
    expect(onAddApp).toHaveBeenCalledTimes(1);

    rerender(sheet({ onAddApp: undefined }));
    expect(screen.queryByRole("button", { name: "Add app" })).toBeNull();
  });

  it("Given an open sheet, When Escape is pressed, Then it asks to close", () => {
    const onOpenChange = vi.fn();
    renderWithLng(sheet({ onOpenChange }));

    fireEvent.keyDown(screen.getByRole("dialog"), { key: "Escape" });
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("Given a trigger button, When the sheet opens and Escape closes it, Then focus enters the sheet and returns to the trigger", async () => {
    function Host() {
      const [open, setOpen] = React.useState(false);
      const triggerRef = React.useRef<HTMLButtonElement>(null);
      return (
        <>
          <button ref={triggerRef} type="button" onClick={() => setOpen(true)}>
            Tools
          </button>
          <ToolWindowSheet
            open={open}
            onOpenChange={setOpen}
            windows={[OUTLINE]}
            onSelect={() => {}}
            triggerRef={triggerRef}
          />
        </>
      );
    }
    renderWithLng(<Host />);
    const trigger = screen.getByRole("button", { name: "Tools" });
    fireEvent.click(trigger);

    const dialog = await screen.findByRole("dialog");
    expect(dialog.contains(document.activeElement)).toBe(true);

    fireEvent.keyDown(dialog, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(trigger).toHaveFocus();
  });

  it("Given the sheet, When open, Then motion is motion-safe, it sticks to the bottom with a dvh cap and safe-area padding", () => {
    renderWithLng(sheet());

    const dialog = screen.getByRole("dialog");
    expect(hasUnguardedMotion(dialog)).toBe(false);
    expect(dialog).toHaveClass("inset-x-0", "bottom-0", "max-h-[90dvh]");
    expect(dialog.className).toContain("env(safe-area-inset-bottom)");
    const overlay = document.querySelector('[data-slot="dialog-overlay"]');
    expect(hasUnguardedMotion(overlay)).toBe(false);
  });

  it("Given Chinese copy, When the sheet opens with add-app, Then labels and count announcement are translated", () => {
    renderWithLng(sheet({ onAddApp: () => {}, windows: [CHANGES] }), "zh-CN");

    const changes = screen.getByRole("button", { name: "Changes" });
    expect(changes).toHaveAccessibleDescription("共 3 项 运行中 需要留意");
    expect(
      screen.getByRole("button", { name: "添加应用" }),
    ).toBeInTheDocument();
  });
});

describe("ToolWindowSheet app menu", () => {
  const touch = { pointerType: "touch", button: 0, clientX: 5, clientY: 5 };
  const menu = () => screen.queryByRole("menu");
  const tile = (name: string) => screen.getByRole("button", { name });

  /** 宿主：移除就是把应用从清单里拿掉，正占满一屏的窗口不在清单里就收起。 */
  function Host({
    onSelect = () => {},
    openWindow,
  }: {
    onSelect?: (id: string) => void;
    openWindow?: string;
  }) {
    const [open, setOpen] = React.useState(true);
    const [ids, setIds] = React.useState(["app:vnc", "app:wiki"]);
    const triggerRef = React.useRef<HTMLButtonElement>(null);
    const apps = ids.map((id) => ({
      ...VNC,
      id,
      label: id === "app:vnc" ? "Remote desktop" : "Wiki",
      menuItems: [
        {
          label: "Remove from side",
          onSelect: () => setIds((all) => all.filter((it) => it !== id)),
        },
      ],
      content: <div>{id} body</div>,
    }));
    const shown = apps.find((app) => app.id === openWindow);
    return (
      <>
        <button ref={triggerRef} type="button">
          Page tools
        </button>
        {shown ? (
          <ToolWindowScreen
            window={shown}
            onClose={() => {}}
            onSwitchWindow={() => {}}
            triggerRef={triggerRef}
          />
        ) : null}
        <ToolWindowSheet
          open={open}
          onOpenChange={setOpen}
          windows={[
            { ...OUTLINE, menuItems: [{ label: "Never", onSelect() {} }] },
          ]}
          apps={apps}
          onSelect={onSelect}
          triggerRef={triggerRef}
        />
      </>
    );
  }

  describe("by touch", () => {
    beforeEach(() => vi.useFakeTimers());
    afterEach(() => vi.useRealTimers());

    it("Given an app held down, Then its menu opens and lifting the finger does not open the app", () => {
      const onSelect = vi.fn();
      renderWithLng(<Host onSelect={onSelect} />);
      const vnc = tile("Remote desktop");
      fireEvent.pointerDown(vnc, touch);
      act(() => vi.advanceTimersByTime(600));
      expect(menu()).not.toBeNull();
      fireEvent.pointerUp(vnc, touch);
      fireEvent.click(vnc);
      expect(onSelect).not.toHaveBeenCalled();
      expect(menu()).not.toBeNull();
    });

    it.each([
      ["scrolls the list", "pointerCancel", touch],
      ["moves away", "pointerMove", { ...touch, clientY: 40 }],
      ["lifts early", "pointerUp", touch],
    ] as const)(
      "Given a finger that %s before the menu opens, Then no menu opens",
      (_, event, init) => {
        renderWithLng(<Host />);
        const vnc = tile("Remote desktop");
        fireEvent.pointerDown(vnc, touch);
        act(() => vi.advanceTimersByTime(200));
        fireEvent[event](vnc, init);
        act(() => vi.advanceTimersByTime(600));
        expect(menu()).toBeNull();
      },
    );

    it("Given a built-in window or an app without menu items held down, Then no menu opens", () => {
      const { unmount } = renderWithLng(<Host />);
      fireEvent.pointerDown(tile("Outline"), touch);
      act(() => vi.advanceTimersByTime(600));
      expect(menu()).toBeNull();
      expect(fireEvent.contextMenu(tile("Outline"))).toBe(true);
      expect(menu()).toBeNull();
      unmount();

      renderWithLng(sheet());
      fireEvent.pointerDown(tile("Remote desktop"), touch);
      act(() => vi.advanceTimersByTime(600));
      expect(menu()).toBeNull();
    });
  });

  it("Given an app, When its tile is drawn, Then holding it cannot select text or raise the iOS callout", () => {
    renderWithLng(<Host />);
    expect(tile("Remote desktop")).toHaveClass(
      "select-none",
      "[-webkit-touch-callout:none]",
    );
  });

  it("Given a right click, When Remove is chosen, Then the app leaves the list while the sheet and the other app stay", async () => {
    const user = userEvent.setup();
    renderWithLng(<Host />);
    expect(fireEvent.contextMenu(tile("Remote desktop"))).toBe(false);
    await user.click(
      await screen.findByRole("menuitem", { name: "Remove from side" }),
    );

    await waitFor(() => expect(menu()).toBeNull());
    expect(screen.queryByRole("button", { name: "Remote desktop" })).toBeNull();
    expect(tile("Wiki")).toBeInTheDocument();
    const dialog = screen.getByRole("dialog", { name: "Tools" });
    await waitFor(() =>
      expect(dialog.contains(document.activeElement)).toBe(true),
    );
  });

  it("Given the menu was dismissed, When the tile is then activated from the keyboard, Then the app opens", async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    renderWithLng(<Host onSelect={onSelect} />);
    fireEvent.contextMenu(tile("Remote desktop"));
    await user.keyboard("{Escape}");
    await waitFor(() => expect(menu()).toBeNull());
    expect(tile("Remote desktop")).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(onSelect).toHaveBeenCalledWith("app:vnc");
  });

  it("Given only a keyboard or a screen reader, When the app's options button is used, Then the same menu opens", async () => {
    const user = userEvent.setup();
    renderWithLng(<Host />);
    act(() => tile("Remote desktop").focus());
    await user.tab();
    const options = tile("Remote desktop options");
    expect(options).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(menu()).not.toBeNull();
    expect(
      screen.getByRole("menuitem", { name: "Remove from side" }),
    ).toHaveFocus();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(menu()).toBeNull());

    // 读屏的激活只发 click，没有指针事件。
    fireEvent.click(options);
    expect(menu()).not.toBeNull();
    expect(
      screen.queryByRole("button", { name: "Outline options" }),
    ).toBeNull();
  });

  it("Given the app filling the screen is removed, Then its window goes away and the sheet keeps the focus", async () => {
    const user = userEvent.setup();
    renderWithLng(<Host openWindow="app:vnc" />);
    expect(screen.getByText("app:vnc body")).toBeInTheDocument();
    fireEvent.contextMenu(tile("Remote desktop"));
    await user.click(
      await screen.findByRole("menuitem", { name: "Remove from side" }),
    );

    await waitFor(() => expect(screen.queryByText("app:vnc body")).toBeNull());
    const dialog = screen.getByRole("dialog", { name: "Tools" });
    await waitFor(() => expect(menu()).toBeNull());
    await waitFor(() =>
      expect(dialog.contains(document.activeElement)).toBe(true),
    );
  });
});
