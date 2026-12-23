/**
 * 界面接管登记表与统一内容识别入口。
 *
 * 登记表只负责从已启用插件建立「(placement, name) → 插件引用」的映射；
 * `recognizeSurfaces` 调度围栏与标签两个识别器，按书写顺序输出逐字节可还原的分段。
 */

import {
  MarkdownBlockTracker,
  indexLines,
  normalizeFenceName,
  readFenceBlock,
  type WorkCounter,
} from "./recognize-fence";
import {
  MidLineTagFailCache,
  ParagraphInlineCodeCache,
  isValidTagName,
  scanTagsFromContentLine,
} from "./recognize-tag";

export type SurfacePlacement = "tag" | "fence";

export interface SurfaceClaim {
  readonly placement: SurfacePlacement;
  readonly name: string;
}

/** 登记表返回的插件记录；`ref` 为不透明泛型，供上层挂接宿主视图或资源表。 */
export interface SurfacePluginEntry<TRef = unknown> {
  readonly pluginKey: string;
  readonly version: string;
  readonly entryHash: string;
  readonly ref: TRef;
}

export type SurfacePluginInput<TRef = undefined> = {
  readonly pluginKey: string;
  readonly version: string;
  readonly entryHash: string;
  /** 仅 `enabled !== false` 的插件进入登记表。 */
  readonly enabled?: boolean;
  readonly claims: ReadonlyArray<SurfaceClaim>;
} & (undefined extends TRef ? { readonly ref?: TRef } : { readonly ref: TRef });

export interface SurfaceRegistration<TRef = unknown> {
  readonly placement: SurfacePlacement;
  readonly name: string;
  readonly plugin: SurfacePluginEntry<TRef>;
}

export interface TextSegment {
  readonly kind: "text";
  readonly text: string;
}

export interface SurfaceMatchSegment<TRef = unknown> {
  readonly kind: "surface";
  readonly placement: SurfacePlacement;
  readonly name: string;
  readonly index: number;
  readonly source: string;
  readonly content: string;
  readonly complete: boolean;
  readonly plugin: SurfacePluginEntry<TRef>;
}

export type SurfaceSegment<TRef = unknown> =
  | TextSegment
  | SurfaceMatchSegment<TRef>;

export interface RecognizeSurfacesOptions {
  readonly streaming?: boolean;
  /** 可选工作量计数（供测试验证线性复杂度，业务调用方无需传入）。 */
  readonly stats?: WorkCounter;
}

export type { WorkCounter };

/**
 * 界面接管登记表：将 `(placement, name)` 映射到已启用插件的不可变记录。
 * - `tag` 名称严格匹配小写 `[a-z][a-z0-9-]{0,31}`；
 * - `fence` 名称忽略大小写并归一化为小写。
 */
export class SurfaceRegistry<TRef = unknown> {
  private readonly tagMap = new Map<string, SurfacePluginEntry<TRef>>();
  private readonly fenceMap = new Map<string, SurfacePluginEntry<TRef>>();
  private readonly tagNameSet = new Set<string>();
  private readonly fenceNameSet = new Set<string>();

  constructor(plugins: ReadonlyArray<SurfacePluginInput<TRef>> = []) {
    for (const plugin of plugins) {
      if (plugin.enabled === false) continue;
      const entry: SurfacePluginEntry<TRef> = {
        pluginKey: plugin.pluginKey,
        version: plugin.version,
        entryHash: plugin.entryHash,
        ref: (plugin as { ref: TRef }).ref,
      };
      for (const claim of plugin.claims) {
        if (claim.placement === "tag") {
          if (!isValidTagName(claim.name)) continue;
          if (!this.tagMap.has(claim.name)) {
            this.tagMap.set(claim.name, entry);
            this.tagNameSet.add(claim.name);
          }
        } else if (claim.placement === "fence") {
          const normalized = normalizeFenceName(claim.name);
          if (!normalized) continue;
          if (!this.fenceMap.has(normalized)) {
            this.fenceMap.set(normalized, entry);
            this.fenceNameSet.add(normalized);
          }
        }
      }
    }
  }

  static empty<TRef = never>(): SurfaceRegistry<TRef> {
    return new SurfaceRegistry<TRef>([]);
  }

  static fromPlugins<TRef = undefined>(
    plugins: ReadonlyArray<SurfacePluginInput<TRef>>,
  ): SurfaceRegistry<TRef> {
    return new SurfaceRegistry<TRef>(plugins);
  }

  get isEmpty(): boolean {
    return this.tagMap.size === 0 && this.fenceMap.size === 0;
  }

  get size(): number {
    return this.tagMap.size + this.fenceMap.size;
  }

  get tagNames(): ReadonlySet<string> {
    return this.tagNameSet;
  }

  get fenceNames(): ReadonlySet<string> {
    return this.fenceNameSet;
  }

  get(
    placement: SurfacePlacement,
    name: string,
  ): SurfacePluginEntry<TRef> | undefined {
    if (placement === "tag") {
      return isValidTagName(name) ? this.tagMap.get(name) : undefined;
    }
    if (placement === "fence") {
      const normalized = normalizeFenceName(name);
      return normalized ? this.fenceMap.get(normalized) : undefined;
    }
    return undefined;
  }

  has(placement: SurfacePlacement, name: string): boolean {
    return this.get(placement, name) !== undefined;
  }

  entries(): ReadonlyArray<SurfaceRegistration<TRef>> {
    const out: SurfaceRegistration<TRef>[] = [];
    for (const [name, plugin] of this.tagMap) {
      out.push({ placement: "tag", name, plugin });
    }
    for (const [name, plugin] of this.fenceMap) {
      out.push({ placement: "fence", name, plugin });
    }
    return out;
  }
}

interface PendingSurface<TRef> {
  readonly placement: SurfacePlacement;
  readonly name: string;
  readonly start: number;
  readonly end: number;
  readonly content: string;
  readonly complete: boolean;
  readonly plugin: SurfacePluginEntry<TRef>;
}

/**
 * 给定回复正文与登记表，按书写顺序切分为 `text` 与 `surface` 分段。
 *
 * - 空登记表直接原样返回单个 `text` 段（空串返回空数组）；
 * - 拼接所有分段（`text` 或 `source`）与原文逐字节一致；
 * - 顶层单趟扫描，先开启的结构（围栏或标签）决定边界，总时间严格 O(n)。
 */
export function recognizeSurfaces<TRef>(
  text: string,
  registry: SurfaceRegistry<TRef>,
  options: RecognizeSurfacesOptions = {},
): SurfaceSegment<TRef>[] {
  if (text.length === 0) return [];
  if (registry.isEmpty) {
    return [{ kind: "text", text }];
  }

  const streaming = options.streaming ?? false;
  const stats = options.stats;
  const hasTags = registry.tagNames.size > 0;
  const lines = indexLines(text, stats);
  const inlineCache = new ParagraphInlineCodeCache(streaming);
  const failCache = new MidLineTagFailCache(text.length);
  const noCloseAfter = new Set<string>();
  const tracker = new MarkdownBlockTracker();
  const matches: PendingSurface<TRef>[] = [];
  let lastSurfaceEnd = 0;

  for (let i = 0; i < lines.length; i += 1) {
    if (stats) stats.steps += 1;
    const cls = tracker.classifyLine(text, lines[i]!, stats);
    if (cls.kind === "blank" || cls.kind === "indented-code") {
      continue;
    }

    // 先检查围栏代码块：无论语言是否登记，围栏内都不应再触发标签识别。
    if (cls.kind === "fence" && cls.fenceOpen) {
      const block = readFenceBlock(text, lines, i, cls.fenceOpen, stats);
      if (cls.fenceOpen.language) {
        const plugin = registry.get("fence", cls.fenceOpen.language);
        if (plugin) {
          matches.push({
            placement: "fence",
            name: cls.fenceOpen.language,
            start: block.start,
            end: block.end,
            content: block.content,
            complete: block.complete,
            plugin,
          });
        }
      }
      lastSurfaceEnd = block.end;
      i = block.endLineIndex;
      continue;
    }

    if (!hasTags) {
      tracker.inParagraph = true;
      continue;
    }

    const scan = scanTagsFromContentLine(
      text,
      lines,
      i,
      cls.indent.offset,
      lastSurfaceEnd,
      registry.tagNames,
      streaming,
      tracker.listStack,
      inlineCache,
      failCache,
      noCloseAfter,
      (tag) => {
        const plugin = registry.get("tag", tag.name);
        if (!plugin) return;
        matches.push({
          placement: "tag",
          name: tag.name,
          start: tag.start,
          end: tag.end,
          content: tag.content,
          complete: tag.complete,
          plugin,
        });
      },
      stats,
    );
    lastSurfaceEnd = scan.lastSurfaceEnd;
    if (scan.reachedEofSurface) break;
    i = scan.endLineIndex;
    tracker.inParagraph = !scan.endedOnSurface;
  }

  if (matches.length === 0) {
    return [{ kind: "text", text }];
  }

  const segments: SurfaceSegment<TRef>[] = [];
  const counts = new Map<string, number>();
  let cursor = 0;

  for (const m of matches) {
    if (stats) stats.steps += 1;
    if (m.start > cursor) {
      segments.push({ kind: "text", text: text.slice(cursor, m.start) });
    }
    const key = `${m.placement}:${m.name}`;
    const index = counts.get(key) ?? 0;
    counts.set(key, index + 1);
    segments.push({
      kind: "surface",
      placement: m.placement,
      name: m.name,
      index,
      source: text.slice(m.start, m.end),
      content: m.content,
      complete: m.complete,
      plugin: m.plugin,
    });
    cursor = m.end;
  }

  if (cursor < text.length) {
    segments.push({ kind: "text", text: text.slice(cursor) });
  }

  return segments;
}
