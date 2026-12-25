import {
  recognizeSurfaces,
  type RecognizeSurfacesOptions,
  type SurfaceMatchSegment,
  type SurfaceRegistry,
  type TextSegment,
} from "./registry";

/** 一段被接管内容的标识：哪条消息、哪一项接管、第几段、内容摘要。 */
export interface SurfaceIdentity {
  message: number;
  /** 接管位置与名称，例如 `tag:名称`。 */
  surface: string;
  /** 同一条消息里同一项接管的第几段，从 0 开始。 */
  index: number;
  /** 原文（含标记）的摘要；还在输出时随内容变化。 */
  digest: string;
}

export type IdentifiedSegment<TRef = unknown> =
  | TextSegment
  | (SurfaceMatchSegment<TRef> & { readonly identity: SurfaceIdentity });

/** 接管项 → 已经出现过几段。 */
export type SurfaceCounts = ReadonlyMap<string, number>;

/** 一段被接管内容在当前对话里的位置键（不含摘要，供对话内存索引）。 */
export function surfaceSlotKey(
  identity: Pick<SurfaceIdentity, "message" | "surface" | "index">,
): string {
  return `${identity.message}:${identity.surface}:${identity.index}`;
}

/** 一段被接管内容在插件调用里的稳定标识：同一段内容重挂不变，内容或位置不同则不同。 */
export function surfaceContentId(identity: SurfaceIdentity): string {
  return `${surfaceSlotKey(identity)}:${identity.digest}`;
}

function surfaceOf(segment: SurfaceMatchSegment): string {
  return `${segment.placement}:${segment.name}`;
}

/**
 * 内容摘要：对 UTF-16 码元做 cyrb53，取 53 位，写成 14 位十六进制。
 * 只用来分辨内容是否相同，不能防伪造。
 */
export function surfaceDigest(source: string): string {
  let h1 = 0xdeadbeef;
  let h2 = 0x41c6ce57;
  for (let i = 0; i < source.length; i += 1) {
    const unit = source.charCodeAt(i);
    h1 = Math.imul(h1 ^ unit, 2654435761);
    h2 = Math.imul(h2 ^ unit, 1597334677);
  }
  h1 = Math.imul(h1 ^ (h1 >>> 16), 2246822507);
  h1 ^= Math.imul(h2 ^ (h2 >>> 13), 3266489909);
  h2 = Math.imul(h2 ^ (h2 >>> 16), 2246822507);
  h2 ^= Math.imul(h1 ^ (h1 >>> 13), 3266489909);
  const value = 4294967296 * (2097151 & h2) + (h1 >>> 0);
  return value.toString(16).padStart(14, "0");
}

/** 数出这些正文里每一项接管各有几段。 */
export function countSurfaces<TRef>(
  texts: readonly string[],
  registry: SurfaceRegistry<TRef>,
): SurfaceCounts {
  const counts = new Map<string, number>();
  if (registry.isEmpty) return counts;
  for (const text of texts) {
    for (const segment of recognizeSurfaces(text, registry)) {
      if (segment.kind !== "surface") continue;
      const surface = surfaceOf(segment);
      counts.set(surface, (counts.get(surface) ?? 0) + 1);
    }
  }
  return counts;
}

/**
 * 切分一段回答，并给每一段被接管的内容标上标识。
 *
 * 一条消息的回答会被工具调用隔成几段正文，段号却按整条消息数：`before` 传同一条消息里
 * 更早那几段正文的 `countSurfaces`。
 */
export function identifySurfaces<TRef>(
  message: number,
  text: string,
  registry: SurfaceRegistry<TRef>,
  options: RecognizeSurfacesOptions & { before?: SurfaceCounts } = {},
): IdentifiedSegment<TRef>[] {
  return recognizeSurfaces(text, registry, options).map((segment) => {
    if (segment.kind !== "surface") return segment;
    const surface = surfaceOf(segment);
    return {
      ...segment,
      identity: {
        message,
        surface,
        index: (options.before?.get(surface) ?? 0) + segment.index,
        digest: surfaceDigest(segment.source),
      },
    };
  });
}
