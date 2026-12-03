// 设置 › 设备页的一行（spec 2026-11-25「设备页」）：在线状态、设备类型图标、名称、标签、
// 类型与版本、系统、装有的运行时摘要；离线时写「离线 · 上次在线 <时间>」。展开一行显示
// 这台设备上报的情况。
//
// 桌面端与控制台共用这一行。宿主独有的东西——行菜单（改名、删除、升级、端口转发、TLS
// 信任…）、直连地址、配对告警、另一台桌面端的会话列表——经插槽进来；拖动排序的传感器
// 也在宿主（包里没有 dnd-kit），这里只收 DeviceRowDragBinding 与上移/下移回调。
import * as React from "react";
import {
  ChevronDown,
  ChevronRight,
  GripVertical,
  Monitor,
  Pin,
  Server,
} from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { formatRelativeTime } from "../lib/relative-time";

import { DeviceFactsDetail } from "./device-facts-detail";
import {
  DeviceLabel,
  deviceLabelText,
  type DeviceLabelParts,
} from "./device-label";
import { deviceRuntimeSummary } from "./device-runtimes";
import type {
  DeviceDetailPorts,
  DeviceListItemView,
  DeviceRowDragBinding,
} from "./types";

export type DeviceListRowProps = {
  device: DeviceListItemView;
  /** 整份列表算出的标签；缺席时只显示原来的名字。 */
  label?: DeviceLabelParts;
  now: number;
  expanded: boolean;
  onExpandedChange: (expanded: boolean) => void;
  /** 宿主的拖动实现（useSortable 的结果）；不传 = 不能拖。 */
  drag?: DeviceRowDragBinding;
  /** 拖动柄上的方向键等价物；两个都不传 = 这一行不能排序。 */
  onMoveUp?: () => void;
  onMoveDown?: () => void;
  /** 「本机始终排第一」开着时的本机行：固定在第一位，不画排序柄。 */
  pinned?: boolean;
  /** 配对行告警（TOFU 不符、协议拒绝）：状态点改成告警色。 */
  alert?: boolean;
  /** 名称旁的宿主徽标（例如 TLS 信任模式）。 */
  badges?: React.ReactNode;
  /** 副行末尾的宿主信息（例如直连地址、版本徽标、可达路径）。 */
  meta?: React.ReactNode;
  /** 行菜单。 */
  menu?: React.ReactNode;
  /** 标题行下方的宿主内容（告警、升级进度、端口转发…），不随展开收起。 */
  children?: React.ReactNode;
  /** 展开区的写入口。 */
  detail?: DeviceDetailPorts;
  /** 展开区末尾的宿主内容。 */
  detailExtra?: React.ReactNode;
  /** 行根节点的 data-testid；宿主沿用自己的测试锚点。 */
  testId?: string;
};

export function DeviceListRow(props: DeviceListRowProps) {
  const { t } = useUiTranslation();
  const { device, now, drag } = props;
  const reorderable = Boolean(props.onMoveUp || props.onMoveDown);
  const Icon = device.kind === "agentred" ? Server : Monitor;
  // 名字始终是这一行自己的；标签只给它补后缀。
  const label: DeviceLabelParts = {
    kind: "",
    fingerprint: "",
    ...props.label,
    name: device.name,
  };
  const fullLabel = deviceLabelText(label, t);

  // 柄聚焦后直接按 ↑/↓ 就移动这一行；空格提起后的方向键走宿主的 KeyboardSensor。
  const onHandleKeyDown = (e: React.KeyboardEvent<HTMLElement>) => {
    if (!drag?.isDragging && (e.key === "ArrowUp" || e.key === "ArrowDown")) {
      e.preventDefault();
      if (e.key === "ArrowUp") props.onMoveUp?.();
      else props.onMoveDown?.();
      return;
    }
    drag?.handle?.listeners?.onKeyDown?.(e);
  };

  const statusText = device.online
    ? null
    : device.kind === "desktop"
      ? device.lastSeenAt > 0
        ? t("devices.row.appNotRunningSince", {
            time: formatRelativeTime(device.lastSeenAt, now, t),
          })
        : t("devices.row.appNotRunning")
      : device.lastSeenAt > 0
        ? t("devices.row.offlineSince", {
            time: formatRelativeTime(device.lastSeenAt, now, t),
          })
        : t("devices.row.offline");

  const toggleLabel = props.expanded
    ? t("devices.row.collapse", { name: fullLabel })
    : t("devices.row.expand", { name: fullLabel });

  return (
    <div
      ref={drag?.setNodeRef}
      style={drag?.style}
      data-testid={props.testId ?? "device-list-row"}
      data-fingerprint={device.fingerprint}
      className={cn(
        "flex flex-col gap-1 rounded-md p-3",
        props.alert ? "bg-destructive/5" : "bg-field-fill",
      )}
    >
      <div className="flex items-center gap-3">
        {reorderable ? (
          <button
            type="button"
            ref={drag?.handle?.ref}
            aria-label={t("devices.row.reorder", { name: fullLabel })}
            {...(drag?.handle?.attributes ?? {})}
            {...(drag?.handle?.listeners ?? {})}
            onKeyDown={onHandleKeyDown}
            className={cn(
              "shrink-0 touch-none select-none rounded-sm text-muted-foreground hover:text-foreground focus-visible:focus-outline",
              drag && "cursor-grab",
            )}
          >
            <GripVertical className="size-3.5" aria-hidden="true" />
          </button>
        ) : props.pinned ? (
          <Pin
            role="img"
            aria-label={t("devices.row.pinned")}
            className="size-3.5 shrink-0 text-muted-foreground"
          />
        ) : null}
        <span
          aria-label={
            device.online ? t("devices.row.online") : t("devices.row.offline")
          }
          className={cn(
            "size-2 shrink-0 rounded-full",
            props.alert
              ? "bg-destructive"
              : device.online
                ? "bg-status-running"
                : "bg-muted-foreground",
          )}
        />
        <div className="flex size-7 shrink-0 items-center justify-center rounded-md bg-secondary">
          <Icon className="size-4" aria-hidden="true" />
        </div>
        <div className="min-w-0 flex-1">
          <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
            <DeviceLabel
              parts={label}
              nameClassName="font-medium"
              suffixClassName="font-medium text-muted-foreground"
            />
            {device.isSelf ? (
              <span className="rounded-sm bg-primary-soft px-1.5 py-0.5 text-2xs font-semibold text-primary-text">
                {t("devices.row.thisDevice")}
              </span>
            ) : null}
            {props.badges}
            {device.labels.map((label) => (
              <span
                key={label}
                className="rounded-sm bg-button-fill px-1.5 py-0.5 text-2xs text-muted-foreground"
              >
                {label}
              </span>
            ))}
          </div>
          <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground">
            <span>
              {device.kind === "agentred"
                ? t("devices.row.kind.agentred")
                : t("devices.row.kind.desktop")}
            </span>
            {device.version ? (
              <span className="font-mono">{device.version}</span>
            ) : null}
            {device.platform ? (
              <>
                <span aria-hidden="true">·</span>
                <span className="font-mono">{device.platform}</span>
              </>
            ) : null}
            {statusText ? (
              <>
                <span aria-hidden="true">·</span>
                <span>{statusText}</span>
              </>
            ) : null}
            {props.meta}
          </div>
        </div>
        <span
          data-testid="device-runtime-summary"
          className="max-w-[40%] shrink-0 truncate text-2xs text-muted-foreground"
        >
          {deviceRuntimeSummary(device.facts, t)}
        </span>
        <button
          type="button"
          aria-expanded={props.expanded}
          aria-label={toggleLabel}
          title={toggleLabel}
          onClick={() => props.onExpandedChange(!props.expanded)}
          className="flex size-7 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:focus-outline"
        >
          {props.expanded ? (
            <ChevronDown className="size-4" aria-hidden="true" />
          ) : (
            <ChevronRight className="size-4" aria-hidden="true" />
          )}
        </button>
        {props.menu}
      </div>
      {props.children}
      {props.expanded ? (
        <DeviceFactsDetail device={device} now={now} ports={props.detail}>
          {props.detailExtra}
        </DeviceFactsDetail>
      ) : null}
    </div>
  );
}
