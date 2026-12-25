import { Ellipsis } from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { copyTextWithToast } from "../lib/clipboard-toast";
import {
  previewKind,
  resolvePreviewRelPath,
  toRelPath,
} from "../lib/previewable";
import { cn } from "../lib/utils";
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuTrigger,
} from "../ui/context-menu";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";

import type {
  WorkspacePreviewSourceMode,
  WorkspaceRowFileActions,
} from "./ports";
import {
  CONTEXT_MENU_PARTS,
  DROPDOWN_MENU_PARTS,
  RowMenu,
  type RowMenuModel,
} from "./row-menu";
import { useSidebarListRow } from "./sidebar-list";
import { indentStyle } from "./tree-indent";

export type SidebarRowProps = {
  /** 会话工作目录；`""` 表示没有工作目录，`undefined` 表示控制台不暴露绝对路径。 */
  cwd?: string;
  /** 当前工作根实参（主根 = `""`）。 */
  root?: string;
  sourceMode: WorkspacePreviewSourceMode;
  kind: "file" | "dir";
  path: string;
  name: string;
  nameChildren?: React.ReactNode;
  nameClassName?: string;
  chainPrefix?: string;
  depth: number;
  title?: string;
  expanded?: boolean;
  onToggle?: () => void;
  rowKey?: string;
  ariaLabel?: string;
  lead: React.ReactNode;
  trailing?: React.ReactNode;
  testId: string;
  className?: string;
  rowData?: Record<string, string | undefined>;
  fileActions?: WorkspaceRowFileActions;
};

type RowClickAction = "preview" | "external" | "none";

function resolveClickAction(
  previewPath: string | null,
  absPath: string | null,
  fileActions?: WorkspaceRowFileActions,
): RowClickAction {
  const canPreview = previewPath !== null && Boolean(fileActions?.onPreview);
  const canExternal = absPath !== null && Boolean(fileActions?.onOpenExternal);
  if (!canPreview) return canExternal ? "external" : "none";
  if (fileActions?.openAction === "external" && canExternal) return "external";
  return "preview";
}

export function SidebarRow({
  cwd,
  root = "",
  sourceMode,
  kind,
  path,
  name,
  nameChildren,
  nameClassName,
  chainPrefix,
  depth,
  title,
  expanded = false,
  onToggle,
  rowKey,
  ariaLabel,
  lead,
  trailing,
  testId,
  className,
  rowData,
  fileActions,
}: SidebarRowProps) {
  const { t } = useUiTranslation();
  const [menuOpen, setMenuOpen] = React.useState(false);

  const previewPath =
    kind === "file"
      ? cwd === undefined
        ? previewKind(path) !== null
          ? path.replace(/\\/g, "/")
          : null
        : resolvePreviewRelPath(path, cwd)
      : null;

  const relPath =
    (cwd === undefined ? path.replace(/\\/g, "/") : toRelPath(path, cwd)) ??
    path;

  const absPath = fileActions?.resolveAbsPath
    ? fileActions.resolveAbsPath(path)
    : null;

  const rowAction =
    kind === "file"
      ? resolveClickAction(previewPath, absPath, fileActions)
      : "none";

  const interactive = kind === "dir" || rowAction !== "none";
  const active =
    previewPath !== null &&
    fileActions?.activePreview != null &&
    previewPath === fileActions.activePreview.path &&
    root === fileActions.activePreview.root;

  const copy = React.useCallback(
    (text: string) => {
      void copyTextWithToast(text, { successTitle: t("workspace.copied") });
    },
    [t],
  );

  const onPreview =
    previewPath !== null && fileActions?.onPreview
      ? () =>
          fileActions.onPreview!(previewPath, {
            sourceMode,
            root,
            clickCount: 1,
          })
      : null;

  const onPreviewInNewTab =
    previewPath !== null && fileActions?.onPreviewInNewTab
      ? () =>
          fileActions.onPreviewInNewTab!(previewPath, {
            sourceMode,
            root,
            fromDoubleClick: false,
          })
      : null;

  const onOpenWith =
    absPath !== null && fileActions?.onOpenExternal
      ? () => fileActions.onOpenExternal!(path)
      : null;

  const onReveal =
    absPath !== null && fileActions?.onReveal
      ? () => fileActions.onReveal!(path)
      : null;

  const model: RowMenuModel = {
    kind,
    previewPath,
    absPath,
    relPath,
    name,
    expanded,
    onToggle: () => onToggle?.(),
    onPreview,
    onPreviewInNewTab,
    onOpenWith,
    onReveal,
    onCopy: copy,
  };

  const listRow = useSidebarListRow(`${kind}:${rowKey ?? path}`, {
    toggle: kind === "dir" ? () => model.onToggle() : null,
    activate:
      kind === "file" && rowAction !== "none"
        ? () =>
            rowAction === "external"
              ? model.onOpenWith?.()
              : model.onPreview?.()
        : null,
    openMenu: () => setMenuOpen(true),
  });

  const nameNode = chainPrefix ? (
    <span
      dir="rtl"
      className={cn(
        "min-w-0 shrink truncate text-left font-mono",
        nameClassName,
      )}
      data-testid="chain-name"
    >
      <span className="opacity-55" data-testid="chain-prefix">
        {chainPrefix}
      </span>
      {name}
    </span>
  ) : (
    <span className={cn("min-w-0 shrink truncate font-mono", nameClassName)}>
      {nameChildren ?? name}
    </span>
  );

  const body = (
    <>
      {lead}
      {nameNode}
      {trailing}
    </>
  );
  const bodyClassName =
    "flex min-w-0 flex-1 items-center gap-1.5 py-1.5 text-left";

  const row = (
    <div
      {...rowData}
      {...listRow}
      aria-expanded={kind === "dir" ? expanded : undefined}
      aria-label={nameChildren ? ariaLabel : undefined}
      aria-level={listRow?.role === "treeitem" ? depth + 1 : undefined}
      aria-selected={listRow ? active : undefined}
      data-testid={testId}
      data-name={name}
      title={title}
      style={indentStyle(depth)}
      className={cn(
        "group/row flex items-center gap-1.5 rounded-md pr-1 pl-2 text-xs text-muted-foreground transition-colors",
        "outline-none focus-visible:focus-outline",
        interactive && "hover:bg-accent/60 hover:on-accent",
        active && "bg-accent text-accent-foreground",
        className,
      )}
    >
      {interactive ? (
        <button
          type="button"
          tabIndex={-1}
          aria-label={ariaLabel}
          className={bodyClassName}
          onClick={(event) => {
            if (kind === "dir") {
              model.onToggle();
            } else if (rowAction === "external") {
              if (event.detail < 2) model.onOpenWith?.();
            } else if (previewPath !== null && fileActions?.onPreview) {
              fileActions.onPreview(previewPath, {
                sourceMode,
                root,
                clickCount: event.detail,
              });
            }
          }}
          onDoubleClick={
            kind === "file" &&
            previewPath !== null &&
            fileActions?.onPreviewInNewTab
              ? () => {
                  fileActions.onPreviewInNewTab!(previewPath, {
                    sourceMode,
                    root,
                    fromDoubleClick: true,
                  });
                }
              : undefined
          }
        >
          {body}
        </button>
      ) : (
        <div aria-label={ariaLabel} className={bodyClassName}>
          {body}
        </div>
      )}
      <DropdownMenu open={menuOpen} onOpenChange={setMenuOpen}>
        <DropdownMenuTrigger asChild>
          <button
            type="button"
            tabIndex={-1}
            aria-label={t("workspace.row.menu")}
            className="flex size-6 shrink-0 items-center justify-center rounded-md text-muted-foreground opacity-0 transition-opacity group-focus-within/row:opacity-100 group-hover/row:opacity-100 hover:text-foreground focus-visible:opacity-100 data-[state=open]:opacity-100"
          >
            <Ellipsis className="size-3.5" aria-hidden="true" />
          </button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          <RowMenu model={model} parts={DROPDOWN_MENU_PARTS} />
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  );

  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>{row}</ContextMenuTrigger>
      <ContextMenuContent>
        <RowMenu model={model} parts={CONTEXT_MENU_PARTS} />
      </ContextMenuContent>
    </ContextMenu>
  );
}
