import { GitFork } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";

/**
 * 「这条对话是分叉出来的」。它的名字只在末尾多一截后缀，列表行与标签一截断就和原来
 * 那条一模一样，所以标记放在标题前面。
 */
export function SessionForkMark({ className }: { className?: string }) {
  const { t } = useUiTranslation();
  const name = t("sessionRow.forked");
  return (
    <span
      role="img"
      aria-label={name}
      title={name}
      className={cn(
        "inline-flex size-3 shrink-0 items-center justify-center text-muted-foreground",
        className,
      )}
    >
      <GitFork aria-hidden="true" className="size-full" />
    </span>
  );
}
