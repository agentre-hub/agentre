import type { TerminalTransport } from "../terminal/transport";

export type SessionTerminalUnavailableReason =
  | "offline"
  | "terminal_disabled"
  | "error";

export interface SessionTerminalUnavailable {
  reason: SessionTerminalUnavailableReason;
  /** Optional execution device name for display in guidance copy. */
  deviceName?: string;
}

export interface SessionTerminalTab {
  /** Terminal identifier (PTY terminalId). */
  id: string;
  /** Starting work root canonical identifier ("" = primary root). */
  root?: string;
  /** Starting work root absolute path, used for multi-root tab labels. */
  rootPath?: string;
  /** 1-based monotonic sequence within the session ("Terminal N"). */
  seq: number;
  /** Attached to an already-running command PTY; does not open/close PTY. */
  attach?: boolean;
  /** Command name when attached. */
  command?: string;
  /** Process exited; tab stays open so the user can read remaining output. */
  exited: boolean;
}

export interface SessionTerminalRootOption {
  path: string;
  name: string;
}

export interface SessionTerminalsSnapshot {
  tabs: readonly SessionTerminalTab[];
  activeId: string | null;
  /** Set when the terminal cannot be used right now (offline, disabled, error). */
  unavailable?: SessionTerminalUnavailable | null;
}

export interface SessionTerminalsPort {
  /** Current state snapshot (tabs, activeId, unavailable). */
  getSnapshot(): SessionTerminalsSnapshot;
  /** Subscribe to snapshot changes (compatible with useSyncExternalStore). */
  subscribe(listener: () => void): () => void;
  /** Open and activate a new terminal tab. */
  create(rootPath?: string): void | Promise<void>;
  /** Close a terminal tab. */
  close(id: string): void | Promise<void>;
  /** Activate an existing terminal tab. */
  activate(id: string): void;
  /** Return the TerminalTransport for a tab id (used by built-in panel and mobile keybar). */
  getTransport(id: string): TerminalTransport | null;
  /** Optional: inform the host whether the terminal window is currently mounted on screen. */
  setViewing?(viewing: boolean): void;
  /** Optional: retry when unavailable (e.g. device offline). */
  retry?(): void | Promise<void>;
  /** Optional: work roots available for this session. Omit when host does not support root switching. */
  roots?: readonly SessionTerminalRootOption[];
  /** Optional: currently selected work root path. */
  currentRootPath?: string;
  /** Optional: select work root for newly created terminals. */
  onSelectRoot?(path: string): void;
}
