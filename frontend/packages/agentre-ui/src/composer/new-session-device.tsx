import * as React from "react";
import {
  ChevronDown,
  FolderOpen,
  Monitor,
  Server,
  TriangleAlert,
} from "lucide-react";

import {
  DeviceLabel,
  deviceLabels,
  deviceLabelText,
} from "../device/device-label";
import { BackendLogo } from "../engine/ai-brand-logo";
import { engineDeviceReasonText } from "../engine/engine-device-reason";
import type {
  EngineDeviceReasonView,
  EngineDeviceStatusView,
} from "../engine/ports";
import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import {
  newConversationChipClass,
  stripChipClass,
} from "../new-conversation/chip";
import { BottomSheet } from "../ui/bottom-sheet";
import { Button } from "../ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";
import { Skeleton } from "../ui/skeleton";
import { useTouch } from "../ui/touch";

/**
 * 新会话「将在 [设备] 上运行」与「无处可跑」（规格 2026-11-25「会话」）。
 *
 * 判定由宿主经共享派发函数算好递进来（桌面端 `ListNewSessionCandidates`，控制台走 server
 * 的派发函数），这里只负责怎么读：芯片、按派发顺序的设备弹层、设为项目默认设备、逐设备
 * 原因与就地修复。能力差异用可选回调表达：没给 `onSetProjectDefault` 就没有那一行，没给
 * `onFix` 就没有修复按钮。
 */

/** 派发方案里的一台设备：在引擎配置「各设备上」那一行之上多了项目路径与是否选中。 */
export type NewSessionDeviceView = EngineDeviceStatusView & {
  /** 绑定项目时这台设备上的项目路径；没配或无项目为空。 */
  projectPath?: string;
  chosen?: boolean;
};

export type NewSessionPlanView = {
  found: boolean;
  /** 选中的那台设备的指纹；没有能跑的设备时为空。 */
  chosen: string;
  /** manual / project_default / account_order。 */
  chosenBy: string;
  engine: {
    name: string;
    /** 引擎配置绑定的供应商名；空 = 原生登录。 */
    providerName?: string;
  };
  /** 按派发顺序。 */
  devices: readonly NewSessionDeviceView[];
};

export type NewSessionPlanState =
  | { kind: "loading" }
  | { kind: "failed" }
  | { kind: "ready"; plan: NewSessionPlanView };

/** 能就地修复的原因：加项目路径、去登录、安装、改成员的「在哪跑」。 */
export type NewSessionDeviceFix =
  | "addPath"
  | "login"
  | "install"
  | "constraint";

export function newSessionDeviceFix(
  reason: EngineDeviceReasonView | undefined,
): NewSessionDeviceFix | null {
  switch (reason?.code) {
    case "no_project_path":
      return "addPath";
    case "not_logged_in":
      return "login";
    case "runtime_missing":
    case "runtime_too_old":
      return "install";
    case "label_missing":
    case "not_in_devices":
      return "constraint";
    default:
      return null;
  }
}

/** 「这次改用」能跑的另一份引擎配置。 */
export type NewSessionAlternativeEngine = {
  id: string;
  name: string;
  runtime: string;
};

export type NewSessionDeviceLineProps = {
  state: NewSessionPlanState;
  agentName: string;
  /** 绑定的项目名；空 = 无项目（弹层写模型来源，没有「设为项目默认设备」）。 */
  projectName?: string;
  /** 项目默认设备的指纹；弹层里那一行带「项目默认」。 */
  projectDefault?: string;
  /** 「只影响这一次」：手动指定这台设备。 */
  onPickDevice: (fingerprint: string) => void;
  /** 把这台设备设为项目默认；缺席（或无项目）时没有那一行。 */
  onSetProjectDefault?: (fingerprint: string) => void;
  /** 就地修复；缺席时无处可跑只列原因。 */
  onFix?: (device: NewSessionDeviceView, fix: NewSessionDeviceFix) => void;
  alternative?: NewSessionAlternativeEngine | null;
  onUseAlternative?: (id: string) => void;
  onRetry?: () => void;
};

export function NewSessionDeviceLine(props: NewSessionDeviceLineProps) {
  const { t } = useUiTranslation();
  const { state } = props;
  if (state.kind === "loading") return null;
  if (state.kind === "failed") {
    return (
      <div
        data-testid="new-session-device-failed"
        className="mt-2 flex items-center justify-center gap-2 text-2xs text-muted-foreground"
      >
        <span>{t("newSessionDevice.loadFailed")}</span>
        {props.onRetry ? (
          <Button variant="outline" size="xs" onClick={props.onRetry}>
            {t("common.retry")}
          </Button>
        ) : null}
      </div>
    );
  }
  const { plan } = state;
  const chosen = plan.found
    ? plan.devices.find((d) => d.fingerprint === plan.chosen)
    : undefined;
  if (!chosen) return <NoDevicePanel {...props} plan={plan} />;
  return <DeviceLine {...props} plan={plan} chosen={chosen} />;
}

function useDeviceName() {
  const { t } = useUiTranslation();
  return React.useCallback(
    (d: NewSessionDeviceView) =>
      d.isSelf
        ? d.name
          ? t("newSessionDevice.selfNamed", { name: d.name })
          : t("newSessionDevice.self")
        : d.name || d.fingerprint,
    [t],
  );
}

function useDeviceLabels(devices: readonly NewSessionDeviceView[]) {
  const { t } = useUiTranslation();
  const nameOf = useDeviceName();
  // 同名判断用设备自己的名字：本机有名字时不用带「本机 · 」前缀的显示名，
  // 没名字时仍按显示的「本机」比较。
  const compareNameOf = React.useCallback(
    (device: NewSessionDeviceView) =>
      device.isSelf && device.name ? device.name : nameOf(device),
    [nameOf],
  );
  const labels = React.useMemo(
    () =>
      deviceLabels(devices, (device) => ({
        fingerprint: device.fingerprint,
        name: compareNameOf(device),
        kind: device.kind,
      })),
    [devices, compareNameOf],
  );
  // 类型与指纹后缀按比较名算好，显示名再换回本机带前缀的名字。
  const partsOf = React.useCallback(
    (device: NewSessionDeviceView) => ({
      ...labels(device),
      name: nameOf(device),
    }),
    [labels, nameOf],
  );
  return {
    t,
    partsOf,
    fullNameOf: (device: NewSessionDeviceView) =>
      deviceLabelText(partsOf(device), t),
  };
}

function DeviceIcon({
  device,
  className,
}: {
  device: NewSessionDeviceView;
  className?: string;
}) {
  const Comp = device.kind === "agentred" ? Server : Monitor;
  return <Comp className={cn("size-3 shrink-0", className)} aria-hidden />;
}

const CHIP_SLOT = "\u2063";

function DevicePickerContent({
  plan,
  chosen,
  projectName,
  projectDefault,
  onPickDevice,
  onSetProjectDefault,
  isTouch,
  hideTitle,
  onClose,
}: {
  plan: NewSessionPlanView;
  chosen?: NewSessionDeviceView;
  projectName?: string;
  projectDefault?: string;
  onPickDevice: (fingerprint: string) => void;
  onSetProjectDefault?: (fingerprint: string) => void;
  isTouch?: boolean;
  hideTitle?: boolean;
  onClose: () => void;
}) {
  const { t } = useUiTranslation();
  const { partsOf } = useDeviceLabels(plan.devices);
  const titleId = React.useId();
  const source = plan.engine.providerName
    ? t("newSessionDevice.viaProvider", {
        provider: plan.engine.providerName,
      })
    : t("newSessionDevice.native");
  const offerDefault =
    Boolean(chosen) &&
    Boolean(projectName) &&
    onSetProjectDefault !== undefined &&
    chosen?.fingerprint !== projectDefault;

  return (
    <div data-testid="new-session-device-picker">
      <div className="flex items-baseline justify-between gap-2 px-3 py-2">
        <span
          id={titleId}
          className={hideTitle ? "sr-only" : "text-2xs font-semibold"}
        >
          {t("newSessionDevice.pickerTitle")}
        </span>
        <span className="text-2xs text-muted-foreground">
          {t("newSessionDevice.pickerScope")}
        </span>
      </div>
      <div role="radiogroup" aria-labelledby={titleId}>
        {plan.devices.map((d) => {
          const checked = chosen ? d.fingerprint === chosen.fingerprint : false;
          const detail = d.eligible
            ? d.projectPath || (projectName ? "" : source)
            : d.reason
              ? engineDeviceReasonText(d.reason, t)
              : t("engineProfiles.profile.reason.unknown");
          return (
            <button
              key={d.fingerprint}
              type="button"
              role="radio"
              aria-checked={checked}
              disabled={!d.eligible}
              onClick={() => {
                onPickDevice(d.fingerprint);
                onClose();
              }}
              className={cn(
                "flex w-full items-start gap-2 px-3 py-2 text-left",
                isTouch && "min-h-11",
                d.eligible
                  ? "cursor-pointer hover:bg-accent"
                  : "cursor-not-allowed opacity-60",
              )}
            >
              <span
                className={cn(
                  "mt-1 size-3.5 shrink-0 rounded-full border-[1.5px]",
                  checked
                    ? "border-primary shadow-[inset_0_0_0_3px_var(--primary)]"
                    : "border-border-strong",
                )}
                aria-hidden="true"
              />
              <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                <span className="flex min-w-0 items-center gap-1 text-xs font-semibold">
                  <DeviceIcon device={d} />
                  <DeviceLabel
                    parts={partsOf(d)}
                    suffixClassName="font-normal text-muted-foreground"
                  />
                  {projectDefault && d.fingerprint === projectDefault ? (
                    <span className="shrink-0 font-normal text-muted-foreground">
                      · {t("newSessionDevice.projectDefaultMark")}
                    </span>
                  ) : null}
                </span>
                {detail ? (
                  <span
                    title={detail}
                    className="truncate font-mono text-2xs text-muted-foreground"
                  >
                    {detail}
                  </span>
                ) : null}
              </span>
            </button>
          );
        })}
      </div>
      {offerDefault && chosen ? (
        <div className="flex items-center justify-between gap-2 bg-muted px-3 py-2">
          <span className="min-w-0 truncate text-2xs text-muted-foreground">
            {t("newSessionDevice.setDefaultQuestion", {
              project: projectName,
            })}
          </span>
          <button
            type="button"
            onClick={() => onSetProjectDefault?.(chosen.fingerprint)}
            className="shrink-0 cursor-pointer text-2xs text-primary-text underline-offset-2 hover:underline"
          >
            {t("newSessionDevice.setDefault")}
          </button>
        </div>
      ) : null}
    </div>
  );
}

function DeviceLine({
  plan,
  chosen,
  projectName,
  projectDefault,
  onPickDevice,
  onSetProjectDefault,
}: NewSessionDeviceLineProps & {
  plan: NewSessionPlanView;
  chosen: NewSessionDeviceView;
}) {
  const { t } = useUiTranslation();
  const { partsOf, fullNameOf } = useDeviceLabels(plan.devices);
  const [open, setOpen] = React.useState(false);
  // 芯片的项目图标跟着设备走，不跟着「怎么选中的」走：手动选中项目默认设备、或刚把它
  // 设为项目默认，芯片同样是项目图标（规格「会话」）。
  const byProjectDefault =
    Boolean(projectDefault) && chosen.fingerprint === projectDefault;
  // 芯片嵌在句子中间：用占位符取整句再切开，各语言自己决定芯片前后的字。
  const [before = "", after = ""] = t("newSessionDevice.willRun", {
    device: CHIP_SLOT,
  }).split(CHIP_SLOT);

  return (
    <div
      data-testid="new-session-device-line"
      className="mt-2 flex flex-wrap items-center justify-center gap-1.5 rounded-md px-2 py-1"
    >
      {before.trim() ? (
        <span className="text-2xs text-muted-foreground">{before.trim()}</span>
      ) : null}
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger asChild>
          <button
            type="button"
            data-testid="new-session-device-chip"
            data-project-default={byProjectDefault ? "true" : undefined}
            aria-label={t("newSessionDevice.chipAria", {
              device: fullNameOf(chosen),
            })}
            className={cn(
              "inline-flex items-center gap-1 rounded-sm px-1.5 py-0.5 text-2xs font-medium transition-colors underline-offset-2 hover:underline focus-visible:focus-outline",
              chosen.isSelf
                ? "bg-primary-soft text-primary-text"
                : "bg-status-running-bg text-status-running-text",
            )}
          >
            {byProjectDefault ? (
              <FolderOpen className="size-3" aria-hidden="true" />
            ) : (
              <DeviceIcon device={chosen} />
            )}
            <DeviceLabel parts={partsOf(chosen)} className="gap-0" />
            <ChevronDown className="size-3 opacity-60" aria-hidden="true" />
          </button>
        </PopoverTrigger>
        <PopoverContent align="center" className="w-72 p-0">
          <DevicePickerContent
            plan={plan}
            chosen={chosen}
            projectName={projectName}
            projectDefault={projectDefault}
            onPickDevice={onPickDevice}
            onSetProjectDefault={onSetProjectDefault}
            onClose={() => setOpen(false)}
          />
        </PopoverContent>
      </Popover>
      {after.trim() ? (
        <span className="text-2xs text-muted-foreground">{after.trim()}</span>
      ) : null}
    </div>
  );
}

const FIX_KEY: Record<NewSessionDeviceFix, string> = {
  addPath: "newSessionDevice.fix.addPath",
  login: "newSessionDevice.fix.login",
  install: "newSessionDevice.fix.install",
  constraint: "newSessionDevice.fix.constraint",
};

function NoDeviceContent({
  plan,
  agentName,
  onFix,
  alternative,
  onUseAlternative,
  touch,
}: Pick<
  NewSessionDeviceLineProps,
  "agentName" | "onFix" | "alternative" | "onUseAlternative"
> & { plan: NewSessionPlanView; touch?: boolean }) {
  const { t } = useUiTranslation();
  const { partsOf } = useDeviceLabels(plan.devices);
  return (
    <>
      <span className="text-xs font-semibold">
        {t("newSessionDevice.noneTitle", { name: agentName })}
      </span>
      <ul className="flex flex-col gap-1">
        {plan.devices.map((d) => {
          const fix = onFix ? newSessionDeviceFix(d.reason) : null;
          return (
            <li
              key={d.fingerprint}
              className="flex min-w-0 items-center gap-2 text-2xs"
            >
              <DeviceIcon device={d} className="text-muted-foreground" />
              <DeviceLabel
                parts={partsOf(d)}
                className="min-w-28 max-w-[60%] shrink-0 font-medium"
                suffixClassName="text-muted-foreground"
              />
              <span className="min-w-0 flex-1 truncate font-mono text-muted-foreground">
                {d.reason
                  ? engineDeviceReasonText(d.reason, t)
                  : t("engineProfiles.profile.reason.unknown")}
              </span>
              {fix ? (
                <Button
                  variant="outline"
                  size="xs"
                  touch={touch}
                  onClick={() => onFix?.(d, fix)}
                >
                  {t(FIX_KEY[fix])}
                </Button>
              ) : null}
            </li>
          );
        })}
      </ul>
      {alternative && onUseAlternative ? (
        <Button
          variant="outline"
          size="xs"
          touch={touch}
          className="w-fit"
          onClick={() => onUseAlternative(alternative.id)}
        >
          <span aria-hidden="true" className="inline-flex">
            <BackendLogo
              backendType={alternative.runtime}
              className="size-3.5 rounded-sm"
            />
          </span>
          {t("newSessionDevice.useAlternative", { engine: alternative.name })}
        </Button>
      ) : null}
    </>
  );
}

function NoDevicePanel({
  plan,
  agentName,
  onFix,
  alternative,
  onUseAlternative,
}: NewSessionDeviceLineProps & { plan: NewSessionPlanView }) {
  return (
    <div
      data-testid="new-session-no-device"
      className="mt-2 flex w-[420px] max-w-full flex-col gap-2 rounded-md bg-destructive-soft px-3 py-2.5 text-left"
    >
      <NoDeviceContent
        plan={plan}
        agentName={agentName}
        onFix={onFix}
        alternative={alternative}
        onUseAlternative={onUseAlternative}
      />
    </div>
  );
}

/** 选中的那台设备在按钮上怎么写。 */
export type NewSessionDeviceSummary =
  | { kind: "loading" }
  | { kind: "failed" }
  | { kind: "none"; label: string }
  | { kind: "chosen"; label: string };

function chosenDevice(plan: NewSessionPlanView | null) {
  return plan?.found
    ? plan.devices.find((d) => d.fingerprint === plan.chosen)
    : undefined;
}

export function useNewSessionDeviceSummary(
  state: NewSessionPlanState,
): NewSessionDeviceSummary {
  const { t } = useUiTranslation();
  const plan = state.kind === "ready" ? state.plan : null;
  const { fullNameOf } = useDeviceLabels(plan ? plan.devices : []);
  if (!plan) return { kind: state.kind === "failed" ? "failed" : "loading" };
  const chosen = chosenDevice(plan);
  return chosen
    ? { kind: "chosen", label: fullNameOf(chosen) }
    : { kind: "none", label: t("newConversation.device.noDevice") };
}

/** 设备列表本身：读取中、读取失败可重试、逐台列出。 */
export function NewSessionDeviceList({
  isTouch,
  hideTitle,
  onClose,
  ...props
}: NewSessionDeviceLineProps & {
  isTouch?: boolean;
  /** 外面已经写了标题（底部面板）。 */
  hideTitle?: boolean;
  onClose: () => void;
}) {
  const { t } = useUiTranslation();
  if (props.state.kind === "loading") {
    return (
      <div aria-busy="true" className="flex flex-col gap-2 px-3 py-3">
        <Skeleton className="h-3 w-28" />
        <Skeleton className="h-3 w-20" />
      </div>
    );
  }
  if (props.state.kind === "failed") {
    return (
      <div
        data-testid="new-session-device-failed"
        className={cn(
          "flex items-center gap-2 text-2xs text-muted-foreground",
          hideTitle && "px-3 py-2",
        )}
      >
        <span>{t("newSessionDevice.loadFailed")}</span>
        {props.onRetry ? (
          <Button
            variant="outline"
            size="xs"
            touch={isTouch}
            onClick={() => {
              props.onRetry?.();
              onClose();
            }}
          >
            {t("common.retry")}
          </Button>
        ) : null}
      </div>
    );
  }
  return (
    <DevicePickerContent
      plan={props.state.plan}
      chosen={chosenDevice(props.state.plan)}
      projectName={props.projectName}
      projectDefault={props.projectDefault}
      onPickDevice={props.onPickDevice}
      onSetProjectDefault={props.onSetProjectDefault}
      isTouch={isTouch}
      hideTitle={hideTitle}
      onClose={onClose}
    />
  );
}

/** 新建对话页的设备 chip：与 Agent / 项目 chip 同形，不夹在句子里。 */
export function NewSessionDeviceChip({
  touch,
  disabled,
  presentation,
  ...props
}: NewSessionDeviceLineProps & {
  touch?: boolean;
  /** 正在发出：照常显示，点不开。 */
  disabled?: boolean;
  /** 省略 = 按钮旁的浮层；`"sheet"` = 从屏幕底部弹出，按钮是手机按钮行里的一颗。 */
  presentation?: "sheet";
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch(touch);
  const [open, setOpen] = React.useState(false);
  const sheet = presentation === "sheet";
  const { state } = props;
  const plan = state.kind === "ready" ? state.plan : null;
  const summary = useNewSessionDeviceSummary(state);
  const { partsOf } = useDeviceLabels(plan ? plan.devices : []);
  const chosen = chosenDevice(plan);
  const byProjectDefault =
    Boolean(props.projectDefault) &&
    chosen?.fingerprint === props.projectDefault;

  const muted = "size-3.5 shrink-0 text-muted-foreground";
  let face: React.ReactNode;
  let ariaLabel = t("newConversation.device.label");
  if (summary.kind === "chosen" && chosen) {
    ariaLabel = t("newSessionDevice.chipAria", { device: summary.label });
    face = (
      <>
        {byProjectDefault ? (
          <FolderOpen className={muted} aria-hidden="true" />
        ) : (
          <DeviceIcon device={chosen} />
        )}
        <DeviceLabel parts={partsOf(chosen)} className="gap-0" />
      </>
    );
  } else if (summary.kind === "none") {
    ariaLabel = summary.label;
    face = (
      <>
        <TriangleAlert
          className="size-3.5 shrink-0 text-status-waiting"
          aria-hidden="true"
        />
        <span className="truncate">{summary.label}</span>
      </>
    );
  } else {
    face = (
      <>
        <Monitor className={muted} aria-hidden="true" />
        {summary.kind === "loading" ? (
          <Skeleton className="h-3 w-14" />
        ) : (
          <span className="truncate">{t("newConversation.device.label")}</span>
        )}
      </>
    );
  }

  const trigger = (
    <button
      type="button"
      disabled={disabled || summary.kind === "loading"}
      data-testid="new-session-device-chip"
      data-project-default={byProjectDefault ? "true" : undefined}
      aria-label={ariaLabel}
      aria-expanded={open}
      className={cn(
        sheet ? stripChipClass() : newConversationChipClass(isTouch),
        summary.kind === "none" && "text-status-waiting-text",
      )}
    >
      {face}
      {sheet ? null : <ChevronDown className={muted} aria-hidden="true" />}
    </button>
  );
  const list = (
    <NewSessionDeviceList
      {...props}
      isTouch={isTouch}
      hideTitle={sheet}
      onClose={() => setOpen(false)}
    />
  );

  if (sheet) {
    return (
      <BottomSheet
        open={open}
        onOpenChange={setOpen}
        trigger={trigger}
        title={t("newSessionDevice.pickerTitle")}
      >
        <div className="min-h-0 overflow-y-auto pb-2">{list}</div>
      </BottomSheet>
    );
  }
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>{trigger}</PopoverTrigger>
      <PopoverContent
        align="start"
        className={cn("w-72", state.kind === "failed" ? "p-2" : "p-0")}
      >
        {list}
      </PopoverContent>
    </Popover>
  );
}

/** 输入框下方的「没有设备能跑」说明：只读原因 + 就地修复 + 改用别的引擎配置。 */
export function NewSessionDeviceProblem(
  props: NewSessionDeviceLineProps & { touch?: boolean },
) {
  const isTouch = useTouch(props.touch);
  if (props.state.kind !== "ready") return null;
  const { plan } = props.state;
  const chosen = plan.found
    ? plan.devices.find((d) => d.fingerprint === plan.chosen)
    : undefined;
  if (chosen) return null;
  return (
    <div
      data-testid="new-session-device-problem"
      className="mt-2 flex w-full flex-col items-start gap-2 text-left"
    >
      <NoDeviceContent
        plan={plan}
        agentName={props.agentName}
        onFix={props.onFix}
        alternative={props.alternative}
        onUseAlternative={props.onUseAlternative}
        touch={isTouch}
      />
    </div>
  );
}
