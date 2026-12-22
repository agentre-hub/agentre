import * as React from "react";
import { Bot, Loader2, Save, Timer } from "lucide-react";

import { TaskExecPills } from "../board/exec-pills";
import { TaskProjectPill } from "../board/task-form-pills";
import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import {
  fallbackPermissionModeMetaUI,
  PERMISSION_MODE_META_UI,
  type PermissionMode,
} from "../permission-mode";
import { Button } from "../ui/button";
import { Input } from "../ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../ui/select";
import { Switch } from "../ui/switch";
import { Textarea } from "../ui/textarea";
import { useTouch } from "../ui/touch";
import { AutomationSourceCard } from "./automation-source-card";
import { AutomationWebhookBlock } from "./automation-webhook-block";
import {
  AUTOMATION_TIMEZONES,
  type AutomationEditorProps,
} from "./editor-types";
import { describeAutomationCron } from "./cron-description";
import { formatAutomationClock } from "./format";
import { AutomationSectionCard } from "./section-card";

const DEFAULT_PERMISSION_MODES: readonly PermissionMode[] = Object.keys(
  PERMISSION_MODE_META_UI,
);
const INHERIT_PERMISSION_VALUE = "__inherit__";

function resolvePermissionModeLabel(mode: PermissionMode): string {
  const meta =
    PERMISSION_MODE_META_UI[mode] ?? fallbackPermissionModeMetaUI(mode);
  return meta.label;
}

/**
 * 自动化设置编辑器（桌面端与网页控制台共用，挂载于 AutomationPage 的 renderSettings 插槽）。
 * 自上而下依次呈现：名称与执行设备、触发卡（定时 + Webhook）、数据源脚本卡、调用 Agent 卡、保存按钮。
 */
export function AutomationEditor({
  draft,
  onChange,
  onSave,
  saving = false,
  busy = false,
  errors,
  execDevices,
  cronValid = true,
  timezones = AUTOMATION_TIMEZONES,
  interpreters,
  projects,
  agentOptions,
  enginePort,
  devicePort,
  modelTargetPort,
  permissionModes = DEFAULT_PERMISSION_MODES,
  defaultPermissionMode,
  webhook,
  dryRun,
  secretsEditable = true,
  nextRunAt = 0,
  lastCheckedAt = 0,
  now,
}: AutomationEditorProps) {
  const { t } = useUiTranslation();
  const [fallbackNow] = React.useState(() => Date.now());
  const currentNow = now ?? fallbackNow;

  const nameId = React.useId();
  const execDeviceId = React.useId();
  const cronId = React.useId();
  const cronHintId = React.useId();
  const timezoneId = React.useId();
  const promptId = React.useId();
  const promptRef = React.useRef<HTMLTextAreaElement | null>(null);

  const controlsDisabled = saving || busy;

  const selectedExecDevice = React.useMemo(
    () =>
      execDevices?.find(
        (device) => device.fingerprint === draft.execDeviceFingerprint,
      ) ?? null,
    [execDevices, draft.execDeviceFingerprint],
  );

  // 清单读到了、却找不到草稿里的那台：它已从账号移除。只提示，不改草稿 —— 选了一台才算改。
  const execDeviceRemoved =
    execDevices !== null &&
    draft.execDeviceFingerprint.trim() !== "" &&
    selectedExecDevice === null;

  const timezoneOptions = React.useMemo(() => {
    const current = draft.schedule.timezone.trim();
    if (!current || timezones.includes(current)) {
      return timezones;
    }
    return [current, ...timezones];
  }, [draft.schedule.timezone, timezones]);

  const triggerSubtitle = React.useMemo(() => {
    if (draft.schedule.enabled) {
      if (!cronValid) {
        return t("automation.editor.trigger.cronInvalid");
      }
      if (nextRunAt > 0) {
        return t("automation.header.nextRun", {
          time: formatAutomationClock(nextRunAt),
        });
      }
      return undefined;
    }
    if (draft.webhookEnabled) {
      return t("automation.trigger.webhook");
    }
    return t("automation.trigger.manualOnly");
  }, [draft.schedule.enabled, draft.webhookEnabled, cronValid, nextRunAt, t]);

  const cronDescription = cronValid
    ? describeAutomationCron(draft.schedule.cron, t)
    : null;

  // 清单里选着的那台说了算；没有清单（未登录）时，能填密钥的就是执行设备本身。
  const execDeviceIsLocal =
    selectedExecDevice?.isCurrent ?? (secretsEditable && !execDeviceRemoved);

  const touch = useTouch();
  const hasItemsContext =
    Boolean(draft.source?.enabled) || draft.webhookEnabled;
  const variableChips = hasItemsContext
    ? (["{{items}}", "{{itemCount}}", "{{date}}"] as const)
    : (["{{date}}"] as const);

  const insertVariableAtCaret = (token: string) => {
    const el = promptRef.current;
    const current = draft.prompt;
    const start = el?.selectionStart ?? current.length;
    const end = el?.selectionEnd ?? current.length;
    const nextPrompt = current.slice(0, start) + token + current.slice(end);
    onChange({ ...draft, prompt: nextPrompt });
    const nextPos = start + token.length;
    queueMicrotask(() => {
      const target = promptRef.current;
      if (!target) return;
      target.focus();
      target.setSelectionRange(nextPos, nextPos);
    });
  };

  return (
    <div className="flex flex-col gap-4">
      {/* 1. 名称与执行设备 */}
      <div className="flex flex-wrap items-start gap-3">
        <div className="flex min-w-60 flex-1 flex-col gap-1">
          <label htmlFor={nameId} className="text-2xs text-muted-foreground">
            {t("automation.editor.name")}
          </label>
          <Input
            id={nameId}
            value={draft.name}
            disabled={controlsDisabled}
            aria-invalid={Boolean(errors?.name)}
            onChange={(e) => onChange({ ...draft, name: e.target.value })}
          />
          {errors?.name ? (
            <p role="alert" className="text-2xs text-destructive-text">
              {errors.name}
            </p>
          ) : null}
        </div>

        {execDevices !== null ? (
          <div className="flex w-64 shrink-0 flex-col gap-1">
            <label
              htmlFor={execDeviceId}
              className="text-2xs text-muted-foreground"
            >
              {t("automation.editor.execDevice")}
            </label>
            <Select
              value={execDeviceRemoved ? "" : draft.execDeviceFingerprint}
              disabled={controlsDisabled || execDevices.length === 0}
              onValueChange={(value) =>
                onChange({ ...draft, execDeviceFingerprint: value })
              }
            >
              <SelectTrigger
                id={execDeviceId}
                aria-label={t("automation.editor.execDevice")}
                aria-invalid={Boolean(errors?.execDevice)}
              >
                <SelectValue
                  placeholder={t("automation.editor.execDevicePlaceholder")}
                />
              </SelectTrigger>
              <SelectContent>
                {execDevices.map((device) => (
                  <SelectItem
                    key={device.fingerprint}
                    value={device.fingerprint}
                  >
                    <span className="flex items-center gap-1.5">
                      <span
                        className={cn(
                          "h-1.5 w-1.5 shrink-0 rounded-full",
                          device.online
                            ? "bg-status-running"
                            : "bg-muted-foreground/40",
                        )}
                        aria-hidden
                      />
                      <span className="truncate">{device.name}</span>
                      <span className="text-3xs text-muted-foreground">
                        {device.online
                          ? t("automation.editor.deviceOnline")
                          : t("statusName.offline")}
                      </span>
                    </span>
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            {errors?.execDevice ? (
              <p role="alert" className="text-2xs text-destructive-text">
                {errors.execDevice}
              </p>
            ) : execDeviceRemoved ? (
              <p className="text-2xs text-status-waiting-text">
                {t("automation.editor.execDeviceRemovedHint")}
              </p>
            ) : null}
          </div>
        ) : null}
      </div>

      {/* 2. 触发卡（定时 + Webhook） */}
      <AutomationSectionCard
        icon={Timer}
        title={t("automation.editor.trigger.title")}
        subtitle={triggerSubtitle}
      >
        <div className="flex flex-col gap-2.5">
          <div className="flex items-center justify-between gap-2">
            <span className="text-xs font-medium text-foreground">
              {t("automation.trigger.schedule")}
            </span>
            <Switch
              checked={draft.schedule.enabled}
              disabled={controlsDisabled}
              aria-label={t("automation.trigger.schedule")}
              onCheckedChange={(enabled) =>
                onChange({
                  ...draft,
                  schedule: { ...draft.schedule, enabled },
                })
              }
            />
          </div>

          {draft.schedule.enabled ? (
            <div className="flex flex-wrap items-start gap-3">
              <div className="flex flex-col gap-1">
                <label
                  htmlFor={cronId}
                  className="text-2xs text-muted-foreground"
                >
                  {t("automation.editor.trigger.cron")}
                </label>
                <Input
                  id={cronId}
                  value={draft.schedule.cron}
                  disabled={controlsDisabled}
                  aria-invalid={Boolean(errors?.cron) || !cronValid}
                  aria-describedby={
                    cronDescription && !errors?.cron ? cronHintId : undefined
                  }
                  onChange={(e) =>
                    onChange({
                      ...draft,
                      schedule: { ...draft.schedule, cron: e.target.value },
                    })
                  }
                  className="w-44 font-mono text-xs"
                />
                {errors?.cron ? (
                  <p role="alert" className="text-2xs text-destructive-text">
                    {errors.cron}
                  </p>
                ) : cronDescription ? (
                  <p
                    id={cronHintId}
                    className="w-44 text-2xs text-muted-foreground"
                  >
                    {cronDescription.text}
                  </p>
                ) : null}
              </div>

              <div className="flex flex-col gap-1">
                <label
                  htmlFor={timezoneId}
                  className="text-2xs text-muted-foreground"
                >
                  {t("automation.editor.trigger.timezone")}
                </label>
                <Select
                  value={draft.schedule.timezone}
                  disabled={controlsDisabled}
                  onValueChange={(timezone) =>
                    onChange({
                      ...draft,
                      schedule: { ...draft.schedule, timezone },
                    })
                  }
                >
                  <SelectTrigger
                    id={timezoneId}
                    className="w-48"
                    aria-label={t("automation.editor.trigger.timezone")}
                    aria-invalid={Boolean(errors?.timezone)}
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {timezoneOptions.map((tz) => (
                      <SelectItem key={tz} value={tz}>
                        {tz}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                {errors?.timezone ? (
                  <p role="alert" className="text-2xs text-destructive-text">
                    {errors.timezone}
                  </p>
                ) : null}
              </div>
            </div>
          ) : null}
        </div>

        <AutomationWebhookBlock
          enabled={draft.webhookEnabled}
          onEnabledChange={(webhookEnabled) =>
            onChange({ ...draft, webhookEnabled })
          }
          webhook={webhook}
          disabled={controlsDisabled}
        />
      </AutomationSectionCard>

      {/* 3. 数据源脚本卡 */}
      <AutomationSourceCard
        source={draft.source}
        onChange={(source) => onChange({ ...draft, source })}
        interpreters={interpreters}
        dryRun={dryRun}
        secretsEditable={secretsEditable}
        execDeviceName={selectedExecDevice?.name}
        execDeviceIsLocal={execDeviceIsLocal}
        lastCheckedAt={lastCheckedAt}
        now={currentNow}
        errors={errors}
        disabled={controlsDisabled}
      />

      {/* 4. 调用 Agent 卡 */}
      <AutomationSectionCard
        icon={Bot}
        title={t("automation.editor.agent.title")}
        subtitle={t("automation.editor.agent.subtitle")}
      >
        <div className="flex flex-wrap items-center gap-1.5">
          <TaskProjectPill
            projectId={draft.projectId}
            projects={projects}
            disabled={controlsDisabled}
            onChange={(projectId) => onChange({ ...draft, projectId })}
          />
          <TaskExecPills
            agentId={draft.agentId}
            projectId={draft.projectId}
            engineProfileId={draft.engineProfileId}
            agentOptions={agentOptions}
            disabled={controlsDisabled}
            onAgentChange={(agentId) => onChange({ ...draft, agentId })}
            enginePort={enginePort}
            devicePort={devicePort}
            modelTargetPort={modelTargetPort}
          />
          <span className="flex-1" />
          <Select
            value={draft.permissionMode || INHERIT_PERMISSION_VALUE}
            disabled={controlsDisabled}
            onValueChange={(value) =>
              onChange({
                ...draft,
                permissionMode: value === INHERIT_PERMISSION_VALUE ? "" : value,
              })
            }
          >
            <SelectTrigger
              className="h-7 w-56 text-2xs"
              aria-label={t("permissionMode.heading")}
              aria-invalid={Boolean(errors?.permissionMode)}
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={INHERIT_PERMISSION_VALUE}>
                {defaultPermissionMode
                  ? t("automation.editor.agent.permissionFollowWithMode", {
                      mode: resolvePermissionModeLabel(defaultPermissionMode),
                    })
                  : t("automation.editor.agent.permissionFollow")}
              </SelectItem>
              {permissionModes.map((mode) => (
                <SelectItem key={mode} value={mode}>
                  {resolvePermissionModeLabel(mode)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>

        {errors?.agent ? (
          <p role="alert" className="text-2xs text-destructive-text">
            {errors.agent}
          </p>
        ) : null}
        {errors?.permissionMode ? (
          <p role="alert" className="text-2xs text-destructive-text">
            {errors.permissionMode}
          </p>
        ) : null}

        <div className="flex flex-col gap-1">
          <label htmlFor={promptId} className="text-2xs text-muted-foreground">
            {t("automation.editor.agent.prompt")}
          </label>
          <Textarea
            ref={promptRef}
            id={promptId}
            value={draft.prompt}
            disabled={controlsDisabled}
            aria-invalid={Boolean(errors?.prompt)}
            onChange={(e) => onChange({ ...draft, prompt: e.target.value })}
            className="min-h-32 rounded-md text-xs leading-relaxed"
          />
          {errors?.prompt ? (
            <p role="alert" className="text-2xs text-destructive-text">
              {errors.prompt}
            </p>
          ) : null}
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          {variableChips.map((token) => (
            <button
              key={token}
              type="button"
              disabled={controlsDisabled}
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => insertVariableAtCaret(token)}
              className={cn(
                "cursor-pointer rounded-full bg-button-fill px-2 py-0.5 font-mono text-3xs text-muted-foreground transition-colors hover:bg-button-fill-hover hover:text-foreground focus-visible:focus-outline disabled:cursor-not-allowed disabled:opacity-50",
                touch && "min-h-11 px-3 text-xs",
              )}
            >
              {token}
            </button>
          ))}
        </div>
      </AutomationSectionCard>

      {/* 5. 表单级错误与保存按钮 */}
      {errors?.form ? (
        <p role="alert" className="text-xs text-destructive-text">
          {errors.form}
        </p>
      ) : null}

      <div className="flex justify-end">
        <Button
          type="button"
          className="cursor-pointer"
          disabled={controlsDisabled}
          onClick={onSave}
        >
          {saving ? (
            <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden />
          ) : (
            <Save className="h-3.5 w-3.5" aria-hidden />
          )}
          {saving ? t("common.saving") : t("common.save")}
        </Button>
      </div>
    </div>
  );
}
