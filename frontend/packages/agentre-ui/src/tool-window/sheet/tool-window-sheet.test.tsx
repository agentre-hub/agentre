import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createInstance } from "i18next";
import { GitCompareArrows, ListTree, Monitor } from "lucide-react";
import * as React from "react";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { describe, expect, it, vi } from "vitest";

import { AGENTRE_UI_NAMESPACE, agentreUiResources } from "../../i18n";
import type { ToolWindowDefinition } from "../types";
import {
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
