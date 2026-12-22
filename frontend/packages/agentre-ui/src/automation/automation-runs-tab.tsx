import * as React from "react";
import { ChevronLeft, Clock, ExternalLink, Loader2 } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { formatRelativeTime } from "../lib/relative-time";
import { cn } from "../lib/utils";
import { Badge } from "../ui/badge";
import { Button } from "../ui/button";
import { AutomationFailureNotice } from "./failure-notice";
import {
  formatAutomationClock,
  formatAutomationDuration,
  RUN_STATUS_META,
  TRIGGER_LABEL_KEY,
} from "./format";
import type { AutomationRunsState, AutomationRunView } from "./types";

/**
 * 窄到放不下「列表 + 详情」两栏时隐藏。看的是详情区自己的宽度（`@container/automation`）
 * 而不是视口：桌面窗口去掉导航与左栏后，这里比窗口窄得多。
 */
export const HIDDEN_WHEN_NARROW = "@max-[656px]/automation:hidden";

export interface AutomationRunsTabProps {
  runs: AutomationRunsState;
  now: number;
  /** 已打开的那条；null 时窄容器只显示列表，宽容器显示第一条。 */
  openRun: AutomationRunView | null;
  onOpenRunChange: (runId: string | null) => void;
  /** 窄容器里不画「‹ 运行记录」（宿主自己有返回键）。 */
  hideBack?: boolean;
  onOpenSession?: (run: AutomationRunView) => void;
}

/** 运行记录页签：记录列表 + 运行详情；宽容器并排，窄容器一次只显示一个。 */
export function AutomationRunsTab({
  runs,
  now,
  openRun,
  onOpenRunChange,
  hideBack = false,
  onOpenSession,
}: AutomationRunsTabProps) {
  const { t } = useUiTranslation();
  const selectedRun = openRun ?? runs.items[0] ?? null;

  // 窄容器里列表与详情共用一个滚动区：打开时从详情开头看起，返回时回到刚才那条。
  const listRef = React.useRef<HTMLDivElement>(null);
  const detailRef = React.useRef<HTMLDivElement>(null);
  const openRunId = openRun?.id ?? null;
  const lastOpenRunIdRef = React.useRef(openRunId);
  React.useLayoutEffect(() => {
    const previous = lastOpenRunIdRef.current;
    lastOpenRunIdRef.current = openRunId;
    if (previous === openRunId) return;
    const isHidden = (el: HTMLElement | null) =>
      el !== null && getComputedStyle(el).display === "none";
    if (openRunId !== null) {
      if (isHidden(listRef.current)) {
        detailRef.current?.scrollIntoView({ block: "start" });
      }
    } else if (isHidden(detailRef.current)) {
      Array.from(listRef.current?.children ?? [])
        .find((row) => (row as HTMLElement).dataset.runId === previous)
        ?.scrollIntoView({ block: "center" });
    }
  }, [openRunId]);

  if (runs.status === "loading") {
    return (
      <div className="flex items-center justify-center gap-2 px-2 py-10 text-sm text-muted-foreground">
        <Loader2 className="h-4 w-4 animate-spin" aria-hidden />
        {t("automation.runs.loading")}
      </div>
    );
  }

  if (runs.status === "failed") {
    return (
      <div className="px-2 py-10">
        <AutomationFailureNotice
          title={t("automation.runs.loadFailed")}
          error={runs.error}
          onRetry={runs.onRetry}
        />
      </div>
    );
  }

  if (runs.items.length === 0) {
    return (
      <p className="px-2 py-8 text-center text-sm text-muted-foreground">
        {t("automation.runs.empty")}
      </p>
    );
  }

  return (
    <div className="flex gap-4">
      <div
        ref={listRef}
        className={cn(
          "flex w-80 shrink-0 flex-col gap-1 @max-[656px]/automation:w-full",
          openRun && HIDDEN_WHEN_NARROW,
        )}
      >
        {runs.items.map((run) => {
          const meta = RUN_STATUS_META[run.status];
          const Icon = meta.icon;
          const isSelected = selectedRun?.id === run.id;
          return (
            <button
              key={run.id}
              type="button"
              data-run-id={run.id}
              onClick={() => onOpenRunChange(run.id)}
              aria-current={isSelected ? "true" : undefined}
              className={cn(
                "flex cursor-pointer flex-col gap-1 rounded-md px-3 py-2.5 text-left transition-colors outline-none focus-visible:focus-outline",
                isSelected
                  ? "bg-button-fill"
                  : "bg-field-fill hover:bg-field-fill-hover",
                // 窄容器只有列表时没有「当前这条」。
                isSelected &&
                  !openRun &&
                  "@max-[656px]/automation:bg-field-fill",
              )}
            >
              <span className="flex min-w-0 items-center gap-1.5 text-xs font-medium">
                <Icon
                  className={cn(
                    "h-3 w-3 shrink-0",
                    meta.toneClass,
                    meta.spin && "animate-spin",
                  )}
                  aria-hidden
                />
                <span
                  className={cn(
                    "shrink-0",
                    meta.toneClass === "text-muted-foreground"
                      ? "text-foreground"
                      : meta.toneClass,
                  )}
                >
                  {t(meta.labelKey)}
                </span>
                {run.itemCount > 0 ? (
                  <span className="truncate text-muted-foreground">
                    · {t("automation.runs.itemCount", { count: run.itemCount })}
                  </span>
                ) : null}
              </span>
              <span className="flex items-center gap-1.5 font-mono text-3xs text-muted-foreground">
                <Clock className="h-3 w-3 shrink-0" aria-hidden />
                <span className="truncate">
                  {formatAutomationClock(run.firedAt)} ·{" "}
                  {formatRelativeTime(run.firedAt, now, t)}
                  {run.trigger !== "schedule"
                    ? ` · ${t(TRIGGER_LABEL_KEY[run.trigger])}`
                    : ""}
                </span>
              </span>
            </button>
          );
        })}
      </div>
      <div
        ref={detailRef}
        className={cn(
          "min-w-0 flex-1 scroll-mt-5",
          !openRun && HIDDEN_WHEN_NARROW,
        )}
      >
        {openRun && !hideBack ? (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="mb-2 -ml-2.5 cursor-pointer @min-[656px]/automation:hidden"
            onClick={() => onOpenRunChange(null)}
          >
            <ChevronLeft className="h-3.5 w-3.5" aria-hidden />
            {t("automation.tabs.runs")}
          </Button>
        ) : null}
        {selectedRun ? (
          <AutomationRunDetail
            run={selectedRun}
            onOpenSession={onOpenSession}
          />
        ) : null}
      </div>
    </div>
  );
}

function AutomationRunDetail({
  run,
  onOpenSession,
}: {
  run: AutomationRunView;
  onOpenSession?: (run: AutomationRunView) => void;
}) {
  const { t } = useUiTranslation();
  const meta = RUN_STATUS_META[run.status];
  const isInFlight =
    run.status === "queued" ||
    run.status === "running" ||
    run.status === "waiting";
  const showDuration = run.session != null || run.durationMs > 0;
  const sessionDeviceLabel = run.session
    ? run.session.deviceName ||
      (run.session.isLocalDevice ? t("automation.runs.localDevice") : "")
    : "";

  return (
    <div className="flex flex-col gap-3">
      <div className="flex items-center gap-2">
        <Badge
          variant={meta.failed ? "destructive" : "secondary"}
          className={cn("shrink-0", !meta.failed && meta.toneClass)}
        >
          {t(meta.labelKey)}
        </Badge>
        <span className="text-sm font-semibold text-foreground">
          {formatAutomationClock(run.firedAt)}
        </span>
        <span className="flex-1" />
        {run.session ? (
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="cursor-pointer"
            disabled={!run.session.openable || !onOpenSession}
            onClick={() => onOpenSession?.(run)}
          >
            <ExternalLink className="h-3.5 w-3.5" aria-hidden />
            {t("automation.runs.openSession")}
          </Button>
        ) : null}
      </div>

      <div className="grid grid-cols-[5rem_1fr] gap-x-3 gap-y-1.5 text-xs">
        <span className="text-muted-foreground">
          {t("automation.runs.trigger")}
        </span>
        <span className="text-foreground">
          {t(TRIGGER_LABEL_KEY[run.trigger])}
        </span>
        {run.session ? (
          <>
            <span className="text-muted-foreground">
              {t("automation.runs.session")}
            </span>
            <span className="truncate text-foreground">
              {run.session.title}
            </span>
            {sessionDeviceLabel ? (
              <>
                <span className="text-muted-foreground">
                  {t("automation.runs.device")}
                </span>
                <span className="text-foreground">{sessionDeviceLabel}</span>
              </>
            ) : null}
          </>
        ) : null}
        {showDuration ? (
          <>
            <span className="text-muted-foreground">
              {t("automation.runs.duration")}
            </span>
            <span className="font-mono text-foreground">
              {isInFlight ? "—" : formatAutomationDuration(run.durationMs)}
            </span>
          </>
        ) : null}
      </div>

      {run.reason ? (
        <pre
          data-selectable-text="true"
          className={cn(
            "select-text whitespace-pre-wrap break-words rounded-md bg-field-fill p-2.5 font-mono text-2xs leading-relaxed",
            meta.failed ? "text-destructive-text" : "text-muted-foreground",
          )}
        >
          {run.reason}
        </pre>
      ) : null}

      {run.items.length > 0 ? (
        <div className="flex flex-col gap-1">
          <span className="text-2xs text-muted-foreground">
            {t("automation.runs.items")}
          </span>
          {run.items.map((item, idx) => (
            <div
              key={`${item.dedupeKey}-${idx}`}
              className="flex items-center gap-2 text-xs"
            >
              <span className="truncate text-foreground">{item.title}</span>
              {item.dedupeKey ? (
                <span className="shrink-0 font-mono text-3xs text-muted-foreground">
                  {item.dedupeKey}
                </span>
              ) : null}
            </div>
          ))}
        </div>
      ) : null}

      {run.prompt ? (
        <div className="flex flex-col gap-1">
          <span className="text-2xs text-muted-foreground">
            {t("automation.runs.prompt")}
          </span>
          <pre
            data-selectable-text="true"
            className="select-text whitespace-pre-wrap break-words rounded-md bg-field-fill p-2.5 font-mono text-2xs leading-relaxed text-foreground"
          >
            {run.prompt}
          </pre>
        </div>
      ) : null}
    </div>
  );
}
