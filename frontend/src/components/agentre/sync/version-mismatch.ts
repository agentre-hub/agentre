import type { TFunction } from "i18next";

import type { sync_svc } from "../../../../wailsjs/go/models";

export type SyncVersionMismatch = sync_svc.SyncVersionMismatchView;

/** 两端的同步版本 + 「两端需要使用同一版本」;同步页与账号区用同一句,不判断哪一端更旧。 */
export function syncVersionMismatchText(
  mismatch: SyncVersionMismatch,
  t: TFunction,
): string {
  if (!mismatch.serverVersion) {
    return t("sync.status.versionMissingDetail", {
      clientVersion: mismatch.clientVersion,
    });
  }
  return t("sync.status.versionMismatchDetail", {
    serverVersion: mismatch.serverVersion,
    clientVersion: mismatch.clientVersion,
  });
}
