import * as React from "react";

import { useSurfaceConversation } from "./conversation";
import {
  countSurfaces,
  identifySurfaces,
  type IdentifiedSegment,
} from "./identity";
import type { SurfacePlugin, SurfacesPort } from "./port";
import { SurfaceRegistry } from "./registry";
import { SurfaceSlot } from "./surface-slot";

const NO_PLUGINS = SurfaceRegistry.empty<SurfacePlugin>();
const NO_TEXTS: readonly string[] = [];

type SurfaceSegment = Extract<
  IdentifiedSegment<SurfacePlugin>,
  { kind: "surface" }
>;

export interface SurfaceTextProps {
  /** 宿主没有接入时不传，与登记表为空相同。 */
  port: SurfacesPort | undefined;
  messageId: number;
  sessionId: number;
  rowKey: string;
  text: string;
  /** 同一条消息里更早的几段正文，段号接着它们数。 */
  textsBefore?: readonly string[];
  /** 这段正文还在输出。 */
  streaming: boolean;
  onOpenLink?: (url: string) => void | Promise<void>;
  /** 没有被接管的正文怎样显示；`start` 是它在 `text` 里的起点。 */
  renderText: (
    text: string,
    context: { start: number; registry: SurfaceRegistry<SurfacePlugin> },
  ) => React.ReactNode;
}

function useSurfaceRegistry(
  port: SurfacesPort | undefined,
): SurfaceRegistry<SurfacePlugin> {
  const subscribe = React.useCallback(
    (listener: () => void) => port?.registry.subscribe(listener) ?? (() => {}),
    [port],
  );
  const getSnapshot = () => port?.registry.getSnapshot() ?? NO_PLUGINS;
  return React.useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
}

/**
 * agent 回答里的一段正文：被接管的内容交给插件，其余照常显示。没有被接管的内容时不加任何
 * 外壳，输出与直接调用 `renderText` 相同。
 */
export function SurfaceText({
  port,
  messageId,
  sessionId,
  rowKey,
  text,
  textsBefore = NO_TEXTS,
  streaming,
  onOpenLink,
  renderText,
}: SurfaceTextProps) {
  const registry = useSurfaceRegistry(port);
  const conversation = useSurfaceConversation();
  React.useEffect(
    () => conversation.forgetReleased(registry),
    [conversation, registry],
  );

  // 流式期间每个 token 都会重建这个数组，内容却没变，所以按内容比较。
  const textsBeforeKey = textsBefore.join("\u0000");
  const before = React.useMemo(
    () => countSurfaces(textsBefore, registry),
    // eslint-disable-next-line react-hooks/exhaustive-deps -- 见上
    [textsBeforeKey, registry],
  );
  const segments = React.useMemo(
    () => identifySurfaces(messageId, text, registry, { streaming, before }),
    [messageId, text, registry, streaming, before],
  );

  const [, rerender] = React.useReducer((count: number) => count + 1, 0);
  const handleUnrecognized = React.useCallback(
    (slotKey: string, surface: string, attempt: string) => {
      conversation.markUnrecognized(slotKey, surface, attempt);
      rerender();
    },
    [conversation],
  );

  const slotKeyOf = ({ identity }: SurfaceSegment) =>
    `${identity.message}:${identity.surface}:${identity.index}`;
  // 写到一半时不能识别不代表写完后也不能：输出期间只记一次，内容定下来后再试一次。
  const attemptOf = ({ complete, identity }: SurfaceSegment) =>
    streaming && !complete ? "writing" : identity.digest;

  // 插件不能识别的并回前后正文，与没有插件时逐字相同。正文的 key 取它前面有几段被接管的
  // 内容，这样后面不断追加时已经显示的不会重建。
  const parts: (
    | { kind: "text"; key: string; text: string; start: number }
    | { kind: "surface"; segment: SurfaceSegment; slotKey: string }
  )[] = [];
  let start = 0;
  let surfaces = 0;
  for (const segment of segments) {
    const written = segment.kind === "text" ? segment.text : segment.source;
    const slotKey = segment.kind === "surface" ? slotKeyOf(segment) : "";
    if (
      segment.kind === "surface" &&
      !conversation.isUnrecognized(slotKey, attemptOf(segment))
    ) {
      parts.push({ kind: "surface", segment, slotKey });
    } else {
      const last = parts.at(-1);
      if (last?.kind === "text") last.text += written;
      else {
        parts.push({
          kind: "text",
          key: `text-${surfaces}`,
          text: written,
          start,
        });
      }
    }
    if (segment.kind === "surface") surfaces += 1;
    start += written.length;
  }
  const hasSurface = parts.some((part) => part.kind === "surface");

  return (
    <>
      {parts.map((part) => {
        if (part.kind === "text") {
          // 与被接管内容相邻的空行不占一段正文的间距。
          if (hasSurface && !part.text.trim()) return null;
          return (
            <React.Fragment key={part.key}>
              {renderText(part.text, { start: part.start, registry })}
            </React.Fragment>
          );
        }
        if (!port) return null;
        const { segment, slotKey } = part;
        return (
          <SurfaceSlot
            key={`${slotKey}:${segment.plugin.pluginKey}`}
            port={port}
            conversation={conversation}
            slotKey={slotKey}
            surface={segment.identity.surface}
            rowKey={rowKey}
            sessionId={sessionId}
            plugin={segment.plugin}
            content={segment.content}
            complete={segment.complete}
            attempt={attemptOf(segment)}
            onUnrecognized={handleUnrecognized}
            onOpenLink={onOpenLink}
          />
        );
      })}
    </>
  );
}
