/**
 * 桌面端本机草稿存储（localStorage + LRU 上限），供界面插件、记忆页与审阅共用。
 */

import {
  LOCAL_DRAFT_STORAGE_PREFIX,
  MAX_LOCAL_DRAFTS,
  createLocalDraftStore,
  type LocalDraftStore,
  type SaveLocalDraftOptions,
} from "@agentre-hub/agentre-ui";

import { getBrowserStorage } from "./platform";

export { LOCAL_DRAFT_STORAGE_PREFIX, MAX_LOCAL_DRAFTS };
export type { SaveLocalDraftOptions };

export const desktopLocalDraftStore: LocalDraftStore = createLocalDraftStore({
  getStorage: getBrowserStorage,
});

export function loadLocalDraft(
  key: string,
): Record<string, unknown> | undefined {
  return desktopLocalDraftStore.load(key);
}

export function saveLocalDraft(
  key: string,
  values: Record<string, unknown> | null,
  options?: SaveLocalDraftOptions,
): void {
  desktopLocalDraftStore.save(key, values, options);
}

export function listLocalDraftKeys(prefix: string): string[] {
  return desktopLocalDraftStore.listKeys(prefix);
}

export function removeLocalDraftsByPrefix(prefix: string): void {
  desktopLocalDraftStore.removeByPrefix(prefix);
}
