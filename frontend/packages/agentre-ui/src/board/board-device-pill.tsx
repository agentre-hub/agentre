import { Monitor, Server } from "lucide-react";

import {
  DeviceLabel,
  deviceLabels,
  type DeviceLabelParts,
} from "../device/device-label";
import { engineDeviceReasonText } from "../engine/engine-device-reason";
import type { EngineDeviceReasonView } from "../engine/ports";
import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";

import { usePickerOpen } from "./use-picker-open";

/** 设备那一颗的一个候选：宿主用自己的派发函数算出来，顺序即派发顺序。 */
export interface BoardDeviceOption {
  fingerprint: string;
  /** 设备名；空时显示指纹。`isSelf` 时不看它，写「这台电脑」。 */
  name: string;
  /** desktop / agentred，决定图标。 */
  kind: string;
  /** 这一行就是宿主自己这台电脑（只有桌面端有）。 */
  isSelf?: boolean;
  eligible: boolean;
  /** 任务的项目在这台设备上的路径；没项目或没路径时不填。 */
  projectPath?: string;
  /** 跑不了时的原因（共享派发函数的原因码）。 */
  reason?: EngineDeviceReasonView | null;
}

export interface BoardDevicePillProps {
  /** 共享 pill 形状（`TASK_PILL_CLASS` 经 `ExecPillContext.className` 递给宿主）。 */
  className: string;
  devices: readonly BoardDeviceOption[];
  /** 设备指纹；空串 = 自动（按派发规则选）。 */
  value: string;
  onChange: (fingerprint: string) => void;
  disabled?: boolean;
  /** 宿主要自己管弹层开合时传（如挂到系统返回上）；不传由组件自己管。 */
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
}

function DeviceIcon({ kind }: { kind: string }) {
  const Comp = kind === "agentred" ? Server : Monitor;
  return <Comp className="size-3 shrink-0" aria-hidden="true" />;
}

/**
 * 任务表单执行段的**设备**那一颗（规格 2026-11-25「看板任务」）：可选，不选 = 自动；从
 * 任务开会话时它就是手动指定的那台，之后跑不了时回落到自动结果（同新会话）。
 *
 * 跑不了的设备**留在列表里并写原因**：藏掉的话，用户只会得出「那台设备不存在」这个错误
 * 结论。选中的那台已不在候选里时照样写出存下的指纹，不装作「自动」。
 */
export function BoardDevicePill({
  className,
  devices,
  value,
  onChange,
  disabled,
  open: openProp,
  onOpenChange,
}: BoardDevicePillProps) {
  const { t } = useUiTranslation();
  const [open, setOpen] = usePickerOpen(openProp, onOpenChange);
  const nameOf = (d: BoardDeviceOption) =>
    d.isSelf ? t("board.exec.thisComputer") : d.name || d.fingerprint;
  const labels = deviceLabels(devices, (device) => ({
    fingerprint: device.fingerprint,
    name: nameOf(device),
    kind: device.kind,
  }));
  const partsOf = (device: BoardDeviceOption): DeviceLabelParts =>
    labels(device);
  const selected = value
    ? devices.find((d) => d.fingerprint === value)
    : undefined;
  const selectedParts = selected ? partsOf(selected) : undefined;

  const pick = (fingerprint: string) => {
    onChange(fingerprint);
    setOpen(false);
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          data-testid="board-device-pill"
          disabled={disabled}
          className={className}
          aria-label={t("board.exec.deviceAria")}
        >
          {selected ? <DeviceIcon kind={selected.kind} /> : null}
          {selected && selectedParts ? (
            <DeviceLabel parts={selectedParts} className="gap-0" />
          ) : (
            <span className={cn("truncate", !value && "text-muted-foreground")}>
              {value || t("board.exec.deviceAuto")}
            </span>
          )}
        </button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-72 p-0">
        <div className="px-3 pt-2 pb-1 text-2xs font-semibold">
          {t("board.exec.devicePickerTitle")}
        </div>
        <div className="flex max-h-64 flex-col gap-0.5 overflow-y-auto p-1">
          <button
            type="button"
            data-testid="board-device-row-auto"
            onClick={() => pick("")}
            className={cn(
              "flex w-full cursor-pointer items-center gap-2 rounded-md px-2 py-2 text-left text-xs transition-colors hover:bg-accent focus-visible:focus-outline",
              !value && "bg-button-fill",
            )}
          >
            {t("board.exec.deviceAuto")}
          </button>
          {devices.map((d) => (
            <button
              key={d.fingerprint}
              type="button"
              data-testid={`board-device-row-${d.fingerprint}`}
              disabled={!d.eligible}
              onClick={() => pick(d.fingerprint)}
              className={cn(
                "flex w-full items-start gap-2 rounded-md px-2 py-2 text-left focus-visible:focus-outline",
                d.eligible
                  ? "cursor-pointer hover:bg-accent"
                  : "cursor-not-allowed opacity-60",
                d.fingerprint === value && "bg-button-fill",
              )}
            >
              <span className="mt-0.5 text-muted-foreground">
                <DeviceIcon kind={d.kind} />
              </span>
              <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                <DeviceLabel
                  parts={partsOf(d)}
                  nameClassName="text-xs font-semibold"
                  suffixClassName="text-xs font-semibold text-muted-foreground"
                />
                {d.projectPath ? (
                  <span
                    title={d.projectPath}
                    className="truncate font-mono text-2xs text-muted-foreground"
                  >
                    {d.projectPath}
                  </span>
                ) : null}
                {!d.eligible && d.reason ? (
                  <span className="truncate text-2xs text-status-waiting-text">
                    {engineDeviceReasonText(d.reason, t)}
                  </span>
                ) : null}
              </span>
            </button>
          ))}
        </div>
      </PopoverContent>
    </Popover>
  );
}
