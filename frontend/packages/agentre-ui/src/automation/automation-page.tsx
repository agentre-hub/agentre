import * as React from "react";
import { Loader2, Plus } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Badge } from "../ui/badge";
import { Button } from "../ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "../ui/dialog";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "../ui/segmented-control";
import { AutomationHeader } from "./automation-header";
import { AutomationRunsTab, HIDDEN_WHEN_NARROW } from "./automation-runs-tab";
import { AutomationSidebar } from "./automation-sidebar";
import { AutomationFailureNotice } from "./failure-notice";
import { formatAutomationTriggerSummary } from "./format";
import type {
  AutomationPageProps,
  AutomationTab,
  AutomationView,
} from "./types";

/**
 * 自动化页共享外壳（桌面端与网页控制台共用）。
 * 只负责呈现与交互意图分发；数据拉取、保存、路由与未保存拦截由各自宿主持有。
 */
export function AutomationPage({
  loadState,
  loadError,
  onRetryLoad,
  automations,
  selectedId,
  activeAutomation,
  query,
  onQueryChange,
  onCreate,
  onSelect,
  onRunNow,
  onSave,
  onToggle,
  onDelete,
  onOpenSession,
  tab,
  onTabChange,
  runs,
  renderSettings,
  runId,
  onRunIdChange,
  hideRunBack = false,
  hideListHeader = false,
  hideDetailTitle = false,
  dirty = false,
  saving = false,
  running = false,
  busy = false,
  canRunNow,
  discardConfirm,
  now,
}: AutomationPageProps) {
  const { t } = useUiTranslation();
  const [deleteTarget, setDeleteTarget] = React.useState<AutomationView | null>(
    null,
  );
  const [fallbackNow, setFallbackNow] = React.useState(() => Date.now());
  React.useEffect(() => {
    if (now !== undefined) return;
    const timer = window.setInterval(() => setFallbackNow(Date.now()), 30_000);
    return () => window.clearInterval(timer);
  }, [now]);
  const currentNow = now ?? fallbackNow;

  const filtered = React.useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return automations;
    return automations.filter((item) => {
      const haystack = [
        item.name,
        item.schedule.cron,
        formatAutomationTriggerSummary(item, t),
        item.agent?.name ?? "",
      ]
        .join(" ")
        .toLowerCase();
      return haystack.includes(q);
    });
  }, [automations, query, t]);

  const selectedFromList = React.useMemo(
    () =>
      selectedId != null
        ? (automations.find((item) => item.id === selectedId) ?? null)
        : null,
    [automations, selectedId],
  );
  const active = activeAutomation ?? selectedFromList;
  const persisted =
    active != null && automations.some((item) => item.id === active.id);
  const effectiveCanRunNow =
    !saving &&
    (canRunNow ??
      (!running &&
        !busy &&
        active != null &&
        (dirty ? active.name.trim().length > 0 : persisted)));

  // 自己管时连同所属自动化一起记：换一条看，打开的记录随之作废。
  const [ownRun, setOwnRun] = React.useState<{
    automationId: string;
    runId: string | null;
  } | null>(null);
  const activeId = active?.id;
  const ownRunId = ownRun?.automationId === activeId ? ownRun?.runId : null;
  const pickedRunId = runId !== undefined ? runId : ownRunId;
  // 打开的那条可能在刷新后消失：窄容器里要退回列表，而不是换成另一条的详情。
  const openRun =
    runs.status === "ready" && pickedRunId != null
      ? (runs.items.find((run) => run.id === pickedRunId) ?? null)
      : null;
  const handleRunIdChange = (next: string | null) => {
    if (activeId !== undefined) {
      setOwnRun({ automationId: activeId, runId: next });
    }
    onRunIdChange?.(next);
  };
  const runFillsNarrow = tab === "runs" && openRun !== null;

  if (loadState === "loading") {
    return (
      <div className="flex h-full min-w-0 flex-1 items-center justify-center gap-2 text-sm text-muted-foreground">
        <Loader2 className="h-4 w-4 animate-spin" aria-hidden />
        {t("automation.loading")}
      </div>
    );
  }

  if (loadState === "failed") {
    return (
      <div className="flex h-full min-w-0 flex-1 items-center justify-center p-6">
        <AutomationFailureNotice
          title={t("automation.loadFailed")}
          error={loadError}
          onRetry={onRetryLoad}
        />
      </div>
    );
  }

  return (
    <div className="flex h-full min-h-0 min-w-0 flex-1">
      <AutomationSidebar
        automations={automations}
        filtered={filtered}
        query={query}
        selectedId={selectedId}
        dirty={dirty}
        hideHeader={hideListHeader}
        onQueryChange={onQueryChange}
        onSelect={onSelect}
        onCreate={onCreate}
      />

      <main
        className={cn(
          "content-sheet @container/automation flex min-w-0 flex-1 flex-col",
          // 手机整页：没有外框可浮，铺满。
          hideDetailTitle && "m-0 rounded-none shadow-none",
        )}
      >
        {!active ? (
          <div className="flex flex-1 flex-col items-center justify-center gap-2 text-sm text-muted-foreground">
            <p>{t("automation.list.empty")}</p>
            <Button
              type="button"
              size="sm"
              className="cursor-pointer"
              onClick={onCreate}
            >
              <Plus className="h-3.5 w-3.5" aria-hidden />
              {t("automation.list.create")}
            </Button>
          </div>
        ) : (
          <>
            <div className={cn(runFillsNarrow && HIDDEN_WHEN_NARROW)}>
              <AutomationHeader
                automation={active}
                persisted={persisted}
                dirty={dirty}
                running={running}
                busy={busy}
                canRunNow={effectiveCanRunNow}
                now={currentNow}
                hideTitle={hideDetailTitle}
                saving={saving}
                onSave={onSave}
                onRunNow={onRunNow}
                onToggle={onToggle}
                onRequestDelete={setDeleteTarget}
              />
            </div>

            <div
              className={cn(
                "px-4 pt-3 sm:px-7",
                runFillsNarrow && HIDDEN_WHEN_NARROW,
              )}
            >
              <SegmentedControl
                value={tab}
                onValueChange={(next) => onTabChange(next as AutomationTab)}
                aria-label={t("automation.title")}
              >
                <SegmentedControlItem
                  value="settings"
                  className="cursor-pointer"
                >
                  {t("automation.tabs.settings")}
                </SegmentedControlItem>
                <SegmentedControlItem value="runs" className="cursor-pointer">
                  {t("automation.tabs.runs")}
                  {runs.items.length > 0 ? (
                    <Badge variant="secondary" className="font-mono text-3xs">
                      {runs.items.length}
                    </Badge>
                  ) : null}
                </SegmentedControlItem>
              </SegmentedControl>
            </div>

            <div className="min-h-0 flex-1 overflow-y-auto px-4 py-5 sm:px-7">
              {tab === "settings" ? (
                renderSettings(active)
              ) : (
                <AutomationRunsTab
                  key={active.id}
                  runs={runs}
                  now={currentNow}
                  openRun={openRun}
                  onOpenRunChange={handleRunIdChange}
                  hideBack={hideRunBack}
                  onOpenSession={onOpenSession}
                />
              )}
            </div>
          </>
        )}
      </main>

      <Dialog
        open={deleteTarget != null}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t("automation.deleteDialog.title")}</DialogTitle>
            <DialogDescription>
              {t("automation.deleteDialog.description", {
                name: deleteTarget?.name || t("automation.untitled"),
              })}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              className="cursor-pointer"
              onClick={() => setDeleteTarget(null)}
            >
              {t("common.cancel")}
            </Button>
            <Button
              type="button"
              variant="destructive"
              className="cursor-pointer"
              onClick={() => {
                if (!deleteTarget) return;
                const targetId = deleteTarget.id;
                setDeleteTarget(null);
                onDelete(targetId);
              }}
            >
              {t("common.delete")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog
        open={Boolean(discardConfirm?.open)}
        onOpenChange={(open) => {
          if (!open) discardConfirm?.onCancel();
        }}
      >
        <DialogContent showCloseButton={false} aria-describedby={undefined}>
          <DialogHeader>
            <DialogTitle>
              {t("automation.discardDialog.title", {
                name:
                  discardConfirm?.name ||
                  active?.name ||
                  t("automation.untitled"),
              })}
            </DialogTitle>
          </DialogHeader>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              className="cursor-pointer"
              onClick={() => discardConfirm?.onCancel()}
            >
              {t("automation.discardDialog.keep")}
            </Button>
            <Button
              type="button"
              variant="destructive"
              className="cursor-pointer"
              onClick={() => discardConfirm?.onConfirm()}
            >
              {t("automation.discardDialog.confirm")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
