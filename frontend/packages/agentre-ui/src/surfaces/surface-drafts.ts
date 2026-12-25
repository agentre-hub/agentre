/**
 * 基于 `LocalDraftStore` 的界面插件草稿端口工厂，作用域键由宿主决定。
 */

import type { SurfaceIdentity } from "./identity";
import type { LocalDraftStore } from "./local-draft-store";
import type { SurfaceDraftsPort } from "./port";
import { MAX_SURFACE_VALUES_BYTES } from "./protocol";

export const SURFACE_DRAFT_PREFIX = "surface:";

export interface CreateSurfaceDraftsPortOptions {
  store: Pick<LocalDraftStore, "load" | "save">;
  /** 宿主提供的作用域标识（或按 sessionId 计算）；返回空串时读写均静默跳过。 */
  scope: string | ((sessionId: number) => string);
}

/** 某一作用域下所有界面插件草稿的键前缀；空作用域返回空串。 */
export function surfaceDraftScopePrefix(scope: string): string {
  return scope ? `${SURFACE_DRAFT_PREFIX}${scope}:` : "";
}

/** 构造一条界面插件草稿的存储键；空作用域返回空串。 */
export function formatSurfaceDraftKey(
  scope: string,
  identity: SurfaceIdentity,
): string {
  const prefix = surfaceDraftScopePrefix(scope);
  if (!prefix) return "";
  return `${prefix}${identity.message}:${identity.surface}:${identity.index}:${identity.digest}`;
}

export function createSurfaceDraftsPort(
  options: CreateSurfaceDraftsPortOptions,
): SurfaceDraftsPort {
  const resolveScope = (sessionId: number): string =>
    typeof options.scope === "function"
      ? options.scope(sessionId)
      : options.scope;

  return {
    load(sessionId, identity) {
      const key = formatSurfaceDraftKey(resolveScope(sessionId), identity);
      if (!key) return undefined;
      return options.store.load(key);
    },
    save(sessionId, identity, values) {
      const key = formatSurfaceDraftKey(resolveScope(sessionId), identity);
      if (!key) return;
      options.store.save(key, values, { maxBytes: MAX_SURFACE_VALUES_BYTES });
    },
  };
}

/** 清除某一作用域下全部界面插件草稿；空作用域静默跳过。 */
export function clearSurfaceDraftsByScope(
  store: Pick<LocalDraftStore, "removeByPrefix">,
  scope: string,
): void {
  const prefix = surfaceDraftScopePrefix(scope);
  if (!prefix) return;
  store.removeByPrefix(prefix);
}
