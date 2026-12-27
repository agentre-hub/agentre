import { ChevronDown, ChevronRight, Folder } from "lucide-react";
import type { TFunction } from "i18next";
import type * as React from "react";

import { cn } from "../lib/utils";
import { Spinner } from "../ui/spinner";

import { collapseDirChain, type ChainEntry } from "./dir-chain";
import { FileTypeIcon } from "./file-type-icon";
import {
  countSubtreeChanges,
  GIT_STATUS_META,
  gitStatusLabel,
} from "./git-rows";
import type { WorkspaceEntry, WorkspaceRowFileActions } from "./ports";
import { SidebarRow } from "./sidebar-row";
import { indentStyle } from "./tree-indent";
import type { Level } from "./use-directory-levels";

export type DirectoryTreeContext = {
  cwd?: string;
  root: string;
  levels: Record<string, Level>;
  expanded: ReadonlySet<string>;
  gitStatusByPath: Map<string, string>;
  gitChangePaths: string[];
  chainChildrenOf: (relPath: string) => Array<ChainEntry<string>> | null;
  toggleDir: (relPath: string) => void;
  fileActions?: WorkspaceRowFileActions;
  t: TFunction;
};

function renderFile(
  ctx: DirectoryTreeContext,
  entry: WorkspaceEntry,
  relPath: string,
  depth: number,
) {
  const { t } = ctx;
  const status = ctx.gitStatusByPath.get(relPath);
  const meta = status
    ? (GIT_STATUS_META[status] ?? GIT_STATUS_META.modified)
    : null;
  return (
    <SidebarRow
      key={relPath}
      cwd={ctx.cwd}
      root={ctx.root}
      sourceMode="directory"
      kind="file"
      path={relPath}
      name={entry.name}
      nameClassName={meta?.className}
      depth={depth}
      title={relPath}
      fileActions={ctx.fileActions}
      lead={
        <>
          <span className="size-3.5 shrink-0" aria-hidden="true" />
          <FileTypeIcon path={relPath} />
        </>
      }
      trailing={
        meta ? (
          <>
            <span
              data-status-letter
              aria-hidden="true"
              className={cn(
                "w-3 shrink-0 text-center font-mono text-3xs font-bold",
                meta.className,
              )}
            >
              {meta.letter}
            </span>
            <span className="sr-only">{gitStatusLabel(t, status!)}</span>
          </>
        ) : undefined
      }
      testId="directory-row"
      className={entry.gitIgnored ? "opacity-50" : undefined}
      rowData={{
        "data-git-ignored": entry.gitIgnored ? "true" : undefined,
        "data-git-status": status,
      }}
    />
  );
}

function renderDir(
  ctx: DirectoryTreeContext,
  entry: WorkspaceEntry,
  relPath: string,
  depth: number,
) {
  const { t } = ctx;
  const isOpen = ctx.expanded.has(relPath);
  const chain = collapseDirChain(entry.name, relPath, ctx.chainChildrenOf);
  const label = chain.names.join("/");
  const chainPrefix =
    chain.names.length > 1
      ? `${chain.names.slice(0, -1).join("/")}/`
      : undefined;
  const displayName = chain.names[chain.names.length - 1];
  const frontierPath = chain.cursor;
  const frontierLevel = ctx.levels[frontierPath];
  const subtreeCount = countSubtreeChanges(ctx.gitChangePaths, relPath);
  return (
    <div key={relPath} className="flex flex-col">
      <SidebarRow
        cwd={ctx.cwd}
        root={ctx.root}
        sourceMode="directory"
        kind="dir"
        path={frontierPath}
        rowKey={relPath}
        name={displayName}
        chainPrefix={chainPrefix}
        depth={depth}
        title={label}
        expanded={isOpen}
        onToggle={() => ctx.toggleDir(relPath)}
        fileActions={ctx.fileActions}
        ariaLabel={[
          isOpen
            ? t("workspace.files.collapseFolder", { name: label })
            : t("workspace.files.expandFolder", { name: label }),
          subtreeCount > 0
            ? t("workspace.directory.subtreeChanges", {
                count: subtreeCount,
              })
            : null,
        ]
          .filter((part) => part !== null)
          .join(", ")}
        lead={
          <>
            {frontierLevel?.status === "loading" ? (
              <Spinner
                className="size-3.5 shrink-0"
                aria-label={t("workspace.directory.loading")}
              />
            ) : isOpen ? (
              <ChevronDown className="size-3.5 shrink-0" aria-hidden="true" />
            ) : (
              <ChevronRight className="size-3.5 shrink-0" aria-hidden="true" />
            )}
            <Folder className="size-3.5 shrink-0" aria-hidden="true" />
          </>
        }
        trailing={
          subtreeCount > 0 ? (
            <span
              data-testid="dir-subtree-count"
              aria-hidden="true"
              className={cn(
                "shrink-0 font-mono text-3xs font-medium tabular-nums",
                GIT_STATUS_META.modified.className,
              )}
            >
              {subtreeCount}
            </span>
          ) : undefined
        }
        testId="directory-row"
        className={entry.gitIgnored ? "opacity-50" : undefined}
        rowData={{
          "data-git-ignored": entry.gitIgnored ? "true" : undefined,
        }}
      />
      {isOpen ? (
        <div className="flex flex-col">
          {renderDirectoryLevel(ctx, frontierPath, depth + 1)}
        </div>
      ) : null}
    </div>
  );
}

export function renderDirectoryLevel(
  ctx: DirectoryTreeContext,
  parentPath: string,
  depth: number,
): React.ReactNode {
  const { t } = ctx;
  const level = ctx.levels[parentPath];
  if (level === undefined || level.status === "loading") return null;
  if (level.status === "error") {
    const text =
      level.kind === "offline"
        ? t("workspace.deviceOffline")
        : level.userMessage || t("workspace.directory.readFailed");
    return (
      <div
        role="alert"
        className="py-1.5 pr-2.5 text-xs text-destructive-text"
        style={indentStyle(depth)}
      >
        {text}
      </div>
    );
  }
  if (level.entries.length === 0) {
    return (
      <div
        className="py-1.5 pr-2.5 text-xs text-muted-foreground"
        style={indentStyle(depth)}
      >
        {t("workspace.directory.empty")}
      </div>
    );
  }
  return (
    <>
      {sortEntries(level.entries).map((entry) => {
        const relPath = parentPath ? `${parentPath}/${entry.name}` : entry.name;
        return entry.isDir
          ? renderDir(ctx, entry, relPath, depth)
          : renderFile(ctx, entry, relPath, depth);
      })}
      {level.truncated ? (
        <div
          className="py-1.5 pr-2.5 text-2xs text-muted-foreground"
          style={indentStyle(depth)}
        >
          {t("workspace.directory.truncated", {
            limit: level.entries.length,
          })}
        </div>
      ) : null}
    </>
  );
}

function sortEntries(entries: WorkspaceEntry[]): WorkspaceEntry[] {
  return [...entries].sort((a, b) => {
    if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
    return a.name.localeCompare(b.name);
  });
}
