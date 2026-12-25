import * as React from "react";

import { useUiTranslation } from "../i18n";

import { ChangeRowView } from "./change-row";
import { ChangeTreeRows } from "./change-tree-rows";
import { deriveGitRows, deriveGitTree } from "./git-rows";
import { PanelError, PanelNotice, PanelSkeleton } from "./panel-feedback";
import type { WorkspaceChangesView, WorkspaceRowFileActions } from "./ports";
import { SidebarList } from "./sidebar-list";
import type { GitChangesState } from "./use-git-changes";

export type GitViewProps = {
  cwd?: string;
  root?: string;
  view: WorkspaceChangesView;
  state: GitChangesState;
  onRetry: () => void;
  fileActions?: WorkspaceRowFileActions;
};

export function GitView({
  cwd,
  root,
  view,
  state,
  onRetry,
  fileActions,
}: GitViewProps) {
  const { t } = useUiTranslation();

  const changes = state.status === "loaded" ? state.view.changes : null;
  const rows = React.useMemo(() => deriveGitRows(changes), [changes]);
  const tree = React.useMemo(() => deriveGitTree(rows), [rows]);

  const [collapsed, setCollapsed] = React.useState<ReadonlySet<string>>(
    () => new Set(),
  );
  const toggleDir = (key: string) =>
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (!next.delete(key)) next.add(key);
      return next;
    });

  if (cwd === "") {
    return <PanelNotice text={t("workspace.directory.noCwd")} />;
  }

  if (state.status === "loading") {
    return <PanelSkeleton label={t("workspace.git.loading")} />;
  }

  if (state.status === "error") {
    return (
      <PanelError
        kind={state.kind}
        userMessage={state.userMessage}
        fallbackText={t("workspace.git.readFailed")}
        onRetry={onRetry}
      />
    );
  }

  if (rows.length === 0) {
    return <PanelNotice text={t("workspace.git.cleanUncommitted")} />;
  }

  return (
    <SidebarList
      variant={view}
      label={t("workspace.git.listAria")}
      className="flex flex-col gap-0.5 px-2 py-2.5"
    >
      {view === "tree" ? (
        <ChangeTreeRows
          cwd={cwd}
          root={root}
          level={tree}
          collapsed={collapsed}
          onToggle={toggleDir}
          fileActions={fileActions}
        />
      ) : (
        rows.map((row) => (
          <ChangeRowView
            key={row.path}
            cwd={cwd}
            root={root}
            row={row}
            fileActions={fileActions}
          />
        ))
      )}
      {state.view.truncated ? (
        <div className="py-1.5 pr-2.5 pl-2 text-2xs text-muted-foreground">
          {t("workspace.git.truncated", { limit: rows.length })}
        </div>
      ) : null}
    </SidebarList>
  );
}
