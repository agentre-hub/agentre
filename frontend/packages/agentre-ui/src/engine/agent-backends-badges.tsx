// 徽章与结果条：类型选择器及其徽标 / 只读形态、生效配置摘要、测试结果条与顶部 flash。
// 全部只吃 props，不碰端口，可在测试里单独渲染。
import * as React from "react";
import { AlertCircle, CheckCircle2, Loader2, X } from "lucide-react";

import { useUiTranslation as useTranslation } from "../i18n";
import { Button } from "../ui/button";
import { cn } from "../lib/utils";
import { FailureDetail } from "../transcript/failure-detail";

import {
  truncateFlashText,
  type ResolvedModelTarget,
} from "./agent-backends-utils";
import {
  CLAUDE_TIERS,
  isCLIPathBackend,
  routeConclusion,
  type BackendType,
  type CLIProbe,
  type ClaudeTier,
  type FailureNotice,
  type FlashState,
  type RouteTarget,
} from "./agent-backends-shared";
import { AgentBackendLogo } from "./ai-brand-logo";
import type { PickerProvider } from "./model-target-picker";

// 选择器里的展示顺序：要装命令行的 CLI 引擎在前（最常用的三个打头，Antigravity
// 跟上），Hermes 同属 CLI 子进程后端紧随其后，内置与网关收尾。
const BACKEND_TYPE_ORDER: BackendType[] = [
  "claudecode",
  "codex",
  "piagent",
  "antigravity",
  "hermes",
  "builtin",
  "openclaw",
];

const backendTypeMeta: Record<
  BackendType,
  {
    disabled: boolean;
  }
> = {
  builtin: {
    disabled: false,
  },
  claudecode: {
    disabled: false,
  },
  codex: {
    disabled: false,
  },
  piagent: {
    disabled: false,
  },
  hermes: {
    disabled: false,
  },
  antigravity: {
    disabled: false,
  },
  openclaw: {
    disabled: false,
  },
};

// 类型选择器：两列卡片，每张只放「logo + 名称 + 一个徽标」。
// 不放整句说明 —— 徽标只承载「选之前才有用、选之后就看不到」的事实
// （CLI 装没装 / 内置只能跑本机），其余前置条件选中后表单自己会呈现。
export function BackendTypePicker({
  value,
  onChange,
  probes,
  canCreateBuiltin,
  supportedBackendTypes,
}: {
  value: BackendType;
  onChange: (v: BackendType) => void;
  probes: Partial<Record<BackendType, CLIProbe>>;
  canCreateBuiltin: boolean;
  supportedBackendTypes?: readonly BackendType[];
}) {
  const { t } = useTranslation();
  const groupRef = React.useRef<HTMLDivElement>(null);
  const allowed = supportedBackendTypes
    ? new Set<BackendType>(supportedBackendTypes)
    : null;
  const backendTypes = BACKEND_TYPE_ORDER.filter(
    (backendType) =>
      (canCreateBuiltin || backendType !== "builtin") &&
      (!allowed || allowed.has(backendType)),
  );

  // radiogroup 的键盘契约：方向键换选项并把焦点带过去（Tab 只进出整组）。
  function moveSelection(delta: number) {
    const from = backendTypes.indexOf(value);
    const total = backendTypes.length;
    if (total === 0) return;
    const next = backendTypes[(from + delta + total) % total];
    onChange(next);
    groupRef.current
      ?.querySelector<HTMLButtonElement>(`[data-backend-type="${next}"]`)
      ?.focus();
  }

  return (
    <div
      ref={groupRef}
      role="radiogroup"
      aria-label={t("agentBackends.fields.type")}
      // 对话框是 w-full max-w-xl —— 窗口窄于 sm 时它跟着缩，两列会把
      // 「Claude Code CLI + 未安装」挤到截断，所以窄窗退回单列。
      className="grid grid-cols-1 gap-1.5 sm:grid-cols-2"
      onKeyDown={(e) => {
        if (e.key === "ArrowDown" || e.key === "ArrowRight") {
          e.preventDefault();
          moveSelection(1);
        } else if (e.key === "ArrowUp" || e.key === "ArrowLeft") {
          e.preventDefault();
          moveSelection(-1);
        }
      }}
    >
      {backendTypes.map((backendType) => {
        const checked = value === backendType;
        return (
          <button
            key={backendType}
            type="button"
            role="radio"
            aria-checked={checked}
            data-backend-type={backendType}
            disabled={backendTypeMeta[backendType].disabled}
            // roving tabindex：整组只有选中项可 Tab 聚焦。
            tabIndex={checked ? 0 : -1}
            onClick={() => onChange(backendType)}
            className={cn(
              "flex min-w-0 items-center gap-2 rounded-md px-2.5 py-2 text-left outline-none transition-colors",
              "focus-visible:focus-outline",
              "disabled:pointer-events-none disabled:opacity-50",
              checked
                ? "bg-primary-soft"
                : "bg-field-fill hover:bg-accent/60 hover:on-accent",
            )}
          >
            <span aria-hidden="true">
              <AgentBackendLogo backendType={backendType} className="size-4" />
            </span>
            <span className="min-w-0 flex-1 truncate text-xs font-semibold">
              {t(`agentBackends.backendType.${backendType}.label`)}
            </span>
            <BackendTypeBadge type={backendType} probe={probes[backendType]} />
          </button>
        );
      })}
    </div>
  );
}

function BackendTypeBadge({
  type,
  probe,
}: {
  type: BackendType;
  probe?: CLIProbe;
}) {
  const { t } = useTranslation();
  // 内置引擎的意外之处是「运行设备」会被禁用 —— 提前说，省得用户选完才发现派不出去。
  if (type === "builtin") {
    return (
      <span className="shrink-0 rounded-full bg-field-fill px-1.5 text-2xs text-muted-foreground">
        {t("agentBackends.backendType.builtin.badge")}
      </span>
    );
  }
  // 网关不给徽标：它要填什么，选中之后表单自己会说。
  if (!isCLIPathBackend(type) || !probe) return null;

  const tone =
    probe.state === "installed"
      ? "bg-status-running-bg text-status-running-text"
      : probe.state === "probing"
        ? "bg-secondary text-muted-foreground"
        : "bg-status-waiting-bg text-status-waiting-text";
  return (
    <span
      // e2e 用它断言探测结论，避免拿 i18n 文案当定位符。
      data-probe-state={probe.state}
      className={cn(
        "flex shrink-0 items-center gap-1 rounded-full px-1.5 text-2xs",
        tone,
      )}
      title={probe.state === "installed" ? probe.path : undefined}
    >
      {probe.state === "probing" ? (
        <Loader2 className="size-2.5 animate-spin" aria-hidden="true" />
      ) : null}
      {t(`agentBackends.backendType.probe.${probe.state}`)}
    </span>
  );
}

// 编辑态：类型创建后不可改。渲染整组再 disabled 只是白占地方，换成一行只读摘要。
export function BackendTypeReadonly({ type }: { type: BackendType }) {
  const { t } = useTranslation();
  return (
    <div className="flex flex-col gap-1.5 text-xs">
      <div className="flex items-baseline gap-2">
        <span className="font-medium">{t("agentBackends.fields.type")}</span>
        <span className="text-2xs text-muted-foreground">
          {t("agentBackends.fields.typeLocked")}
        </span>
      </div>
      <div className="flex items-center gap-2 rounded-md bg-field-fill px-2.5 py-2">
        <span aria-hidden="true">
          <AgentBackendLogo backendType={type} className="size-4" />
        </span>
        <span className="min-w-0 flex-1 truncate text-xs font-semibold">
          {t(`agentBackends.backendType.${type}.label`)}
        </span>
      </div>
    </div>
  );
}

export function EffectiveConfigSummary({
  type,
  deviceName,
  cliPath,
  resolvedMainTarget,
  customModel,
  routes,
  catalog,
  referenceCount,
  saveBlockedReason,
  openClawModel,
}: {
  type: BackendType;
  // 引擎配置不属于某台设备：不传 = 摘要里没有设备那一段。
  deviceName?: string;
  cliPath: string;
  resolvedMainTarget: ResolvedModelTarget;
  customModel: string;
  routes: Record<ClaudeTier, RouteTarget>;
  catalog: PickerProvider[];
  referenceCount: number;
  saveBlockedReason: string | null;
  openClawModel: string;
}) {
  const { t } = useTranslation();
  const source =
    type === "openclaw"
      ? t("agentBackends.summary.sources.openclaw")
      : type === "hermes"
        ? t("agentBackends.summary.sources.hermes")
        : resolvedMainTarget.mode === "native"
          ? t("agentBackends.summary.sources.cli")
          : t("agentBackends.summary.sources.agentre", {
              provider: resolvedMainTarget.providerName,
            });
  const effectiveModel =
    type === "openclaw"
      ? openClawModel || t("agentBackends.openclaw.modelGatewayDefault")
      : type === "hermes"
        ? t("agentBackends.summary.hermesModel")
        : resolvedMainTarget.mode === "native"
          ? customModel || t("agentBackends.summary.cliAccountModel")
          : resolvedMainTarget.modelLabel ||
            t("agentBackends.summary.unresolvedModel");
  const mode =
    type === "openclaw"
      ? t("agentBackends.summary.modeGateway")
      : type === "hermes"
        ? t("agentBackends.summary.modeHermes")
        : resolvedMainTarget.mode === "provider-default"
          ? t("agentBackends.binding.modeFollow")
          : resolvedMainTarget.mode === "fixed"
            ? t("agentBackends.binding.modeFixed")
            : resolvedMainTarget.mode === "invalid"
              ? t("agentBackends.summary.modeInvalid")
              : t("agentBackends.summary.modeCli");
  return (
    <section
      data-testid="effective-config-summary"
      className={cn(
        "flex flex-col gap-2 rounded-lg px-3 py-3 text-xs",
        saveBlockedReason ? "bg-status-waiting-bg" : "bg-field-fill",
      )}
    >
      <h3 className="font-semibold">{t("agentBackends.summary.title")}</h3>
      <dl className="grid grid-cols-[110px_minmax(0,1fr)] gap-x-2 gap-y-1 text-2xs">
        {deviceName !== undefined || cliPath.trim() !== "" ? (
          <>
            <dt className="text-muted-foreground">
              {t("agentBackends.summary.runtime")}
            </dt>
            {/* 运行位置要能回答「到底跑哪个可执行文件」，自定义 CLI 路径必须一起显示。 */}
            <dd data-testid="summary-runtime" className="truncate">
              {deviceName}
              {cliPath.trim() !== "" ? (
                <>
                  {deviceName ? (
                    <span
                      className="mx-1 text-decorative-foreground"
                      aria-hidden="true"
                    >
                      ·
                    </span>
                  ) : null}
                  <span className="font-mono">{cliPath.trim()}</span>
                </>
              ) : null}
            </dd>
          </>
        ) : null}
        <dt className="text-muted-foreground">
          {t("agentBackends.summary.source")}
        </dt>
        <dd className="truncate">{source}</dd>
        <dt className="text-muted-foreground">
          {t("agentBackends.summary.model")}
        </dt>
        <dd className="truncate">
          {effectiveModel} · {mode}
        </dd>
        {type === "claudecode" ? (
          <>
            <dt className="text-muted-foreground">
              {t("agentBackends.summary.routes")}
            </dt>
            <dd className="min-w-0">
              {CLAUDE_TIERS.map((tier) => (
                <span key={tier} className="mr-2 inline-block">
                  {tier}:{" "}
                  {routeConclusion(
                    t,
                    routes[tier],
                    resolvedMainTarget,
                    catalog,
                  )}
                </span>
              ))}
            </dd>
          </>
        ) : null}
        <dt className="text-muted-foreground">
          {t("agentBackends.summary.references")}
        </dt>
        <dd>
          {t("agentBackends.summary.referenceCount", { count: referenceCount })}
        </dd>
      </dl>
      {/* 校验结论独立成一整行:通过时给正向确认，不通过时把原因说完整。 */}
      {saveBlockedReason ? (
        <p className="flex items-center gap-1.5 rounded-md bg-status-waiting-bg px-2 py-1.5 text-2xs text-status-waiting-text">
          <AlertCircle className="size-3 shrink-0" aria-hidden="true" />
          {t("agentBackends.summary.cannotSaveReason", {
            reason: saveBlockedReason,
          })}
        </p>
      ) : (
        <p className="flex items-center gap-1.5 rounded-md bg-status-running-bg px-2 py-1.5 text-2xs font-medium text-status-running-text">
          <CheckCircle2 className="size-3 shrink-0" aria-hidden="true" />
          {t("agentBackends.summary.saveReady")}
        </p>
      )}
    </section>
  );
}

export function TestResultPill({ state }: { state: FlashState }) {
  if (!state) return null;
  const ok = state.kind === "ok";
  const { display, full, truncated } = truncateFlashText(state.text);
  return (
    <div
      className={cn(
        "flex items-start gap-2 rounded-md px-3 py-2 text-xs",
        ok
          ? "bg-status-running-bg text-status-running-text"
          : "bg-destructive-soft text-destructive-text",
      )}
      role="status"
    >
      {ok ? (
        <CheckCircle2 className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
      ) : (
        <AlertCircle className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
      )}
      <div className="min-w-0 flex-1">
        <span className="break-words" title={truncated ? full : undefined}>
          {display}
        </span>
        {ok ? null : <FailureDetail detail={state.detail} className="mt-1" />}
      </div>
    </div>
  );
}

/**
 * 清单顶部的提示条：只承载**定位不到某一行或某个字段的失败**（清单没读出来、扫描
 * 没跑完、删除被拒）。成功走 Sonner toast，行内测试的失败贴在那一行下面。
 */
export function FlashBanner({
  failure,
  onDismiss,
}: {
  failure: FailureNotice | null;
  onDismiss: () => void;
}) {
  const { t } = useTranslation();
  if (!failure) return null;
  const { display, full, truncated } = truncateFlashText(failure.text);
  return (
    <div
      className="flex items-start gap-2 bg-destructive-soft px-4 py-2 text-xs text-destructive-text"
      role="status"
    >
      <AlertCircle className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
      <div className="min-w-0 flex-1">
        <span className="break-words" title={truncated ? full : undefined}>
          {display}
        </span>
        <FailureDetail detail={failure.detail} className="mt-1" />
      </div>
      <Button
        type="button"
        variant="ghost"
        size="icon-xs"
        onClick={onDismiss}
        aria-label={t("agentBackends.flash.close")}
      >
        <X className="size-3.5" aria-hidden="true" />
      </Button>
    </div>
  );
}
