import { shortFingerprint } from "../transcript/transcript-rows";

/**
 * 已移除的设备怎么称呼（spec 2026-11-30「会话所在设备已移除」）：最后的名称；没有名称时
 * 显示指纹前 12 位，`title` 给完整指纹（悬停可看）。会话头与提示条、两个宿主共用这一条。
 */
export function removedMachineLabel(
  name: string | undefined,
  fingerprint: string,
): { text: string; title?: string } {
  const known = name?.trim();
  return known
    ? { text: known }
    : { text: shortFingerprint(fingerprint), title: fingerprint };
}
