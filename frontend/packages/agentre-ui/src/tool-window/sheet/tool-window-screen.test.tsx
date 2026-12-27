import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createInstance } from "i18next";
import { GitCompareArrows, Monitor } from "lucide-react";
import * as React from "react";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { describe, expect, it, vi } from "vitest";

import { AGENTRE_UI_NAMESPACE, agentreUiResources } from "../../i18n";
import type { ToolWindowDefinition } from "../types";
import { KeepAliveProvider } from "../keep-alive";
import {
  ToolWindowScreen,
  ToolWindowSheet,
  type ToolWindowScreenProps,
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

  it("Given a viewport, When the screen opens, Then it takes the given height and top and falls back to the full screen without one", () => {
    Object.defineProperty(window, "innerHeight", {
      configurable: true,
      value: 800,
    });
    const view = renderWithLng(
      <ToolWindowScreen
        {...screenProps({ viewport: { height: 500, top: 120 } })}
      />,
    );
    const dialog = screen.getByRole("dialog", { name: "Changes" });
    expect(dialog.style.height).toBe("500px");
    expect(dialog.style.top).toBe("120px");

    view.rerender(<ToolWindowScreen {...screenProps({ viewport: null })} />);
    expect(dialog.style.height).toBe("");
    expect(dialog.style.top).toBe("");
    expect(dialog).toHaveClass("fixed", "inset-0", "h-dvh");
  });

  it("Given the keyboard is up, When a viewport leaves less than the window height, Then the content drops the bottom safe area only while it is up", () => {
    Object.defineProperty(window, "innerHeight", {
      configurable: true,
      value: 800,
    });
    const view = renderWithLng(
      <ToolWindowScreen
        {...screenProps({ viewport: { height: 500, top: 120 } })}
      />,
    );
    const content = () =>
      screen
        .getByRole("dialog", { name: "Changes" })
        .querySelector('[data-slot="tool-window-screen-content"]');
    expect(content()?.className).not.toContain("safe-area-inset-bottom");

    view.rerender(
      <ToolWindowScreen
        {...screenProps({ viewport: { height: 800, top: 0 } })}
      />,
    );
    expect(content()?.className).toContain("safe-area-inset-bottom");
  });

  it("Given the screen has focus and scrolled content, When the viewport changes, Then neither content, focus nor scroll position is lost", () => {
    Object.defineProperty(window, "innerHeight", {
      configurable: true,
      value: 800,
    });
    const LONG: ToolWindowDefinition = {
      id: "long",
      label: "Long",
      icon: Monitor,
      content: (
        <div>
          <input aria-label="Command" />
          <div style={{ height: 2000 }}>long body</div>
        </div>
      ),
    };
    const view = renderWithLng(
      <ToolWindowScreen
        {...screenProps({ window: LONG, viewport: { height: 500, top: 120 } })}
      />,
    );
    const dialog = screen.getByRole("dialog", { name: "Long" });
    const content = dialog.querySelector(
      '[data-slot="tool-window-screen-content"]',
    ) as HTMLElement;
    const input = screen.getByRole("textbox", { name: "Command" });
    content.scrollTop = 120;
    input.focus();
    expect(input).toHaveFocus();

    view.rerender(
      <ToolWindowScreen
        {...screenProps({ window: LONG, viewport: { height: 420, top: 80 } })}
      />,
    );
    expect(screen.getByRole("dialog", { name: "Long" })).toBe(dialog);
    expect(
      dialog.querySelector('[data-slot="tool-window-screen-content"]'),
    ).toBe(content);
    expect(screen.getByRole("textbox", { name: "Command" })).toBe(input);
    expect(input).toHaveFocus();
    expect(content.scrollTop).toBe(120);
  });
});

describe("a window whose content is kept alive", () => {
  const APP: ToolWindowDefinition = {
    id: "app:vnc",
    label: "Remote desktop",
    icon: Monitor,
    keepAlive: { key: "app:vnc@mac", idleMs: 5 * 60 * 1000 },
    content: <button type="button">remote control</button>,
  };

  function Phone({
    open = true,
    sheet = false,
    late = false,
    onClose = () => {},
    viewport = null,
  }: {
    open?: boolean;
    sheet?: boolean;
    late?: boolean;
    onClose?: () => void;
    viewport?: { height: number; top: number } | null;
  }) {
    return (
      <KeepAliveProvider>
        <main>
          <button type="button">page action</button>
        </main>
        {late ? <aside data-testid="late">late</aside> : null}
        <div inert data-testid="already-inert" />
        {open ? (
          <ToolWindowScreen
            {...screenProps({ window: APP, onClose, viewport })}
          />
        ) : null}
        <ToolWindowSheet
          open={sheet}
          onOpenChange={() => {}}
          windows={[APP]}
          onSelect={() => {}}
        />
      </KeepAliveProvider>
    );
  }
  const reachable = (el: HTMLElement) =>
    el.closest("[inert], [aria-hidden='true']") === null;
  const text = (name: string) => screen.getByText(name);

  it("Given the screen is open, Then the page behind is out of reach but the content is not; closing restores the page", async () => {
    const view = renderWithLng(<Phone />);
    expect(reachable(text("remote control"))).toBe(true);
    expect(reachable(text("page action"))).toBe(false);
    // 打开之后页面才长出来的部分也一样。
    view.rerender(<Phone late />);
    await waitFor(() =>
      expect(reachable(screen.getByTestId("late"))).toBe(false),
    );
    view.rerender(<Phone late open={false} />);
    expect(reachable(text("page action"))).toBe(true);
    expect(reachable(screen.getByTestId("late"))).toBe(true);
    expect(screen.getByTestId("already-inert")).toHaveAttribute("inert");
  });

  it("Given a window without kept-alive content, Then the page behind is out of reach too", () => {
    renderWithLng(
      <>
        <button type="button">page action</button>
        <ToolWindowScreen {...screenProps()} />
      </>,
    );
    expect(reachable(text("page action"))).toBe(false);
    expect(reachable(text("changes body"))).toBe(true);
  });

  it("Given the screen closes and opens again, Then the content is the same instance", () => {
    const view = renderWithLng(<Phone />);
    const el = text("remote control");
    view.rerender(<Phone open={false} />);
    expect(reachable(el)).toBe(false);
    view.rerender(<Phone />);
    expect(text("remote control")).toBe(el);
    expect(reachable(el)).toBe(true);
  });

  it("Given the user presses and focuses the content, Then the screen stays; Escape from there closes it", async () => {
    const onClose = vi.fn();
    const user = userEvent.setup();
    renderWithLng(<Phone onClose={onClose} />);
    // Radix 过一拍才开始听外面的按下。
    await act(() => new Promise((resolve) => setTimeout(resolve, 10)));
    await user.click(text("remote control"));
    expect(text("remote control")).toHaveFocus();
    expect(onClose).not.toHaveBeenCalled();
    await user.keyboard("{Escape}");
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("Given the tool sheet is opened over the screen, Then it is above the content, takes over, and leaves the screen open", async () => {
    const onClose = vi.fn();
    const view = renderWithLng(<Phone onClose={onClose} />);
    view.rerender(<Phone sheet onClose={onClose} />);
    const sheet = await screen.findByRole("dialog", { name: "Tools" });
    const level = (el: Element | null | undefined) =>
      Number(/(?:^| )z-(\d+)(?: |$)/.exec(el?.className ?? "")?.[1]);
    const content = level(
      text("remote control").closest("[data-keep-alive-item]")?.parentElement,
    );
    expect(level(sheet)).toBeGreaterThan(content);
    expect(content).toBeGreaterThan(
      level(document.querySelector('[data-slot="tool-window-screen"]')),
    );
    expect(sheet.contains(document.activeElement)).toBe(true);
    expect(reachable(text("remote control"))).toBe(false);
    expect(onClose).not.toHaveBeenCalled();
  });

  it("Given kept-alive content and the keyboard up, When a viewport leaves less than the window height, Then the content drops the bottom safe area only while it is up", () => {
    Object.defineProperty(window, "innerHeight", {
      configurable: true,
      value: 800,
    });
    const view = renderWithLng(<Phone viewport={{ height: 500, top: 120 }} />);
    const content = screen
      .getByRole("dialog", { name: "Remote desktop" })
      .querySelector('[data-slot="tool-window-screen-content"]');
    expect(content?.className).not.toContain("safe-area-inset-bottom");

    view.rerender(<Phone viewport={{ height: 800, top: 0 }} />);
    expect(content?.className).toContain("safe-area-inset-bottom");
  });
});
