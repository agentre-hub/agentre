import * as React from "react";
import { Loader2, Monitor, Server } from "lucide-react";

import {
  DeviceLabel,
  deviceLabels,
  type DeviceLabelParts,
} from "../device/device-label";
import { engineDeviceReasonText } from "../engine/engine-device-reason";
import type { EngineDeviceStatusView } from "../engine/ports";
import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";

/**
 * 成员详情「现在能跑在」（规格 2026-11-25「成员详情『执行』栏」4）：只读。按派发顺序列出
 * 每台参与派发的设备、派发规则对这名成员（不带项目）的判定：能跑的写模型来源，第一台能跑
 * 的带「默认」与左侧色条；跑不了的变灰写原因（与引擎配置「各设备上」同一套措辞）。
 * 判定由宿主经共享派发函数算好递进来。
 */

export type OrgAvailabilityState =
  | { kind: "loading" }
  | { kind: "failed" }
  | { kind: "ready"; devices: readonly EngineDeviceStatusView[] };

export type OrgMemberAvailabilityProps = {
  state: OrgAvailabilityState;
  /** 生效引擎配置绑定的供应商名；空 = 原生登录。 */
  providerName?: string;
  /** 宿主打开那台设备；缺席时各行只读。 */
  onOpenDevice?: (fingerprint: string) => void;
  /** 宿主打开设备顺序；缺席时没有「调整顺序」。 */
  onReorder?: () => void;
  onRetry?: () => void;
};

export function OrgMemberAvailability({
  state,
  providerName,
  onOpenDevice,
  onReorder,
  onRetry,
}: OrgMemberAvailabilityProps) {
  const { t } = useUiTranslation();
  const headingId = React.useId();
  const defaultFingerprint =
    state.kind === "ready"
      ? state.devices.find((d) => d.eligible)?.fingerprint
      : undefined;
  const source = providerName
    ? t("org.availability.viaProvider", { provider: providerName })
    : t("org.availability.native");
  const selfLabel = t("org.availability.self");
  const labels =
    state.kind === "ready"
      ? deviceLabels(state.devices, (device) => ({
          fingerprint: device.fingerprint,
          name: device.name || selfLabel,
          kind: device.kind,
        }))
      : undefined;

  return (
    <section
      aria-labelledby={headingId}
      data-slot="org-member-availability"
      className="flex min-w-0 flex-col gap-2"
    >
      <div className="flex items-center justify-between gap-2">
        <h4
          id={headingId}
          className="font-mono text-2xs font-semibold uppercase tracking-wide text-muted-foreground"
        >
          {t("org.availability.title")}
        </h4>
        {onReorder && (
          <Button
            type="button"
            variant="link"
            size="sm"
            className="h-auto px-0 text-2xs"
            onClick={onReorder}
          >
            {t("org.availability.reorder")}
          </Button>
        )}
      </div>
      {state.kind === "loading" ? (
        <div className="flex items-center gap-2 rounded-lg bg-field-fill px-3 py-2 text-2xs text-muted-foreground">
          <Loader2 className="size-3.5 animate-spin" aria-hidden="true" />
          {t("common.loading")}
        </div>
      ) : state.kind === "failed" ? (
        <div className="flex items-center gap-2 rounded-lg bg-field-fill px-3 py-2 text-2xs text-muted-foreground">
          <span className="flex-1">{t("org.availability.loadFailed")}</span>
          {onRetry && (
            <Button type="button" variant="outline" size="sm" onClick={onRetry}>
              {t("common.retry")}
            </Button>
          )}
        </div>
      ) : state.devices.length === 0 ? (
        <p className="rounded-lg bg-field-fill px-3 py-2 text-2xs text-muted-foreground">
          {t("org.availability.empty")}
        </p>
      ) : (
        <ul className="flex flex-col overflow-hidden rounded-lg bg-field-fill">
          {state.devices.map((device) => (
            <AvailabilityRow
              key={device.fingerprint}
              device={device}
              label={labels?.(device)}
              isDefault={device.fingerprint === defaultFingerprint}
              source={source}
              onOpen={
                onOpenDevice
                  ? () => onOpenDevice(device.fingerprint)
                  : undefined
              }
            />
          ))}
        </ul>
      )}
    </section>
  );
}

function AvailabilityRow({
  device,
  label,
  isDefault,
  source,
  onOpen,
}: {
  device: EngineDeviceStatusView;
  label?: DeviceLabelParts;
  isDefault: boolean;
  source: string;
  onOpen?: () => void;
}) {
  const { t } = useUiTranslation();
  const Icon = device.kind === "agentred" ? Server : Monitor;
  const name = device.name || t("org.availability.self");
  const shown = label ?? { name, kind: "" as const, fingerprint: "" };
  const verdict = device.eligible
    ? source
    : device.reason
      ? engineDeviceReasonText(device.reason, t)
      : t("engineProfiles.profile.reason.unknown");
  const body = (
    <>
      <Icon className="size-3.5 shrink-0" aria-hidden="true" />
      <DeviceLabel
        parts={shown}
        className="flex-1 text-xs font-medium"
        suffixClassName="text-muted-foreground"
      />
      {isDefault && (
        <span className="shrink-0 rounded-sm bg-primary-soft px-1.5 text-2xs font-semibold text-primary-text">
          {t("org.availability.default")}
        </span>
      )}
      <span className="max-w-[55%] shrink-0 truncate font-mono text-2xs">
        {verdict}
      </span>
    </>
  );
  const rowClass = cn(
    "flex w-full min-w-0 items-center gap-2 px-3 py-2 text-left",
    !device.eligible && "text-muted-foreground",
  );
  return (
    <li
      data-device={device.fingerprint}
      data-eligible={device.eligible ? "true" : "false"}
      data-default={isDefault ? "true" : undefined}
      // 默认那台的左侧色条：与选中项同一个主色，色相之外还有「默认」字样。
      className={cn(
        "relative",
        isDefault &&
          "before:absolute before:inset-y-1 before:left-0 before:w-0.5 before:rounded-full before:bg-primary",
      )}
    >
      {onOpen ? (
        <button
          type="button"
          onClick={onOpen}
          className={cn(
            rowClass,
            "cursor-pointer transition-colors hover:bg-accent/45 focus-visible:focus-outline",
          )}
        >
          {body}
        </button>
      ) : (
        <div className={rowClass}>{body}</div>
      )}
    </li>
  );
}
