// 运行时的呈现辅助：每台设备都按这四种已知运行时报告（spec「上报的内容」），名字取引擎
// 类型标签（Claude Code / Codex…），不显示内部 id。
import type { DeviceFactsReportDTO } from "./types";

/** 设备页逐行列出的已知运行时，顺序即显示顺序。 */
export const DEVICE_KNOWN_RUNTIMES = [
  "claudecode",
  "codex",
  "piagent",
  "antigravity",
] as const;

/** 报告原生登录态的运行时。 */
export const DEVICE_NATIVE_LOGIN_RUNTIMES: readonly string[] = [
  "claudecode",
  "codex",
];

type Translate = (key: string, options?: Record<string, unknown>) => string;

export function deviceRuntimeLabel(runtime: string, t: Translate): string {
  return t(`engineProfiles.backendType.${runtime}.shortLabel`, {
    defaultValue: t(`engineProfiles.backendType.${runtime}.label`, {
      defaultValue: runtime,
    }),
  });
}

/**
 * 行上的运行时摘要：找到了的运行时名，用「 · 」连起来。从没上报过时说「还没上报」，
 * 而不是把它说成什么都没装。
 */
export function deviceRuntimeSummary(
  facts: DeviceFactsReportDTO | null | undefined,
  t: Translate,
): string {
  if (!facts) return t("devices.row.notReported");
  const found = (facts.runtimes ?? []).filter((r) => r.found);
  if (found.length === 0) return t("devices.row.noRuntimes");
  return found.map((r) => deviceRuntimeLabel(r.runtime, t)).join(" · ");
}
