import type { SurfaceConversation } from "./conversation";
import {
  identifySurfaces,
  surfaceSlotKey,
  type SurfaceCounts,
} from "./identity";
import type { SurfacePlugin } from "./port";
import type { SurfaceRegistry } from "./registry";

/**
 * 把一段回答正文里的被接管片段替换成插件曾经提供的纯文本版本；
 * 插件未运行过、已停用/卸载/更新、或内容摘要变化时均保持原文，且永不启动插件。
 */
export function resolveSurfaceText(
  messageId: number,
  text: string,
  registry: SurfaceRegistry<SurfacePlugin>,
  conversation: SurfaceConversation,
  options: { before?: SurfaceCounts; streaming?: boolean } = {},
): string {
  if (!text || registry.isEmpty) return text;
  const segments = identifySurfaces(messageId, text, registry, options);
  let out = "";
  for (const segment of segments) {
    if (segment.kind === "text") {
      out += segment.text;
      continue;
    }
    const slotKey = surfaceSlotKey(segment.identity);
    const supplied = conversation.textOf(
      slotKey,
      segment.identity,
      segment.plugin,
    );
    out += supplied ?? segment.source;
  }
  return out;
}
