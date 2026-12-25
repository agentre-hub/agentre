import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createInstance } from "i18next";
import { GitCompareArrows } from "lucide-react";
import * as React from "react";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { describe, expect, it, vi } from "vitest";

import { AGENTRE_UI_NAMESPACE, agentreUiResources } from "../../i18n";
import type { ToolWindowDefinition } from "../types";
import { ToolWindowScreen, type ToolWindowScreenProps } from "./index";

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
  content: <div>changes body</div>,
};

function screenProps(
  overrides: Partial<ToolWindowScreenProps> = {},
): ToolWindowScreenProps {
  return {
    window: CHANGES,
    onClose: () => {},
    onSwitchWindow: () => {},
    ...overrides,
  };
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

describe("ToolWindowScreen", () => {
  it("Given a window, When the screen opens, Then the header has back, title, extras and switch, and content is scrollable", () => {
    const onClose = vi.fn();
    const onSwitchWindow = vi.fn();
    renderWithLng(
      <ToolWindowScreen
        {...screenProps({ onClose, onSwitchWindow })}
        titleBarExtra={<span data-testid="extra">build-1</span>}
      />,
    );

    const dialog = screen.getByRole("dialog", { name: "Changes" });
    expect(dialog).toHaveClass("fixed", "inset-0", "h-dvh");
    expect(screen.getByTestId("extra")).toHaveTextContent("build-1");
    expect(screen.getByText("changes body")).toBeInTheDocument();

    const header = dialog.querySelector(
      '[data-slot="tool-window-screen-header"]',
    );
    expect(header?.className).toContain("env(safe-area-inset-top)");
    const content = dialog.querySelector(
      '[data-slot="tool-window-screen-content"]',
    );
    expect(content).toHaveClass("min-h-0", "flex-1", "overflow-y-auto");
    expect(content?.className).toContain("env(safe-area-inset-bottom)");

    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    expect(onClose).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole("button", { name: "Switch window" }));
    expect(onSwitchWindow).toHaveBeenCalledTimes(1);
  });

  it("Given the screen opens, Then focus enters the window", async () => {
    renderWithLng(<ToolWindowScreen {...screenProps()} />);

    const dialog = await screen.findByRole("dialog", { name: "Changes" });
    expect(dialog.contains(document.activeElement)).toBe(true);
  });

  it("Given the screen is open, When Escape is pressed, Then it closes", () => {
    const onClose = vi.fn();
    renderWithLng(<ToolWindowScreen {...screenProps({ onClose })} />);

    fireEvent.keyDown(screen.getByRole("dialog"), { key: "Escape" });
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("Given a trigger button, When the screen closes, Then focus returns to the trigger", async () => {
    function Host() {
      const [open, setOpen] = React.useState(true);
      const triggerRef = React.useRef<HTMLButtonElement>(null);
      return (
        <>
          <button ref={triggerRef} type="button" onClick={() => setOpen(true)}>
            Tools
          </button>
          {open ? (
            <ToolWindowScreen
              {...screenProps({ onClose: () => setOpen(false) })}
              triggerRef={triggerRef}
            />
          ) : null}
        </>
      );
    }
    renderWithLng(<Host />);
    const trigger = screen.getByRole("button", {
      name: "Tools",
      hidden: true,
    });
    const dialog = await screen.findByRole("dialog", { name: "Changes" });
    expect(dialog.contains(document.activeElement)).toBe(true);

    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(trigger).toHaveFocus();
  });

  it("Given reduced motion, Then every animation utility on the screen is motion-safe", () => {
    renderWithLng(<ToolWindowScreen {...screenProps()} />);
    expect(hasUnguardedMotion(screen.getByRole("dialog"))).toBe(false);
  });

  it("Given Chinese copy, When the screen opens, Then back and switch buttons are translated", () => {
    renderWithLng(<ToolWindowScreen {...screenProps()} />, "zh-CN");
    expect(screen.getByRole("button", { name: "返回" })).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "切换窗口" }),
    ).toBeInTheDocument();
  });
});
