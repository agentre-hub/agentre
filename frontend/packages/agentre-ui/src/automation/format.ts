import type { LucideIcon } from "lucide-react";
import {
  AlertTriangle,
  CheckCircle2,
  Clock,
  Loader2,
  MinusCircle,
  SkipForward,
  Square,
  XCircle,
} from "lucide-react";

import { formatAutomationSchedule } from "./cron-description";
import type {
  AutomationRunStatus,
  AutomationTrigger,
  AutomationView,
} from "./types";

export type AutomationTranslate = (
  key: string,
  options?: Record<string, unknown>,
) => string;

/** 触发时间短格式：`MM-DD HH:mm`（本地时区）。 */
export function formatAutomationClock(ms: number): string {
  if (!ms) return "—";
  const d = new Date(ms);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** 运行耗时格式化：`—` / `<1s` / `38s` / `2m 5s` / `26h 4m`（避免进位后出现 60）。 */
export function formatAutomationDuration(ms: number): string {
  if (!ms || ms <= 0) return "—";
  const totalSeconds = Math.round(ms / 1_000);
  if (totalSeconds < 1) return "<1s";
  if (totalSeconds < 60) return `${totalSeconds}s`;
  if (totalSeconds < 3_600) {
    return `${Math.floor(totalSeconds / 60)}m ${totalSeconds % 60}s`;
  }
  const totalMinutes = Math.round(totalSeconds / 60);
  return `${Math.floor(totalMinutes / 60)}h ${totalMinutes % 60}m`;
}

/**
 * 触发摘要：定时说明、「Webhook」或二者组合；都未启用时给中性的「仅手动」。
 */
export function formatAutomationTriggerSummary(
  automation: Pick<AutomationView, "schedule" | "webhookEnabled">,
  t: AutomationTranslate,
): string {
  const parts: string[] = [];
  if (automation.schedule.enabled && automation.schedule.cron.trim()) {
    parts.push(
      formatAutomationSchedule(
        automation.schedule.cron,
        automation.schedule.timezone,
        t,
      ),
    );
  }
  if (automation.webhookEnabled) {
    parts.push(t("automation.trigger.webhook"));
  }
  if (parts.length === 0) {
    return t("automation.trigger.manualOnly");
  }
  return parts.join(" · ");
}

export interface RunStatusMeta {
  labelKey: string;
  dotClass: string;
  icon: LucideIcon;
  toneClass: string;
  failed: boolean;
  spin?: boolean;
}

/**
 * 运行状态的视觉与文案映射（规格「左栏」）：
 * - waiting: 黄
 * - running: 绿
 * - failed / script_failed / dispatch_failed / expired: 红
 * - 其余（含 queued）: 灰
 */
export const RUN_STATUS_META: Record<AutomationRunStatus, RunStatusMeta> = {
  queued: {
    labelKey: "automation.status.queued",
    dotClass: "bg-muted-foreground/40",
    icon: Clock,
    toneClass: "text-muted-foreground",
    failed: false,
  },
  running: {
    labelKey: "automation.status.running",
    dotClass: "bg-status-running",
    icon: Loader2,
    toneClass: "text-status-running-text",
    failed: false,
    spin: true,
  },
  waiting: {
    labelKey: "automation.status.waiting",
    dotClass: "bg-status-waiting",
    icon: AlertTriangle,
    toneClass: "text-status-waiting-text",
    failed: false,
  },
  completed: {
    labelKey: "automation.status.completed",
    dotClass: "bg-muted-foreground/40",
    icon: CheckCircle2,
    toneClass: "text-muted-foreground",
    failed: false,
  },
  failed: {
    labelKey: "automation.status.failed",
    dotClass: "bg-status-error",
    icon: XCircle,
    toneClass: "text-destructive-text",
    failed: true,
  },
  stopped: {
    labelKey: "automation.status.stopped",
    dotClass: "bg-muted-foreground/40",
    icon: Square,
    toneClass: "text-muted-foreground",
    failed: false,
  },
  skipped: {
    labelKey: "automation.status.skipped",
    dotClass: "bg-muted-foreground/40",
    icon: SkipForward,
    toneClass: "text-muted-foreground",
    failed: false,
  },
  no_items: {
    labelKey: "automation.status.no_items",
    dotClass: "bg-muted-foreground/40",
    icon: MinusCircle,
    toneClass: "text-muted-foreground",
    failed: false,
  },
  script_failed: {
    labelKey: "automation.status.script_failed",
    dotClass: "bg-status-error",
    icon: XCircle,
    toneClass: "text-destructive-text",
    failed: true,
  },
  dispatch_failed: {
    labelKey: "automation.status.dispatch_failed",
    dotClass: "bg-status-error",
    icon: XCircle,
    toneClass: "text-destructive-text",
    failed: true,
  },
  expired: {
    labelKey: "automation.status.expired",
    dotClass: "bg-status-error",
    icon: XCircle,
    toneClass: "text-destructive-text",
    failed: true,
  },
};

export const TRIGGER_LABEL_KEY: Record<AutomationTrigger, string> = {
  schedule: "automation.trigger.schedule",
  manual: "automation.trigger.manual",
  remote: "automation.trigger.remote",
  webhook: "automation.trigger.webhook",
};
