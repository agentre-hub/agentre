import * as React from "react";
import { FolderTree, List } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { ToolWindowTitleBarSlot } from "../tool-window/tool-window-frame";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "../ui/segmented-control";

import { GitView } from "./git-view";
import { PanelNotice } from "./panel-feedback";
import type {
  WorkRootsSource,
  WorkspaceChangesView,
  WorkspacePort,
  WorkspaceRowFileActions,
} from "./ports";
import {
  useWorkspaceGitChanges,
  type GitChangesState,
} from "./use-git-changes";
import { useWorkRoots } from "./use-work-roots";

export type ChangesPanelProps = {
  /** Workspace data port. Required when `state` is not supplied externally. */
  port?: WorkspacePort;
  /** Session identity key used to reset collapse state and discard stale fetches. */
  sourceKey: string;
  /** Working directory path. `""` means no working directory; `undefined` means workspace exists without exposing path. */
  cwd?: string;
  /** Root argument passed to WorkspacePort ("" = session cwd). Ignored when `workRoots` is provided. */
  root?: string;
  /** Optional external work-roots source. When omitted, only inspects session directory (`root = ""`). */
  workRoots?: WorkRootsSource;
  /** Incrementing signal that triggers a refetch in self-fetching mode. */
  refreshTick?: number;
  /** Optional externally managed git state (e.g. shared with badge & directory overlay). */
  state?: GitChangesState;
  /** Retry callback paired with external `state`. */
  onRetry?: () => void;
  /** Explicit availability flag when `state` is externally managed. */
  gitAvailable?: boolean;
  /** Controlled view mode ("tree" | "list"). Uncontrolled when omitted. */
  view?: WorkspaceChangesView;
  onViewChange?: (next: WorkspaceChangesView) => void;
  /** Optional host-specific title bar controls (e.g. desktop StartReviewButton). */
  titleBarExtra?: React.ReactNode;
  /** Optional file interaction callbacks (preview / desktop open / reveal). */
  fileActions?: WorkspaceRowFileActions;
};

export function ChangesPanel({
  port,
  sourceKey,
  cwd,
  root = "",
  workRoots,
  refreshTick = 0,
  state: externalState,
  onRetry: externalRetry,
  gitAvailable: externalGitAvailable,
  view: controlledView,
  onViewChange,
  titleBarExtra,
  fileActions,
}: ChangesPanelProps) {
  const { t } = useUiTranslation();
  const rootSnap = useWorkRoots(workRoots);
  const effectiveCwd = rootSnap ? rootSnap.current : cwd;
  const effectiveRoot = rootSnap ? rootSnap.rootArg : root;

  const [internalView, setInternalView] =
    React.useState<WorkspaceChangesView>("tree");
  const view = controlledView ?? internalView;
  const setView = onViewChange ?? setInternalView;

  const managedExternally = externalState !== undefined;
  const fetched = useWorkspaceGitChanges({
    port: managedExternally ? null : (port ?? null),
    sourceKey,
    cwd: effectiveCwd,
    root: effectiveRoot,
    enabled: !managedExternally,
    refreshTick,
  });

  const state = externalState ?? fetched.state;
  const onRetry = externalRetry ?? fetched.reload;
  // 宿主自己判断能不能列变更时以它为准（桌面端没有目录与不是仓库说同一句）。
  const noWorkingDir =
    externalGitAvailable === undefined && effectiveCwd === "";
  const gitAvailable =
    externalGitAvailable ?? (!noWorkingDir && !fetched.notARepo);

  return (
    <>
      <ToolWindowTitleBarSlot>
        <div className="ml-auto flex shrink-0 items-center gap-1">
          {titleBarExtra}
          {gitAvailable ? (
            <ViewSwitch view={view} onViewChange={setView} />
          ) : null}
        </div>
      </ToolWindowTitleBarSlot>
      <div className="min-h-0 flex-1 overflow-auto">
        {noWorkingDir ? (
          <PanelNotice text={t("workspace.directory.noCwd")} />
        ) : gitAvailable ? (
          <GitView
            key={`${sourceKey}:${effectiveCwd ?? ""}:${effectiveRoot}`}
            cwd={effectiveCwd}
            root={effectiveRoot}
            view={view}
            state={state}
            onRetry={onRetry}
            fileActions={fileActions}
          />
        ) : (
          <PanelNotice text={t("workspace.changes.notARepo")} />
        )}
      </div>
    </>
  );
}

function ViewSwitch({
  view,
  onViewChange,
}: {
  view: WorkspaceChangesView;
  onViewChange: (next: WorkspaceChangesView) => void;
}) {
  const { t } = useUiTranslation();
  const items = [
    {
      value: "tree",
      icon: FolderTree,
      label: t("workspace.changes.viewTree"),
    },
    { value: "list", icon: List, label: t("workspace.changes.viewList") },
  ] as const;
  return (
    <SegmentedControl
      value={view}
      onValueChange={(next) => onViewChange(next as WorkspaceChangesView)}
      aria-label={t("workspace.changes.viewLabel")}
      className="ml-auto shrink-0"
    >
      {items.map(({ value, icon: Icon, label }) => (
        <SegmentedControlItem
          key={value}
          value={value}
          aria-label={label}
          title={label}
          className="size-6 cursor-pointer p-0"
        >
          <Icon className="size-3.5" aria-hidden="true" />
        </SegmentedControlItem>
      ))}
    </SegmentedControl>
  );
}
