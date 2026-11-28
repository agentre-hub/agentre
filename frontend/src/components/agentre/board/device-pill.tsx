import * as React from "react";
import { Monitor, Server } from "lucide-react";
import { useTranslation } from "react-i18next";

import {
  Popover,
  PopoverContent,
  PopoverTrigger,
  cn,
  engineDeviceReasonText,
  useUiTranslation,
} from "@agentre-hub/agentre-ui";

import { ListNewSessionCandidates } from "../../../../wailsjs/go/app/App";
import type { dispatch_svc } from "../../../../wailsjs/go/models";
import { EventsOn } from "../../../../wailsjs/runtime/runtime";

export type BoardDevicePillProps = {
  /** 共享包递过来的 pill 形状；一排触发器必须是同一串。 */
  className: string;
  agentId: number;
  /** `null` = 未归属；设备上这个项目的路径靠它算。 */
  projectId: number | null;
  /** 任务选的引擎配置；`null` = 跟随成员。哪台设备能跑要看它。 */
  engineProfileId: number | null;
  /** 设备指纹；空串 = 自动（按派发规则选）。 */
  value: string;
  onChange: (fingerprint: string) => void;
  disabled?: boolean;
};

// remote_device_watcher_svc 的在线态推送通道。
const REMOTE_DEVICE_STATE_EVENT = "remote.device.state";

function DeviceIcon({ kind }: { kind: string }) {
  const Comp = kind === "agentred" ? Server : Monitor;
  return <Comp className="size-3 shrink-0" aria-hidden="true" />;
}

/**
 * 任务表单执行段的**设备**那一颗（规格 2026-11-25「看板任务」，取代执行目标胶囊）：可选，
 * 不选 = 自动；从任务开会话时它就是手动指定的那台，之后跑不了时回落到自动结果（同新会话）。
 * 候选与能不能跑取自派发函数（`ListNewSessionCandidates`，带任务的成员、项目与引擎配置），
 * 设备上下线推送时重算。跑不了的设备**留在列表里并写原因**：藏掉的话，用户只会得出「那台
 * 设备不存在」这个错误结论。
 */
export function BoardDevicePill({
  className,
  agentId,
  projectId,
  engineProfileId,
  value,
  onChange,
  disabled,
}: BoardDevicePillProps) {
  const { t } = useTranslation();
  const { t: tu } = useUiTranslation();
  const [open, setOpen] = React.useState(false);
  const [devices, setDevices] = React.useState<dispatch_svc.DeviceResult[]>([]);
  const reqRef = React.useRef(0);

  const reload = React.useCallback(async () => {
    const req = ++reqRef.current;
    try {
      const plan = await ListNewSessionCandidates({
        agentId,
        projectId: projectId ?? 0,
        engineProfileId: engineProfileId ?? 0,
        manualDevice: "",
      });
      if (req === reqRef.current) setDevices(plan?.devices ?? []);
    } catch (e) {
      // 算不出来就只剩「自动」：任务照样存得下，开会话时由派发兜底。
      if (req === reqRef.current) setDevices([]);
      console.error("[board] device candidates failed", e);
    }
  }, [agentId, projectId, engineProfileId]);

  React.useEffect(() => {
    void reload();
  }, [reload]);
  React.useEffect(() => {
    const off = EventsOn(REMOTE_DEVICE_STATE_EVENT, () => void reload());
    return () => off?.();
  }, [reload]);

  const nameOf = (d: dispatch_svc.DeviceResult) =>
    d.isSelf ? t("issues.exec.kinds.local") : d.name || d.fingerprint;
  const selected = value
    ? devices.find((d) => d.fingerprint === value)
    : undefined;

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          data-testid="board-device-pill"
          disabled={disabled}
          className={className}
          aria-label={t("issues.exec.deviceAria")}
        >
          {selected ? <DeviceIcon kind={selected.kind} /> : null}
          <span className={cn("truncate", !value && "text-muted-foreground")}>
            {selected
              ? nameOf(selected)
              : value
                ? value
                : t("issues.exec.deviceAuto")}
          </span>
        </button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-72 p-0">
        <div className="px-3 py-2 text-2xs font-semibold">
          {t("issues.exec.devicePickerTitle")}
        </div>
        <div className="max-h-64 overflow-y-auto">
          <button
            type="button"
            data-testid="board-device-row-auto"
            onClick={() => {
              onChange("");
              setOpen(false);
            }}
            className="flex w-full cursor-pointer items-center gap-2 px-3 py-2 text-left text-xs transition-colors hover:bg-accent"
          >
            {t("issues.exec.deviceAuto")}
          </button>
          {devices.map((d) => (
            <button
              key={d.fingerprint}
              type="button"
              data-testid={`board-device-row-${d.fingerprint}`}
              disabled={!d.eligible}
              onClick={() => {
                onChange(d.fingerprint);
                setOpen(false);
              }}
              className={cn(
                "flex w-full items-start gap-2 px-3 py-2 text-left",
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
                <span className="truncate text-xs font-semibold">
                  {nameOf(d)}
                </span>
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
                    {engineDeviceReasonText(d.reason, tu)}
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
