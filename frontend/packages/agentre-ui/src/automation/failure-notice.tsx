import { useUiTranslation } from "../i18n";
import { Button } from "../ui/button";
import type { AutomationLoadError } from "./types";

/** 列表或运行记录读取失败的统一占位：标题 + 业务原因 + 可折叠技术详情 + 重试按钮。 */
export function AutomationFailureNotice({
  title,
  error,
  onRetry,
}: {
  title: string;
  error?: AutomationLoadError | null;
  onRetry?: () => void;
}) {
  const { t } = useUiTranslation();

  return (
    <div className="flex flex-col items-center justify-center gap-2 text-center text-sm text-muted-foreground">
      <p>{title}</p>
      {error && (error.message || error.detail) ? (
        <div className="flex max-w-md flex-col gap-1 text-left text-xs">
          {error.message ? (
            <p className="text-center text-destructive-text">{error.message}</p>
          ) : null}
          {error.detail ? (
            <details>
              <summary className="cursor-pointer rounded-sm outline-none focus-visible:focus-outline">
                {t("common.details")}
              </summary>
              <pre
                data-selectable-text="true"
                className="mt-1 select-text break-all whitespace-pre-wrap rounded-md bg-field-fill p-2 font-mono text-2xs text-muted-foreground"
              >
                {error.detail}
              </pre>
            </details>
          ) : null}
        </div>
      ) : null}
      {onRetry ? (
        <Button type="button" variant="outline" size="sm" onClick={onRetry}>
          {t("common.retry")}
        </Button>
      ) : null}
    </div>
  );
}
