// 文件树：目录链压缩、键盘方向键导航与窄屏抽屉封装。
import {
  Check,
  ChevronDown,
  ChevronRight,
  Folder,
  MessageSquare,
  X,
} from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import { useTouch } from "../ui/touch";

import { STATUS_META } from "./review-file-notices";
import { TOUCH_ICON_BUTTON } from "./touch-classes";
import type { RenderFileIcon, ReviewFileChange } from "./types";

type Dir = {
  name: string;
  path: string;
  dirs: Map<string, Dir>;
  files: ReviewFileChange[];
};

function buildTree(files: ReviewFileChange[]): Dir {
  const root: Dir = { name: "", path: "", dirs: new Map(), files: [] };
  for (const f of files) {
    const parts = f.path.split("/");
    let node = root;
    for (const seg of parts.slice(0, -1)) {
      const p = node.path ? `${node.path}/${seg}` : seg;
      if (!node.dirs.has(seg)) {
        node.dirs.set(seg, { name: seg, path: p, dirs: new Map(), files: [] });
      }
      node = node.dirs.get(seg)!;
    }
    node.files.push(f);
  }
  return root;
}

function chain(d: Dir): { label: string; prefix: string; node: Dir } {
  const names = [d.name];
  let node = d;
  while (node.files.length === 0 && node.dirs.size === 1) {
    node = [...node.dirs.values()][0];
    names.push(node.name);
  }
  return {
    label: names[names.length - 1],
    prefix: names.length > 1 ? names.slice(0, -1).join("/") + "/" : "",
    node,
  };
}

export interface FileTreeProps {
  files: ReviewFileChange[];
  activePath: string;
  viewed: Set<string>;
  unresolvedByPath: Map<string, number>;
  onSelect: (p: string) => void;
  renderFileIcon: RenderFileIcon;
}

export const FileTree = React.memo(function FileTree({
  files,
  activePath,
  viewed,
  unresolvedByPath,
  onSelect,
  renderFileIcon,
}: FileTreeProps) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const root = React.useMemo(() => buildTree(files), [files]);
  const [collapsed, setCollapsed] = React.useState<Set<string>>(
    () => new Set(),
  );
  const treeRef = React.useRef<HTMLDivElement>(null);

  const handleTreeKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (
      e.key !== "ArrowDown" &&
      e.key !== "ArrowUp" &&
      e.key !== "Home" &&
      e.key !== "End"
    ) {
      return;
    }
    const el = treeRef.current;
    if (!el) return;
    const buttons = Array.from(
      el.querySelectorAll<HTMLButtonElement>("button"),
    );
    if (buttons.length === 0) return;
    const idx = buttons.indexOf(document.activeElement as HTMLButtonElement);
    e.preventDefault();
    if (e.key === "Home") buttons[0].focus();
    else if (e.key === "End") buttons[buttons.length - 1].focus();
    else if (e.key === "ArrowDown") {
      buttons[idx < 0 ? 0 : Math.min(buttons.length - 1, idx + 1)].focus();
    } else if (e.key === "ArrowUp") {
      buttons[idx <= 0 ? 0 : idx - 1].focus();
    }
  };

  const indent = (depth: number): React.CSSProperties => ({
    paddingLeft: `${8 + depth * 14}px`,
  });
  const row =
    "group/row flex items-center gap-1.5 rounded-md pr-1.5 pl-2 text-xs text-muted-foreground transition-colors hover:bg-accent/60 hover:on-accent";

  const level = (d: Dir, depth: number): React.ReactNode => (
    <>
      {[...d.dirs.values()]
        .sort((a, b) => a.name.localeCompare(b.name))
        .map((sub) => {
          const c = chain(sub);
          const open = !collapsed.has(sub.path);
          return (
            <React.Fragment key={sub.path}>
              <div
                role="treeitem"
                aria-expanded={open}
                style={indent(depth)}
                className={row}
              >
                <button
                  type="button"
                  onClick={() =>
                    setCollapsed((s) => {
                      const n = new Set(s);
                      if (!n.delete(sub.path)) n.add(sub.path);
                      return n;
                    })
                  }
                  className={cn(
                    "flex min-w-0 flex-1 cursor-pointer items-center gap-1.5 py-1.5 text-left focus-visible:focus-outline",
                    isTouch && "min-h-11",
                  )}
                >
                  {open ? (
                    <ChevronDown
                      className="size-3.5 shrink-0"
                      aria-hidden="true"
                    />
                  ) : (
                    <ChevronRight
                      className="size-3.5 shrink-0"
                      aria-hidden="true"
                    />
                  )}
                  <Folder className="size-3.5 shrink-0" aria-hidden="true" />
                  <span
                    dir="rtl"
                    className="min-w-0 shrink truncate text-left font-mono"
                  >
                    {c.prefix ? (
                      <span className="opacity-55">{c.prefix}</span>
                    ) : null}
                    {c.label}
                  </span>
                </button>
              </div>
              {open ? level(c.node, depth + 1) : null}
            </React.Fragment>
          );
        })}
      {d.files.map((f) => {
        const meta = STATUS_META[f.status] ?? STATUS_META.modified;
        const n = unresolvedByPath.get(f.path) ?? 0;
        const seen = viewed.has(f.path);
        const isActive = f.path === activePath;
        return (
          <div
            key={f.path}
            role="treeitem"
            aria-selected={isActive}
            data-testid="review-file-row"
            data-path={f.path}
            style={indent(depth)}
            title={f.path}
            className={cn(row, isActive && "bg-accent text-accent-foreground")}
          >
            <button
              type="button"
              onClick={() => onSelect(f.path)}
              className={cn(
                "flex min-w-0 flex-1 cursor-pointer items-center gap-1.5 py-1.5 text-left focus-visible:focus-outline",
                isTouch && "min-h-11",
              )}
            >
              <span
                aria-hidden="true"
                className={cn(
                  "w-3.5 shrink-0 text-center font-mono text-3xs font-bold",
                  meta.className,
                )}
              >
                {meta.letter}
              </span>
              {renderFileIcon(f.path)}
              <span
                className={cn(
                  "min-w-0 shrink truncate font-mono",
                  f.status === "deleted" && "line-through",
                  seen && !isActive && "opacity-60",
                )}
              >
                {f.path.split("/").pop()}
              </span>
              {n > 0 || seen ? (
                <span className="ml-auto inline-flex shrink-0 items-center gap-1.5">
                  {n > 0 ? (
                    <span className="inline-flex items-center gap-0.5 font-mono text-3xs text-primary-text">
                      <MessageSquare className="size-3" aria-hidden="true" />
                      {n}
                    </span>
                  ) : null}
                  {seen ? (
                    <Check
                      className="size-3.5 text-status-running-text"
                      aria-label={t("review.diff.viewed")}
                    />
                  ) : null}
                </span>
              ) : null}
            </button>
          </div>
        );
      })}
    </>
  );

  return (
    <div
      ref={treeRef}
      role="tree"
      aria-label={t("review.tabs.files")}
      onKeyDown={handleTreeKeyDown}
      className="flex flex-col gap-0.5 px-2 py-2"
    >
      {level(root, 0)}
    </div>
  );
});

export function FileTreeDrawer({
  onClose,
  children,
}: {
  onClose: () => void;
  children: React.ReactNode;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  return (
    <div
      data-testid="review-tree-drawer"
      role="dialog"
      aria-modal="true"
      aria-label={t("review.diff.tree")}
      className="absolute inset-0 z-30 flex"
    >
      <div className="flex w-[260px] max-w-[80%] flex-col bg-popover shadow-lg">
        <div
          className={cn(
            "flex h-9 shrink-0 items-center justify-between bg-chrome/60 px-3",
            isTouch && "h-11 pr-0",
          )}
        >
          <span className="text-xs font-medium">{t("review.diff.tree")}</span>
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={t("review.diff.treeClose")}
            onClick={onClose}
            className={cn(
              "cursor-pointer text-muted-foreground hover:text-foreground",
              isTouch && TOUCH_ICON_BUTTON,
            )}
          >
            <X aria-hidden="true" />
          </Button>
        </div>
        <div className="min-h-0 flex-1 overflow-auto">{children}</div>
      </div>
      <button
        type="button"
        aria-label={t("review.diff.treeClose")}
        onClick={onClose}
        className="flex-1 bg-background/50"
      />
    </div>
  );
}
