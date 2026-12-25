// frontend/src/stores/peer-session-store.ts
//
// Peer Tab 的会话状态（R19）：一条 (fingerprint, conversationId) 对应一枚 Peer Tab。本 store
// 负责 attach → pull 补齐 → 实时事件归约 的顺序处理（seq 去重：pull 从 0 拉到高水位，
// attach 期间 ≤ 高水位的实时帧由 pull 覆盖、直接丢弃，> 高水位的立即归约；ready 之后
// 由 reducePeerEvent 的游标去重兜底）。发送 / 回答 / 工具权限 / 关闭走 peer 绑定；
// 关闭只 detach（不删除对端会话）。
//
// 事件通道是单条 Wails 广播（peer.event），按 fingerprint+conversationId 路由到各 Peer Tab。
//
// 排队中与未发送的消息在 message-queue-store（与本机会话同一份状态），键是 peerKeyOf：队列以
// 对端发来的快照为准，这里按对端的事件记送达与轮次收场。连接断了（peer.disconnected）就重新
// 接入并补拉，Go 那一侧不自己重拨。

import {
  applyQueueSnapshot,
  noteDelivered,
  noteInterrupted,
  noteTurnEnded,
  settleMissing,
  type ChatImageAttachment,
  type MessageQueueSnapshot,
  type SurfaceReply,
} from "@agentre-hub/agentre-ui";
import { EventSteerConsumed } from "@agentre-hub/agentre-wire";
import { create } from "zustand";

import {
  PeerAttach,
  PeerCapabilities,
  PeerMessageQueue,
  PeerPull,
  PeerRun,
  PeerSubmitAnswer,
  PeerSubmitToolPermission,
  PeerDetach,
} from "../../wailsjs/go/app/App";
import { EventsOn } from "../../wailsjs/runtime/runtime";
import type { wire } from "../../wailsjs/go/models";
import {
  createPeerTranscript,
  nextLifecycleState,
  reducePeerEvent,
  reducePeerPullPage,
  type PeerEventFrame,
  type PeerTranscriptState,
} from "../components/agentre/peer/peer-transcript";
import {
  toCapabilities,
  type Capabilities,
} from "../components/agentre/capability/types";
import {
  hasMissingMessages,
  messageQueueStore,
  useMessageQueueStore,
} from "./message-queue-store";

export const PEER_EVENT_CHANNEL = "peer.event";
export const PEER_QUEUE_EVENT_CHANNEL = "peer.message-queue";
export const PEER_DISCONNECTED_EVENT_CHANNEL = "peer.disconnected";

const RECONNECT_MAX_DELAY_MS = 30_000;

export type PeerDecisionView =
  | {
      kind: "ask";
      requestId: string;
      questions: PeerAskQuestionView[];
      answered?: boolean;
      skipped?: boolean;
    }
  | {
      kind: "permission";
      requestId: string;
      toolName: string;
      toolCallId: string;
      input?: Record<string, unknown>;
      resolved?: boolean;
      allowed?: boolean;
    };

export type PeerAskQuestionView = {
  id?: string;
  question: string;
  header: string;
  multiSelect?: boolean;
  isOther?: boolean;
  isSecret?: boolean;
  options: { label: string; description: string; preview?: string }[];
};

export type PeerSessionView = {
  key: string;
  fingerprint: string;
  conversationId: string;
  title: string;
  deviceName: string;
  status: "attaching" | "ready" | "error";
  error?: string;
  /**
   * 对端那条会话此刻的生命周期状态（wire 的 running / idle / failed /
   * interrupted）。attach 交回初值，之后由对端的轮次边界与用户消息推进。
   *
   * 它决定「发送」走哪条路：插话只插得进**正在进行的轮次**，闲着的会话要用
   * run 起新一轮。空串 = 还不知道（attach 没成功）。
   */
  lifecycleState: string;
  /** 对端那条会话跑在哪种引擎上，来自 attach；空串 = 还不知道。 */
  backendType: string;
  /** 对端那条会话的能力；null = 还没问到。 */
  caps: Capabilities | null;
  /** attach 返回的高水位；attaching 期间 ≤ 高水位的实时帧由 pull 覆盖、直接丢弃。 */
  highWater: number;
  transcript: PeerTranscriptState;
  sending: boolean;
  lastError?: string;
};

type State = {
  sessions: Record<string, PeerSessionView>;
  attach: (args: {
    fingerprint: string;
    conversationId: string;
    title: string;
    deviceName: string;
  }) => Promise<void>;
  /**
   * 接入失败之后重新接入（失败页的「重试」）。
   *
   * 单独一条路而不是再调 attach：attach 对已有的会话是空操作 —— Tab 重渲染不该
   * 重复接入。只对 status:"error" 的会话生效，已接入 / 接入中的那条不打断。
   */
  reattach: (fingerprint: string, conversationId: string) => Promise<void>;
  detach: (fingerprint: string, conversationId: string) => void;
  /** 问一次对端会话此刻的能力；问不到时交回上一份。 */
  loadCapabilities: (
    fingerprint: string,
    conversationId: string,
  ) => Promise<Capabilities | null>;
  /** 在对端这条**已有**会话上起新一轮（会话空闲时的发送路径）。 */
  run: (
    fingerprint: string,
    conversationId: string,
    text: string,
    images?: ChatImageAttachment[],
    surfaceReplies?: SurfaceReply[],
  ) => Promise<boolean>;
  submitAnswer: (args: {
    fingerprint: string;
    conversationId: string;
    requestId: string;
    answers: Array<{
      questionIndex: number;
      labels: string[];
      otherText?: string;
    }>;
    skipped?: boolean;
  }) => Promise<{ alreadyHandled: boolean } | { error: string }>;
  submitToolPermission: (args: {
    fingerprint: string;
    conversationId: string;
    requestId: string;
    allow: boolean;
    alwaysAllowSession?: boolean;
  }) => Promise<{ alreadyHandled: boolean } | { error: string }>;
};

export const peerKeyOf = (fingerprint: string, conversationId: string) =>
  `${fingerprint}:${conversationId}`;

export const usePeerSessionsStore = create<State>((set, get) => ({
  sessions: {},

  attach: async ({ fingerprint, conversationId, title, deviceName }) => {
    ensureSubscribed();
    const key = peerKeyOf(fingerprint, conversationId);
    if (get().sessions[key]) return;

    set((state) => ({
      sessions: {
        ...state.sessions,
        [key]: {
          key,
          fingerprint,
          conversationId,
          title,
          deviceName,
          status: "attaching",
          lifecycleState: "",
          backendType: "",
          caps: null,
          highWater: 0,
          transcript: createPeerTranscript(),
          sending: false,
        },
      },
    }));
    // 标签页打开前对端可能已经发过队列。
    void seedQueue(fingerprint, conversationId);

    let highWater = 0;
    // attach（接回实时流）与 pull（读历史）是两件事，**接不回不等于读不到**。
    //
    // daemon 对 interrupted 的会话一律回 ErrNoActiveTurn（那一轮的子进程随上一个
    // daemon 进程消亡了），而它同一处也写明「历史仍可 Pull」。对端每次重启都会把
    // 非终态会话标成 interrupted，存量因此会整批沉淀到这一档——把 attach 的失败当成
    // 整条读不到，这些对话就再也打不开，而对端在线、历史也确实在那里。
    let attached = false;
    try {
      const att = await PeerAttach({
        fingerprint,
        conversationId,
      } as Parameters<typeof PeerAttach>[0]);
      highWater = att?.latestSeq ?? 0;
      attached = true;
      set((state) => ({
        sessions: {
          ...state.sessions,
          [key]: {
            ...state.sessions[key],
            highWater,
            // 应答在路上时对端可能已经宣告过一轮开始或结束，那比应答里的新。
            lifecycleState:
              state.sessions[key]?.lifecycleState ||
              (att?.lifecycleState ?? ""),
            backendType: att?.backendType ?? "",
          },
        },
      }));
      void get().loadCapabilities(fingerprint, conversationId);
    } catch {
      // 接不回实时流而已：历史照拉。真正断掉的连接会让紧接着的 pull 一并失败，
      // 那时才是「读不到」，由下面那条 catch 如实收场。
    }

    // pull 补齐：从 0 拉到高水位（对端桌面端历史不回收，OldestSeq 恒为第一条）。
    // 高水位只有 attach 成功那一路才有。接不回时它是 0，拿它当停止判据的话
    // `cursor >= 0` 第一页就成立，历史会被截成一页——那一路只认对端说没有更多。
    try {
      await pullHistory(key, 0, attached ? highWater : Infinity);
    } catch (e) {
      set((state) => ({
        sessions: {
          ...state.sessions,
          [key]: {
            ...state.sessions[key],
            status: "error",
            error: errorMessage(e),
          },
        },
      }));
      return;
    }

    // attach 期间 ≤ 高水位的实时帧已由 pull 覆盖；这里把游标抬到高水位，
    // ready 之后 > 高水位的实时帧正常归约、≤ 高水位的重复帧被去重丢弃。
    const current = get().sessions[key];
    if (!current) return;
    set((state) => {
      const session = state.sessions[key];
      if (!session) return state;
      return {
        sessions: {
          ...state.sessions,
          [key]: {
            ...session,
            status: "ready",
            transcript: {
              ...session.transcript,
              cursor: Math.max(session.transcript.cursor, highWater),
            },
          },
        },
      };
    });
  },

  reattach: async (fingerprint, conversationId) => {
    const key = peerKeyOf(fingerprint, conversationId);
    const failed = get().sessions[key];
    if (!failed || failed.status !== "error") return;
    // 失败的那条先摘掉，attach 才会把它当成一条新的接入从头走。只摘本地这条，
    // 不发 PeerDetach —— 那是「关掉这枚 Tab」，重试是要接回去。
    set((state) => {
      const sessions = { ...state.sessions };
      delete sessions[key];
      return { sessions };
    });
    await get().attach({
      fingerprint,
      conversationId,
      title: failed.title,
      deviceName: failed.deviceName,
    });
  },

  detach: (fingerprint, conversationId) => {
    const key = peerKeyOf(fingerprint, conversationId);
    if (!get().sessions[key]) return;
    set((state) => {
      const sessions = { ...state.sessions };
      delete sessions[key];
      return { sessions };
    });
    // 不再接收对端的事件，排队条留着也没人来摘。
    useMessageQueueStore.getState().forget(key);
    // 只结束本端接入，不删除对端会话（R19）。
    void Promise.resolve(PeerDetach(fingerprint, conversationId)).catch(
      () => {},
    );
  },

  loadCapabilities: async (fingerprint, conversationId) => {
    const key = peerKeyOf(fingerprint, conversationId);
    const session = get().sessions[key];
    if (!session?.backendType) return session?.caps ?? null;
    try {
      const caps = toCapabilities(
        await PeerCapabilities({
          fingerprint,
          conversationId,
          backendType: session.backendType,
        } as Parameters<typeof PeerCapabilities>[0]),
        session.caps,
      );
      set((state) =>
        state.sessions[key]
          ? {
              sessions: {
                ...state.sessions,
                [key]: { ...state.sessions[key], caps },
              },
            }
          : state,
      );
      return caps;
    } catch (e) {
      console.warn("[peer] capabilities load failed", e);
      return get().sessions[key]?.caps ?? null;
    }
  },

  // run 在对端这条**已有**的会话上起新一轮。
  //
  // 它与 steer 的分工就是「那一轮在不在」：插话插不进一条闲着的会话（对端一律回
  // agentruntime: no active turn for session），闲着的会话要开新的一轮。选哪一条
  // 由调用方按 lifecycleState 决定 —— 不是拿错误串事后补救。
  run: async (
    fingerprint,
    conversationId,
    text,
    images = [],
    surfaceReplies = [],
  ) => {
    const key = peerKeyOf(fingerprint, conversationId);
    if (!get().sessions[key]) return false;
    set((state) => ({
      sessions: {
        ...state.sessions,
        [key]: { ...state.sessions[key], sending: true, lastError: undefined },
      },
    }));
    try {
      await PeerRun({
        fingerprint,
        conversationId,
        text,
        ...(images.length > 0
          ? { images: images.map(({ name, dataUrl }) => ({ name, dataUrl })) }
          : {}),
        ...(surfaceReplies.length > 0 ? { surfaceReplies } : {}),
      } as unknown as Parameters<typeof PeerRun>[0]);
      // 这一轮是本端刚起的：不等对端那条 user_message 帧回来就把灯点上，免得
      // 紧接着的第二条消息又被当成「空闲」再开一轮。对端的帧到达时是同一个值。
      set((state) => ({
        sessions: {
          ...state.sessions,
          [key]: { ...state.sessions[key], lifecycleState: "running" },
        },
      }));
      return true;
    } catch (e) {
      set((state) => ({
        sessions: {
          ...state.sessions,
          [key]: { ...state.sessions[key], lastError: errorMessage(e) },
        },
      }));
      return false;
    } finally {
      set((state) => ({
        sessions: {
          ...state.sessions,
          [key]: { ...state.sessions[key], sending: false },
        },
      }));
    }
  },

  submitAnswer: async ({
    fingerprint,
    conversationId,
    requestId,
    answers,
    skipped,
  }) => {
    try {
      const res = await PeerSubmitAnswer({
        fingerprint,
        conversationId,
        requestId,
        answers,
        skipped,
      } as Parameters<typeof PeerSubmitAnswer>[0]);
      return { alreadyHandled: !!res?.alreadyHandled };
    } catch (e) {
      return { error: errorMessage(e) };
    }
  },

  submitToolPermission: async ({
    fingerprint,
    conversationId,
    requestId,
    allow,
    alwaysAllowSession,
  }) => {
    try {
      const res = await PeerSubmitToolPermission({
        fingerprint,
        conversationId,
        requestId,
        allow,
        alwaysAllowSession,
      } as Parameters<typeof PeerSubmitToolPermission>[0]);
      return { alreadyHandled: !!res?.alreadyHandled };
    } catch (e) {
      return { error: errorMessage(e) };
    }
  },
}));

function errorMessage(e: unknown): string {
  if (e instanceof Error) return e.message;
  const err = e as { message?: string } | null;
  return err?.message ?? String(e);
}

// 单条 Wails 广播订阅：peer.event → 按 fingerprint+conversationId 路由到各 Peer Tab。
// attach 期间 ≤ 高水位的实时帧由 pull 覆盖、丢弃；ready 之后由游标去重兜底。
let subscribed = false;
function ensureSubscribed() {
  if (subscribed) return;
  subscribed = true;
  // 后端按 ~16ms 的窗口把帧攒成一批再广播(见 internal/app/peer_event_batch.go):
  // 一批一次 Wails 广播、一次 setState,而不是一个 token 一次。
  // 帧本身**不合并** —— 每帧带自己的 seq,下面按帧去重的口径因此和逐帧送达时一样。
  // 一批里可以混着不同对端 / 不同会话的帧,所以要按 key 分别落。
  EventsOn(PEER_EVENT_CHANNEL, (payload: unknown) => {
    if (!Array.isArray(payload) || payload.length === 0) return;
    const frames = (payload as PeerBroadcast[]).filter(
      (frame) => !!frame && typeof frame === "object",
    );
    applyFrames(frames.filter((frame) => !holdBack(frame)));
    for (const frame of frames) applyToQueue(frame);
  });
  EventsOn(PEER_QUEUE_EVENT_CHANNEL, (payload: unknown) => {
    applyPeerQueue(payload as PeerQueue);
  });
  EventsOn(PEER_DISCONNECTED_EVENT_CHANNEL, (payload: unknown) => {
    const { fingerprint, conversationIds } = payload as {
      fingerprint: string;
      conversationIds: string[];
    };
    for (const id of conversationIds) {
      void reconnect(peerKeyOf(fingerprint, id));
    }
  });
}

/** 把实时帧归约进各自的会话。 */
function applyFrames(frames: PeerBroadcast[]) {
  if (frames.length === 0) return;
  usePeerSessionsStore.setState((state) => {
    let sessions = state.sessions;
    let changed = false;
    for (const frame of frames) {
      const key = peerKeyOf(frame.fingerprint, frame.conversationId);
      // 从**已经应用过本批前面几帧**的那份里取,同一条会话的连续帧才能顺序累积。
      const session = sessions[key];
      if (!session) continue;
      if (frame.turn) {
        if (!changed) {
          sessions = { ...sessions };
          changed = true;
        }
        sessions[key] = {
          ...session,
          lifecycleState: !frame.turn.ended
            ? "running"
            : frame.turn.ok
              ? "idle"
              : "failed",
        };
        continue;
      }
      if (
        session.status === "attaching" &&
        (frame.seq ?? 0) <= session.highWater
      ) {
        continue;
      }
      if (!changed) {
        sessions = { ...sessions };
        changed = true;
      }
      sessions[key] = {
        ...session,
        lifecycleState: nextLifecycleState(
          session.lifecycleState,
          frame.event?.kind,
        ),
        transcript: reducePeerEvent(session.transcript, frame),
      };
    }
    // 整批都被去重丢掉时保持同一个引用,不制造一次无意义的更新。
    return changed ? { sessions } : state;
  });
}

/** 拉一段历史进这条会话的转录；标签页关掉就停，拉不到时抛出。 */
async function pullHistory(key: string, from: number, highWater = Infinity) {
  let cursor = from;
  for (;;) {
    const session = usePeerSessionsStore.getState().sessions[key];
    if (!session) return;
    const page: wire.SessionPullResult = await PeerPull({
      fingerprint: session.fingerprint,
      conversationId: session.conversationId,
      cursor,
    } as Parameters<typeof PeerPull>[0]);
    usePeerSessionsStore.setState((state) => {
      const current = state.sessions[key];
      if (!current) return state; // detach 竞态：连接中已被关闭
      return {
        sessions: {
          ...state.sessions,
          [key]: {
            ...current,
            transcript: reducePeerPullPage(
              current.transcript,
              (page?.notifications ?? []).map((n) => ({
                seq: n.seq,
                params: n.params as unknown as {
                  conversationId: string;
                  event: unknown;
                },
              })),
            ),
          },
        },
      };
    });
    cursor = page?.cursor ?? cursor;
    if (!page?.hasMore || cursor >= highWater) return;
  }
}

/** 正在补拉的会话扣下的实时帧。 */
const held = new Map<string, PeerBroadcast[]>();

function holdBack(frame: PeerBroadcast): boolean {
  if (frame.turn) return false;
  const frames = held.get(peerKeyOf(frame.fingerprint, frame.conversationId));
  // 预览帧丢掉:它的持久帧要么在补拉里,要么紧跟着到。
  if (frames && !frame.preview) frames.push(frame);
  return !!frames;
}

/**
 * 从已归约到的位置补拉。其间到的实时帧先扣着,否则它们会把游标抬过还没拉到的那一段。
 * 交回补齐了没有;已经在补的交给那一次。
 */
async function catchUp(
  key: string,
  before?: () => Promise<void>,
): Promise<boolean> {
  if (held.has(key)) return false;
  held.set(key, []);
  try {
    await before?.();
    const session = usePeerSessionsStore.getState().sessions[key];
    if (!session) return false;
    await pullHistory(key, session.transcript.cursor);
    return true;
  } catch (e) {
    console.warn("[peer] catch up failed", e);
    return false;
  } finally {
    const frames = held.get(key) ?? [];
    held.delete(key);
    applyFrames(frames);
  }
}

/** 重新接回实时流;对端接上时会发来此刻的队列。 */
async function attachAgain(key: string) {
  const session = usePeerSessionsStore.getState().sessions[key];
  if (!session) return;
  const { fingerprint, conversationId, lifecycleState: before } = session;
  let lifecycleState: string;
  try {
    const att = await PeerAttach({
      fingerprint,
      conversationId,
    } as Parameters<typeof PeerAttach>[0]);
    lifecycleState = att?.lifecycleState ?? "";
  } catch {
    return; // 接不回实时流而已:历史照拉,与首次接入同一口径。
  }
  usePeerSessionsStore.setState((state) => {
    const current = state.sessions[key];
    // 应答在路上时对端宣告过的轮次边界比应答新。
    if (!current || !lifecycleState || current.lifecycleState !== before) {
      return state;
    }
    return {
      sessions: {
        ...state.sessions,
        [key]: { ...current, lifecycleState },
      },
    };
  });
  // 断线期间结束的那一轮,结束帧收不到了。
  if (lifecycleState !== "running") {
    messageQueueStore(key).update(noteTurnEnded);
  }
  void usePeerSessionsStore
    .getState()
    .loadCapabilities(fingerprint, conversationId);
}

const reconnecting = new Set<string>();
/** 重连途中又断了的会话。 */
const droppedAgain = new Set<string>();

/** 连接断了:留着最后看到的队列,重新接入直到补齐或标签页关掉。 */
async function reconnect(key: string) {
  droppedAgain.add(key);
  if (reconnecting.has(key)) return;
  reconnecting.add(key);
  try {
    for (
      let delay = 0;
      ;
      delay = Math.min(delay * 2 || 1000, RECONNECT_MAX_DELAY_MS)
    ) {
      if (delay) await new Promise((done) => setTimeout(done, delay));
      // 接入失败的标签页有自己的重试；还在接入的等它拉完。
      const status = usePeerSessionsStore.getState().sessions[key]?.status;
      if (!status || status === "error") return;
      if (status === "attaching") continue;
      droppedAgain.delete(key);
      const caughtUp = await catchUp(key, () => attachAgain(key));
      if (caughtUp && !droppedAgain.has(key)) break;
    }
    settleFromTranscript(key);
  } finally {
    reconnecting.delete(key);
  }
}

type PeerQueue = MessageQueueSnapshot & {
  fingerprint: string;
  conversationId: string;
};

function applyPeerQueue(queue: PeerQueue) {
  const { fingerprint, conversationId, ...snapshot } = queue;
  const key = peerKeyOf(fingerprint, conversationId);
  if (!usePeerSessionsStore.getState().sessions[key]) return;
  messageQueueStore(key).update((state) => applyQueueSnapshot(state, snapshot));
  void recoverMissing(key);
}

async function seedQueue(fingerprint: string, conversationId: string) {
  try {
    const queue = await PeerMessageQueue(fingerprint, conversationId);
    if (queue) applyPeerQueue(queue as unknown as PeerQueue);
  } catch (e) {
    console.warn("[peer] message queue not loaded", e);
  }
}

/** 对端重启或应答丢失后有去向不明的消息:先把对话补齐,再拿它核对。 */
async function recoverMissing(key: string) {
  const session = usePeerSessionsStore.getState().sessions[key];
  if (session?.status !== "ready") return;
  if (!hasMissingMessages(messageQueueStore(key).get())) return;
  if (await catchUp(key)) settleFromTranscript(key);
}

/** 拿对话里的用户消息核对去向不明的那几条;对话没补齐时不要调。 */
function settleFromTranscript(key: string) {
  const session = usePeerSessionsStore.getState().sessions[key];
  if (!session) return;
  const rows = session.transcript.messages
    .filter((m) => m.role === "user")
    .map((m) => ({
      seq: m.seq,
      text: m.blocks.find((b) => b.type === "text")?.text ?? "",
    }));
  messageQueueStore(key).update((state) => settleMissing(state, rows));
}

/** 对端推来的一条：一帧事件，或者（带 turn、没有 event）一轮的开始或结束。 */
type PeerBroadcast = PeerEventFrame & {
  turn?: { ended?: boolean; ok?: boolean };
};

/** 对端送达了哪几条、一轮怎么结束的,记到这条会话的队列上。 */
function applyToQueue(frame: PeerBroadcast) {
  const { fingerprint, conversationId, turn } = frame;
  const key = peerKeyOf(fingerprint, conversationId);
  const { sessions, loadCapabilities } = usePeerSessionsStore.getState();
  if (!sessions[key]) return;
  const queue = messageQueueStore(key);
  if (turn?.ended) {
    queue.update((state) =>
      noteTurnEnded(turn.ok ? state : noteInterrupted(state)),
    );
  } else if (turn) {
    // 送达方式随会话此刻的情形变(claudecode 要等 CLI 起来才知道版本)。
    void loadCapabilities(fingerprint, conversationId);
  } else if (frame.event?.kind === EventSteerConsumed) {
    const steers = (frame.event.steers ?? []) as { QueuedID?: string }[];
    queue.update((state) =>
      noteDelivered(
        state,
        steers.flatMap((steer) => steer.QueuedID || []),
      ),
    );
  }
}
