/**
 * 对话卡片未发送字段值的本机草稿存储（localStorage + LRU 上限）。
 *
 * 卡片草稿只留在当前设备，跨滚动卸载、切会话与重启恢复；达到上限时按最近最少使用
 * 淘汰旧条目，防止长期使用撑爆 localStorage。存储不可用或配额满时静默退回内存态，
 * 绝不打断卡片交互。
 */

import { getBrowserStorage } from "./platform";

export const CARD_DRAFT_STORAGE_PREFIX = "agentre:card-draft:";
const CARD_DRAFT_LRU_KEY = "agentre:card-draft-lru";

/** 本机保留的未发送卡片草稿上限；超出时淘汰最久未读写的条目。 */
export const MAX_CARD_DRAFTS = 200;

function storageKeyOf(key: string): string {
  return `${CARD_DRAFT_STORAGE_PREFIX}${key}`;
}

export function scopedCardDraftKey(scope: string, key: string): string {
  if (!scope || !key) return "";
  return `${scope}:${key}`;
}

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function readLruOrder(storage: Storage): string[] {
  try {
    const raw = storage.getItem(CARD_DRAFT_LRU_KEY);
    if (!raw) return [];
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter((item): item is string => typeof item === "string");
  } catch {
    return [];
  }
}

function writeLruOrder(storage: Storage, order: string[]): void {
  try {
    if (order.length === 0) {
      storage.removeItem(CARD_DRAFT_LRU_KEY);
    } else {
      storage.setItem(CARD_DRAFT_LRU_KEY, JSON.stringify(order));
    }
  } catch {
    // 忽略索引写失败，草稿读取仍可按单键工作。
  }
}

function touchLru(storage: Storage, key: string): string[] {
  const order = readLruOrder(storage).filter((k) => k !== key);
  order.push(key);
  return order;
}

function removeLru(storage: Storage, key: string): void {
  const order = readLruOrder(storage);
  const next = order.filter((k) => k !== key);
  if (next.length !== order.length) {
    writeLruOrder(storage, next);
  }
}

/** 读取一张卡片的未发送草稿；不存在、损坏或存储不可用时返回 undefined。 */
export function loadCardDraft(
  key: string,
): Record<string, unknown> | undefined {
  if (!key) return undefined;
  const storage = getBrowserStorage();
  if (!storage) return undefined;
  try {
    const raw = storage.getItem(storageKeyOf(key));
    if (!raw) return undefined;
    const parsed: unknown = JSON.parse(raw);
    if (!isPlainRecord(parsed)) return undefined;
    writeLruOrder(storage, touchLru(storage, key));
    return { ...parsed };
  } catch {
    return undefined;
  }
}

/** 保存或清除一张卡片的未发送草稿；传 null 或空对象时移除。 */
export function saveCardDraft(
  key: string,
  values: Record<string, unknown> | null,
): void {
  if (!key) return;
  const storage = getBrowserStorage();
  if (!storage) return;
  const fullKey = storageKeyOf(key);
  try {
    if (values === null || Object.keys(values).length === 0) {
      storage.removeItem(fullKey);
      removeLru(storage, key);
      return;
    }
    const order = touchLru(storage, key);
    while (order.length > MAX_CARD_DRAFTS) {
      const evicted = order.shift();
      if (evicted) {
        storage.removeItem(storageKeyOf(evicted));
      }
    }
    storage.setItem(fullKey, JSON.stringify(values));
    writeLruOrder(storage, order);
  } catch {
    // 隐私模式或配额满时静默忽略，卡片内存态仍保持正常交互。
  }
}

/** 本机存着草稿、键以 prefix 开头的那些键；只列键，不算一次读写。 */
export function listCardDraftKeys(prefix: string): string[] {
  const storage = getBrowserStorage();
  if (!storage) return [];
  try {
    const full = storageKeyOf(prefix);
    const keys: string[] = [];
    for (let i = 0; i < storage.length; i += 1) {
      const key = storage.key(i);
      if (key?.startsWith(full)) {
        keys.push(key.slice(CARD_DRAFT_STORAGE_PREFIX.length));
      }
    }
    return keys;
  } catch {
    return [];
  }
}

/** 按会话作用域隔离读取卡片草稿（供占位 sessionId 固定的对端标签页使用）。 */
export function loadScopedCardDraft(
  scope: string,
  key: string,
): Record<string, unknown> | undefined {
  return loadCardDraft(scopedCardDraftKey(scope, key));
}

/** 按会话作用域隔离保存或清除卡片草稿。 */
export function saveScopedCardDraft(
  scope: string,
  key: string,
  values: Record<string, unknown> | null,
): void {
  saveCardDraft(scopedCardDraftKey(scope, key), values);
}

/** 清除本机全部卡片草稿与 LRU 索引，不动界面偏好等其他 localStorage 键。 */
export function clearAllCardDrafts(): void {
  const storage = getBrowserStorage();
  if (!storage) return;
  try {
    const toRemove: string[] = [];
    for (let i = 0; i < storage.length; i += 1) {
      const k = storage.key(i);
      if (
        k &&
        (k.startsWith(CARD_DRAFT_STORAGE_PREFIX) || k === CARD_DRAFT_LRU_KEY)
      ) {
        toRemove.push(k);
      }
    }
    for (const k of toRemove) {
      storage.removeItem(k);
    }
  } catch {
    // 存储不可用时无需清理。
  }
}
