/**
 * 桌面端界面插件未发送草稿的本机存储适配器，复用共享草稿端口工厂与桌面草稿池。
 */

import {
  clearSurfaceDraftsByScope,
  createSurfaceDraftsPort,
  formatSurfaceDraftKey,
  type SurfaceDraftsPort,
  type SurfaceIdentity,
} from "@agentre-hub/agentre-ui";

import { desktopLocalDraftStore } from "./local-drafts";

function sessionScopeOf(sessionId: number): string {
  return `s:${sessionId}`;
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
  return formatSurfaceDraftKey(scope || sessionScopeOf(sessionId), identity);
}

/** 构造桌面端 `SurfaceDraftsPort`；对端标签页传入 `scope` 以隔离固定的占位 `sessionId`。 */
export function createDesktopSurfaceDraftsPort(
  scope?: string,
): SurfaceDraftsPort {
  return createSurfaceDraftsPort({
    store: desktopLocalDraftStore,
    scope: scope || sessionScopeOf,
  });
}

/** 本机会话共用的稳定端口实例。 */
export const desktopSurfaceDrafts: SurfaceDraftsPort =
  createDesktopSurfaceDraftsPort();

/** 删除会话时清掉该会话在本机留下的全部界面插件草稿。 */
export function clearSessionSurfaceDrafts(sessionId: number): void {
  clearSurfaceDraftsByScope(desktopLocalDraftStore, sessionScopeOf(sessionId));
}
