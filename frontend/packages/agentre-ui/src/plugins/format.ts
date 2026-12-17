import type { PluginDeviceStateView } from "./types";

type TranslateFn = (key: string, opts?: Record<string, unknown>) => string;

const UNKNOWN_PERMISSION = null;

/**
 * 将权限标识（或「network: host」这类带冒号明细的项）映射为用户可读文案，未知标识回退原值。
 */
export function formatPermissionLabel(raw: string, t: TranslateFn): string {
  const trimmed = raw.trim();
  if (!trimmed) return raw;
  const colonIdx = trimmed.indexOf(":");
  const id = (colonIdx >= 0 ? trimmed.slice(0, colonIdx) : trimmed).trim();
  const rest = colonIdx >= 0 ? trimmed.slice(colonIdx) : "";
  let label: string | null = UNKNOWN_PERMISSION;
  switch (id.toLowerCase()) {
    case "network":
      label = t("plugins.permissions.network");
      break;
    case "subprocess":
      label = t("plugins.permissions.subprocess");
      break;
    default:
      break;
  }
  if (!label) return raw;
  return `${label}${rest}`;
}

export function formatPermissionList(
  permissions: readonly string[],
  t: TranslateFn,
): string {
  return permissions.map((item) => formatPermissionLabel(item, t)).join(", ");
}

/**
 * 宿主在插件启动连接期间会上报 state="stopped" 且 reason/reasonCode="starting"。
 */
export function isDeviceStarting(
  device: Pick<PluginDeviceStateView, "state" | "reason" | "reasonCode">,
): boolean {
  if (device.state !== "stopped") return false;
  const reason = (device.reasonCode ?? device.reason ?? "")
    .trim()
    .toLowerCase();
  return reason === "starting";
}
