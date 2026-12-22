// 运行时的呈现辅助：每台设备都按清单里要装 CLI 的运行时报告（spec「上报的内容」），名字取引擎
// 类型标签（Claude Code / Codex…），不显示内部 id。
import {
  CLI_RUNTIMES,
  NATIVE_LOGIN_RUNTIMES,
} from "../engine/engine-runtimes.gen";

import type { DeviceFactsReportDTO } from "./types";

/** 设备页逐行列出的已知运行时，顺序即显示顺序。 */
export const DEVICE_KNOWN_RUNTIMES = CLI_RUNTIMES;

/** 报告原生登录态的运行时。 */
export const DEVICE_NATIVE_LOGIN_RUNTIMES: readonly string[] =
  NATIVE_LOGIN_RUNTIMES;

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
