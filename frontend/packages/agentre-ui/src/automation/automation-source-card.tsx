import * as React from "react";
import {
  AlertCircle,
  Database,
  FlaskConical,
  KeyRound,
  Loader2,
  Plus,
  Trash2,
} from "lucide-react";

import { useUiTranslation } from "../i18n";
import { formatRelativeTime } from "../lib/relative-time";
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
import { AutomationDryRunCard } from "./automation-dry-run-card";
import type {
  AutomationDryRunPort,
  AutomationDryRunResult,
  AutomationEnvRow,
  AutomationFieldErrors,
  AutomationInterpreterOption,
  AutomationSourceDraft,
} from "./editor-types";
import { AutomationSectionCard } from "./section-card";

export interface AutomationSourceCardProps {
  source: AutomationSourceDraft | null;
  onChange: (next: AutomationSourceDraft | null) => void;
  interpreters: AutomationInterpreterOption[];
  dryRun: AutomationDryRunPort;
  secretsEditable: boolean;
  execDeviceName?: string;
  /** 执行设备就是正在用的这台：缺的密钥直接在这里填，不必指向别处。 */
  execDeviceIsLocal: boolean;
  lastCheckedAt?: number;
  now: number;
  errors?: AutomationFieldErrors;
  disabled?: boolean;
}

/**
 * 数据源脚本卡片：
 * - 关闭时仅渲染标题行，副标题「未启用」；
 * - 开启时展示解释器（未安装禁用）、二进制路径、脚本、环境变量与试运行。
 */
export function AutomationSourceCard({
  source,
  onChange,
  interpreters,
  dryRun,
  secretsEditable,
  execDeviceName,
  execDeviceIsLocal,
  lastCheckedAt = 0,
  now,
  errors,
  disabled = false,
}: AutomationSourceCardProps) {
  const { t } = useUiTranslation();
  const interpreterId = React.useId();
  const commandPathId = React.useId();
  const scriptId = React.useId();

  const enabled = Boolean(source?.enabled);
  const dryRunCardRef = React.useRef<HTMLDivElement | null>(null);
  // 只有用户点击「试运行」启动的那一次结束后，才把结果块滚进视口；挂载、切自动化、
  // 切页签与无关重渲染都不主动滚。
  const pendingDryRunScrollRef = React.useRef(false);
  const dryRunResultBeforeStartRef = React.useRef<
    AutomationDryRunResult | null | undefined
  >(undefined);
  const dryRunSawRunningRef = React.useRef(false);

  const handleDryRunClick = () => {
    pendingDryRunScrollRef.current = true;
    dryRunResultBeforeStartRef.current = dryRun.result;
    dryRunSawRunningRef.current = false;
    void dryRun.onRun();
  };

  React.useEffect(() => {
    if (!enabled) {
      pendingDryRunScrollRef.current = false;
      dryRunSawRunningRef.current = false;
      return;
    }
    if (!pendingDryRunScrollRef.current) return;
    if (dryRun.running) {
      dryRunSawRunningRef.current = true;
      return;
    }
    const hasNewResult =
      dryRun.result != null &&
      dryRun.result !== dryRunResultBeforeStartRef.current;
    if (hasNewResult) {
      pendingDryRunScrollRef.current = false;
      dryRunSawRunningRef.current = false;
      const reduceMotion =
        typeof window !== "undefined" &&
        Boolean(
          window.matchMedia?.("(prefers-reduced-motion: reduce)")?.matches,
        );
      dryRunCardRef.current?.scrollIntoView?.({
        block: "nearest",
        behavior: reduceMotion ? "auto" : "smooth",
      });
      return;
    }
    if (dryRunSawRunningRef.current) {
      pendingDryRunScrollRef.current = false;
      dryRunSawRunningRef.current = false;
    }
  }, [enabled, dryRun.running, dryRun.result]);

  const interpreterOptions = React.useMemo(() => {
    if (!source || !source.interpreter) return interpreters;
    if (
      interpreters.length === 0 ||
      interpreters.some((opt) => opt.key === source.interpreter)
    ) {
      return interpreters;
    }
    return [
      { key: source.interpreter, path: "", installed: false },
      ...interpreters,
    ];
  }, [interpreters, source]);

  const selectedInterpreter =
    enabled && source
      ? interpreterOptions.find((opt) => opt.key === source.interpreter)
      : undefined;

  const subtitle =
    enabled && source
      ? t("automation.editor.source.subtitleChecked", {
          interpreter: source.interpreter,
          time: formatRelativeTime(lastCheckedAt, now, t),
        })
      : t("automation.editor.source.disabled");

  const handleToggle = (nextEnabled: boolean) => {
    if (!nextEnabled) {
      onChange(source ? { ...source, enabled: false } : null);
      return;
    }
    const defaultInterpreter =
      interpreters.find((opt) => opt.installed)?.key ??
      interpreters[0]?.key ??
      "bash";
    if (source) {
      onChange({
        ...source,
        enabled: true,
        interpreter: source.interpreter || defaultInterpreter,
      });
      return;
    }
    onChange({
      enabled: true,
      interpreter: defaultInterpreter,
      commandPath: "",
      script: "",
      env: [],
    });
  };

  const updateEnv = (nextEnv: AutomationEnvRow[]) => {
    if (!source) return;
    onChange({ ...source, env: nextEnv });
  };

  const updateEnvRow = (index: number, patch: Partial<AutomationEnvRow>) => {
    if (!source) return;
    updateEnv(
      source.env.map((row, i) => (i === index ? { ...row, ...patch } : row)),
    );
  };

  return (
    <AutomationSectionCard
      icon={Database}
      title={t("automation.editor.source.title")}
      subtitle={subtitle}
      action={
        <div className="flex items-center gap-2">
          {enabled ? (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="h-7 cursor-pointer font-mono text-2xs"
              disabled={
                disabled || !dryRun.available || Boolean(dryRun.running)
              }
              title={!dryRun.available ? dryRun.unavailableReason : undefined}
              onClick={handleDryRunClick}
            >
              {dryRun.running ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden />
              ) : (
                <FlaskConical className="h-3.5 w-3.5" aria-hidden />
              )}
              {t("automation.editor.source.dryRun")}
            </Button>
          ) : null}
          <Switch
            checked={enabled}
            disabled={disabled}
            aria-label={t("automation.editor.source.title")}
            onCheckedChange={handleToggle}
          />
        </div>
      }
    >
      {enabled && source ? (
        <>
          {!dryRun.available && dryRun.unavailableReason ? (
            <p className="text-2xs text-muted-foreground">
              {dryRun.unavailableReason}
            </p>
          ) : null}

          <div className="flex flex-wrap items-start gap-3">
            <div className="flex flex-col gap-1">
              <label
                htmlFor={interpreterId}
                className="text-2xs text-muted-foreground"
              >
                {t("automation.editor.source.interpreter")}
              </label>
              <Select
                value={source.interpreter}
                disabled={disabled}
                onValueChange={(value) =>
                  onChange({ ...source, interpreter: value })
                }
              >
                <SelectTrigger
                  id={interpreterId}
                  className="w-40"
                  aria-label={t("automation.editor.source.interpreter")}
                  aria-invalid={Boolean(errors?.interpreter)}
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {interpreterOptions.map((opt) => (
                    <SelectItem
                      key={opt.key}
                      value={opt.key}
                      disabled={!opt.installed}
                    >
                      {opt.installed
                        ? opt.key
                        : t(
                            "automation.editor.source.interpreterNotInstalled",
                            {
                              key: opt.key,
                            },
                          )}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              {errors?.interpreter ? (
                <p role="alert" className="text-2xs text-destructive-text">
                  {errors.interpreter}
                </p>
              ) : null}
            </div>

            <div className="flex flex-col gap-1">
              <label
                htmlFor={commandPathId}
                className="text-2xs text-muted-foreground"
              >
                {t("automation.editor.source.commandPath")}
              </label>
              <Input
                id={commandPathId}
                value={source.commandPath}
                disabled={disabled}
                onChange={(e) =>
                  onChange({ ...source, commandPath: e.target.value })
                }
                placeholder={
                  selectedInterpreter?.path
                    ? t("automation.editor.source.commandPathAuto", {
                        path: selectedInterpreter.path,
                      })
                    : t("automation.editor.source.commandPathPlaceholder")
                }
                aria-invalid={Boolean(errors?.commandPath)}
                className="w-72 font-mono text-xs"
              />
              {errors?.commandPath ? (
                <p role="alert" className="text-2xs text-destructive-text">
                  {errors.commandPath}
                </p>
              ) : null}
            </div>
          </div>

          <div className="flex flex-col gap-1">
            <label
              htmlFor={scriptId}
              className="text-2xs text-muted-foreground"
            >
              {t("automation.editor.source.script")}
            </label>
            <Textarea
              id={scriptId}
              value={source.script}
              disabled={disabled}
              spellCheck={false}
              placeholder={t("automation.editor.source.scriptPlaceholder")}
              onChange={(e) => onChange({ ...source, script: e.target.value })}
              aria-invalid={Boolean(errors?.script)}
              className="min-h-48 rounded-md font-mono text-xs leading-relaxed text-code-foreground"
            />
            {errors?.script ? (
              <p role="alert" className="text-2xs text-destructive-text">
                {errors.script}
              </p>
            ) : null}
          </div>

          <div className="flex flex-col gap-2">
            <div className="flex items-center gap-2">
              <KeyRound
                className="h-3.5 w-3.5 text-muted-foreground"
                aria-hidden
              />
              <span className="text-2xs text-muted-foreground">
                {t("automation.editor.source.env")}
              </span>
              <span className="flex-1" />
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="h-7 cursor-pointer font-mono text-2xs"
                disabled={disabled}
                onClick={() =>
                  updateEnv([
                    ...source.env,
                    { key: "", value: "", secret: false },
                  ])
                }
              >
                <Plus className="h-3.5 w-3.5" aria-hidden />
                {t("automation.editor.source.addEnv")}
              </Button>
            </div>

            {source.env.map((row, index) => {
              const isSecretReadonly = row.secret && !secretsEditable;
              return (
                <div key={index} className="flex flex-col gap-1">
                  <div className="flex items-center gap-2">
                    <Input
                      value={row.key}
                      disabled={disabled}
                      onChange={(e) =>
                        updateEnvRow(index, { key: e.target.value })
                      }
                      placeholder={t("automation.editor.source.envKey")}
                      aria-label={t("automation.editor.source.envKey")}
                      className="w-40 font-mono text-xs"
                    />
                    {isSecretReadonly ? (
                      <div className="flex h-9 flex-1 items-center rounded-md bg-sheet px-3 font-mono text-xs text-muted-foreground">
                        {execDeviceName
                          ? t("automation.editor.source.secretStoredOnDevice", {
                              device: execDeviceName,
                            })
                          : t(
                              "automation.editor.source.secretStoredOnExecDevice",
                            )}
                      </div>
                    ) : (
                      <Input
                        type={row.secret ? "password" : "text"}
                        value={row.value}
                        disabled={disabled}
                        onChange={(e) =>
                          updateEnvRow(index, {
                            value: e.target.value,
                            missing: false,
                          })
                        }
                        placeholder={t("automation.editor.source.envValue")}
                        aria-label={t("automation.editor.source.envValue")}
                        className="flex-1 font-mono text-xs"
                      />
                    )}
                    <label className="flex cursor-pointer items-center gap-1.5 text-2xs text-muted-foreground">
                      <Switch
                        checked={row.secret}
                        disabled={disabled}
                        aria-label={t("automation.editor.source.secret")}
                        onCheckedChange={(checked) =>
                          updateEnvRow(index, { secret: checked })
                        }
                      />
                      {t("automation.editor.source.secret")}
                    </label>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      className="h-8 w-8 cursor-pointer text-muted-foreground hover:bg-button-fill-hover"
                      disabled={disabled}
                      aria-label={t("automation.editor.source.removeEnv")}
                      onClick={() =>
                        updateEnv(source.env.filter((_, i) => i !== index))
                      }
                    >
                      <Trash2 className="h-3.5 w-3.5" aria-hidden />
                    </Button>
                  </div>
                  {row.secret && row.missing ? (
                    <p className="flex items-center gap-1 text-2xs text-status-waiting-text">
                      <AlertCircle className="h-3 w-3 shrink-0" aria-hidden />
                      {execDeviceIsLocal
                        ? t("automation.editor.source.secretMissingLocal")
                        : execDeviceName
                          ? t(
                              "automation.editor.source.secretMissingOnDevice",
                              { device: execDeviceName },
                            )
                          : t("automation.editor.source.secretMissing")}
                    </p>
                  ) : null}
                </div>
              );
            })}

            {errors?.env ? (
              <p role="alert" className="text-2xs text-destructive-text">
                {errors.env}
              </p>
            ) : null}
          </div>

          {dryRun.result ? (
            <AutomationDryRunCard ref={dryRunCardRef} result={dryRun.result} />
          ) : null}
        </>
      ) : null}
    </AutomationSectionCard>
  );
}
