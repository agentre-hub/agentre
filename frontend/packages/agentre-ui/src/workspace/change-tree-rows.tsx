import { ChevronDown, ChevronRight, Folder } from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";

import { ChangeRowView } from "./change-row";
import type { GitTreeDir, GitTreeLevel } from "./git-rows";
import type { WorkspaceRowFileActions } from "./ports";
import { SidebarRow } from "./sidebar-row";

type Props = {
  cwd?: string;
  root?: string;
  level: GitTreeLevel;
  depth?: number;
  collapsed: ReadonlySet<string>;
  onToggle: (key: string) => void;
  fileActions?: WorkspaceRowFileActions;
};

export function ChangeTreeRows({ level, depth = 0, ...shared }: Props) {
  const { cwd, root, collapsed, fileActions } = shared;
  return (
    <>
      {level.dirs.map((dir) => {
        const open = !collapsed.has(dir.key);
        return (
          <React.Fragment key={dir.key}>
            <DirRow {...shared} dir={dir} depth={depth} open={open} />
            {open ? (
              <ChangeTreeRows {...shared} level={dir.level} depth={depth + 1} />
            ) : null}
          </React.Fragment>
        );
      })}
      {level.files.map((row) => (
        <ChangeRowView
          key={row.path}
          cwd={cwd}
          root={root}
          row={row}
          depth={depth}
          fileActions={fileActions}
        />
      ))}
    </>
  );
}

function DirRow({
  cwd,
  root,
  dir,
  depth,
  open,
  onToggle,
  fileActions,
}: Pick<Props, "cwd" | "root" | "onToggle" | "fileActions"> & {
  dir: GitTreeDir;
  depth: number;
  open: boolean;
}) {
  const { t } = useUiTranslation();
  const label = dir.names.join("/");
  const prefix = dir.names.slice(0, -1);
  const Chevron = open ? ChevronDown : ChevronRight;
  return (
    <SidebarRow
      cwd={cwd}
      root={root}
      sourceMode="git"
      kind="dir"
      path={dir.path}
      rowKey={dir.key}
      name={dir.names[dir.names.length - 1]}
      chainPrefix={prefix.length > 0 ? `${prefix.join("/")}/` : undefined}
      depth={depth}
      title={label}
      expanded={open}
      onToggle={() => onToggle(dir.key)}
      fileActions={fileActions}
      ariaLabel={[
        open
          ? t("workspace.files.collapseFolder", { name: label })
          : t("workspace.files.expandFolder", { name: label }),
        t("workspace.directory.subtreeChanges", { count: dir.count }),
      ].join(", ")}
      lead={
        <>
          <Chevron className="size-3.5 shrink-0" aria-hidden="true" />
          <Folder className="size-3.5 shrink-0" aria-hidden="true" />
        </>
      }
      trailing={
        <span
          aria-hidden="true"
          className="ml-auto shrink-0 font-mono text-3xs tabular-nums"
        >
          {dir.count}
        </span>
      }
      testId="git-dir-row"
    />
  );
}
