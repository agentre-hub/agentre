// 纯函数模块：跨轮对话串的行号映射与「已过时」判定。
// 不依赖 DOM 或 React，方便单独单测。
import type {
  DeliverableAttachment,
  LineAnchor,
  ReviewFileChange,
  ReviewThread,
} from "./types";

/** 文本 / Markdown 附件可按行评论的最大字节数（1 MiB）。 */
export const MAX_LINE_COMMENTABLE_BYTES = 1024 * 1024;

/** 落库原代码/文档片段的最大字节数（UTF-8，与后端上限一致）。 */
export const MAX_SNIPPET_BYTES = 16384;

export interface LineMapping {
  /** 1-based 旧行号 → 对应新行号（完全未变时有值，改动/删除时返回 null）。 */
  oldToNew(oldLine: number): number | null;
  /** 为任意旧行号找最接近的新行号（新文件为空时返回 null）。 */
  nearestNewLine(oldLine: number): number | null;
  oldCount: number;
  newCount: number;
}

export interface ThreadResolveContext {
  shownRound: number;
  filePath: string;
  oldPath?: string;
  fileStatus: ReviewFileChange["status"];
  /** 写下对话串那一轮对应侧的文件正文（source 取该轮 head，base 取该轮 base）；拿不到时为 null/undefined。 */
  threadFileContent?: string | null;
  /** 当前展示范围内对应侧的文件正文；文件已删或拿不到时为 null/undefined。 */
  targetFileContent?: string | null;
}

export interface ResolvedThread {
  outdated: boolean;
  /** "line" 挂在指定行下；"header" 无法落到具体行时挂在文件头下方。 */
  placement: "line" | "header";
  anchor?: LineAnchor;
  snippet?: { startLine: number; lines: string[] };
}

export function splitLines(text: string): string[] {
  if (text === "") return [];
  const raw = text.split(/\r?\n/);
  // 文件末尾换行不视作多出来的空行，与 git/diff 行号一致。
  if (raw.length > 0 && raw[raw.length - 1] === "") {
    raw.pop();
  }
  return raw;
}

export function sliceLines(
  text: string,
  startLine: number,
  endLine: number,
): string[] {
  const lines = splitLines(text);
  const s = Math.max(1, startLine);
  const e = Math.min(lines.length, Math.max(s, endLine));
  if (s > lines.length) return [];
  return lines.slice(s - 1, e);
}

/**
 * 按 1-based 闭区间从正文截取待落库的原代码/文档片段：
 * 行间用 "\n" 连接，UTF-8 字节数不超过上限（默认 16384 字节），超出时在行尾截断。
 */
export function extractSnippet(
  text: string | null | undefined,
  startLine: number,
  endLine: number,
  maxBytes: number = MAX_SNIPPET_BYTES,
): string | undefined {
  if (!text) return undefined;
  const lines = sliceLines(text, startLine, endLine);
  if (lines.length === 0) return undefined;
  const encoder = new TextEncoder();
  const kept: string[] = [];
  let bytes = 0;
  for (const line of lines) {
    const sepBytes = kept.length > 0 ? 1 : 0;
    const lineBytes = encoder.encode(line).length;
    if (bytes + sepBytes + lineBytes > maxBytes) break;
    kept.push(line);
    bytes += sepBytes + lineBytes;
  }
  return kept.length > 0 ? kept.join("\n") : undefined;
}

/** 判断对话串是否属于该文件（含重命名后的旧路径跟踪）。 */
export function threadMatchesFile(
  threadPath: string,
  file: Pick<ReviewFileChange, "path" | "oldPath">,
): boolean {
  return (
    threadPath === file.path ||
    (file.oldPath !== undefined && threadPath === file.oldPath)
  );
}

/**
 * 基于 Myers O(ND) 行的最小编辑脚本，建立旧文件每一行到新文件的映射。
 * 过大文件（超过上限）退化为前后缀匹配，避免主线程卡顿。
 */
export function computeLineMapping(
  oldText: string,
  newText: string,
): LineMapping {
  const a = splitLines(oldText);
  const b = splitLines(newText);
  const n = a.length;
  const m = b.length;

  // 1-based 下标：map[i] = 新文件 1-based 行号，0 表示该行被改或被删。
  const map = new Int32Array(n + 1);

  if (n > 0 && m > 0) {
    // 先剥离共同前后缀，绝大多数改动文件只需要 diff 中间很短的一段。
    let prefix = 0;
    while (prefix < n && prefix < m && a[prefix] === b[prefix]) {
      map[prefix + 1] = prefix + 1;
      prefix++;
    }

    let suffix = 0;
    while (
      suffix < n - prefix &&
      suffix < m - prefix &&
      a[n - 1 - suffix] === b[m - 1 - suffix]
    ) {
      map[n - suffix] = m - suffix;
      suffix++;
    }

    const midA = a.slice(prefix, n - suffix);
    const midB = b.slice(prefix, m - suffix);
    if (midA.length > 0 && midB.length > 0) {
      const pairs = myersEqualPairs(midA, midB, 2500);
      for (const [ai, bi] of pairs) {
        map[prefix + ai + 1] = prefix + bi + 1;
      }
    }
  }

  return {
    oldCount: n,
    newCount: m,
    oldToNew(oldLine: number): number | null {
      if (oldLine < 1 || oldLine > n) return null;
      const v = map[oldLine];
      return v > 0 ? v : null;
    },
    nearestNewLine(oldLine: number): number | null {
      if (m === 0) return null;
      const clamped = Math.max(1, Math.min(n, oldLine));
      if (n > 0 && map[clamped] > 0) return map[clamped];

      // 向两侧扩散找最近一个未改动的锚行。
      for (let dist = 1; dist <= n; dist++) {
        const down = clamped + dist;
        if (down <= n && map[down] > 0) {
          return Math.max(1, Math.min(m, map[down]));
        }
        const up = clamped - dist;
        if (up >= 1 && map[up] > 0) {
          return Math.max(1, Math.min(m, map[up]));
        }
      }
      // 整文件重写，按原行号夹到新文件范围内。
      return Math.max(1, Math.min(m, clamped));
    },
  };
}

/** Myers 最小编辑距离，返回相等行对 [oldIdx, newIdx]（0-based）。 */
function myersEqualPairs(
  a: string[],
  b: string[],
  maxD: number,
): [number, number][] {
  const n = a.length;
  const m = b.length;
  const limit = Math.min(maxD, n + m);
  const offset = limit;
  const v = new Int32Array(2 * limit + 1);
  const trace: Int32Array[] = [];

  let foundD = -1;
  for (let d = 0; d <= limit; d++) {
    trace.push(v.slice());
    for (let k = -d; k <= d; k += 2) {
      let x: number;
      if (k === -d || (k !== d && v[offset + k - 1] < v[offset + k + 1])) {
        x = v[offset + k + 1];
      } else {
        x = v[offset + k - 1] + 1;
      }
      let y = x - k;
      while (x < n && y < m && a[x] === b[y]) {
        x++;
        y++;
      }
      v[offset + k] = x;
      if (x >= n && y >= m) {
        foundD = d;
        break;
      }
    }
    if (foundD >= 0) break;
  }

  if (foundD < 0) return [];

  const pairs: [number, number][] = [];
  let x = n;
  let y = m;
  for (let d = foundD; d > 0; d--) {
    const prevV = trace[d];
    const k = x - y;
    const prevK =
      k === -d || (k !== d && prevV[offset + k - 1] < prevV[offset + k + 1])
        ? k + 1
        : k - 1;
    const prevX = prevV[offset + prevK];
    const prevY = prevX - prevK;

    while (x > prevX && y > prevY) {
      x--;
      y--;
      pairs.push([x, y]);
    }
    x = prevX;
    y = prevY;
  }
  while (x > 0 && y > 0) {
    x--;
    y--;
    pairs.push([x, y]);
  }

  pairs.reverse();
  return pairs;
}

const MAPPING_CACHE_LIMIT = 256;
const mappingCache = new Map<string, LineMapping>();

function mappingCacheKey(oldText: string, newText: string): string {
  return `${oldText.length}:${newText.length}\u0000${oldText}\u0000${newText}`;
}

/** 按 (threadContent, targetContent) 缓存行号映射，避免重复跑 Myers diff。 */
export function getCachedLineMapping(
  oldText: string,
  newText: string,
): LineMapping {
  const key = mappingCacheKey(oldText, newText);
  const hit = mappingCache.get(key);
  if (hit) {
    // 刷新 LRU 顺序。
    mappingCache.delete(key);
    mappingCache.set(key, hit);
    return hit;
  }
  const computed = computeLineMapping(oldText, newText);
  mappingCache.set(key, computed);
  if (mappingCache.size > MAPPING_CACHE_LIMIT) {
    const oldest = mappingCache.keys().next().value;
    if (oldest !== undefined) mappingCache.delete(oldest);
  }
  return computed;
}

function lineAnchorOf(thread: ReviewThread): LineAnchor | null {
  if (
    thread.anchor.kind === "codeLine" ||
    thread.anchor.kind === "attachmentLine"
  ) {
    return {
      side: thread.anchor.side,
      startLine: thread.anchor.startLine,
      endLine: thread.anchor.endLine,
    };
  }
  return null;
}

/** 从 ReviewThread 自身字段提取原代码片段（优先 outdated，其次落库的 snippet）。 */
function snippetFromThread(
  thread: ReviewThread,
): { startLine: number; lines: string[] } | undefined {
  if (thread.outdated) return thread.outdated;
  const la = lineAnchorOf(thread);
  if (thread.snippet && la) {
    const lines = splitLines(thread.snippet);
    if (lines.length > 0) {
      return { startLine: la.startLine, lines };
    }
  }
  return undefined;
}

/**
 * 解析一条对话串在当前展示轮次中的落点与过时状态。
 * - 同轮：沿用原行号（若后端已标记 outdated 则保留）。
 * - 早期轮次：比较写评论那一轮的文件正文与当前展示正文：
 *   - 锚定区间每一行都未变且仍连续 → 映射到新行号，不标过时；
 *   - 任意一行改了/删了，或文件被删 → 标「已过时」，保留原代码片段，挂到最近映射行；
 *   - 无法映射（文件已删、目标文件为空或拿不到历史正文）→ 挂在文件头下方。
 */
export function resolveThreadAnchor(
  thread: ReviewThread,
  ctx: ThreadResolveContext,
): ResolvedThread {
  const la = lineAnchorOf(thread);
  if (!la) {
    return {
      outdated: Boolean(thread.outdated),
      placement: "header",
      snippet: thread.outdated,
    };
  }
  const isBaseSide = la.side === "original";
  const buildSnippet = () => {
    if (thread.outdated) return thread.outdated;
    if (ctx.threadFileContent != null) {
      const lines = sliceLines(ctx.threadFileContent, la.startLine, la.endLine);
      if (lines.length > 0) {
        return { startLine: la.startLine, lines };
      }
    }
    return snippetFromThread(thread);
  };

  // 文件在源分支被删：源侧对话串必然过时，且没有目标行可挂。
  if (ctx.fileStatus === "deleted" && !isBaseSide) {
    return {
      outdated: true,
      placement: "header",
      snippet: buildSnippet(),
    };
  }

  // 当前展示的就是写下该对话串的那一轮（或后端未提供更早轮次的历史对比）。
  if (thread.round === ctx.shownRound) {
    if (ctx.targetFileContent != null) {
      const total = splitLines(ctx.targetFileContent).length;
      if (total === 0 || la.endLine > total) {
        return {
          outdated: Boolean(thread.outdated),
          placement: "header",
          snippet: thread.outdated,
        };
      }
    }
    return {
      outdated: Boolean(thread.outdated),
      placement: "line",
      anchor: {
        side: la.side,
        startLine: la.startLine,
        endLine: la.endLine,
      },
      snippet: thread.outdated,
    };
  }

  // 早期轮次写的对话串：需要对比历史正文与当前正文。
  if (ctx.threadFileContent == null || ctx.targetFileContent == null) {
    return {
      outdated: true,
      placement: "header",
      snippet: buildSnippet(),
    };
  }

  const mapping = getCachedLineMapping(
    ctx.threadFileContent,
    ctx.targetFileContent,
  );
  const start = Math.max(1, la.startLine);
  const end = Math.max(start, la.endLine);

  const firstMapped = mapping.oldToNew(start);
  let contiguous = firstMapped !== null;
  if (contiguous && firstMapped !== null) {
    for (let line = start + 1; line <= end; line++) {
      const mapped = mapping.oldToNew(line);
      if (mapped !== firstMapped + (line - start)) {
        contiguous = false;
        break;
      }
    }
  }

  if (contiguous && firstMapped !== null) {
    return {
      outdated: false,
      placement: "line",
      anchor: {
        side: la.side,
        startLine: firstMapped,
        endLine: firstMapped + (end - start),
      },
    };
  }

  // 至少有一行变化、删除或被插入打断 → 已过时。
  const nearest = mapping.nearestNewLine(end) ?? mapping.nearestNewLine(start);
  if (nearest === null) {
    return {
      outdated: true,
      placement: "header",
      snippet: buildSnippet(),
    };
  }

  return {
    outdated: true,
    placement: "line",
    anchor: {
      side: la.side,
      startLine: nearest,
      endLine: nearest,
    },
    snippet: buildSnippet(),
  };
}

/** 把解析结果合并到 ReviewThread 视图对象，供 ThreadCard 渲染「已过时」标签与原代码片段。 */
export function applyResolvedThread(
  thread: ReviewThread,
  resolved: ResolvedThread,
): ReviewThread {
  if (!resolved.outdated) {
    if (!thread.outdated) return thread;
    const { outdated: _drop, ...rest } = thread;
    return rest;
  }
  const la = lineAnchorOf(thread);
  const snippet = resolved.snippet ??
    snippetFromThread(thread) ?? {
      startLine: la?.startLine ?? 1,
      lines: [],
    };
  return {
    ...thread,
    outdated: snippet,
  };
}

/** 将不在当前改动列表中的对话串标为「已过时」，优先使用历史正文或自带 snippet。 */
export function toOutdatedThread(
  thread: ReviewThread,
  histContent?: string | null,
): ReviewThread {
  const la = lineAnchorOf(thread);
  let snippet = thread.outdated;
  if (!snippet && histContent != null && la) {
    const lines = sliceLines(histContent, la.startLine, la.endLine);
    if (lines.length > 0) {
      snippet = { startLine: la.startLine, lines };
    }
  }
  if (!snippet) {
    snippet = snippetFromThread(thread) ?? {
      startLine: la?.startLine ?? 1,
      lines: [],
    };
  }
  return {
    ...thread,
    outdated: snippet,
  };
}

/**
 * 判断一个交付物附件是否支持按行评论：
 * 仅 Markdown / 纯文本、大小 ≤ 1 MiB、不含 NUL 字节、且不含无效 UTF-8 替换符时按行评论；
 * 否则按「其他文件」整文件卡处理。
 */
export function isAttachmentLineCommentable(
  item: Pick<
    DeliverableAttachment,
    "kind" | "size" | "original" | "modified"
  > & { invalidUtf8?: boolean },
): boolean {
  if (item.kind !== "markdown" && item.kind !== "text") return false;
  if (item.size > MAX_LINE_COMMENTABLE_BYTES) return false;
  if (item.invalidUtf8) return false;
  for (const text of [item.modified, item.original]) {
    if (text == null) continue;
    if (text.includes("\u0000") || text.includes("\uFFFD")) return false;
  }
  return true;
}

export type AttachmentThreadAnchor = Extract<
  ReviewThread["anchor"],
  { kind: "attachmentLine" | "imagePin" | "attachmentFile" }
>;

/**
 * 交付物「已查看」集合的键：同时包含文件名与版本哈希，
 * 同名文件交付新版本后自动变为未查看，未变文件保持已查看。
 */
export function deliverableViewedKey(
  item: Pick<DeliverableAttachment, "id" | "sha256" | "name">,
): string {
  return `${item.name}\0${item.sha256 || item.id}`;
}

export function isAttachmentAnchor(
  anchor: ReviewThread["anchor"],
): anchor is AttachmentThreadAnchor {
  return (
    anchor.kind === "attachmentLine" ||
    anchor.kind === "imagePin" ||
    anchor.kind === "attachmentFile"
  );
}

/**
 * 判断一条附件讨论串是否属于某个交付物附件：
 * 跨轮同一文件的唯一标识是文件名 `name`（不同文件可能内容哈希相同，绝不按 id/sha256 跨文件匹配）。
 */
export function threadMatchesDeliverable(
  thread: ReviewThread,
  item: Pick<DeliverableAttachment, "id" | "name">,
): boolean {
  if (!isAttachmentAnchor(thread.anchor)) return false;
  return thread.anchor.name === item.name;
}

/**
 * 判断一条附件讨论串是否写在当前展示的这个版本上：
 * 版本标识是内容哈希（`item.sha256` / `item.id`）与锚点 `anchor.attachmentId`。
 * 只要版本一致，即使跨轮后 ManifestDiff 仍带 prevUrl/original，也不算过时。
 */
export function isThreadOnShownVersion(
  thread: ReviewThread,
  item: Pick<DeliverableAttachment, "id" | "sha256">,
): boolean {
  if (!isAttachmentAnchor(thread.anchor)) return false;
  const attId = thread.anchor.attachmentId;
  return attId === item.id || (Boolean(item.sha256) && attId === item.sha256);
}

/**
 * 判断一条附件讨论串是否写在当前项自带的上一版本（prevUrl / original）上。
 */
export function isThreadOnPrevVersion(
  thread: ReviewThread,
  item: Pick<DeliverableAttachment, "id" | "sha256" | "prevId" | "status">,
  shownRound?: number,
): boolean {
  if (!isAttachmentAnchor(thread.anchor)) return false;
  if (isThreadOnShownVersion(thread, item)) return false;
  if (item.prevId) {
    return thread.anchor.attachmentId === item.prevId;
  }
  // 兼容未提供 prevId 的宿主：仅在确实发生修改且正好是上一轮时，视作对应 prevUrl/original。
  return (
    item.status === "modified" &&
    shownRound !== undefined &&
    thread.round === shownRound - 1
  );
}

export interface DeliverableThreadResolveContext {
  shownRound: number;
  item?: DeliverableAttachment;
  /** 写下对话串那一轮的文本附件正文（用于 attachmentLine 跨轮映射）。 */
  threadFileContent?: string | null;
}

export interface ResolvedDeliverableThread {
  outdated: boolean;
  removed: boolean;
  oldImageRound?: number;
  anchor?: LineAnchor;
  snippet?: { startLine: number; lines: string[] };
}

/**
 * 交付物讨论串的统一「已过时 / 已移除」判定（规格单一出处）：
 * - attachmentLine：同一版本保持原行号；版本不同时复用 Myers 行映射，拿不到旧正文则回退 stored snippet；附件已删时标 removed + outdated；
 * - imagePin：版本标识与当前展示版本不同即标 outdated 并记录 oldImageRound，未变（同版本哈希）则不过时；附件已删时标 removed；
 * - attachmentFile：整文件评论永不标已过时，仅附件被移除时标 removed；
 * - checklistItem：清单项讨论永不标已过时。
 */
export function resolveDeliverableThread(
  thread: ReviewThread,
  ctx: DeliverableThreadResolveContext,
): ResolvedDeliverableThread {
  const { item, shownRound } = ctx;
  const removed = !item || item.status === "deleted";

  switch (thread.anchor.kind) {
    case "attachmentLine": {
      if (removed) {
        return {
          outdated: true,
          removed: true,
          snippet: thread.outdated ?? snippetFromThread(thread),
        };
      }
      const onShown = isThreadOnShownVersion(thread, item);
      if (onShown) {
        const resolved = resolveThreadAnchor(thread, {
          shownRound: thread.round,
          filePath: thread.anchor.name,
          fileStatus: item.status === "added" ? "added" : "modified",
          targetFileContent: item.modified,
        });
        return {
          outdated: resolved.outdated,
          removed: false,
          anchor: resolved.anchor,
          snippet: resolved.snippet,
        };
      }
      // 左侧（side="original"）锚点指向的是 attachmentId 之前的版本，不是 attachmentId 本身的正文；
      // 跨轮后不再拿 attachmentId 的正文做行映射，直接标已过时并保留落库 snippet。
      if (thread.anchor.side === "original") {
        return {
          outdated: true,
          removed: false,
          snippet: thread.outdated ?? snippetFromThread(thread),
        };
      }
      const oldContent =
        ctx.threadFileContent !== undefined
          ? ctx.threadFileContent
          : isThreadOnPrevVersion(thread, item, shownRound)
            ? item.original
            : undefined;
      const effectiveShownRound =
        thread.round === shownRound ? shownRound + 1 : shownRound;
      const resolved = resolveThreadAnchor(thread, {
        shownRound: effectiveShownRound,
        filePath: thread.anchor.name,
        fileStatus: item.status === "added" ? "added" : "modified",
        threadFileContent: oldContent,
        targetFileContent: item.modified,
      });
      return {
        outdated: resolved.outdated,
        removed: false,
        anchor: resolved.anchor,
        snippet: resolved.snippet,
      };
    }
    case "imagePin": {
      if (removed) {
        return {
          outdated: Boolean(thread.outdated),
          removed: true,
        };
      }
      const onShown = isThreadOnShownVersion(thread, item);
      if (onShown) {
        return {
          outdated: Boolean(thread.outdated),
          removed: false,
        };
      }
      return {
        outdated: true,
        removed: false,
        oldImageRound: thread.round,
      };
    }
    case "attachmentFile":
      return {
        outdated: false,
        removed,
      };
    case "checklistItem":
      return {
        outdated: false,
        removed: false,
      };
    case "codeLine":
      return {
        outdated: Boolean(thread.outdated),
        removed: false,
      };
  }
}
