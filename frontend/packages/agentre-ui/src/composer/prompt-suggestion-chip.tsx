import { Sparkles, X } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";

export type PromptSuggestionChipProps = {
  suggestion: string;
  touch?: boolean;
  /** 空框按回车时短暂高亮 Tab 徽章，温和提示用 Tab 填入而不误发。 */
  nudged?: boolean;
  onAccept: () => void;
  onDismiss: () => void;
};

/**
 * A2 形态：挂在 ChatComposer 上方的单条轻胶囊，展示底层 CLI 原生预测的下一条用户输入。
 * 遵循保守策略：点击或按 Tab 只填入输入框供继续编辑，不直接发送。
 */
export function PromptSuggestionChip({
  suggestion,
  touch = false,
  nudged = false,
  onAccept,
  onDismiss,
}: PromptSuggestionChipProps) {
  const { t } = useUiTranslation();

  return (
    <div
      data-testid="prompt-suggestion-chip"
      className={cn(
        "flex items-center gap-1.5 rounded-lg bg-field-fill py-1 pr-1 pl-2.5 transition-colors",
        "hover:bg-field-fill-hover",
      )}
    >
      <button
        type="button"
        data-testid="prompt-suggestion-accept"
        onClick={onAccept}
        className="flex min-w-0 flex-1 cursor-pointer items-center gap-2 text-left outline-none focus-visible:focus-outline"
        title={suggestion}
      >
        <Sparkles
          className="size-3.5 shrink-0 text-primary-text"
          aria-hidden="true"
        />
        <span className="min-w-0 flex-1 truncate text-xs text-foreground">
          {suggestion}
        </span>
        <span
          className={cn(
            "shrink-0 rounded px-1.5 py-0.5 font-mono text-2xs leading-none transition-all",
            nudged
              ? "scale-105 bg-primary text-primary-foreground"
              : "bg-sheet text-muted-foreground",
          )}
        >
          {touch
            ? t("chatComposer.promptSuggestion.fill")
            : t("chatComposer.promptSuggestion.tabKey")}
        </span>
      </button>
      <Button
        type="button"
        variant="ghost"
        size="icon-sm"
        data-testid="prompt-suggestion-dismiss"
        className={cn(
          "shrink-0 text-muted-foreground",
          touch ? "size-7" : "size-5",
        )}
        aria-label={t("chatComposer.promptSuggestion.dismiss")}
        title={
          touch
            ? t("chatComposer.promptSuggestion.dismiss")
            : t("chatComposer.promptSuggestion.dismissTitle")
        }
        onClick={onDismiss}
      >
        <X className="size-3" aria-hidden="true" />
      </Button>
    </div>
  );
}
