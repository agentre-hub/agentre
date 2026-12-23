import {
  countSurfaces,
  identifySurfaces,
  type SurfaceCounts,
  type SurfaceIdentity,
} from "./identity";
import type { SurfaceRegistry } from "./registry";

/**
 * 一条用户消息回答了哪一段被接管的内容，随消息保存。那一段是否定格由之后的用户消息里有没有
 * 认得出它的这一份推出，不另存状态。
 */
export interface SurfaceReply {
  /**
   * 从这条用户消息往前数，它与第几条含有同一段内容（`surface`、`index`、`digest` 都相同）的
   * 回答对应，0 是最近的一条。不用消息 id：每台设备的消息 id 各编各的。
   */
  message: number;
  surface: string;
  index: number;
  digest: string;
  /** 用户填写的值，一个 JSON 对象；宿主给的可能还没有核对过。 */
  values?: unknown;
  /** 插件给出的可读文字，也就是用户消息的正文。 */
  text: string;
}

/** 一段回答正文，以及段号要接着它们数的更早几段。 */
export interface AnswerText {
  readonly text: string;
  readonly before?: readonly string[];
}

interface HistoryMessage {
  readonly role: string;
  readonly surfaceReplies?: readonly SurfaceReply[];
}

/** 一条回答在整个对话里的位置，用来认出它的内容被哪条消息回答过。 */
export interface SurfaceHistory {
  /** 回答了这一段的那一份；几台设备先后回答过时取最早的。 */
  replyTo(
    identity: SurfaceIdentity,
    registry: SurfaceRegistry<unknown>,
  ): SurfaceReply | undefined;
  /** 此刻在对话末尾回答这一段，`SurfaceReply.message` 该写几。 */
  distanceOf(
    identity: SurfaceIdentity,
    registry: SurfaceRegistry<unknown>,
  ): number;
}

// 行按消息缓存，不随后面的消息重建，所以「后面还有哪些消息」不能写在行里；放在模块级，以消息
// 对象对应，每次建行时更新。
const conversationOf = new WeakMap<object, readonly HistoryMessage[]>();
const textsOf = new WeakMap<object, readonly AnswerText[]>();
const keysOf = new WeakMap<
  readonly AnswerText[],
  { registry: SurfaceRegistry<unknown>; keys: ReadonlySet<string> }
>();

type SurfaceKey = Pick<SurfaceIdentity, "surface" | "index" | "digest">;

const keyOf = ({ surface, index, digest }: SurfaceKey) =>
  `${surface}\n${index}\n${digest}`;

/** 记下这段对话此刻有哪些消息。 */
export function noteConversation(messages: readonly HistoryMessage[]): void {
  for (const message of messages) conversationOf.set(message, messages);
}

/** 记下这条回答此刻有哪几段正文，含还在输出的部分。 */
export function noteAnswer(
  message: HistoryMessage,
  texts: readonly AnswerText[],
): void {
  textsOf.set(message, texts);
}

/** 读出这条回答已记下的正文分段及各自的前置正文。 */
export function answerTexts(message: HistoryMessage): readonly AnswerText[] {
  return textsOf.get(message) ?? [];
}

/** 这条回答里有哪些被接管的内容。 */
function keysIn(
  message: HistoryMessage,
  registry: SurfaceRegistry<unknown>,
): ReadonlySet<string> {
  const texts = textsOf.get(message) ?? [];
  const known = keysOf.get(texts);
  if (known?.registry === registry) return known.keys;
  const keys = new Set<string>();
  for (const { text, before = [] } of texts) {
    const counts: SurfaceCounts = countSurfaces(before, registry);
    for (const segment of identifySurfaces(0, text, registry, {
      before: counts,
    })) {
      if (segment.kind === "surface") keys.add(keyOf(segment.identity));
    }
  }
  keysOf.set(texts, { registry, keys });
  return keys;
}

/** `message` 之后、`until` 之前（不给就到末尾）还有几条回答含有同一段内容。 */
function countLater(
  message: HistoryMessage,
  key: string,
  registry: SurfaceRegistry<unknown>,
  until?: HistoryMessage,
): number {
  const conversation = conversationOf.get(message) ?? [];
  const at = conversation.indexOf(message);
  if (at < 0) return 0;
  let count = 0;
  for (const later of conversation.slice(at + 1)) {
    if (later === until) break;
    if (later.role === "assistant" && keysIn(later, registry).has(key)) {
      count += 1;
    }
  }
  return count;
}

/** 这份回话说的是不是同一段内容；是哪一条回答里的那一段另看 `message`。 */
export function isReplyTo(reply: SurfaceReply, identity: SurfaceKey): boolean {
  return keyOf(reply) === keyOf(identity);
}

/** `replies` 是 `message` 之后带着回话的用户消息，由早到晚。 */
export function surfaceHistory(
  message: HistoryMessage,
  replies: readonly HistoryMessage[] = [],
): SurfaceHistory {
  return {
    replyTo(identity, registry) {
      for (const carrier of replies) {
        for (const reply of carrier.surfaceReplies ?? []) {
          if (
            isReplyTo(reply, identity) &&
            reply.message ===
              countLater(message, keyOf(identity), registry, carrier)
          ) {
            return reply;
          }
        }
      }
      return undefined;
    },
    distanceOf: (identity, registry) =>
      countLater(message, keyOf(identity), registry),
  };
}
