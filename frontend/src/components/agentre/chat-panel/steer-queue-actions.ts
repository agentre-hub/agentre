// 排队条背后的那几个动作：发进正在跑的一轮、撤回、改送达方式、处置未送达的。
//
// 本机会话（use-chat-actions）与 Peer Tab（peer-panel）共用：两边只有 RPC 不同，收在
// SteerQueuePorts 里。这里只动队列的状态，文字放回哪个输入框、错误怎么显示归调用方 ——
// 抛出的都是要告诉用户的错误，「刚好被 AI 读走了」不算。

import {
  steerDraft,
  toSteerReceipt,
  type ChatImageAttachment,
  type QueuedItem,
  type SteerDeliveryMode,
  type SteerDraft,
  type SteerResponse,
  type SurfaceReply,
} from "@agentre-hub/agentre-ui";

import { splitErrorDetail } from "@/lib/error-detail";
import {
  useQueuedMessagesStore,
  type QueueKey,
} from "@/stores/queued-messages-store";

import type { DeliveryProfile } from "../capability/types";
import {
  isChatSteerNoActiveError,
  isNothingToWithdrawError,
  isSteerNotFoundError,
} from "./commands";

/** 引擎收下一条（或改了它的送达方式）之后的应答；两条链路的 DTO 都是这个形状。 */
export type SteerReceiptDTO = SteerResponse & { queuedId: string };

export type SteerQueuePorts = {
  enqueue: () => Promise<SteerReceiptDTO>;
  changeMode: (
    queuedId: string,
    mode: SteerDeliveryMode,
  ) => Promise<SteerReceiptDTO>;
  /** queuedId 为空 = 清空整条队列。 */
  cancel: (queuedId: string) => Promise<{ removed?: string[] | null }>;
  /** 这条会话此刻的送达能力；从没问到过为 null，不抛错。 */
  delivery: () => Promise<DeliveryProfile | null>;
};

const queue = () => useQueuedMessagesStore.getState();

function findItem(key: QueueKey, id: string): QueuedItem | undefined {
  const { queuedBySession, droppedBySession } = queue();
  return [
    ...(queuedBySession.get(key)?.items ?? []),
    ...(droppedBySession.get(key) ?? []),
  ].find((item) => item.id === id);
}

const errorMessage = (e: unknown) => splitErrorDetail(e).msg;

/** 每条会话点过几次停止，见 submitSteer。 */
const stops = new Map<QueueKey, number>();

/** 用户点了停止。要在请求发出之前调。 */
export function noteStop(key: QueueKey): void {
  stops.set(key, (stops.get(key) ?? 0) + 1);
}

let localSequence = 0;

/**
 * 把一条消息发进正在跑的这一轮。提交那一刻就挂进排队条，回执到了再换成引擎认的编号。
 *
 * 交回 false 表示那一轮已经自己结束，调用方改成照常起新一轮。那一轮要是出错或被停止收场的，
 * 消息留在「未送达」里、交回 true：停止之后没送到的不能自己开启新的一轮。`keepUndelivered`
 * 为假时改为抛错，由调用方恢复（界面插件）。
 *
 * 其余失败时这一条已经从排队条摘掉，抛出原错误；其间用户已经从「未送达」里领回去了的不抛。
 */
export async function submitSteer(
  key: QueueKey,
  ports: Pick<SteerQueuePorts, "enqueue" | "delivery">,
  message: {
    text: string;
    images: ChatImageAttachment[];
    /** 回执到达之前显示的送达方式。 */
    mode: "insert" | "after_turn";
    /** 这条消息回答的界面内容。 */
    surfaceReply?: SurfaceReply;
  },
  { keepUndelivered = true }: { keepUndelivered?: boolean } = {},
): Promise<boolean> {
  const { text, images, mode, surfaceReply } = message;
  const id = `local-${++localSequence}`;
  const stopsBefore = stops.get(key);
  queue().enqueue(key, {
    id,
    text,
    mode,
    ...(images.length > 0 ? { images } : {}),
    ...(surfaceReply ? { surfaceReply } : {}),
  });
  try {
    // 能力与回执一起问：「立即」会不会中止命令得按此刻的引擎说，说错了用户会停掉不想停的。
    const [dto, profile] = await Promise.all([
      ports.enqueue(),
      ports.delivery(),
    ]);
    queue().adopt(key, id, {
      queuedId: dto.queuedId,
      ...toSteerReceipt(dto, profile, { hasImages: images.length > 0 }),
    });
    return true;
  } catch (e: unknown) {
    const queued = queue()
      .queuedBySession.get(key)
      ?.items.some((item) => item.id === id);
    if (isChatSteerNoActiveError(errorMessage(e))) {
      if (queued && stops.get(key) === stopsBefore) {
        queue().remove(key, id);
        return false;
      }
      if (keepUndelivered) {
        if (queued) queue().undeliver(key, id);
        return true;
      }
    }
    if (!findItem(key, id)) return true;
    queue().remove(key, id);
    throw e;
  }
}

/** 正在撤回的那几条：删除没有在途标记可看，靠它挡住连点。 */
const cancelling = new Set<string>();

/** 删除一条，或清空（queuedId 为空）。 */
export async function cancelSteers(
  key: QueueKey,
  ports: Pick<SteerQueuePorts, "cancel">,
  queuedId: string,
): Promise<void> {
  const lock = `${key}\n${queuedId}`;
  if (cancelling.has(lock)) return;
  cancelling.add(lock);
  try {
    const { removed } = await ports.cancel(queuedId);
    queue().withdraw(key, removed ?? []);
  } catch (e: unknown) {
    if (!isSteerNotFoundError(errorMessage(e))) throw e;
    const items = queue().queuedBySession.get(key)?.items ?? [];
    for (const item of items) {
      if (queuedId ? item.id === queuedId : item.cancellable) {
        queue().markTaken(key, item.id);
      }
    }
  } finally {
    cancelling.delete(lock);
  }
}

/**
 * 撤回一条，交回要放进输入框的文字和图片。只有引擎确认移除了**这一条**才交回：它若在等
 * 应答时被 AI 取走，转录里已经有了，再放回去就成了两份。
 */
export async function withdrawToDraft(
  key: QueueKey,
  ports: Pick<SteerQueuePorts, "cancel">,
  queuedId: string,
): Promise<SteerDraft | null> {
  const item = findItem(key, queuedId);
  if (!item || item.pending || item.withdrawing || item.changing) return null;
  queue().setWithdrawing(key, queuedId, true);
  try {
    const removed = (await ports.cancel(queuedId)).removed ?? [];
    const held = findItem(key, queuedId);
    queue().withdraw(key, removed);
    if (removed.includes(queuedId)) return held ? steerDraft([item]) : null;
    queue().setWithdrawing(key, queuedId, false);
    return null;
  } catch (e: unknown) {
    if (isSteerNotFoundError(errorMessage(e))) {
      queue().markTaken(key, queuedId);
      return null;
    }
    queue().setWithdrawing(key, queuedId, false);
    throw e;
  }
}

/** 给一条排着的改送达方式；`now` 即「立即」。 */
export async function changeSteerMode(
  key: QueueKey,
  ports: Pick<SteerQueuePorts, "changeMode" | "delivery">,
  queuedId: string,
  mode: SteerDeliveryMode,
): Promise<void> {
  const item = findItem(key, queuedId);
  if (!item || item.pending || item.withdrawing || item.changing) return;
  queue().setChanging(key, queuedId, mode === "now" ? "now" : "mode");
  try {
    const [dto, profile] = await Promise.all([
      ports.changeMode(queuedId, mode),
      ports.delivery(),
    ]);
    queue().applyReceipt(
      key,
      queuedId,
      toSteerReceipt(dto, profile, {
        requested: mode,
        hasImages: (item.images?.length ?? 0) > 0,
      }),
    );
  } catch (e: unknown) {
    if (isSteerNotFoundError(errorMessage(e))) {
      queue().markTaken(key, queuedId);
      return;
    }
    queue().setChanging(key, queuedId, null);
    throw e;
  }
}

const settling = new Set<QueueKey>();

/**
 * 取走「未送达」的那几条，交回它们的文字和图片。引擎可能还留着一份（例如一轮以故障收场），
 * 不先撤掉，恢复重发会送两遍，丢弃之后还会送达。撤不成就都留着，抛错让用户稍后再试；其间
 * 被 AI 取走的由 consume 摘掉，不交回。
 */
export async function takeUndelivered(
  key: QueueKey,
  ports: Pick<SteerQueuePorts, "cancel">,
): Promise<SteerDraft> {
  const items = queue().droppedBySession.get(key) ?? [];
  if (settling.has(key)) return steerDraft([]);
  settling.add(key);
  try {
    for (const item of items) {
      if (item.pending) continue;
      try {
        await ports.cancel(item.id);
      } catch (e: unknown) {
        if (!isNothingToWithdrawError(errorMessage(e))) throw e;
      }
    }
    return queue().takeDropped(
      key,
      items.map((item) => item.id),
    );
  } finally {
    settling.delete(key);
  }
}
