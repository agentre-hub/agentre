import * as React from "react";

import { useUiTranslation } from "../i18n";

import { DirectorySearchPanel } from "./directory-search-panel";
import {
  renderDirectoryLevel,
  type DirectoryTreeContext,
} from "./directory-tree-rows";
import { PanelError, PanelNotice, PanelSkeleton } from "./panel-feedback";
import type {
  WorkspaceChange,
  WorkspacePort,
  WorkspaceRowFileActions,
} from "./ports";
import { SidebarList } from "./sidebar-list";
import { ROOT, useDirectoryLevels, type Level } from "./use-directory-levels";
import {
  INACTIVE_DIRECTORY_SEARCH,
  type DirectorySearch,
} from "./use-directory-search";

export type DirectoryViewProps = {
  port: WorkspacePort;
  sourceKey: string;
  /** `""` = explicitly no cwd; `undefined` = workspace exists (path hidden). */
  cwd?: string;
  root?: string;
  showIgnored: boolean;
  refreshTick?: number;
  gitChanges?: readonly WorkspaceChange[] | null;
  search?: DirectorySearch;
  /** Optional host-specific empty state when `cwd === ""` (e.g. desktop local-path-missing). */
  emptyCwdSlot?: React.ReactNode;
  fileActions?: WorkspaceRowFileActions;
};

export function DirectoryView({
  port,
  sourceKey,
  cwd,
  root = "",
  showIgnored,
  refreshTick = 0,
  gitChanges = null,
  search = INACTIVE_DIRECTORY_SEARCH,
  emptyCwdSlot,
  fileActions,
}: DirectoryViewProps) {
  const { t } = useUiTranslation();
  const [levels, setLevels] = React.useState<Record<string, Level>>({});

  const gitStatusByPath = React.useMemo(() => {
    const map = new Map<string, string>();
    for (const c of gitChanges ?? []) map.set(c.path, c.status);
    return map;
  }, [gitChanges]);
  const gitChangePaths = React.useMemo(
    () => (gitChanges ?? []).map((c) => c.path),
    [gitChanges],
  );
  const [expanded, setExpanded] = React.useState<ReadonlySet<string>>(
    () => new Set(),
  );

  const { load, chainChildrenOf } = useDirectoryLevels({
    port,
    sourceKey,
    cwd,
    root,
    showIgnored,
    refreshTick,
    levels,
    setLevels,
    expanded,
    setExpanded,
  });

  const toggleDir = (relPath: string) => {
    const isOpen = expanded.has(relPath);
    setExpanded((prev) => {
      const next = new Set(prev);
      if (isOpen) next.delete(relPath);
      else next.add(relPath);
      return next;
    });
    const cached = levels[relPath];
    if (!isOpen && (cached === undefined || cached.status === "error")) {
      load(relPath);
    }
  };

  if (cwd === "") {
    if (emptyCwdSlot) return <>{emptyCwdSlot}</>;
    return <PanelNotice text={t("workspace.directory.noCwd")} />;
  }

  if (search.active) {
    return (
      <DirectorySearchPanel
        cwd={cwd}
        root={root}
        search={search}
        fileActions={fileActions}
      />
    );
  }

  const rootLevel = levels[ROOT];
  if (rootLevel === undefined || rootLevel.status === "loading") {
    return <PanelSkeleton label={t("workspace.directory.loading")} />;
  }
  if (rootLevel.status === "error") {
    return (
      <PanelError
        kind={rootLevel.kind}
        userMessage={rootLevel.userMessage}
        fallbackText={t("workspace.directory.readFailed")}
        onRetry={() => load(ROOT)}
      />
    );
  }

  const treeCtx: DirectoryTreeContext = {
    cwd,
    root,
    levels,
    expanded,
    gitStatusByPath,
    gitChangePaths,
    chainChildrenOf,
    toggleDir,
    fileActions,
    t,
  };

  return (
    <SidebarList
      variant="tree"
      label={t("workspace.directory.treeAria")}
      className="flex flex-col gap-0.5 px-2 py-2.5"
    >
      {renderDirectoryLevel(treeCtx, ROOT, 0)}
    </SidebarList>
  );
}
