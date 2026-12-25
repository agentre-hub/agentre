import "@testing-library/jest-dom/vitest";

import { act, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import * as React from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { TerminalTransport } from "../terminal/transport";
import { useTerminalTransport } from "../terminal/transport-context";
import { TouchProvider } from "../ui/touch";

import type {
  SessionTerminalsPort,
  SessionTerminalsSnapshot,
  SessionTerminalTab,
} from "./ports";
import { SessionTerminalWindow } from "./session-terminal-window";

// Fake TerminalPanel: records mount/unmount lifecycle and exposes a button to
// simulate user typing into xterm (calling transport.write).
const panelEvents = vi.hoisted(() => ({
  mounts: [] as string[],
  unmounts: [] as string[],
}));

vi.mock("../terminal/terminal-panel", () => ({
  TerminalPanel: function FakeTerminalPanel(props: {
    terminalID: string;
    active?: boolean;
    onClose: () => void;
    onNewTerminal?: () => void;
    surface?: string;
  }) {
    const transport = useTerminalTransport();
    React.useEffect(() => {
      panelEvents.mounts.push(props.terminalID);
      return () => {
        panelEvents.unmounts.push(props.terminalID);
      };
    }, [props.terminalID]);
    return (
      <div
        data-testid={`terminal-panel-${props.terminalID}`}
        data-active={String(Boolean(props.active))}
        data-surface={props.surface}
      >
        <textarea
          aria-label={`terminal-input-${props.terminalID}`}
          onChange={(e) => {
            void transport.write(props.terminalID, e.target.value);
          }}
        />
        <button
          type="button"
          onClick={() => void transport.write(props.terminalID, "c")}
        >
          type-c-{props.terminalID}
        </button>
      </div>
    );
  },
}));

function makeTransport(): TerminalTransport {
  return {
    subscribe: vi.fn(() => () => {}),
    open: vi.fn().mockResolvedValue(undefined),
    close: vi.fn().mockResolvedValue(undefined),
    write: vi.fn().mockResolvedValue(undefined),
    resize: vi.fn().mockResolvedValue(undefined),
  };
}

function createFakePort(initial: Partial<SessionTerminalsSnapshot> = {}) {
  let snapshot: SessionTerminalsSnapshot = {
    tabs: [],
    activeId: null,
    unavailable: null,
    ...initial,
  };
  const listeners = new Set<() => void>();
  const transports = new Map<string, TerminalTransport>();

  const emit = () => {
    for (const l of listeners) l();
  };

  let nextSeq = snapshot.tabs.length + 1;

  const port: SessionTerminalsPort = {
    getSnapshot: () => snapshot,
    subscribe: (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    create: vi.fn((rootPath?: string) => {
      const id = `t-${nextSeq}`;
      const tab: SessionTerminalTab = {
        id,
        seq: nextSeq++,
        root: rootPath ?? "",
        rootPath: rootPath ?? "",
        exited: false,
      };
      transports.set(id, makeTransport());
      snapshot = {
        ...snapshot,
        tabs: [...snapshot.tabs, tab],
        activeId: id,
      };
      emit();
    }),
    close: vi.fn((id: string) => {
      const tabs = snapshot.tabs.filter((t) => t.id !== id);
      const activeId =
        snapshot.activeId === id ? (tabs[0]?.id ?? null) : snapshot.activeId;
      snapshot = { ...snapshot, tabs, activeId };
      emit();
    }),
    activate: vi.fn((id: string) => {
      snapshot = { ...snapshot, activeId: id };
      emit();
    }),
    getTransport: (id: string) => {
      let tr = transports.get(id);
      if (!tr) {
        tr = makeTransport();
        transports.set(id, tr);
      }
      return tr;
    },
    retry: vi.fn(),
  };

  return {
    port,
    transports,
    setSnapshot(next: Partial<SessionTerminalsSnapshot>) {
      snapshot = { ...snapshot, ...next };
      emit();
    },
  };
}

beforeEach(() => {
  panelEvents.mounts = [];
  panelEvents.unmounts = [];
  vi.clearAllMocks();
});

describe("SessionTerminalWindow", () => {
  it("Given no tabs, Then shows New terminal button and creates a tab on click", async () => {
    const { port } = createFakePort();
    render(<SessionTerminalWindow port={port} />);

    const btn = screen.getByRole("button", { name: "New terminal" });
    await userEvent.click(btn);

    expect(port.create).toHaveBeenCalledTimes(1);
    expect(
      await screen.findByRole("tab", { name: "Terminal 1" }),
    ).toHaveAttribute("aria-selected", "true");
    expect(await screen.findByTestId("terminal-panel-t-1")).toHaveAttribute(
      "data-active",
      "true",
    );
  });

  it("Given multiple tabs, When switching tabs, Then previous terminal stays mounted and closing unmounts it", async () => {
    const { port } = createFakePort({
      tabs: [
        { id: "t-1", seq: 1, exited: false },
        { id: "t-2", seq: 2, exited: false },
      ],
      activeId: "t-1",
    });
    render(<SessionTerminalWindow port={port} />);

    await screen.findByTestId("terminal-panel-t-1");
    await screen.findByTestId("terminal-panel-t-2");
    expect(panelEvents.unmounts).toEqual([]);

    await userEvent.click(screen.getByRole("tab", { name: "Terminal 2" }));
    expect(port.activate).toHaveBeenCalledWith("t-2");
    expect(screen.getByTestId("terminal-panel-t-1")).toHaveAttribute(
      "data-active",
      "false",
    );
    expect(screen.getByTestId("terminal-panel-t-2")).toHaveAttribute(
      "data-active",
      "true",
    );
    expect(panelEvents.unmounts).toEqual([]);

    await userEvent.click(
      screen.getByRole("button", { name: "Close Terminal 2" }),
    );
    expect(port.close).toHaveBeenCalledWith("t-2");
    expect(panelEvents.unmounts).toContain("t-2");
  });

  it("Given no work roots on port, Then no root selector is shown; with 2+ roots and onSelectRoot, root selector works", async () => {
    const { port } = createFakePort({
      tabs: [{ id: "t-1", seq: 1, rootPath: "/repo-wt", exited: false }],
      activeId: "t-1",
    });
    const { rerender } = render(<SessionTerminalWindow port={port} />);
    expect(screen.queryByRole("combobox")).toBeNull();
    expect(screen.getByRole("tab", { name: "Terminal 1" })).toBeInTheDocument();

    const onSelectRoot = vi.fn();
    const withRoots: SessionTerminalsPort = {
      ...port,
      roots: [
        { path: "/repo", name: "repo" },
        { path: "/repo-wt", name: "wt" },
      ],
      currentRootPath: "/repo",
      onSelectRoot,
    };
    rerender(<SessionTerminalWindow port={withRoots} />);
    expect(
      screen.getByRole("tab", { name: "Terminal 1 · wt" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("combobox")).toBeInTheDocument();
  });

  it("Given device offline, Then shows offline notice with Retry button", async () => {
    const { port } = createFakePort({
      unavailable: { reason: "offline" },
    });
    render(<SessionTerminalWindow port={port} />);

    expect(screen.getByText(/offline/i)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(port.retry).toHaveBeenCalledTimes(1);
  });

  it("Given desktop terminal switch is off, Then explains where to enable it on that computer", () => {
    const { port } = createFakePort({
      unavailable: { reason: "terminal_disabled", deviceName: "My Mac" },
    });
    render(<SessionTerminalWindow port={port} />);

    expect(screen.getByText(/My Mac/)).toBeInTheDocument();
    expect(
      screen.getByText(/Allow the console to use the terminal/i),
    ).toBeInTheDocument();
  });

  it("Given non-touch mode, Then mobile keybar is not rendered", async () => {
    const { port } = createFakePort({
      tabs: [{ id: "t-1", seq: 1, exited: false }],
      activeId: "t-1",
    });
    render(<SessionTerminalWindow port={port} />);
    await screen.findByTestId("terminal-panel-t-1");

    expect(screen.queryByRole("toolbar")).toBeNull();
  });

  it("Given touch mode, Then mobile keybar renders 44x44 accessible keys, sends sequences, supports sticky Ctrl, and keeps focus", async () => {
    const { port } = createFakePort({
      tabs: [{ id: "t-1", seq: 1, exited: false }],
      activeId: "t-1",
    });
    const transport = port.getTransport("t-1")!;

    render(
      <TouchProvider touch>
        <SessionTerminalWindow port={port} />
      </TouchProvider>,
    );
    await screen.findByTestId("terminal-panel-t-1");

    const toolbar = screen.getByRole("toolbar", { name: "Terminal keys" });
    const escBtn = within(toolbar).getByRole("button", { name: "Esc" });
    const tabBtn = within(toolbar).getByRole("button", { name: "Tab" });
    const ctrlBtn = within(toolbar).getByRole("button", { name: "Ctrl" });
    const upBtn = within(toolbar).getByRole("button", { name: "Arrow up" });
    const downBtn = within(toolbar).getByRole("button", { name: "Arrow down" });
    const leftBtn = within(toolbar).getByRole("button", { name: "Arrow left" });
    const rightBtn = within(toolbar).getByRole("button", {
      name: "Arrow right",
    });

    for (const btn of [
      escBtn,
      tabBtn,
      ctrlBtn,
      upBtn,
      downBtn,
      leftBtn,
      rightBtn,
    ]) {
      expect(btn.className).toContain("min-h-11");
      expect(btn.className).toContain("min-w-11");
    }

    // Focus stays on terminal input when tapping a keybar button (pointerdown/mousedown prevented).
    const textarea = screen.getByLabelText("terminal-input-t-1");
    act(() => textarea.focus());
    expect(document.activeElement).toBe(textarea);
    const md = new MouseEvent("mousedown", { bubbles: true, cancelable: true });
    escBtn.dispatchEvent(md);
    expect(md.defaultPrevented).toBe(true);
    fireEvent.click(escBtn);
    expect(document.activeElement).toBe(textarea);
    expect(transport.write).toHaveBeenLastCalledWith("t-1", "\x1b");

    fireEvent.click(tabBtn);
    expect(transport.write).toHaveBeenLastCalledWith("t-1", "\t");
    fireEvent.click(upBtn);
    expect(transport.write).toHaveBeenLastCalledWith("t-1", "\x1b[A");
    fireEvent.click(downBtn);
    expect(transport.write).toHaveBeenLastCalledWith("t-1", "\x1b[B");
    fireEvent.click(leftBtn);
    expect(transport.write).toHaveBeenLastCalledWith("t-1", "\x1b[D");
    fireEvent.click(rightBtn);
    expect(transport.write).toHaveBeenLastCalledWith("t-1", "\x1b[C");

    // Sticky Ctrl: press arms, press again cancels.
    expect(ctrlBtn).toHaveAttribute("aria-pressed", "false");
    fireEvent.click(ctrlBtn);
    expect(ctrlBtn).toHaveAttribute("aria-pressed", "true");
    fireEvent.click(ctrlBtn);
    expect(ctrlBtn).toHaveAttribute("aria-pressed", "false");

    // Arm Ctrl, then type 'c' in terminal → sends \x03 and disarms Ctrl.
    fireEvent.click(ctrlBtn);
    expect(ctrlBtn).toHaveAttribute("aria-pressed", "true");
    fireEvent.click(screen.getByRole("button", { name: "type-c-t-1" }));
    expect(transport.write).toHaveBeenLastCalledWith("t-1", "\x03");
    expect(ctrlBtn).toHaveAttribute("aria-pressed", "false");
  });
});
