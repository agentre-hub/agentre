import * as React from "react";
import { Eye, EyeOff, Search } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { Toggle } from "../ui/toggle";

import { DirectoryView } from "./directory-view";
import { GitStatusBar } from "./git-status-bar";
import type {
  WorkRootsSource,
  WorkspaceChange,
  WorkspaceGitState,
  WorkspacePort,
  WorkspaceRowFileActions,
} from "./ports";
import { useDirectorySearch } from "./use-directory-search";
import { useWorkspaceGitState } from "./use-git-state";
import { useWorkRoots } from "./use-work-roots";

export type DirectoryPanelProps = {
  port: WorkspacePort;
  sourceKey: string;
  /** Working directory path. `""` means no working directory; `undefined` means workspace exists without exposing path. */
  cwd?: string;
  /** Root argument passed to WorkspacePort ("" = session cwd). Ignored when `workRoots` is provided. */
  root?: string;
  /** Optional external work-roots source. When omitted, only inspects session directory (`root = ""`). */
  workRoots?: WorkRootsSource;
  /** Incrementing signal that triggers a refetch. */
  refreshTick?: number;
  /**
   * Optional externally managed git branch state.
   * When `undefined`, DirectoryPanel fetches via `port.gitState`.
   * Pass `null` explicitly to suppress internal fetching.
   */
  gitState?: WorkspaceGitState | null;
  /** Optional git changes list for tree overlay badges & file colors. */
  gitChanges?: readonly WorkspaceChange[] | null;
  /** Controlled showIgnored state. Uncontrolled when omitted. */
  showIgnored?: boolean;
  onShowIgnoredChange?: (next: boolean) => void;
  /** Optional host-specific empty state when `cwd === ""`. */
  emptyCwdSlot?: React.ReactNode;
  /** Optional file interaction callbacks (preview / desktop open / reveal). */
  fileActions?: WorkspaceRowFileActions;
};

export function DirectoryPanel({
  port,
  sourceKey,
  cwd,
  root = "",
  workRoots,
  refreshTick = 0,
  gitState: externalGitState,
  gitChanges = null,
  showIgnored: controlledShowIgnored,
  onShowIgnoredChange,
  emptyCwdSlot,
  fileActions,
}: DirectoryPanelProps) {
  const { t } = useUiTranslation();
  const rootSnap = useWorkRoots(workRoots);
  const effectiveCwd = rootSnap ? rootSnap.current : cwd;
  const effectiveRoot = rootSnap ? rootSnap.rootArg : root;

  const [internalShowIgnored, setInternalShowIgnored] = React.useState(false);
  const showIgnored = controlledShowIgnored ?? internalShowIgnored;
  const setShowIgnored = onShowIgnoredChange ?? setInternalShowIgnored;

  const fetchedGitState = useWorkspaceGitState({
    port: externalGitState === undefined ? port : null,
    sourceKey,
    cwd: effectiveCwd,
    root: effectiveRoot,
    enabled: externalGitState === undefined,
    refreshTick,
  });
  const gitState =
    externalGitState === undefined ? fetchedGitState : externalGitState;

  const search = useDirectorySearch(
    port,
    sourceKey,
    effectiveRoot,
    showIgnored,
  );

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex h-8 shrink-0 items-center gap-1.5 px-2">
        <GitStatusBar state={gitState} />
        <Toggle
          size="sm"
          className="ml-auto h-6 w-6 shrink-0 p-0 data-[state=on]:bg-transparent data-[state=on]:text-primary"
          pressed={showIgnored}
          onPressedChange={setShowIgnored}
          aria-label={t("workspace.directory.showIgnored")}
          title={
            showIgnored
              ? t("workspace.directory.showIgnoredOn")
              : t("workspace.directory.showIgnoredOff")
          }
        >
          {showIgnored ? (
            <Eye className="size-3" aria-hidden="true" />
          ) : (
            <EyeOff className="size-3" aria-hidden="true" />
          )}
        </Toggle>
        {effectiveCwd !== "" ? (
          <Toggle
            size="sm"
            className="h-6 w-6 shrink-0 p-0 data-[state=on]:bg-transparent data-[state=on]:text-primary"
            pressed={search.active}
            onPressedChange={search.toggle}
            aria-label={t("workspace.directory.search")}
            title={
              search.active
                ? t("workspace.directory.searchOn")
                : t("workspace.directory.searchOff")
            }
          >
            <Search className="size-3" aria-hidden="true" />
          </Toggle>
        ) : null}
      </div>
      <div className="min-h-0 flex-1 overflow-auto">
        <DirectoryView
          port={port}
          sourceKey={sourceKey}
          cwd={effectiveCwd}
          root={effectiveRoot}
          showIgnored={showIgnored}
          refreshTick={refreshTick}
          gitChanges={gitChanges}
          search={search}
          emptyCwdSlot={emptyCwdSlot}
          fileActions={fileActions}
        />
      </div>
    </div>
  );
}
