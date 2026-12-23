/**
 * 桌面端界面插件未发送草稿的本机存储适配器，复用 `local-drafts.ts` 的 localStorage + LRU 池。
 */

import {
  MAX_SURFACE_VALUES_BYTES,
  type SurfaceDraftsPort,
  type SurfaceIdentity,
} from "@agentre-hub/agentre-ui";

import {
  loadLocalDraft,
  removeLocalDraftsByPrefix,
  saveLocalDraft,
} from "./local-drafts";

const SURFACE_DRAFT_PREFIX = "surface:";

function sessionPrefixOf(sessionId: number): string {
  return `${SURFACE_DRAFT_PREFIX}s:${sessionId}:`;
}

/**
 * 界面插件草稿的存储键：本机会话号（或对端作用域）+ 内容标识四元组。
 * 同一位置出现不同内容摘要时键不同，不会读到旧草稿。
 */
export function surfaceDraftKey(
  sessionId: number,
  identity: SurfaceIdentity,
  scope?: string,
): string {
  const prefix = scope
    ? `${SURFACE_DRAFT_PREFIX}${scope}:`
    : sessionPrefixOf(sessionId);
  return `${prefix}${identity.message}:${identity.surface}:${identity.index}:${identity.digest}`;
}

/** 构造桌面端 `SurfaceDraftsPort`；对端标签页传入 `scope` 以隔离固定的占位 `sessionId`。 */
export function createDesktopSurfaceDraftsPort(
  scope?: string,
): SurfaceDraftsPort {
  return {
    load(sessionId, identity) {
      return loadLocalDraft(surfaceDraftKey(sessionId, identity, scope));
    },
    save(sessionId, identity, values) {
      saveLocalDraft(surfaceDraftKey(sessionId, identity, scope), values, {
        maxBytes: MAX_SURFACE_VALUES_BYTES,
      });
    },
  };
}

/** 本机会话共用的稳定端口实例。 */
export const desktopSurfaceDrafts: SurfaceDraftsPort =
  createDesktopSurfaceDraftsPort();

/** 删除会话时清掉该会话在本机留下的全部界面插件草稿。 */
export function clearSessionSurfaceDrafts(sessionId: number): void {
  removeLocalDraftsByPrefix(sessionPrefixOf(sessionId));
}
