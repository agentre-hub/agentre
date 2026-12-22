// 吸顶文件头：状态字母、路径、增删行统计、未解决数、快速评论、已看勾选与更多操作菜单。
import { MessageSquare, MessageSquarePlus, MoreHorizontal } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { copyTextWithToast } from "../lib/clipboard-toast";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import { Checkbox } from "../ui/checkbox";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";
import { useTouch } from "../ui/touch";

import { CollapseToggle } from "./bits";
import { PathLabel, STATUS_META } from "./review-file-notices";
import { TOUCH_ICON_BUTTON } from "./touch-classes";
import type { ReviewFileActions, ReviewFileChange } from "./types";

export interface FileHeaderProps {
  file: ReviewFileChange;
  stats: { added: number; deleted: number };
  seen: boolean;
  readOnly: boolean;
  unresolved: number;
  fileActions?: ReviewFileActions;
  onToggleViewed: () => void;
  onKeyboardAddComment: () => void;
}

export function FileHeader({
  file: f,
  stats,
  seen,
  readOnly,
  unresolved,
  fileActions,
  onToggleViewed,
  onKeyboardAddComment,
}: FileHeaderProps) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const meta = STATUS_META[f.status] ?? STATUS_META.modified;
  return (
    <div
      data-testid="review-file-header"
      className={cn(
        "sticky top-0 z-20 flex h-9 items-center gap-2 bg-sheet-header px-3",
        // 里面每一颗都是真的 44px，间距与两侧留白让出来给路径。
        isTouch && "h-11 gap-1 px-0",
      )}
    >
      <CollapseToggle collapsed={seen} onToggle={onToggleViewed} />
      <span
        aria-hidden="true"
        className={cn(
          "w-3 shrink-0 text-center font-mono text-3xs font-bold",
          meta.className,
        )}
      >
        {meta.letter}
      </span>
      <PathLabel path={f.path} oldPath={f.oldPath} />
      {!f.binary ? (
        <span
          aria-hidden="true"
          className="inline-flex shrink-0 items-center gap-1 font-mono text-3xs font-medium"
        >
          {stats.added > 0 ? (
            <span className="text-status-running-text">+{stats.added}</span>
          ) : null}
          {stats.deleted > 0 ? (
            <span className="text-destructive-text">−{stats.deleted}</span>
          ) : null}
        </span>
      ) : null}
      {unresolved > 0 ? (
        <span
          title={t("review.diff.threads", { count: unresolved })}
          className="inline-flex shrink-0 items-center gap-0.5 font-mono text-3xs text-primary-text"
        >
          <MessageSquare className="size-3" aria-hidden="true" />
          {unresolved}
        </span>
      ) : null}
      <div className="flex-1" />
      {!readOnly && !f.binary && !f.tooLarge ? (
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          data-testid={`review-file-comment-${f.path}`}
          aria-label={t("review.diff.addComment")}
          title={t("review.diff.addComment")}
          onClick={onKeyboardAddComment}
          className={cn(
            "cursor-pointer text-muted-foreground hover:text-foreground",
            isTouch && TOUCH_ICON_BUTTON,
          )}
        >
          <MessageSquarePlus aria-hidden="true" />
        </Button>
      ) : null}
      <label
        data-testid="viewed-toggle"
        className={cn(
          "inline-flex shrink-0 cursor-pointer items-center gap-1.5 rounded-md px-1.5 py-1 text-2xs text-muted-foreground transition-colors hover:bg-accent hover:text-foreground",
          isTouch && "min-h-11",
        )}
      >
        <Checkbox
          checked={seen}
          onCheckedChange={onToggleViewed}
          className="size-3.5 cursor-pointer [&_svg]:size-3"
        />
        {t("review.diff.viewed")}
      </label>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            data-testid="review-file-menu"
            aria-label={t("review.diff.fileMenu")}
            className={cn(
              "cursor-pointer text-muted-foreground hover:text-foreground",
              isTouch && TOUCH_ICON_BUTTON,
            )}
          >
            <MoreHorizontal aria-hidden="true" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          <DropdownMenuItem
            data-testid="review-file-copy-path"
            onSelect={() =>
              void copyTextWithToast(f.path, {
                successTitle: t("common.copied"),
              })
            }
          >
            {t("review.diff.copyPath")}
          </DropdownMenuItem>
          {fileActions?.openWith && f.status !== "deleted" ? (
            <DropdownMenuItem
              data-testid="review-file-open-with"
              onSelect={() => fileActions.openWith!(f.path)}
            >
              {t("review.diff.openWith")}
            </DropdownMenuItem>
          ) : null}
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  );
}
