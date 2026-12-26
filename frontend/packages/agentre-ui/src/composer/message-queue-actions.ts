/**
 * 排队条背后的动作：发进正在跑的一轮、撤回、删除、清空、改送达方式、处置未发送的。
 *
 * 两个宿主只提供 RPC（`MessageQueuePorts`）与放状态的地方（`MessageQueueStore`）。文字放进哪个
 * 输入框、错误怎么显示归宿主：抛出的都是要告诉用户的错误，「被别处先处理了」不算。
 */

import type { SurfaceReply } from "../surfaces/history";
import type { ChatImageAttachment } from "./chat-composer";
import {
  addSending,
  claimsToSettle,
  hostEntries,
  keepUnansweredClaim,
  localMessage,
  markOperation,
  noteRefusal,
  receiveClaim,
  settleSending,
  takeLocal,
  type MessageClaimRequest,
  type MessageQueueEntry,
  type MessageQueueState,
  type OutgoingMessage,
  type QueueOperation,
  type UnansweredClaim,
} from "./message-queue";
import {
  steerDraft,
  type SteerDeliveryMode,
  type SteerDraft,
} from "./steer-queue";

/** 放一条会话的队列状态。`update` 之后 `get` 要立刻读得到新的一份。 */
export type MessageQueueStore = {
  get: () => MessageQueueState;
  update: (fn: (state: MessageQueueState) => MessageQueueState) => void;
};

/** 领到的一条，完整内容。 */
export type ClaimedMessage = {
  id: string;
  text: string;
  images: readonly { dataUrl: string }[];
};

/**
 * 一次请求为什么没成。
 *
 * - `no_turn`：没有正在跑的一轮。
 * - `gone`：已经没有这一条：AI 读走了，或在别处处理了。
 * - `lost`：不知道对端收没收到（断线、超时）。
 * - `rejected`：其余。`note` 是对端说的原因，撤回时给了它就锁住那一条、不抛错。
 */
export type MessageQueueFailure = {
  kind: "no_turn" | "gone" | "lost" | "rejected";
  note?: string;
};

export type MessageQueuePorts = {
  /** 交回应答里的队列版本（`RuntimeSteerResponse.queue_revision`），没有就不给。 */
  steer: (message: {
    queuedId: string;
    text: string;
    images: ChatImageAttachment[];
    surfaceReply?: SurfaceReply;
  }) => Promise<{ queueRevision?: number } | undefined>;
  changeMode: (queuedId: string, mode: SteerDeliveryMode) => Promise<unknown>;
  claim: (request: MessageClaimRequest) => Promise<readonly ClaimedMessage[]>;
  /** 认出上面几个请求抛的错。 */
  failure: (err: unknown) => MessageQueueFailure;
};

/**
 * 一条消息发出去之后怎样了。
 *
 * - `accepted`：执行端收下了。
 * - `turn_ended`：那一轮已经自己结束，由宿主开新的一轮。
 * - `undelivered`：那一轮被停下或出错了，消息留在「未发送」里。
 * - `unknown`：应答丢了。它仍显示为正在发送，由重连后的快照与对话定；宿主不要另外恢复或重发。
 */
export type SubmitStatus =
  | "accepted"
  | "turn_ended"
  | "undelivered"
  | "unknown";

export type MessageQueueActions = {
  /**
   * 发进正在跑的一轮，提交那一刻就显示。没送成时这一条已经移走，抛出原错误。`keepUndelivered`
   * 为假时不留进「未发送」，改为抛错，由调用方恢复（界面插件）。
   */
  submit: (
    message: Omit<OutgoingMessage, "id">,
    options?: { keepUndelivered?: boolean },
  ) => Promise<{ id: string; status: SubmitStatus }>;
  /** 撤回一条，交回要放进输入框的内容；没拿到（别处先处理了）为 null。 */
  withdraw: (id: string) => Promise<SteerDraft | null>;
  remove: (id: string) => Promise<void>;
  /** 清空排队中的全部。 */
  clear: () => Promise<void>;
  /** `now` 即「立即」。 */
  changeMode: (id: string, mode: SteerDeliveryMode) => Promise<void>;
  /** 领回未发送的（省略编号 = 此刻显示的全部），合成一份草稿；没拿到为 null。 */
  restore: (ids?: readonly string[]) => Promise<SteerDraft | null>;
  /** 丢弃未发送的。 */
  discard: (ids?: readonly string[]) => Promise<void>;
  /**
   * 把应答丢了、执行端又已经不再列出的领取各再要一次；要回来的内容按原来那个动作交给 `giveBack`。
   * 不抛错：又没有应答的，等下一次接上执行端。宿主不直接调，见 `useUnansweredClaims`。
   */
  settleClaims: (giveBack: (draft: SteerDraft) => void) => Promise<void>;
};

/** 不用 `crypto.randomUUID()`：非 HTTPS 的网页里没有它。 */
function newId(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) =>
    byte.toString(16).padStart(2, "0"),
  ).join("");
}

/** 自己不留状态，可以随处重建。 */
export function messageQueueActions(
  store: MessageQueueStore,
  ports: MessageQueuePorts,
): MessageQueueActions {
  /** 占住 `key` 做一件事；已经有一件在途就不做。 */
  async function exclusively<T>(
    key: string,
    operation: QueueOperation,
    act: () => Promise<T>,
  ): Promise<T | null> {
    if (store.get().busy[key]) return null;
    store.update((s) => markOperation(s, key, operation));
    try {
      return await act();
    } finally {
      store.update((s) => markOperation(s, key, null));
    }
  }

  /**
   * 领取一次；应答丢了就用同一个编号再要一次。领到的留在本页的「未发送」里，由调用方取走 ——
   * 接下来的一步没成也不会丢。
   */
  async function claim(unanswered: UnansweredClaim): Promise<void> {
    const { request, entries } = unanswered;
    // 自动重试可能正在途中：内容要不要，按最近一次点的算。
    store.update((s) =>
      s.unanswered.some((c) => c.request.claimId === request.claimId)
        ? keepUnansweredClaim(s, unanswered)
        : s,
    );
    for (let retried = false; ; retried = true) {
      try {
        const messages = await ports.claim(request);
        store.update((s) =>
          receiveClaim(
            s,
            request,
            messages.map((m) => received(s, m, entries)),
          ),
        );
        return;
      } catch (err: unknown) {
        const { kind } = ports.failure(err);
        if (kind === "lost" && !retried) continue;
        if (kind === "lost" && !request.discard) {
          store.update((s) => keepUnansweredClaim(s, unanswered));
          throw err;
        }
        store.update((s) => receiveClaim(s, request, []));
        if (kind === "gone" || kind === "no_turn") return;
        throw err;
      }
    }
  }

  /** 见 `MessageQueueActions.settleClaims`；一条领取的那一份。 */
  async function repeat(
    { request, entries }: UnansweredClaim,
    giveBack: (draft: SteerDraft) => void,
  ): Promise<void> {
    const messages = await ports.claim(request).catch((err: unknown) => {
      const { kind } = ports.failure(err);
      return kind === "gone" || kind === "no_turn" ? [] : null;
    });
    // 仍不知道去向，或执行端说不行：条目留着，用户再点时照常告诉他。
    if (!messages) return;
    const { unanswered, settledIds } = store.get();
    const waiting = unanswered.find(
      (c) => c.request.claimId === request.claimId,
    );
    // 用户又点的那一次先拿到了，由它处置。
    if (!waiting && messages.every((m) => settledIds.includes(m.id))) return;
    store.update((s) =>
      receiveClaim(
        s,
        request,
        messages.map((m) => received(s, m, entries)),
      ),
    );
    const draft = take(messages.map((m) => m.id));
    if (draft && !waiting?.unwanted) giveBack(draft);
  }

  /** 撤回排队中的一条；`discard` = 删除。领到的留在本页，见 `claim`。 */
  async function claimQueued(id: string, discard: boolean): Promise<void> {
    const state = store.get();
    const entry = hostEntries(state, "queued").find((e) => e.id === id);
    if (!entry?.cancellable) return;
    const unanswered = state.unanswered.find(
      (c) => c.request.scope === "queued" && c.request.ids?.includes(id),
    );
    await claim({
      request: unanswered?.request ?? {
        claimId: newId(),
        scope: "queued",
        ids: [id],
        ...(discard ? { discard } : {}),
      },
      entries: [entry],
      unwanted: discard,
    }).catch((err: unknown) => refuse([id], err));
  }

  /** 对端说了为什么撤不回：锁住这几条；没说的照常抛出。 */
  function refuse(ids: readonly string[], err: unknown): void {
    const { kind, note } = ports.failure(err);
    if (kind !== "rejected" || !note) throw err;
    store.update((s) => noteRefusal(s, ids, note));
  }

  function take(ids: readonly string[]): SteerDraft | null {
    const { state, taken } = takeLocal(store.get(), ids);
    store.update(() => state);
    if (taken.length === 0) return null;
    return steerDraft(
      taken.map(({ id, text, images }) => ({
        id,
        text,
        images,
        cancellable: false,
      })),
    );
  }

  /** 把未发送的都领到本页，交回涉及的编号（按显示的先后）。 */
  async function claimUndelivered(
    wanted: readonly string[] | undefined,
    discard: boolean,
  ): Promise<string[]> {
    const state = store.get();
    const isWanted = ({ id }: { id: string }) => !wanted || wanted.includes(id);
    const entries = hostEntries(state, "undelivered").filter(isWanted);
    const ids = [
      ...entries,
      ...state.local.filter((m) => m.phase === "undelivered").filter(isWanted),
    ].map((m) => m.id);

    const unanswered = state.unanswered.filter(
      (c) => c.request.scope === "undelivered" && c.entries.some(isWanted),
    );
    for (const c of unanswered) await claim({ ...c, unwanted: discard });
    const covered = new Set(
      unanswered.flatMap((c) => c.entries.map((e) => e.id)),
    );
    const rest = entries.filter((e) => !covered.has(e.id));
    if (rest.length > 0) {
      await claim({
        request: {
          claimId: newId(),
          scope: "undelivered",
          ids: rest.map((e) => e.id),
          ...(discard ? { discard } : {}),
        },
        entries: rest,
      });
    }
    return ids;
  }

  return {
    async submit(message, { keepUndelivered = true } = {}) {
      const id = newId();
      const { text, images, surfaceReply } = message;
      const settle = (
        outcome: Parameters<typeof settleSending>[2],
        queueRevision?: number,
      ) => store.update((s) => settleSending(s, id, outcome, queueRevision));
      let queueRevision: number | undefined;
      store.update((s) => addSending(s, { ...message, id }));
      try {
        const reply = await ports.steer({
          queuedId: id,
          text,
          images,
          ...(surfaceReply ? { surfaceReply } : {}),
        });
        queueRevision = reply?.queueRevision;
      } catch (err: unknown) {
        const state = store.get();
        const sending = localMessage(state, id);
        if (sending?.phase !== "sending") {
          // 执行端已经列出过它；状态整份重来过（换了会话）的话看不出去向，照常抛出。
          if (state.ownIds.includes(id)) return { id, status: "accepted" };
          throw err;
        }
        const { kind } = ports.failure(err);
        if (kind === "lost") {
          settle("lost");
          return { id, status: "unknown" };
        }
        if (kind === "no_turn" && !sending.interrupted) {
          settle("refused");
          return { id, status: "turn_ended" };
        }
        if (kind === "no_turn" && keepUndelivered) {
          settle("undelivered");
          return { id, status: "undelivered" };
        }
        settle("refused");
        throw err;
      }
      settle("accepted", queueRevision);
      return { id, status: "accepted" };
    },

    withdraw: (id) =>
      exclusively(id, "withdraw", async () => {
        await claimQueued(id, false);
        return take([id]);
      }),

    async remove(id) {
      await exclusively(id, "remove", async () => {
        await claimQueued(id, true);
        take([id]);
      });
    },

    async clear() {
      await exclusively("queued", "remove", async () => {
        const state = store.get();
        const entries = hostEntries(state, "queued").filter(
          (e) => e.cancellable,
        );
        for (const c of state.unanswered) {
          if (c.request.scope === "queued") {
            await claim({ ...c, unwanted: true });
          }
        }
        take(entries.map((e) => e.id));
        await claim({
          request: { claimId: newId(), scope: "queued", discard: true },
          entries,
        }).catch((err: unknown) =>
          refuse(
            entries.map((e) => e.id),
            err,
          ),
        );
      });
    },

    async changeMode(id, mode) {
      const queued = hostEntries(store.get(), "queued");
      if (!queued.some((e) => e.id === id)) return;
      await exclusively(id, mode === "now" ? "now" : "mode", async () => {
        try {
          await ports.changeMode(id, mode);
        } catch (err: unknown) {
          const { kind } = ports.failure(err);
          if (kind !== "gone" && kind !== "no_turn") throw err;
        }
      });
    },

    restore: (ids) =>
      exclusively("undelivered", "withdraw", async () =>
        take(await claimUndelivered(ids, false)),
      ),

    async discard(ids) {
      await exclusively("undelivered", "remove", async () => {
        take(await claimUndelivered(ids, true));
      });
    },

    async settleClaims(giveBack) {
      const claims = claimsToSettle(store.get());
      if (claims.length === 0) return;
      store.update((s) => claims.reduce(keepUnansweredClaim, s));
      await Promise.all(claims.map((c) => repeat(c, giveBack)));
    },
  };
}

/** 领到的一条。图片只有内容：这个页面自己发的，沿用原来的附件（带文件名）。 */
function received(
  state: MessageQueueState,
  message: ClaimedMessage,
  entries: readonly MessageQueueEntry[],
) {
  const { id, text } = message;
  const sent = localMessage(state, id)?.images;
  return {
    id,
    text,
    images:
      sent?.length === message.images.length
        ? sent
        : message.images.map(({ dataUrl }) => ({
            dataUrl,
            mediaType: /^data:([^;,]+)/.exec(dataUrl)?.[1] ?? "",
            name: "",
          })),
    source: entries.find((e) => e.id === id)?.source,
  };
}
