import * as React from "react";

import {
  BoardDevicePill as SharedBoardDevicePill,
  type BoardDeviceOption,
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

function toOption(d: dispatch_svc.DeviceResult): BoardDeviceOption {
  return {
    fingerprint: d.fingerprint,
    name: d.name,
    kind: d.kind,
    isSelf: d.isSelf,
    eligible: d.eligible,
    projectPath: d.projectPath,
    reason: d.reason,
  };
}

/**
 * 任务表单执行段的**设备**那一颗（规格 2026-11-25「看板任务」）的桌面端接线：呈现在共享
 * 包，候选与能不能跑取自派发函数（`ListNewSessionCandidates`，带任务的成员、项目与引擎
 * 配置），设备上下线推送时重算。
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
  const [devices, setDevices] = React.useState<BoardDeviceOption[]>([]);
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
      if (req === reqRef.current)
        setDevices((plan?.devices ?? []).map(toOption));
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

  return (
    <SharedBoardDevicePill
      className={className}
      devices={devices}
      value={value}
      onChange={onChange}
      disabled={disabled}
    />
  );
}
