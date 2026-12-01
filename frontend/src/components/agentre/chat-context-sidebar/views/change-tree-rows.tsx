import { ChevronDown, ChevronRight, Folder } from "lucide-react";
import * as React from "react";
import { useTranslation } from "react-i18next";

import type { GitTreeDir, GitTreeLevel } from "../git-rows";

import { ChangeRowView } from "./change-row";
import { SidebarRow } from "./sidebar-row";

type Props = {
  sessionId: number;
  cwd: string;
  remote: boolean;
  level: GitTreeLevel;
  depth?: number;
  /** 被收起的目录（按 GitTreeDir.key）。 */
  collapsed: ReadonlySet<string>;
  onToggle: (key: string) => void;
};

/** ChangeTreeRows 渲染「变更」树的一层，展开的目录逐层递归。 */
export function ChangeTreeRows({ level, depth = 0, ...shared }: Props) {
  const { sessionId, cwd, remote, collapsed } = shared;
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
          sessionId={sessionId}
          cwd={cwd}
          remote={remote}
          row={row}
          depth={depth}
        />
      ))}
    </>
  );
}

function DirRow({
  sessionId,
  cwd,
  remote,
  dir,
  depth,
  open,
  onToggle,
}: Pick<Props, "sessionId" | "cwd" | "remote" | "onToggle"> & {
  dir: GitTreeDir;
  depth: number;
  open: boolean;
}) {
  const { t } = useTranslation();
  const label = dir.names.join("/");
  const prefix = dir.names.slice(0, -1);
  const Chevron = open ? ChevronDown : ChevronRight;
  return (
    <SidebarRow
      sessionId={sessionId}
      cwd={cwd}
      remote={remote}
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
      // 主按钮有显式 aria-label，按钮里的数字进不了可访问名，文字版写在这里。
      ariaLabel={[
        open
          ? t("chatContext.files.collapseFolder", { name: label })
          : t("chatContext.files.expandFolder", { name: label }),
        t("chatContext.directory.subtreeChanges", { count: dir.count }),
      ].join(", ")}
      lead={
        <>
          <Chevron className="size-3.5 shrink-0" aria-hidden="true" />
          <Folder className="size-3.5 shrink-0" aria-hidden="true" />
        </>
      }
      trailing={
        // 这棵树里每个目录都有变动，数字只是规模，不像「目录」那样用状态色提醒。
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
