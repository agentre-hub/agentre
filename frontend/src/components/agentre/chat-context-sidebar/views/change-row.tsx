import { useTranslation } from "react-i18next";

import { FileTypeIcon } from "@/components/agentre/file-type-icon";
import { cn } from "@agentre-hub/agentre-ui";

import { GIT_STATUS_META, gitStatusLabel, type GitRow } from "../git-rows";

import { SidebarRow } from "./sidebar-row";

type Props = {
  sessionId: number;
  cwd: string;
  remote: boolean;
  row: GitRow;
  /** 在树里的层级；缺省 = 扁平列表里的一行，名字后面带目录后缀。 */
  depth?: number;
};

/**
 * ChangeRowView 是「变更」里一个文件的行渲染，树与列表共用：状态字母、类型图标、
 * 名字与 `±N` 角标。两种视图只差两处——树里字母占住目录行 chevron 的那一格，让同级
 * 的目录名与文件名对齐；目录由树的层级表达，所以不再带目录后缀。
 *
 * 行的交互语义仍全部来自 SidebarRow：单击开临时预览标签、双击转常驻、⋯ 与右键
 * 是同一份菜单。
 */
export function ChangeRowView({ sessionId, cwd, remote, row, depth }: Props) {
  const { t } = useTranslation();
  const meta = GIT_STATUS_META[row.status] ?? GIT_STATUS_META.modified;
  const inTree = depth !== undefined;
  return (
    <SidebarRow
      sessionId={sessionId}
      cwd={cwd}
      remote={remote}
      sourceMode="git"
      kind="file"
      path={row.path}
      name={row.name}
      depth={depth ?? 0}
      title={row.oldPath ? `${row.oldPath} → ${row.path}` : row.path}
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
          {/*
            窄栏下先挤掉的是目录后缀：它的 shrink 权重大到会先缩到没有，列表里的
            文件名因此实际上永不被截断；只有 basename 自己就超宽时才轮到它省略。
            目录后缀从头截断（rtl 让省略号落在开头），根目录下的文件为空。
          */}
          {inTree ? null : (
            <span
              dir="rtl"
              className="min-w-0 flex-1 shrink-[9999] truncate text-left font-mono text-3xs opacity-55"
            >
              {row.dir}
            </span>
          )}
          {/* 二进制文件没有可信的行数，只列出文件本身。 */}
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

/** 两者皆为 0 时不出角标。 */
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
