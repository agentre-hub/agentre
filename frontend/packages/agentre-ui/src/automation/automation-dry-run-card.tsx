import * as React from "react";
import { CheckCircle2, XCircle } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import type { AutomationDryRunResult } from "./editor-types";
import { formatAutomationDuration } from "./format";

export interface AutomationDryRunCardProps {
  result: AutomationDryRunResult;
}

/** 试运行结果卡：成功展示退出码、耗时、条目（已处理过标记）与将发送的提示词；失败展示超时、解析错误与 stderr/stdout。 */
export const AutomationDryRunCard = React.forwardRef<
  HTMLDivElement,
  AutomationDryRunCardProps
>(function AutomationDryRunCard({ result }, ref) {
  const { t } = useUiTranslation();
  const newCount = result.items.filter((item) => item.isNew).length;

  return (
    <div ref={ref} className="flex flex-col gap-2.5 rounded-md bg-sheet p-3">
      <div className="flex flex-wrap items-center gap-2 font-mono text-3xs text-muted-foreground">
        {result.ok ? (
          <CheckCircle2
            className="h-3.5 w-3.5 shrink-0 text-status-running"
            aria-hidden
          />
        ) : (
          <XCircle
            className="h-3.5 w-3.5 shrink-0 text-destructive-text"
            aria-hidden
          />
        )}
        <span>
          {t("automation.editor.dryRun.exitCode", { code: result.exitCode })}
        </span>
        <span>·</span>
        <span>{formatAutomationDuration(result.durationMs)}</span>
        {result.ok ? (
          <>
            <span>·</span>
            <span>
              {t("automation.editor.dryRun.itemSummary", {
                total: result.items.length,
                fresh: newCount,
              })}
            </span>
            <span>·</span>
            <span>{t("automation.editor.dryRun.noSideEffects")}</span>
          </>
        ) : null}
        {result.timedOut ? (
          <>
            <span>·</span>
            <span className="text-destructive-text">
              {t("automation.editor.dryRun.timedOut")}
            </span>
          </>
        ) : null}
      </div>

      {result.ok ? (
        <>
          {result.items.length > 0 ? (
            <div className="flex flex-col gap-1">
              {result.items.map((item, idx) => (
                <div
                  key={`${item.dedupeKey}-${idx}`}
                  className="flex items-center gap-2 text-xs"
                >
                  <span
                    className={cn(
                      "truncate",
                      item.isNew
                        ? "text-foreground"
                        : "text-muted-foreground line-through",
                    )}
                  >
                    {item.title}
                  </span>
                  {item.dedupeKey ? (
                    <span className="shrink-0 font-mono text-3xs text-muted-foreground">
                      {item.dedupeKey}
                    </span>
                  ) : null}
                  {!item.isNew ? (
                    <span className="shrink-0 text-3xs text-muted-foreground">
                      {t("automation.editor.dryRun.alreadyHandled")}
                    </span>
                  ) : null}
                </div>
              ))}
            </div>
          ) : (
            <p className="text-2xs text-muted-foreground">
              {t("automation.editor.dryRun.noItems")}
            </p>
          )}

          {result.prompt ? (
            <div className="flex flex-col gap-1">
              <span className="text-2xs text-muted-foreground">
                {t("automation.editor.dryRun.promptPreview")}
              </span>
              <pre
                data-selectable-text="true"
                className="select-text whitespace-pre-wrap break-words rounded-md bg-field-fill p-2.5 font-mono text-2xs leading-relaxed text-foreground"
              >
                {result.prompt}
              </pre>
            </div>
          ) : null}
        </>
      ) : (
        <div className="flex flex-col gap-2">
          {result.error ? (
            <pre
              data-selectable-text="true"
              className="select-text whitespace-pre-wrap break-words rounded-md bg-field-fill p-2.5 font-mono text-2xs leading-relaxed text-destructive-text"
            >
              {result.error}
            </pre>
          ) : null}
          {result.parseError ? (
            <div className="flex flex-col gap-1">
              <span className="text-2xs text-destructive-text">
                {t("automation.editor.dryRun.parseError")}
              </span>
              <pre
                data-selectable-text="true"
                className="select-text whitespace-pre-wrap break-words rounded-md bg-field-fill p-2.5 font-mono text-2xs leading-relaxed text-destructive-text"
              >
                {result.parseError}
              </pre>
            </div>
          ) : null}
          {result.stderr ? (
            <div className="flex flex-col gap-1">
              <span className="text-2xs text-muted-foreground">stderr</span>
              <pre
                data-selectable-text="true"
                className="select-text whitespace-pre-wrap break-words rounded-md bg-field-fill p-2.5 font-mono text-2xs leading-relaxed text-destructive-text"
              >
                {result.stderr}
              </pre>
            </div>
          ) : null}
          {result.stdout ? (
            <div className="flex flex-col gap-1">
              <span className="text-2xs text-muted-foreground">stdout</span>
              <pre
                data-selectable-text="true"
                className="select-text whitespace-pre-wrap break-words rounded-md bg-field-fill p-2.5 font-mono text-2xs leading-relaxed text-muted-foreground"
              >
                {result.stdout}
              </pre>
            </div>
          ) : null}
        </div>
      )}
    </div>
  );
});
