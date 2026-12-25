export interface WorkspaceEntry {
  name: string;
  isDir: boolean;
  size?: number;
  gitIgnored?: boolean;
}

export interface WorkspaceListDirResult {
  path?: string;
  entries: WorkspaceEntry[];
  truncated: boolean;
}

export interface WorkspaceSearchHit {
  path: string;
  isDir: boolean;
}

export interface WorkspaceSearchFilesResult {
  hits: WorkspaceSearchHit[];
  truncated: boolean;
}

export interface WorkspaceChange {
  path: string;
  oldPath?: string;
  status: string;
  added?: number;
  deleted?: number;
  binary?: boolean;
}

export interface WorkspaceGitChangesResult {
  notARepo?: boolean;
  baseRef?: string;
  truncated?: boolean;
  changes: WorkspaceChange[];
}

export interface WorkspaceGitState {
  branch?: string;
  worktree?: string;
  dirty?: number;
  ahead?: number;
  behind?: number;
  hasUpstream?: boolean;
  notARepo?: boolean;
  commonDir?: string;
}

export type WorkspaceFailureKind = "offline" | "error";

export interface WorkspaceFailure {
  kind: WorkspaceFailureKind;
  /**
   * Optional localized user-facing message from a coded backend error.
   * Raw machine/transport English error strings must never be placed here.
   */
  userMessage?: string;
}

export function createWorkspaceError(
  kind: WorkspaceFailureKind,
  userMessage?: string,
): Error & WorkspaceFailure {
  const err = new Error(userMessage || kind) as Error & WorkspaceFailure;
  err.kind = kind;
  if (userMessage) {
    err.userMessage = userMessage;
  }
  return err;
}

export function workspaceFailureKind(err: unknown): WorkspaceFailureKind {
  const kind = (err as { kind?: unknown } | null | undefined)?.kind;
  return kind === "offline" ? "offline" : "error";
}

export function workspaceFailureUserMessage(err: unknown): string | undefined {
  const msg = (err as { userMessage?: unknown } | null | undefined)
    ?.userMessage;
  return typeof msg === "string" && msg.trim() !== "" ? msg.trim() : undefined;
}

export interface WorkspacePort {
  listDir(params: {
    root: string;
    relPath: string;
    showIgnored: boolean;
  }): Promise<WorkspaceListDirResult>;
  searchFiles(params: {
    root: string;
    query: string;
    showIgnored: boolean;
  }): Promise<WorkspaceSearchFilesResult>;
  gitChanges(params: { root: string }): Promise<WorkspaceGitChangesResult>;
  gitState(params: { root: string }): Promise<WorkspaceGitState>;
}

export interface WorkRootItem {
  path: string;
  name: string;
  isWorktree?: boolean;
  isPrimary?: boolean;
  aiHere?: boolean;
}

export interface WorkRootsSnapshot {
  /** Current active root absolute path (or session cwd). Empty string when unavailable. */
  current: string;
  /** Root argument passed to WorkspacePort ("" = primary/session cwd). */
  rootArg: string;
  /** Claimed work roots when multi-root switching is supported. */
  roots?: readonly WorkRootItem[];
  /** Optional handler to switch active root. */
  onSelect?: (path: string) => void;
}

export interface WorkRootsSource {
  getSnapshot(): WorkRootsSnapshot;
  subscribe(cb: () => void): () => void;
}

export type WorkspacePreviewSourceMode = "directory" | "git";
export type WorkspaceOpenAction = "preview" | "external";
export type WorkspaceChangesView = "tree" | "list";

export interface WorkspaceRowFileActions {
  onPreview?: (
    path: string,
    options: {
      sourceMode: WorkspacePreviewSourceMode;
      root: string;
      clickCount: number;
    },
  ) => void;
  onPreviewInNewTab?: (
    path: string,
    options: {
      sourceMode: WorkspacePreviewSourceMode;
      root: string;
      fromDoubleClick?: boolean;
    },
  ) => void;
  /** Optional desktop-only capability: open file with system default app. */
  onOpenExternal?: (path: string) => void;
  /** Optional desktop-only capability: reveal file/folder in system file manager. */
  onReveal?: (path: string) => void;
  /** Optional desktop-only resolver for local absolute path. */
  resolveAbsPath?: (path: string) => string | null;
  /** User preference for single-click behavior on files. Defaults to "preview". */
  openAction?: WorkspaceOpenAction;
  /** Active previewed file for highlighting the matching row. */
  activePreview?: { path: string; root: string } | null;
}
