/**
 * 跨设备程序应用键编码与解码：
 *
 * 多台设备可能安装相同本地 id 的程序应用（如 `status-panel`），
 * 而共享 `AppsPort` 仅按 `id` 寻址；宿主对非本机（或跨设备列表中的）程序应用以
 * `<deviceFingerprint>::<rawAppId>` 唯一标识，避免不同设备上的同名应用互相覆盖。
 */

const PROGRAM_APP_SEPARATOR = "::";

export function encodeProgramAppId(
  deviceFingerprint: string,
  rawAppId: string,
): string {
  return `${deviceFingerprint}${PROGRAM_APP_SEPARATOR}${rawAppId}`;
}

export function decodeProgramAppId(
  compositeId: string,
): { deviceFingerprint: string; rawAppId: string } | null {
  const idx = compositeId.indexOf(PROGRAM_APP_SEPARATOR);
  if (idx <= 0) return null;
  const deviceFingerprint = compositeId.slice(0, idx);
  const rawAppId = compositeId.slice(idx + PROGRAM_APP_SEPARATOR.length);
  if (!deviceFingerprint || !rawAppId) return null;
  return { deviceFingerprint, rawAppId };
}
