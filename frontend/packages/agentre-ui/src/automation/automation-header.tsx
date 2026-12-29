import * as React from "react";
import {
  Loader2,
  MoreHorizontal,
  Play,
  Power,
  PowerOff,
  Save,
  Trash2,
} from "lucide-react";

import { useUiTranslation } from "../i18n";
import { formatRelativeTime } from "../lib/relative-time";
import { cn } from "../lib/utils";
import { AgentAvatar } from "../ui/agent-avatar";
import { Badge } from "../ui/badge";
import { Button } from "../ui/button";
import { useTouch } from "../ui/touch";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";
import {
  formatAutomationClock,
  formatAutomationTriggerSummary,
  RUN_STATUS_META,
} from "./format";
import type { AutomationView } from "./types";

export interface AutomationHeaderProps {
  automation: AutomationView;
  persisted: boolean;
  dirty: boolean;
  running: boolean;
  busy: boolean;
  canRunNow: boolean;
  now: number;
  /** 宿主页头已写着名称：不再重复头像与名称。 */
  hideTitle?: boolean;
  saving?: boolean;
  onSave?: () => void;
  onRunNow: () => void;
  onToggle: (id: string, nextEnabled: boolean) => void;
  onRequestDelete: (automation: AutomationView) => void;
}

/** 详情区头部：Agent 头像、名称、状态徽标（仅停用/运行中/等你处理）、副行与操作按钮。 */
export function AutomationHeader({
  automation,
  persisted,
  dirty,
  running,
  busy,
  canRunNow,
  now,
  hideTitle = false,
  saving = false,
  onSave,
  onRunNow,
  onToggle,
  onRequestDelete,
}: AutomationHeaderProps) {
  const { t } = useUiTranslation();
  const touch = useTouch();
  const triggerSummary = formatAutomationTriggerSummary(automation, t);
  const lastMeta = automation.lastRun
    ? RUN_STATUS_META[automation.lastRun.status]
    : null;

  const showStatusBadge =
    !automation.enabled ||
    automation.lastRun?.status === "running" ||
    automation.lastRun?.status === "waiting";

  const statusBadge = !showStatusBadge ? null : !automation.enabled ? (
    <Badge variant="secondary" className="shrink-0 font-mono text-3xs">
      {t("automation.status.disabled")}
    </Badge>
  ) : lastMeta ? (
    <Badge
      variant="secondary"
      className={cn("shrink-0 font-mono text-3xs", lastMeta.toneClass)}
    >
      {t(lastMeta.labelKey)}
    </Badge>
  ) : null;

  const showSave = onSave !== undefined && (dirty || !persisted);
  const runHintId = React.useId();
  // 运行中、保存中按钮上已有转圈，只有「还缺名称」需要说出来。
  const needsName =
    !canRunNow && !running && !busy && !saving && automation.name.trim() === "";

  const showNextRun =
    automation.enabled &&
    automation.schedule.enabled &&
    automation.schedule.nextRunAt > 0;

  const execDevice = automation.execDevice;
  const showExecDevice = execDevice != null && !execDevice.isCurrent;
  // 名字为空且不是本机：清单里没有它，这台自动化的定时 / Webhook / 远程运行没人跑。
  const execDeviceRemoved =
    showExecDevice && (execDevice.name ?? "").trim() === "";

  return (
    // 标题那组有最小宽度，放不下时按钮整组换到下一行，而不是把名称压成竖排。
    <div className="flex flex-wrap items-center gap-x-3.5 gap-y-2.5 px-4 py-4 sm:px-7">
      <div className="flex min-w-[min(100%,16rem)] flex-1 items-start gap-3.5">
        {hideTitle ? null : (
          <AgentAvatar
            size="lg"
            color={automation.agent?.color}
            name={automation.agent?.name ?? ""}
            iconKey={automation.agent?.iconKey}
            avatarDataUrl={automation.agent?.avatarDataUrl}
            className="h-11 w-11 shrink-0 rounded-lg"
          />
        )}
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          {hideTitle ? null : (
            <div className="flex items-center gap-2">
              <span className="truncate text-lg font-semibold text-foreground">
                {automation.name || t("automation.untitled")}
              </span>
              {statusBadge}
            </div>
          )}
          <div
            className={cn(
              "flex flex-wrap items-center text-muted-foreground",
              touch
                ? "gap-x-1.5 gap-y-0.5 text-xs"
                : "gap-2 font-mono text-3xs",
            )}
          >
            {hideTitle ? statusBadge : null}
            <span>{triggerSummary}</span>
            {showNextRun ? (
              <>
                <span aria-hidden>·</span>
                <span>
                  {t("automation.header.nextRun", {
                    time: formatAutomationClock(automation.schedule.nextRunAt),
                  })}
                </span>
              </>
            ) : null}
            {automation.lastRun && lastMeta ? (
              <>
                <span aria-hidden>·</span>
                <span>
                  {t("automation.header.lastRun", {
                    time: formatRelativeTime(automation.lastRun.at, now, t),
                    status: t(lastMeta.labelKey),
                  })}
                </span>
              </>
            ) : null}
            {showExecDevice && execDevice ? (
              <>
                <span aria-hidden>·</span>
                <span
                  className={cn(
                    execDeviceRemoved && "text-status-waiting-text",
                  )}
                >
                  {execDeviceRemoved
                    ? t("automation.header.execDeviceRemoved")
                    : t("automation.header.execOn", {
                        device: execDevice.name,
                      })}
                </span>
              </>
            ) : null}
          </div>
        </div>
      </div>
      <div className="flex max-w-full flex-col gap-1">
        <div className="flex flex-wrap items-center gap-2">
          {showSave ? (
            <Button
              type="button"
              size="sm"
              className="cursor-pointer"
              onClick={onSave}
              disabled={saving || busy || running}
            >
              {saving ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden />
              ) : (
                <Save className="h-3.5 w-3.5" aria-hidden />
              )}
              {saving ? t("common.saving") : t("common.save")}
            </Button>
          ) : null}
          <Button
            type="button"
            variant={showSave ? "outline" : "default"}
            size="sm"
            className="cursor-pointer"
            onClick={onRunNow}
            disabled={!canRunNow}
            aria-describedby={needsName ? runHintId : undefined}
          >
            {running ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden />
            ) : (
              <Play className="h-3.5 w-3.5" aria-hidden />
            )}
            {dirty
              ? t("automation.header.saveAndRun")
              : t("automation.header.runNow")}
          </Button>
          {persisted ? (
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="cursor-pointer"
              onClick={() => onToggle(automation.id, !automation.enabled)}
              disabled={busy}
            >
              {automation.enabled ? (
                <PowerOff className="h-3.5 w-3.5" aria-hidden />
              ) : (
                <Power className="h-3.5 w-3.5" aria-hidden />
              )}
              {automation.enabled
                ? t("automation.header.disable")
                : t("automation.header.enable")}
            </Button>
          ) : null}
          {persisted ? (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  type="button"
                  variant="outline"
                  size="icon-sm"
                  className="cursor-pointer"
                  aria-label={t("automation.header.more")}
                  disabled={busy}
                >
                  <MoreHorizontal className="h-4 w-4" aria-hidden />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem
                  className="cursor-pointer text-destructive-text"
                  onSelect={() => onRequestDelete(automation)}
                >
                  <Trash2 className="mr-2 h-3.5 w-3.5" aria-hidden />
                  {t("common.delete")}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          ) : null}
        </div>
        {needsName ? (
          <p id={runHintId} className="text-2xs text-muted-foreground">
            {t("automation.header.runNeedsName")}
          </p>
        ) : null}
      </div>
    </div>
  );
}
