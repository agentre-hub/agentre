import * as React from "react";

import {
  SessionTerminalWindow,
  type SessionTerminalRootOption,
  type SessionTerminalsPort,
  type SessionTerminalsSnapshot,
  type SessionTerminalTab,
} from "@agentre-hub/agentre-ui";
import { useSessionRoot } from "@/stores/session-root-store";
import { useSessionTerminalsStore } from "@/stores/session-terminals-store";

import { terminalContainer } from "./session-terminals-host";
import { useToolWindowFrameKeys } from "./tool-window-frame";

type Props = {
  sessionId: number;
};

const EMPTY_SNAPSHOT: SessionTerminalsSnapshot = {
  tabs: [],
  activeId: null,
};

function createDesktopSessionTerminalsPort(
  sessionId: number,
  roots: readonly SessionTerminalRootOption[],
): SessionTerminalsPort {
  let cachedEntry = useSessionTerminalsStore.getState().bySession[sessionId];
  let cachedSnapshot: SessionTerminalsSnapshot = cachedEntry
    ? { tabs: cachedEntry.tabs, activeId: cachedEntry.activeId }
    : EMPTY_SNAPSHOT;

  return {
    getSnapshot() {
      const entry = useSessionTerminalsStore.getState().bySession[sessionId];
      if (entry === cachedEntry) return cachedSnapshot;
      cachedEntry = entry;
      cachedSnapshot = entry
        ? { tabs: entry.tabs, activeId: entry.activeId }
        : EMPTY_SNAPSHOT;
      return cachedSnapshot;
    },
    subscribe(listener) {
      return useSessionTerminalsStore.subscribe(listener);
    },
    create() {
      useSessionTerminalsStore.getState().openInCurrentRoot(sessionId);
    },
    close(id) {
      useSessionTerminalsStore.getState().close(sessionId, id);
    },
    activate(id) {
      useSessionTerminalsStore.getState().setActive(sessionId, id);
    },
    getTransport() {
      return null;
    },
    setViewing(viewing) {
      useSessionTerminalsStore.getState().setViewing(sessionId, viewing);
    },
    roots,
  };
}

/**
 * Desktop adapter for the shared SessionTerminalWindow.
 *
 * Terminal panels stay mounted in SessionTerminalsHost (outside chat tabs) so
 * hiding the window or switching sessions never kills a PTY; here we only
 * attach the active tab's portal container via `renderTerminal`.
 */
export function TerminalToolWindow({ sessionId }: Props) {
  const { roots } = useSessionRoot(sessionId);

  const port = React.useMemo(
    () => createDesktopSessionTerminalsPort(sessionId, roots),
    [sessionId, roots],
  );

  const renderTerminal = React.useCallback(
    (tab: SessionTerminalTab) => (
      <TerminalSlot
        key={`${sessionId}:${tab.id}`}
        sessionId={sessionId}
        terminalId={tab.id}
      />
    ),
    [sessionId],
  );

  return <SessionTerminalWindow port={port} renderTerminal={renderTerminal} />;
}

/** 把当前标签的终端容器挂进窗口；卸载时只摘下来，面板与进程留在 Host 里。 */
function TerminalSlot({
  sessionId,
  terminalId,
}: {
  sessionId: number;
  terminalId: string;
}) {
  const ref = React.useRef<HTMLDivElement>(null);
  React.useLayoutEffect(() => {
    const slot = ref.current;
    if (!slot) return;
    const el = terminalContainer(sessionId, terminalId);
    slot.appendChild(el);
    return () => {
      if (el.parentNode === slot) slot.removeChild(el);
    };
  }, [sessionId, terminalId]);
  // 面板属于常驻宿主那棵 React 树，它的按键不经 React 冒到工具窗外壳：在这里用原生
  // 监听交给外壳（⇧Esc 隐藏、⇧⌘' 最大化）。
  const frameKeys = useToolWindowFrameKeys();
  React.useEffect(() => {
    const slot = ref.current;
    if (!slot || !frameKeys) return;
    slot.addEventListener("keydown", frameKeys);
    return () => slot.removeEventListener("keydown", frameKeys);
  }, [frameKeys]);
  return <div ref={ref} className="flex min-h-0 min-w-0 flex-1" />;
}
