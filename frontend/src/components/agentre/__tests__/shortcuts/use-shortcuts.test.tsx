import React from "react";
import { act, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { SIDEBAR_AXIS_KEY } from "@/lib/sidebar-axis-state";
import { useSettingsDialogStore } from "@/stores/settings-dialog-store";
import { useSidebarAxisStore } from "@/stores/sidebar-axis-store";

import type { DesktopPlatform } from "../../chrome";

import {
  PALETTE_COMMANDS_ID,
  SESSION_LOCATE_ID,
  SESSION_NEXT_PENDING_ID,
  TAB_REOPEN_ID,
} from "../../shortcuts/registry";
import {
  ShortcutsProvider,
  useShortcutsContext,
} from "../../shortcuts/shortcuts-provider";
import { STORAGE_KEY } from "../../shortcuts/storage";
import type { AttentionEntry } from "../../shortcuts/types";
import { useShortcutLabel } from "../../shortcuts/use-shortcut-label";

function LocationProbe() {
  const loc = useLocation();
  return <span data-testid="loc">{loc.pathname}</span>;
}

function ChatScopeBinder(props: {
  entries: AttentionEntry[];
  onSelect: (a: number, s: number) => void;
}) {
  const { setSessionScope } = useShortcutsContext();
  React.useEffect(() => {
    setSessionScope({ entries: props.entries, onSelect: props.onSelect });
    return () => setSessionScope(null);
  }, [props.entries, props.onSelect, setSessionScope]);
  return null;
}

function PaletteScopeBinder(props: {
  toggle: () => void;
  openWith?: (q: string) => void;
  enabled: boolean;
}) {
  const { setPaletteScope } = useShortcutsContext();
  React.useEffect(() => {
    if (!props.enabled) return;
    const openWith = props.openWith ?? (() => {});
    setPaletteScope({ toggle: props.toggle, openWith });
    return () => setPaletteScope(null);
  }, [props.toggle, props.openWith, props.enabled, setPaletteScope]);
  return null;
}

function renderHarness(opts: {
  platform?: DesktopPlatform;
  chatEntries?: AttentionEntry[];
  onSelect?: (a: number, s: number) => void;
  initialPath?: string;
  paletteToggle?: () => void;
  paletteOpenWith?: (q: string) => void;
  paletteScopeMounted?: boolean;
}) {
  const onSelect = opts.onSelect ?? vi.fn();
  const paletteToggle = opts.paletteToggle ?? vi.fn();
  const paletteOpenWith = opts.paletteOpenWith ?? vi.fn();
  return {
    onSelect,
    paletteToggle,
    paletteOpenWith,
    ...render(
      <MemoryRouter initialEntries={[opts.initialPath ?? "/chat"]}>
        <Routes>
          <Route
            path="*"
            element={
              <ShortcutsProvider platform={opts.platform ?? "darwin"}>
                <LocationProbe />
                {opts.chatEntries ? (
                  <ChatScopeBinder
                    entries={opts.chatEntries}
                    onSelect={onSelect}
                  />
                ) : null}
                {opts.paletteScopeMounted ? (
                  <PaletteScopeBinder
                    toggle={paletteToggle}
                    openWith={paletteOpenWith}
                    enabled={opts.paletteScopeMounted}
                  />
                ) : null}
                <input data-testid="input" />
              </ShortcutsProvider>
            }
          />
        </Routes>
      </MemoryRouter>,
    ),
  };
}

function press(key: string, init: KeyboardEventInit = {}) {
  const event = new KeyboardEvent("keydown", {
    key,
    cancelable: true,
    ...init,
  });
  act(() => {
    window.dispatchEvent(event);
  });
  return event;
}
function release(key: string, init: KeyboardEventInit = {}) {
  act(() => {
    window.dispatchEvent(new KeyboardEvent("keyup", { key, ...init }));
  });
}

beforeEach(() => {
  localStorage.clear();
});

afterEach(() => {
  localStorage.clear();
});

describe("ShortcutsProvider chord dispatch — darwin", () => {
  it("dispatches ⌘E to chat", () => {
    renderHarness({ platform: "darwin", initialPath: "/settings" });
    press("e", { metaKey: true });
    expect(screen.getByTestId("loc").textContent).toBe("/chat");
    release("Meta");
  });

  it("Given the index is grouped by time, When ⌘D is pressed, Then it lands on the index and switches to the project axis", () => {
    // 合并之后「项目」不再是一个页面，而是索引的一个分组维度。⌘D 跟着改口径：
    // 落到索引并切到项目轴（并持久化，跟点 AxisPicker 一样）。
    useSidebarAxisStore.getState().setAxis("time");
    renderHarness({ platform: "darwin", initialPath: "/settings" });

    press("d", { metaKey: true });

    expect(screen.getByTestId("loc").textContent).toBe("/chat");
    expect(useSidebarAxisStore.getState().axis).toBe("project");
    expect(localStorage.getItem(SIDEBAR_AXIS_KEY)).toBe("project");
    release("Meta");
  });

  it("dispatches ⌘B to issues", () => {
    renderHarness({ platform: "darwin", initialPath: "/chat" });
    press("b", { metaKey: true });
    expect(screen.getByTestId("loc").textContent).toBe("/issues");
    release("Meta");
  });

  it("dispatches ⌘Y to automations", () => {
    renderHarness({ platform: "darwin", initialPath: "/chat" });
    press("y", { metaKey: true });
    expect(screen.getByTestId("loc").textContent).toBe("/automations");
    release("Meta");
  });

  it("dispatches ⌘U to the memory page", () => {
    renderHarness({ platform: "darwin", initialPath: "/chat" });
    press("u", { metaKey: true });
    expect(screen.getByTestId("loc").textContent).toBe("/memory");
    release("Meta");
  });

  it("ignores chords belonging to the chat scope when no scope is mounted", () => {
    renderHarness({ platform: "darwin", initialPath: "/settings" });
    press("1", { metaKey: true });
    // No scope → not consumed, no navigation side-effect; remain on /settings.
    expect(screen.getByTestId("loc").textContent).toBe("/settings");
    release("Meta");
  });

  // NOTE: ⌘1..9 now dispatches to TabsScope (chat.tab.N) which takes priority
  // over the historical SessionScope (chat.session.N). When no TabsScope is mounted,
  // the chord is consumed (no-op) without falling back to SessionScope.
  it("⌘1 is consumed (no-op) when TabsScope is not mounted — chat.tab.1 takes priority over chat.session.1", () => {
    const onSelect = vi.fn();
    renderHarness({
      platform: "darwin",
      initialPath: "/chat",
      chatEntries: [
        { agentId: 7, sessionId: 42 },
        { agentId: 7, sessionId: 43 },
      ],
      onSelect,
    });
    press("1", { metaKey: true });
    // No TabsScope mounted → chord is consumed but session scope is NOT called.
    expect(onSelect).not.toHaveBeenCalled();
    release("Meta");
  });
});

describe("ShortcutsProvider settings dialog dispatch", () => {
  beforeEach(() => {
    useSettingsDialogStore.setState({ open: false, page: "appearance" });
  });

  it("Given settings is closed, When ⌘, is pressed, Then the settings dialog opens over the current page without navigating", () => {
    renderHarness({ platform: "darwin", initialPath: "/issues" });

    press(",", { metaKey: true });

    expect(useSettingsDialogStore.getState().open).toBe(true);
    expect(screen.getByTestId("loc").textContent).toBe("/issues");
    release("Meta");
  });

  it("Given settings is open, When ⌘, is pressed again, Then it closes", () => {
    useSettingsDialogStore.setState({ open: true, page: "files" });
    renderHarness({ platform: "darwin", initialPath: "/chat" });

    press(",", { metaKey: true });

    expect(useSettingsDialogStore.getState().open).toBe(false);
    expect(screen.getByTestId("loc").textContent).toBe("/chat");
    release("Meta");
  });

  it("Ctrl+, toggles settings on linux", () => {
    renderHarness({ platform: "linux", initialPath: "/chat" });

    press(",", { ctrlKey: true });

    expect(useSettingsDialogStore.getState().open).toBe(true);
    release("Control");
  });
});

describe("ShortcutsProvider palette dispatch", () => {
  it("⌘P calls paletteScope.toggle when scope is mounted", () => {
    const toggle = vi.fn();
    renderHarness({
      platform: "darwin",
      paletteToggle: toggle,
      paletteScopeMounted: true,
    });
    press("p", { metaKey: true });
    expect(toggle).toHaveBeenCalledTimes(1);
    release("Meta");
  });

  it("ignores Ctrl+P on darwin", () => {
    const toggle = vi.fn();
    renderHarness({
      platform: "darwin",
      paletteToggle: toggle,
      paletteScopeMounted: true,
    });
    press("p", { ctrlKey: true });
    expect(toggle).not.toHaveBeenCalled();
    release("Control");
  });

  it("⌘P is a no-op when no palette scope is mounted", () => {
    const toggle = vi.fn();
    renderHarness({
      platform: "darwin",
      paletteToggle: toggle,
      paletteScopeMounted: false,
    });
    press("p", { metaKey: true });
    expect(toggle).not.toHaveBeenCalled();
    release("Meta");
  });

  it("ignores chords while IME composition is active", () => {
    const toggle = vi.fn();
    renderHarness({
      platform: "darwin",
      initialPath: "/chat",
      paletteToggle: toggle,
      paletteScopeMounted: true,
    });
    // 模拟 IME 合成中按下 ⌘P:isComposing=true 时 handleKeyDown 应立刻 return
    act(() => {
      window.dispatchEvent(
        new KeyboardEvent("keydown", {
          key: "p",
          metaKey: true,
          isComposing: true,
        }),
      );
    });
    expect(toggle).not.toHaveBeenCalled();
  });
});

describe("ShortcutsProvider cmd.new-chat dispatch", () => {
  it("⌘N calls paletteScope.openWith with the seed query", () => {
    const openWith = vi.fn();
    renderHarness({
      platform: "darwin",
      paletteOpenWith: openWith,
      paletteScopeMounted: true,
    });
    press("n", { metaKey: true });
    expect(openWith).toHaveBeenCalledTimes(1);
    expect(openWith).toHaveBeenCalledWith("> ");
    release("Meta");
  });

  it("⌘N is a no-op when palette scope is not mounted", () => {
    const openWith = vi.fn();
    renderHarness({
      platform: "darwin",
      paletteOpenWith: openWith,
      paletteScopeMounted: false,
    });
    press("n", { metaKey: true });
    expect(openWith).not.toHaveBeenCalled();
    release("Meta");
  });

  it("Ctrl+N on linux dispatches the same way", () => {
    const openWith = vi.fn();
    renderHarness({
      platform: "linux",
      paletteOpenWith: openWith,
      paletteScopeMounted: true,
    });
    press("n", { ctrlKey: true });
    expect(openWith).toHaveBeenCalledWith("> ");
    release("Control");
  });
});

describe("ShortcutsProvider chord dispatch — linux uses Ctrl", () => {
  it("ignores Meta-modified chords on linux", () => {
    renderHarness({ platform: "linux", initialPath: "/chat" });

    press("e", { metaKey: true });
    expect(screen.getByTestId("loc").textContent).toBe("/chat");
    release("Meta");
  });

  it("dispatches Ctrl+D to the project axis on linux", () => {
    useSidebarAxisStore.getState().setAxis("agent");
    renderHarness({ platform: "linux", initialPath: "/settings" });

    press("d", { ctrlKey: true });

    expect(screen.getByTestId("loc").textContent).toBe("/chat");
    expect(useSidebarAxisStore.getState().axis).toBe("project");
    release("Control");
  });
});

describe("ShortcutsProvider registerAction and new global shortcuts", () => {
  function ActionRegistrar({
    id,
    handler,
  }: {
    id: string;
    handler: () => void;
  }) {
    const { registerAction } = useShortcutsContext();
    React.useEffect(
      () => registerAction(id, handler),
      [id, handler, registerAction],
    );
    return null;
  }

  function renderWithChildren(
    children: React.ReactNode,
    platform: DesktopPlatform = "darwin",
    initialPath = "/settings",
  ) {
    return render(
      <MemoryRouter initialEntries={[initialPath]}>
        <Routes>
          <Route
            path="*"
            element={
              <ShortcutsProvider platform={platform}>
                <LocationProbe />
                {children}
              </ShortcutsProvider>
            }
          />
        </Routes>
      </MemoryRouter>,
    );
  }

  it.each([
    [PALETTE_COMMANDS_ID, "k", { metaKey: true }, { ctrlKey: true }],
    [
      SESSION_LOCATE_ID,
      "E",
      { metaKey: true, shiftKey: true },
      { ctrlKey: true, shiftKey: true },
    ],
    [
      SESSION_NEXT_PENDING_ID,
      "A",
      { metaKey: true, shiftKey: true },
      { ctrlKey: true, shiftKey: true },
    ],
    [
      TAB_REOPEN_ID,
      "T",
      { metaKey: true, shiftKey: true },
      { ctrlKey: true, shiftKey: true },
    ],
  ] as const)(
    "Given a registered handler for %s, When its chord is pressed on macOS or Windows, Then the handler runs and preventDefault is called",
    (id, key, macMods, winMods) => {
      const macHandler = vi.fn();
      const macRender = renderWithChildren(
        <ActionRegistrar id={id} handler={macHandler} />,
        "darwin",
      );
      const macEvent = press(key, macMods);
      expect(macHandler).toHaveBeenCalledTimes(1);
      expect(macEvent.defaultPrevented).toBe(true);
      macRender.unmount();

      const winHandler = vi.fn();
      renderWithChildren(
        <ActionRegistrar id={id} handler={winHandler} />,
        "windows",
      );
      const winEvent = press(key, winMods);
      expect(winHandler).toHaveBeenCalledTimes(1);
      expect(winEvent.defaultPrevented).toBe(true);
    },
  );

  it.each([
    [PALETTE_COMMANDS_ID, "k", { metaKey: true }],
    [SESSION_LOCATE_ID, "E", { metaKey: true, shiftKey: true }],
    [SESSION_NEXT_PENDING_ID, "A", { metaKey: true, shiftKey: true }],
    [TAB_REOPEN_ID, "T", { metaKey: true, shiftKey: true }],
  ] as const)(
    "Given no handler is registered for %s, When its chord is pressed, Then nothing runs and preventDefault is NOT called",
    (_id, key, mods) => {
      renderWithChildren(null, "darwin");
      const event = press(key, mods);
      expect(event.defaultPrevented).toBe(false);
    },
  );

  function ActionProbe({
    onReady,
    onRender,
  }: {
    onReady: (
      register: (id: string, handler: () => void) => () => void,
      setBinding: (
        actionId: string,
        chord: { mod: "primary"; key: string },
      ) => void,
    ) => void;
    onRender?: () => void;
  }) {
    const { registerAction, setBinding } = useShortcutsContext();
    React.useEffect(() => {
      onReady(registerAction, setBinding);
    }, [onReady, registerAction, setBinding]);
    React.useEffect(() => {
      onRender?.();
    });
    return null;
  }

  it("Given two registrations for the same id, Then the later one wins and unregistering the older one does not remove the newer one", () => {
    let ctxRegister:
      | ((id: string, handler: () => void) => () => void)
      | undefined;

    renderWithChildren(
      <ActionProbe
        onReady={(register) => {
          ctxRegister = register;
        }}
      />,
      "darwin",
    );
    const first = vi.fn();
    const second = vi.fn();

    const unregisterFirst = ctxRegister!(PALETTE_COMMANDS_ID, first);
    const unregisterSecond = ctxRegister!(PALETTE_COMMANDS_ID, second);

    press("k", { metaKey: true });
    expect(first).not.toHaveBeenCalled();
    expect(second).toHaveBeenCalledTimes(1);

    // 卸载早前的注册不得影响后注册的处理器。
    unregisterFirst();
    press("k", { metaKey: true });
    expect(second).toHaveBeenCalledTimes(2);

    // 卸载当前生效的处理器后，按键不再被消费。
    unregisterSecond();
    const afterUnregister = press("k", { metaKey: true });
    expect(second).toHaveBeenCalledTimes(2);
    expect(afterUnregister.defaultPrevented).toBe(false);
  });

  it("Given the same handler reference is registered twice, When the older registration is unregistered, Then the newer registration stays active", () => {
    let ctxRegister:
      | ((id: string, handler: () => void) => () => void)
      | undefined;

    renderWithChildren(
      <ActionProbe
        onReady={(register) => {
          ctxRegister = register;
        }}
      />,
      "darwin",
    );
    const shared = vi.fn();

    const unregisterFirst = ctxRegister!(TAB_REOPEN_ID, shared);
    const unregisterSecond = ctxRegister!(TAB_REOPEN_ID, shared);

    unregisterFirst();
    press("T", { metaKey: true, shiftKey: true });
    expect(shared).toHaveBeenCalledTimes(1);

    unregisterSecond();
    const after = press("T", { metaKey: true, shiftKey: true });
    expect(shared).toHaveBeenCalledTimes(1);
    expect(after.defaultPrevented).toBe(false);
  });

  it("Given a context consumer is mounted, When registerAction and unregister are called, Then the consumer does not re-render", () => {
    const onRender = vi.fn();
    let ctxRegister:
      | ((id: string, handler: () => void) => () => void)
      | undefined;

    renderWithChildren(
      <ActionProbe
        onReady={(register) => {
          ctxRegister = register;
        }}
        onRender={onRender}
      />,
      "darwin",
    );
    expect(onRender).toHaveBeenCalledTimes(1);

    let unregister!: () => void;
    act(() => {
      unregister = ctxRegister!(PALETTE_COMMANDS_ID, () => {});
    });
    expect(onRender).toHaveBeenCalledTimes(1);

    act(() => {
      unregister();
    });
    expect(onRender).toHaveBeenCalledTimes(1);
  });

  it("Given a new shortcut is rebound via setBinding, Then the new chord invokes its registered handler and the old default does not", () => {
    let ctxSetBinding:
      | ((actionId: string, chord: { mod: "primary"; key: string }) => void)
      | undefined;
    const handler = vi.fn();

    renderWithChildren(
      <>
        <ActionProbe
          onReady={(_register, setBinding) => {
            ctxSetBinding = setBinding;
          }}
        />
        <ActionRegistrar id={PALETTE_COMMANDS_ID} handler={handler} />
      </>,
      "darwin",
    );

    act(() => {
      ctxSetBinding!(PALETTE_COMMANDS_ID, { mod: "primary", key: "L" });
    });

    const oldEvent = press("k", { metaKey: true });
    expect(handler).not.toHaveBeenCalled();
    expect(oldEvent.defaultPrevented).toBe(false);

    const newEvent = press("l", { metaKey: true });
    expect(handler).toHaveBeenCalledTimes(1);
    expect(newEvent.defaultPrevented).toBe(true);
  });

  it("Given IME composition is active, When ⌘K is pressed, Then palette.commands handler does not run and preventDefault is not called", () => {
    const handler = vi.fn();
    renderWithChildren(
      <ActionRegistrar id={PALETTE_COMMANDS_ID} handler={handler} />,
      "darwin",
    );

    const event = press("k", { metaKey: true, isComposing: true });
    expect(handler).not.toHaveBeenCalled();
    expect(event.defaultPrevented).toBe(false);

    // WebKit 选词上屏瞬间可能只带 keyCode=229 而不带 isComposing。
    const webkitEvent = press("k", { metaKey: true, keyCode: 229 });
    expect(handler).not.toHaveBeenCalled();
    expect(webkitEvent.defaultPrevented).toBe(false);
  });

  it("Given a user override bound nav.chat to ⌘K, When ⌘K is pressed, Then nav.chat runs, palette.commands stays unbound and its shortcut label is empty", () => {
    localStorage.setItem(
      STORAGE_KEY,
      JSON.stringify({
        version: 1,
        bindings: { "nav.chat": { mod: "primary", key: "K" } },
      }),
    );

    const commandsHandler = vi.fn();
    function LabelProbe() {
      return (
        <span data-testid="commands-label">
          {useShortcutLabel(PALETTE_COMMANDS_ID)}
        </span>
      );
    }

    renderWithChildren(
      <>
        <ActionRegistrar id={PALETTE_COMMANDS_ID} handler={commandsHandler} />
        <LabelProbe />
      </>,
      "darwin",
      "/settings",
    );

    expect(screen.getByTestId("commands-label").textContent).toBe("");

    press("k", { metaKey: true });
    expect(screen.getByTestId("loc").textContent).toBe("/chat");
    expect(commandsHandler).not.toHaveBeenCalled();
  });
});
