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
// 运行中发出的消息排在 queued-messages-store 里（与本机会话同一套动作，见
// steer-queue-actions），键是 peerKeyOf；这里只按对端的事件把送达的摘掉、在一轮结束时
// 定去向。

import type {
  ChatImageAttachment,
  SurfaceReply,
} from "@agentre-hub/agentre-ui";
import { EventSteerConsumed } from "@agentre-hub/agentre-wire";
import { create } from "zustand";

import {
  PeerAttach,
  PeerCapabilities,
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
import { useQueuedMessagesStore } from "./queued-messages-store";

export const PEER_EVENT_CHANNEL = "peer.event";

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
    let pullCursor = 0;
    for (;;) {
      let page: wire.SessionPullResult;
      try {
        page = await PeerPull({
          fingerprint,
          conversationId,
          cursor: pullCursor,
        } as Parameters<typeof PeerPull>[0]);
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
      const current = get().sessions[key];
      if (!current) return; // 拉取期间被关闭
      set((state) => {
        const session = state.sessions[key];
        if (!session) return state; // detach 竞态：连接中已被关闭
        return {
          sessions: {
            ...state.sessions,
            [key]: {
              ...session,
              transcript: reducePeerPullPage(
                session.transcript,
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
      pullCursor = page?.cursor ?? pullCursor;
      if (!page?.hasMore) break;
      // 高水位只有 attach 成功那一路才有。接不回时它是 0，拿它当停止判据的话
      // `cursor >= 0` 第一页就成立，历史会被截成一页——那一路只认对端说没有更多。
      if (attached && pullCursor >= highWater) break;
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
    useQueuedMessagesStore.getState().clear(key);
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
    const frames = payload as PeerBroadcast[];
    usePeerSessionsStore.setState((state) => {
      let sessions = state.sessions;
      let changed = false;
      for (const frame of frames) {
        if (!frame || typeof frame !== "object") continue;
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
    for (const frame of frames) applyToQueue(frame);
  });
}

/** 对端推来的一条：一帧事件，或者（带 turn、没有 event）一轮的开始或结束。 */
type PeerBroadcast = PeerEventFrame & {
  turn?: { ended?: boolean; ok?: boolean; queuedIds?: string[] };
};

/** 对端送达了哪几条、一轮怎么结束的，落到这条会话的排队条上。 */
function applyToQueue(frame: PeerBroadcast) {
  if (!frame || typeof frame !== "object") return;
  const { fingerprint, conversationId, turn } = frame;
  const key = peerKeyOf(fingerprint, conversationId);
  const { sessions, loadCapabilities } = usePeerSessionsStore.getState();
  if (!sessions[key]) return;
  const queue = useQueuedMessagesStore.getState();
  if (turn?.ended) {
    queue.settleTurn(key, !!turn.ok);
  } else if (turn) {
    if (turn.queuedIds?.length) queue.consume(key, turn.queuedIds);
    // 送达方式随会话此刻的情形变（claudecode 要等 CLI 起来才知道版本）。
    void loadCapabilities(fingerprint, conversationId);
  } else if (frame.event?.kind === EventSteerConsumed) {
    const steers = (frame.event.steers ?? []) as { QueuedID?: string }[];
    queue.consume(
      key,
      steers.flatMap((steer) => steer.QueuedID || []),
    );
  }
}
