import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";

import { FileTypeIcon } from "./file-type-icon";
import { GIT_STATUS_META, gitStatusLabel, type GitRow } from "./git-rows";
import type { WorkspaceRowFileActions } from "./ports";
import { SidebarRow } from "./sidebar-row";

type Props = {
  cwd?: string;
  root?: string;
  row: GitRow;
  depth?: number;
  fileActions?: WorkspaceRowFileActions;
};

export function ChangeRowView({ cwd, root, row, depth, fileActions }: Props) {
  const { t } = useUiTranslation();
  const meta = GIT_STATUS_META[row.status] ?? GIT_STATUS_META.modified;
  const inTree = depth !== undefined;
  return (
    <SidebarRow
      cwd={cwd}
      root={root}
      sourceMode="git"
      kind="file"
      path={row.path}
      name={row.name}
      depth={depth ?? 0}
      title={row.oldPath ? `${row.oldPath} → ${row.path}` : row.path}
      fileActions={fileActions}
      lead={
        <>
          <span
            data-status-letter
            aria-hidden="true"
            className={cn(
              "shrink-0 text-center font-mono text-3xs font-bold",
              inTree ? "w-3.5" : "w-3",
              meta.className,
            )}
          >
            {meta.letter}
          </span>
          <span className="sr-only">{gitStatusLabel(t, row.status)}</span>
          <FileTypeIcon path={row.path} />
        </>
      }
      trailing={
        <>
          {inTree ? null : (
            <span
              dir="rtl"
              className="min-w-0 flex-1 shrink-[9999] truncate text-left font-mono text-3xs opacity-55"
            >
              {row.dir}
            </span>
          )}
          {row.binary ? null : (
            <DiffBadge plus={row.added} minus={row.deleted} />
          )}
        </>
      }
      testId="git-row"
      rowData={{ "data-path": row.path, "data-status": row.status }}
    />
  );
}

function DiffBadge({ plus, minus }: { plus: number; minus: number }) {
  if (plus <= 0 && minus <= 0) return null;
  return (
    <span
      aria-hidden="true"
      className="ml-auto inline-flex shrink-0 items-center gap-1 font-mono text-3xs font-medium"
    >
      {plus > 0 ? (
        <span className="text-status-running-text">+{plus}</span>
      ) : null}
      {minus > 0 ? (
        <span className="text-destructive-text">−{minus}</span>
      ) : null}
    </span>
  );
}
