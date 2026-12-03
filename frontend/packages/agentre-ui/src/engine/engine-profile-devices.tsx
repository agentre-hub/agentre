// 引擎配置编辑框末尾只读的「各设备上」：每台参与派发的设备一行，写这份配置所属运行时
// 在那台设备上的版本，以及「可运行（经供应商 / 原生登录）」或跑不了的原因。数据由宿主经
// engineProfiles.deviceStatus 端口给（派发判定的逐设备输出），这里只负责呈现。
import * as React from "react";
import { Loader2, Monitor, Server } from "lucide-react";

import { useUiTranslation as useTranslation } from "../i18n";
import { cn } from "../lib/utils";

import {
  DeviceLabel,
  deviceLabels,
  type DeviceLabelParts,
} from "../device/device-label";
import { engineDeviceReasonText } from "./engine-device-reason";
import type { EngineDeviceStatusView, EngineID } from "./ports";
import { useEngineSettingsPorts } from "./ports-context";

type LoadState =
  | { kind: "loading" }
  | { kind: "ready"; devices: EngineDeviceStatusView[] }
  | { kind: "failed" };

export function EngineProfileDevices({
  profileId,
  providerName,
  onOpenDevice,
}: {
  profileId: EngineID;
  /** 配置绑定的供应商名；空 = 走 CLI 原生登录。 */
  providerName?: string;
  /** 宿主打开「设备」页并展开那台设备；缺席时各行只读。 */
  onOpenDevice?: (fingerprint: string) => void;
}) {
  const { t } = useTranslation();
  const ports = useEngineSettingsPorts();
  const deviceStatus = ports.engineProfiles?.deviceStatus;
  const [state, setState] = React.useState<LoadState>({ kind: "loading" });
  const headingId = React.useId();

  React.useEffect(() => {
    if (!deviceStatus) return;
    let cancelled = false;
    setState({ kind: "loading" });
    deviceStatus(profileId).then(
      (devices) => {
        if (!cancelled) setState({ kind: "ready", devices: devices ?? [] });
      },
      () => {
        if (!cancelled) setState({ kind: "failed" });
      },
    );
    return () => {
      cancelled = true;
    };
  }, [deviceStatus, profileId]);

  if (!deviceStatus) return null;

  const selfLabel = t("newSessionDevice.self");
  const labels =
    state.kind === "ready"
      ? deviceLabels(state.devices, (device) => ({
          fingerprint: device.fingerprint,
          name: device.name || (device.isSelf ? selfLabel : ""),
          kind: device.kind,
        }))
      : undefined;

  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-2">
      <span id={headingId} className="text-xs font-medium">
        {t("engineProfiles.profile.devices.title")}
      </span>
      {state.kind === "loading" ? (
        <div className="flex items-center gap-2 rounded-lg bg-field-fill px-3 py-2 text-2xs text-muted-foreground">
          <Loader2 className="size-3.5 animate-spin" aria-hidden="true" />
          {t("common.loading")}
        </div>
      ) : state.kind === "failed" ? (
        <p className="rounded-lg bg-field-fill px-3 py-2 text-2xs text-muted-foreground">
          {t("engineProfiles.profile.devices.loadFailed")}
        </p>
      ) : state.devices.length === 0 ? (
        <p className="rounded-lg bg-field-fill px-3 py-2 text-2xs text-muted-foreground">
          {t("engineProfiles.profile.devices.empty")}
        </p>
      ) : (
        <div className="flex flex-col overflow-hidden rounded-lg bg-field-fill">
          {state.devices.map((device) => (
            <DeviceRow
              key={device.fingerprint}
              device={device}
              label={labels?.(device)}
              providerName={providerName}
              onOpen={
                onOpenDevice
                  ? () => onOpenDevice(device.fingerprint)
                  : undefined
              }
            />
          ))}
        </div>
      )}
    </section>
  );
}

function DeviceRow({
  device,
  label,
  providerName,
  onOpen,
}: {
  device: EngineDeviceStatusView;
  label?: DeviceLabelParts;
  providerName?: string;
  onOpen?: () => void;
}) {
  const { t } = useTranslation();
  const Icon = device.kind === "agentred" ? Server : Monitor;
  // 派发结果里本机没有账号名时 name 为空：写「本机」；有名字时另挂「这台电脑」标记（同设备页）。
  const selfLabel = t("newSessionDevice.self");
  const displayName = device.name || (device.isSelf ? selfLabel : "");
  const shown = label ?? {
    name: displayName,
    kind: "" as const,
    fingerprint: "",
  };
  const showSelfBadge = device.isSelf && displayName !== selfLabel;
  const verdict = device.eligible
    ? providerName
      ? t("engineProfiles.profile.devices.runnableProvider", {
          provider: providerName,
        })
      : t("engineProfiles.profile.devices.runnableNative")
    : device.reason
      ? engineDeviceReasonText(device.reason, t)
      : t("engineProfiles.profile.reason.unknown");
  const body = (
    <>
      <Icon
        className={cn(
          "size-4 shrink-0",
          !device.eligible && "text-muted-foreground",
        )}
        aria-hidden="true"
      />
      <span className="flex min-w-0 flex-1 flex-col">
        <span className="flex min-w-0 items-center gap-1.5">
          <DeviceLabel
            parts={shown}
            nameClassName={cn(
              "text-xs font-medium",
              !device.eligible && "text-muted-foreground",
            )}
            suffixClassName="text-xs font-medium text-muted-foreground"
          />
          {showSelfBadge ? (
            <span className="shrink-0 rounded-sm bg-primary-soft px-1.5 py-0.5 text-2xs font-semibold text-primary-text">
              {t("devices.row.thisDevice")}
            </span>
          ) : null}
        </span>
        {device.version ? (
          <span className="truncate font-mono text-2xs text-muted-foreground">
            {device.version}
          </span>
        ) : null}
      </span>
      <span
        className={cn(
          "max-w-[55%] shrink-0 truncate rounded-sm px-1.5 py-0.5 font-mono text-2xs",
          device.eligible
            ? "bg-status-running-bg text-status-running-text"
            : "bg-status-waiting-bg text-status-waiting-text",
        )}
      >
        {verdict}
      </span>
    </>
  );
  const rowClass = "flex min-w-0 items-center gap-2.5 px-3 py-2 text-left";
  return onOpen ? (
    <button
      type="button"
      className={cn(
        rowClass,
        "w-full cursor-pointer transition-colors hover:bg-accent/45 focus-visible:focus-outline",
      )}
      onClick={onOpen}
    >
      {body}
    </button>
  ) : (
    <div className={rowClass}>{body}</div>
  );
}
