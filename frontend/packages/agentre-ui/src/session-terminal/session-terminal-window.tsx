import * as React from "react";
import { Plus, RotateCw, X } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { pathBasename } from "../lib/work-root-path";
import type { TerminalSurface } from "../terminal/terminal-theme";
import { TerminalTransportProvider } from "../terminal/transport-context";
import {
  ToolWindowTitleBarSlot,
  useToolWindowFrameKeys,
} from "../tool-window/tool-window-frame";
import { Button } from "../ui/button";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../ui/select";
import { useTouch } from "../ui/touch";

import { TerminalMobileKeybar, wrapTransportWithCtrl } from "./mobile-keybar";
import type {
  SessionTerminalRootOption,
  SessionTerminalsPort,
  SessionTerminalTab,
  SessionTerminalUnavailable,
} from "./ports";

const LazyTerminalPanel = React.lazy(() =>
  import("../terminal/terminal-panel").then((m) => ({
    default: m.TerminalPanel,
  })),
);

export interface SessionTerminalWindowProps {
  port: SessionTerminalsPort;
  /**
   * Optional custom terminal body renderer (used by desktop to mount its
   * persistent portal container from SessionTerminalsHost). When omitted,
   * the window renders built-in TerminalPanels via `port.getTransport(id)`,
   * keeping all open tabs mounted so switching tabs never ends a PTY.
   */
  renderTerminal?: (
    tab: SessionTerminalTab,
    active: boolean,
  ) => React.ReactNode;
  /** Forward host shortcuts past xterm when using the built-in TerminalPanel. */
  passThroughKey?: (ev: KeyboardEvent) => boolean;
  /** Terminal surface token; defaults to "sheet". */
  surface?: TerminalSurface;
  /** Explicit touch-mode override (inherits TouchProvider by default). */
  touch?: boolean;
}

function useTerminalLabel(roots?: readonly SessionTerminalRootOption[]) {
  const { t } = useUiTranslation();
  return React.useCallback(
    (tab: SessionTerminalTab): string => {
      const title = tab.command
        ? t("sessionTerminal.tabTitleWithCommand", { command: tab.command })
        : t("sessionTerminal.tabTitle", { n: tab.seq });
      if (!roots || roots.length < 2 || !tab.rootPath) return title;
      const name =
        roots.find((r) => r.path === tab.rootPath)?.name ??
        pathBasename(tab.rootPath);
      return t("sessionTerminal.withRoot", { title, root: name });
    },
    [roots, t],
  );
}

/**
 * Shared session terminal tool window (desktop + web console + mobile).
 *
 * Host supplies a SessionTerminalsPort. Terminal lifetime follows the tab:
 * closing a tab ends the PTY, switching tabs keeps it alive, and docking /
 * floating / maximizing does not reload.
 */
export function SessionTerminalWindow({
  port,
  renderTerminal,
  passThroughKey,
  surface = "sheet",
  touch: touchOverride,
}: SessionTerminalWindowProps) {
  const { t } = useUiTranslation();
  const touch = useTouch(touchOverride);
  const snapshot = React.useSyncExternalStore(
    port.subscribe,
    port.getSnapshot,
    port.getSnapshot,
  );
  const labelOf = useTerminalLabel(port.roots);

  React.useLayoutEffect(() => {
    port.setViewing?.(true);
    return () => port.setViewing?.(false);
  }, [port]);

  const [ctrlArmed, setCtrlArmed] = React.useState(false);
  const ctrlArmedRef = React.useRef(false);
  React.useLayoutEffect(() => {
    ctrlArmedRef.current = ctrlArmed;
  }, [ctrlArmed]);

  const disarmCtrl = React.useCallback(() => {
    ctrlArmedRef.current = false;
    setCtrlArmed(false);
  }, []);

  const toggleCtrl = React.useCallback(() => {
    setCtrlArmed((prev) => {
      const next = !prev;
      ctrlArmedRef.current = next;
      return next;
    });
  }, []);

  const { tabs, activeId, unavailable } = snapshot;

  // Reset sticky Ctrl when switching tabs or when no tab is active.
  React.useEffect(() => {
    disarmCtrl();
  }, [activeId, disarmCtrl]);

  const handleSendMobileSeq = React.useCallback(
    (seq: string) => {
      if (!activeId) return;
      const transport = port.getTransport(activeId);
      if (!transport) return;
      if (ctrlArmedRef.current) {
        disarmCtrl();
      }
      void transport.write(activeId, seq);
    },
    [activeId, port, disarmCtrl],
  );

  const newTerminal = () => {
    void port.create(port.currentRootPath);
  };

  const showRootPicker =
    Boolean(port.onSelectRoot) && Boolean(port.roots && port.roots.length >= 2);

  if (unavailable) {
    return <UnavailableNotice unavailable={unavailable} onRetry={port.retry} />;
  }

  if (tabs.length === 0) {
    return (
      <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-2 px-4">
        {showRootPicker && port.roots && port.onSelectRoot ? (
          <RootSelect
            roots={port.roots}
            value={port.currentRootPath ?? port.roots[0]?.path ?? ""}
            onChange={port.onSelectRoot}
          />
        ) : null}
        <Button type="button" variant="outline" size="sm" onClick={newTerminal}>
          <Plus aria-hidden="true" />
          {t("sessionTerminal.new")}
        </Button>
      </div>
    );
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <ToolWindowTitleBarSlot>
        <div
          role="tablist"
          aria-label={t("sessionTerminal.label")}
          className="flex h-7 min-w-0 flex-1 items-center gap-0.5 overflow-x-auto px-1"
        >
          {tabs.map((tab) => {
            const label = labelOf(tab);
            const selected = tab.id === activeId;
            return (
              <div
                key={tab.id}
                className={cn(
                  "group/terminal-tab flex h-6 shrink-0 items-center rounded-md text-xs",
                  selected
                    ? "bg-button-fill text-foreground"
                    : "text-muted-foreground hover:bg-rail-accent",
                  tab.exited && "opacity-60",
                )}
              >
                <button
                  type="button"
                  role="tab"
                  aria-selected={selected}
                  onClick={() => port.activate(tab.id)}
                  className="max-w-48 truncate pr-1 pl-2 outline-none focus-visible:focus-outline-inset"
                >
                  {label}
                </button>
                <button
                  type="button"
                  aria-label={t("sessionTerminal.close", { name: label })}
                  onClick={() => void port.close(tab.id)}
                  className="mr-0.5 flex size-4 items-center justify-center rounded-sm hover:bg-accent"
                >
                  <X className="size-3" aria-hidden="true" />
                </button>
              </div>
            );
          })}
          {showRootPicker && port.roots && port.onSelectRoot ? (
            <RootSelect
              roots={port.roots}
              value={port.currentRootPath ?? port.roots[0]?.path ?? ""}
              onChange={port.onSelectRoot}
              compact
            />
          ) : null}
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={t("sessionTerminal.new")}
            onClick={newTerminal}
          >
            <Plus aria-hidden="true" />
          </Button>
        </div>
      </ToolWindowTitleBarSlot>

      <div className="flex min-h-0 min-w-0 flex-1 flex-col">
        {renderTerminal
          ? activeId === null
            ? null
            : (() => {
                const activeTab = tabs.find((tb) => tb.id === activeId);
                return activeTab ? renderTerminal(activeTab, true) : null;
              })()
          : tabs.map((tab) => (
              <BuiltInTerminalPane
                key={tab.id}
                tab={tab}
                active={tab.id === activeId}
                port={port}
                ctrlArmedRef={ctrlArmedRef}
                disarmCtrl={disarmCtrl}
                passThroughKey={passThroughKey}
                surface={surface}
              />
            ))}
      </div>

      {touch && activeId !== null ? (
        <TerminalMobileKeybar
          ctrlArmed={ctrlArmed}
          onToggleCtrl={toggleCtrl}
          onSendSequence={handleSendMobileSeq}
        />
      ) : null}
    </div>
  );
}

function BuiltInTerminalPane({
  tab,
  active,
  port,
  ctrlArmedRef,
  disarmCtrl,
  passThroughKey,
  surface,
}: {
  tab: SessionTerminalTab;
  active: boolean;
  port: SessionTerminalsPort;
  ctrlArmedRef: React.RefObject<boolean>;
  disarmCtrl: () => void;
  passThroughKey?: (ev: KeyboardEvent) => boolean;
  surface: TerminalSurface;
}) {
  const frameKeys = useToolWindowFrameKeys();
  const paneRef = React.useRef<HTMLDivElement>(null);

  React.useEffect(() => {
    const el = paneRef.current;
    if (!el || !frameKeys) return;
    el.addEventListener("keydown", frameKeys);
    return () => el.removeEventListener("keydown", frameKeys);
  }, [frameKeys]);

  const rawTransport = port.getTransport(tab.id);
  const transport = React.useMemo(
    () =>
      rawTransport
        ? wrapTransportWithCtrl(rawTransport, ctrlArmedRef, disarmCtrl)
        : null,
    [rawTransport, ctrlArmedRef, disarmCtrl],
  );

  const handleClose = React.useCallback(
    () => void port.close(tab.id),
    [port, tab.id],
  );
  const handleNewTerminal = React.useCallback(
    () => void port.create(port.currentRootPath),
    [port],
  );

  if (!transport) return null;

  return (
    <div
      ref={paneRef}
      className={cn(
        "flex min-h-0 min-w-0 flex-1 flex-col",
        !active && "hidden",
      )}
    >
      <TerminalTransportProvider transport={transport}>
        <React.Suspense fallback={null}>
          <LazyTerminalPanel
            terminalID={tab.id}
            projectId={0}
            deviceId=""
            active={active}
            attach={tab.attach}
            onClose={handleClose}
            onNewTerminal={handleNewTerminal}
            passThroughKey={passThroughKey}
            surface={surface}
          />
        </React.Suspense>
      </TerminalTransportProvider>
    </div>
  );
}

function UnavailableNotice({
  unavailable,
  onRetry,
}: {
  unavailable: SessionTerminalUnavailable;
  onRetry?: () => void | Promise<void>;
}) {
  const { t } = useUiTranslation();

  let message: string;
  if (unavailable.reason === "offline") {
    message = t("sessionTerminal.unavailable.offline");
  } else if (unavailable.reason === "terminal_disabled") {
    message = unavailable.deviceName
      ? t("sessionTerminal.unavailable.terminalDisabledDevice", {
          device: unavailable.deviceName,
        })
      : t("sessionTerminal.unavailable.terminalDisabled");
  } else {
    message = t("sessionTerminal.unavailable.error");
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-3 px-4 py-6 text-center text-xs text-muted-foreground">
      <p role="status">{message}</p>
      {onRetry && unavailable.reason !== "terminal_disabled" ? (
        <Button
          type="button"
          size="sm"
          variant="outline"
          onClick={() => void onRetry()}
        >
          <RotateCw aria-hidden="true" />
          {t("sessionTerminal.retry")}
        </Button>
      ) : null}
    </div>
  );
}

function RootSelect({
  roots,
  value,
  onChange,
  compact = false,
}: {
  roots: readonly SessionTerminalRootOption[];
  value: string;
  onChange: (path: string) => void;
  compact?: boolean;
}) {
  const { t } = useUiTranslation();
  return (
    <Select value={value} onValueChange={onChange}>
      <SelectTrigger
        aria-label={t("sessionTerminal.rootSelect")}
        className={cn(
          "text-xs",
          compact ? "h-6 w-auto max-w-36 px-2" : "h-7 w-48",
        )}
      >
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {roots.map((r) => (
          <SelectItem key={r.path} value={r.path}>
            {r.name}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}
