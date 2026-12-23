/**
 * 本机草稿存储工厂（Storage + LRU 上限），供界面插件、记忆页与审阅共用。
 *
 * 草稿只留在当前设备，跨滚动卸载、切会话与重启恢复；达到上限或存储配额压力时按
 * 最近最少使用淘汰旧条目。存储不可用、条目损坏或配额满时静默降级，绝不打断交互。
 */

export const LOCAL_DRAFT_STORAGE_PREFIX = "agentre:local-draft:";
const LOCAL_DRAFT_LRU_KEY = "agentre:local-draft-lru";

/** 本机保留的未发送草稿上限；超出时淘汰最久未读写的条目。 */
export const MAX_LOCAL_DRAFTS = 200;

export interface SaveLocalDraftOptions {
  /** 单条草稿序列化后的最大 UTF-8 字节数；超出时拒绝写入。 */
  maxBytes?: number;
}

export interface LocalDraftStoreOptions {
  /** 返回宿主提供的 Web Storage 实例；不可用时返回 null。 */
  getStorage: () => Storage | null;
  /** 保留条数上限，默认 `MAX_LOCAL_DRAFTS`。 */
  maxEntries?: number;
}

export interface LocalDraftStore {
  /** 读取一条未发送草稿；不存在、损坏或存储不可用时返回 undefined。 */
  load(key: string): Record<string, unknown> | undefined;
  /** 保存或清除一条未发送草稿；传 null 或空对象时移除。 */
  save(
    key: string,
    values: Record<string, unknown> | null,
    options?: SaveLocalDraftOptions,
  ): void;
  /** 列出键以 prefix 开头的草稿键；只列键，不算一次读写。 */
  listKeys(prefix: string): string[];
  /** 清除所有键以 prefix 开头的草稿，并同步清理 LRU 索引。 */
  removeByPrefix(prefix: string): void;
  /** 清除本机全部草稿与 LRU 索引，不动其他存储键。 */
  clearAll(): void;
}

function storageKeyOf(key: string): string {
  return `${LOCAL_DRAFT_STORAGE_PREFIX}${key}`;
}

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function utf8ByteLength(text: string): number {
  return new TextEncoder().encode(text).length;
}

function readLruOrder(storage: Storage): string[] {
  try {
    const raw = storage.getItem(LOCAL_DRAFT_LRU_KEY);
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
      storage.removeItem(LOCAL_DRAFT_LRU_KEY);
    } else {
      storage.setItem(LOCAL_DRAFT_LRU_KEY, JSON.stringify(order));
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

export function createLocalDraftStore(
  options: LocalDraftStoreOptions,
): LocalDraftStore {
  const maxEntries = options.maxEntries ?? MAX_LOCAL_DRAFTS;

  const resolveStorage = (): Storage | null => {
    try {
      return options.getStorage();
    } catch {
      return null;
    }
  };

  return {
    load(key) {
      if (!key) return undefined;
      const storage = resolveStorage();
      if (!storage) return undefined;
      const fullKey = storageKeyOf(key);
      try {
        const raw = storage.getItem(fullKey);
        if (!raw) return undefined;
        const parsed: unknown = JSON.parse(raw);
        if (!isPlainRecord(parsed)) {
          storage.removeItem(fullKey);
          removeLru(storage, key);
          return undefined;
        }
        writeLruOrder(storage, touchLru(storage, key));
        return { ...parsed };
      } catch {
        try {
          storage.removeItem(fullKey);
          removeLru(storage, key);
        } catch {
          // 忽略清理失败。
        }
        return undefined;
      }
    },

    save(key, values, saveOptions = {}) {
      if (!key) return;
      const storage = resolveStorage();
      if (!storage) return;
      const fullKey = storageKeyOf(key);
      try {
        if (values === null || Object.keys(values).length === 0) {
          storage.removeItem(fullKey);
          removeLru(storage, key);
          return;
        }
        const serialized = JSON.stringify(values);
        if (
          saveOptions.maxBytes !== undefined &&
          (serialized.length > saveOptions.maxBytes ||
            utf8ByteLength(serialized) > saveOptions.maxBytes)
        ) {
          return;
        }
        const order = touchLru(storage, key);
        while (order.length > maxEntries) {
          const evicted = order.shift();
          if (evicted) {
            storage.removeItem(storageKeyOf(evicted));
          }
        }
        // 单次写入触发配额错误时，按 LRU 逐条淘汰更旧的草稿后重试。
        while (true) {
          try {
            storage.setItem(fullKey, serialized);
            writeLruOrder(storage, order);
            return;
          } catch {
            if (order.length <= 1) return;
            const evicted = order.shift();
            if (evicted && evicted !== key) {
              storage.removeItem(storageKeyOf(evicted));
            } else {
              return;
            }
          }
        }
      } catch {
        // 隐私模式或配额满时静默忽略，内存态仍保持正常交互。
      }
    },

    listKeys(prefix) {
      const storage = resolveStorage();
      if (!storage) return [];
      try {
        const full = storageKeyOf(prefix);
        const keys: string[] = [];
        for (let i = 0; i < storage.length; i += 1) {
          const key = storage.key(i);
          if (key?.startsWith(full)) {
            keys.push(key.slice(LOCAL_DRAFT_STORAGE_PREFIX.length));
          }
        }
        return keys;
      } catch {
        return [];
      }
    },

    removeByPrefix(prefix) {
      if (!prefix) return;
      const storage = resolveStorage();
      if (!storage) return;
      try {
        const full = storageKeyOf(prefix);
        const toRemove: string[] = [];
        for (let i = 0; i < storage.length; i += 1) {
          const key = storage.key(i);
          if (key?.startsWith(full)) {
            toRemove.push(key);
          }
        }
        for (const key of toRemove) {
          storage.removeItem(key);
        }
        const order = readLruOrder(storage);
        const next = order.filter((k) => !k.startsWith(prefix));
        if (next.length !== order.length) {
          writeLruOrder(storage, next);
        }
      } catch {
        // 存储不可用时无需清理。
      }
    },

    clearAll() {
      const storage = resolveStorage();
      if (!storage) return;
      try {
        const toRemove: string[] = [];
        for (let i = 0; i < storage.length; i += 1) {
          const key = storage.key(i);
          if (
            key &&
            (key.startsWith(LOCAL_DRAFT_STORAGE_PREFIX) ||
              key === LOCAL_DRAFT_LRU_KEY)
          ) {
            toRemove.push(key);
          }
        }
        for (const key of toRemove) {
          storage.removeItem(key);
        }
      } catch {
        // 存储不可用时无需清理。
      }
    },
  };
}
