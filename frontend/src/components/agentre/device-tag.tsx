import * as React from "react";
import { MapPin, Server, Unlink } from "lucide-react";
import { useTranslation } from "react-i18next";

import { cn, StatusMark } from "@agentre-hub/agentre-ui";

type DeviceTagProps = React.ComponentProps<"span"> & {
  deviceId: string;
  deviceName: string;
  online: boolean;
  // lastSeen: 远端离线时显示的"上次在线"时长后缀,例如 "2h"。
  // 由调用方格式化好后传入(空串或 undefined 时不渲染)。仅在 online=false 时生效。
  lastSeen?: string;
  // removed: 这台机器已被移除（spec 2026-11-30「会话所在设备已移除」）。名字由调用方给
  // （见 removedMachineLabel），悬停看全指纹走 title。移除是既成事实，不是离线：不挂离线
  // 图标，也不写离线字样。
  removed?: boolean;
};

// DeviceTag 渲染 agent / location 的设备归属 chip。
//   - deviceId === "" → 本地(蓝色 MapPin)
//   - deviceId !== "" + online → 远端在线(绿色 Server + name)
//   - deviceId !== "" + !online → 远端离线(离线图标 StatusMark,名「离线」+ name [· lastSeen])
//   - deviceId !== "" + removed → 已被移除(断链图标,名「已移除」+ name)
//
// 共享给 MembersTab / Command Palette / 聊天头三处使用,保证视觉一致。
//
// 拆成单文件而不是放进 primitives.tsx,是为了让 device-tag.test.tsx
// 不被 primitives barrel 带进来的 shortcuts → use-project-tree →
// wailsjs 这条传递依赖链污染(否则测试需要额外 vi.mock 一堆运行时桩)。
export function DeviceTag({
  className,
  deviceId,
  deviceName,
  online,
  lastSeen,
  removed,
  ...props
}: DeviceTagProps) {
  const { t } = useTranslation();

  if (!deviceId) {
    return (
      <span
        className={cn(
          "inline-flex items-center gap-1 rounded-sm bg-primary-soft px-1.5 py-0.5 text-2xs font-medium text-primary-text",
          className,
        )}
        {...props}
      >
        <MapPin className="size-3" aria-hidden="true" />
        {t("deviceTag.local")}
      </span>
    );
  }
  if (removed) {
    return (
      <span
        className={cn(
          "inline-flex items-center gap-1 rounded-sm bg-muted px-1.5 py-0.5 text-2xs font-medium text-muted-foreground",
          className,
        )}
        data-removed="true"
        {...props}
      >
        <Unlink
          className="size-3"
          role="img"
          aria-label={t("deviceTag.removed")}
        />
        {deviceName}
      </span>
    );
  }
  if (online) {
    return (
      <span
        className={cn(
          "inline-flex items-center gap-1 rounded-sm bg-status-running-bg px-1.5 py-0.5 text-2xs font-medium text-status-running-text",
          className,
        )}
        {...props}
      >
        <Server className="size-3" aria-hidden="true" />
        {deviceName}
      </span>
    );
  }
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1 rounded-sm bg-muted px-1.5 py-0.5 text-2xs font-medium text-muted-foreground",
        className,
      )}
      {...props}
    >
      <StatusMark state="offline" className="size-3" />
      {deviceName}
      {lastSeen ? ` · ${lastSeen}` : ""}
    </span>
  );
}
