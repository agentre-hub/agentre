// 「已看」状态持久化：按 审阅 id + 文件路径 记下看过的是文件的哪一版。
// 只认右侧（展示的那个提交）：「全部改动」「自上一轮以来」左侧不同，看的是同一版文件。
// 同时记提交指纹与正文指纹：正文未加载时凭提交即可判定；提交变了但正文没变仍算已看。
// 判定只读不写——切到旧轮次时内容不同，不代表最新一轮那次「已看」作废。
import type { ReviewFileChange } from "./types";

const KEY_PREFIX = "agentre.review.viewed.";
const DELIV_KEY_PREFIX = "agentre.review.viewedDeliv.";

/** 文件的一版：meta = 提交指纹（不知道提交时没有），content = 正文指纹（加载后才有）。 */
export interface FileVersion {
  meta?: string;
  content?: string;
}

export type ViewedRecord = FileVersion;

function getStorage(): Storage | null {
  try {
    if (typeof window === "undefined" || !window.localStorage) return null;
    return window.localStorage;
  } catch {
    return null;
  }
}

/** 快速确定性 FNV-1a 32 位哈希，用于生成文件内容版本指纹。 */
function fnv1a(input: string): string {
  let hash = 0x811c9dc5;
  for (let i = 0; i < input.length; i++) {
    hash ^= input.charCodeAt(i);
    hash = Math.imul(hash, 0x01000193);
  }
  return (hash >>> 0).toString(16).padStart(8, "0");
}

export function computeFileVersion(
  file: Pick<
    ReviewFileChange,
    "status" | "modified" | "binary" | "newSize" | "rightCommit"
  >,
  loaded?: { modified: string } | null,
  headCommit?: string,
): FileVersion {
  const exists = file.status === "deleted" ? "gone" : "here";
  const commit = file.rightCommit ?? headCommit;
  const out: FileVersion = {};
  if (commit) out.meta = `${exists}:${commit}`;
  if (file.binary) {
    // 二进制没有正文可比；不知道提交时退回大小。
    if (!commit) out.meta = `${exists}:${file.newSize ?? ""}`;
    return out;
  }
  const text = loaded ? loaded.modified : file.modified;
  if (text !== undefined) {
    out.content = `${exists}:${text.length}:${fnv1a(text)}`;
  }
  return out;
}

export function loadViewedDeliverables(reviewId: string): Set<string> {
  const storage = getStorage();
  if (!storage) return new Set();
  try {
    const parsed = JSON.parse(
      storage.getItem(`${DELIV_KEY_PREFIX}${reviewId}`) ?? "[]",
    ) as unknown;
    if (!Array.isArray(parsed)) return new Set();
    return new Set(parsed.filter((x): x is string => typeof x === "string"));
  } catch {
    return new Set();
  }
}

export function saveViewedDeliverables(
  reviewId: string,
  keys: Set<string>,
): void {
  const storage = getStorage();
  if (!storage) return;
  try {
    if (keys.size === 0) {
      storage.removeItem(`${DELIV_KEY_PREFIX}${reviewId}`);
    } else {
      storage.setItem(
        `${DELIV_KEY_PREFIX}${reviewId}`,
        JSON.stringify([...keys]),
      );
    }
  } catch {
    // 存储配额满或隐私模式时静默降级为内存态。
  }
}

export function loadViewedMap(reviewId: string): Record<string, ViewedRecord> {
  const storage = getStorage();
  if (!storage) return {};
  try {
    const parsed = JSON.parse(
      storage.getItem(`${KEY_PREFIX}${reviewId}`) ?? "{}",
    ) as unknown;
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      return {};
    }
    const out: Record<string, ViewedRecord> = {};
    for (const [path, value] of Object.entries(parsed)) {
      if (value && typeof value === "object") out[path] = value as ViewedRecord;
    }
    return out;
  } catch {
    return {};
  }
}

function saveViewedMap(
  reviewId: string,
  map: Record<string, ViewedRecord>,
): void {
  const storage = getStorage();
  if (!storage) return;
  try {
    if (Object.keys(map).length === 0) {
      storage.removeItem(`${KEY_PREFIX}${reviewId}`);
    } else {
      storage.setItem(`${KEY_PREFIX}${reviewId}`, JSON.stringify(map));
    }
  } catch {
    // 存储配额满或隐私模式时静默降级为内存态。
  }
}

export function setFileViewed(
  reviewId: string,
  path: string,
  version: FileVersion,
  viewed: boolean,
): void {
  const map = loadViewedMap(reviewId);
  if (viewed) map[path] = version;
  else delete map[path];
  saveViewedMap(reviewId, map);
}

/** 提交相同即同一版；提交不同（或未知）时比正文，正文还没加载就先按没看过。 */
export function isFileViewed(
  stored: ViewedRecord | undefined,
  current: FileVersion,
): boolean {
  if (!stored) return false;
  if (stored.meta !== undefined && stored.meta === current.meta) return true;
  return stored.content !== undefined && stored.content === current.content;
}
