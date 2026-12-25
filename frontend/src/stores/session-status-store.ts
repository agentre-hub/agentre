// frontend/src/stores/session-status-store.ts
//
// session-status-store 是「session 运行时态」的唯一前端 source of truth。
// 任何想知道一个 session 当前 agentStatus / needsAttention / permissionMode 的
// 渲染处（tab / sidebar 行 / 详情 toolbar）都从这里读，不再各自维护 overlay。
//
// 写入路径有 6 条，全部往这里汇：
//   1. chat-agents-store.reload() 拉回 ListChatAgents 后 bulkUpsert 所有 sessions。
//   2. useChatSession.reload() 拉回 LoadChatSession 后 upsert 单条。
//   3. 一轮起手时 chat-panel 的 beginTurn 乐观 upsert("running")，不依赖后端在
//      turn 起手时 emit session_status。
//   4. ChatStreamsHost 收到 session_status 事件后 upsert。
//   5. ChatStreamsHost 收到应用级终态（chat:turn-end）：终态经 chat-streams-store 的 endTurn
//      写入，没能开跑的一轮经 noteUnsavedTurn 记在内存里。
//   6. ChatStreamsHost 收到应用级的后台工作变化（chat:background-work）后 setWork。
//
// 同值短路（upsert 内、bulkUpsert 逐条）保证只有真的字段变化才换 Map 引用，
// 避免 ListChatAgents 一刷就让所有订阅者集体 re-render。

import { create } from "zustand";

import type { chat_svc } from "../../wailsjs/go/models";

// SessionStatusPatch 类型定义已统一到 @/stores/types，此处 import 供内部用 + re-export。
import type {
  AgentStatus,
  SessionStatusPatch,
  SessionWork,
  UnsavedTurn,
} from "./types";
export type { SessionStatusPatch };

// DoneEvent 对应 turn 结束时的各种终态事件。
// chat-streams-store 的 finishStream / consumeSteer 通过 bumpDone 写入；
// chat-panel 通过 useSessionStatus(sid)?.lastDoneEvent 拉取做副作用。
//
// 字段含义与 ChatStreamEvent 对齐（仅保留 done 路径需要的最小子集）：
//   - message: done/error/aborted 时后端随事件附带的最终（或 partial）ChatMessage（可选）
//   - error:   error 事件的错误文案
//   - steer_consumed 携带所有 ChatStreamEvent 字段（queuedIds / assistantMessage 等）
export type DoneEvent =
  | { kind: "done"; message?: chat_svc.ChatMessage; [key: string]: unknown }
  | {
      kind: "error";
      error?: string;
      message?: chat_svc.ChatMessage;
      // 还没开始流式就结束的一轮随应用级终态带上的用户消息；launchMessageId 是失败的那一行。
      userMessages?: chat_svc.ChatMessage[];
      launchMessageId?: number;
      [key: string]: unknown;
    }
  | { kind: "aborted"; message?: chat_svc.ChatMessage; [key: string]: unknown }
  | { kind: "closed"; [key: string]: unknown }
  | { kind: "steer_consumed"; [key: string]: unknown };

export type SessionStatusValue = {
  agentStatus: AgentStatus;
  needsAttention: boolean;
  // permissionMode 只有 claudecode 被动 ExitPlanMode 透传时才带值；
  // 详情页 Composer 据此回写 useChatSession session.permissionMode。
  permissionMode?: string;
  // doneTick 每次 turn 结束（done/error/aborted/closed/steer_consumed）自增一次；
  // ChatPanel 订阅变化后调 reload，拿到后端写好的最终 blocks。
  doneTick: number;
  // turnDoneTick 只数真正的一轮结束，不数后台 subagent 活动的收尾（它不算一轮，见
  // chat-streams-store 的 finishStream）。useChatSession 据它判断手上的快照是否过期。
  turnDoneTick: number;
  // lastDoneEvent 缓存最近一次结束事件，供 ChatPanel 做副作用（MarkRead/错误文案等）。
  lastDoneEvent: DoneEvent | null;
  // unsavedTurn 非空时，会话行是空闲的也显示成出错，直到新的一轮开始或结束、或用户关掉提示
  // （库里没有这次失败，快照不能把它抹掉）。
  unsavedTurn?: UnsavedTurn | null;
} & SessionWork; // 后台工作；upsert patch 省略的字段保留旧值。

type State = {
  statuses: Map<number, SessionStatusValue>;
};

type Actions = {
  // upsert 写单条；同值短路。permissionMode 缺省 = 不携带（不会清掉旧 mode）。
  // doneTick/lastDoneEvent 字段从既有 entry 保留（只有 bumpDone 才修改它们）。
  upsert: (sessionId: number, patch: SessionStatusPatch) => void;
  // bulkUpsert 整批刷（ListChatAgents 的入口）。逐条同值短路，整批没变化时
  // 直接返回旧 state，订阅者不动。
  bulkUpsert: (entries: Iterable<[number, SessionStatusPatch]>) => void;
  // setWork 只更新后台工作，不碰主对话的状态。没有条目的会话不新建：它的状态还不知道，
  // 等列表或详情拉回来时一并带上。
  setWork: (sessionId: number, work: SessionWork) => void;
  remove: (sessionId: number) => void;
  // bumpDone 自增 doneTick 并记录最近事件；由 chat-streams-store 调用。background 表示
  // 收尾的是后台 subagent 活动，不是一轮：turnDoneTick 不动。
  bumpDone: (
    sessionId: number,
    ev: DoneEvent,
    opts?: { background?: boolean },
  ) => void;
  // noteUnsavedTurn 记下一轮没能开跑、什么都没保存的失败。会话正在跑时不记；在等用户处理时
  // 只给提示、不盖掉等待。
  noteUnsavedTurn: (
    sessionId: number,
    turn: Omit<UnsavedTurn, "savedStatus">,
  ) => void;
  // clearUnsavedTurn 撤掉上面那条，状态回到会话行真正的那个。
  clearUnsavedTurn: (sessionId: number) => void;
  // 测试隔离用，生产代码不该调。
  __reset: () => void;
};

// shownStatus：会话行是 saved 时该显示的状态。
function shownStatus(saved: AgentStatus, unsaved: boolean): AgentStatus {
  return unsaved && saved === "idle" ? "error" : saved;
}

const NO_WORK: SessionWork = { bgRunning: false, bgAgents: 0, bgCommands: 0 };

// sessionWorkOf 从后端给的会话对象 / 状态帧里取出后台工作的三个字段。
export function sessionWorkOf(src: Partial<SessionWork>): SessionWork {
  return {
    bgRunning: src.bgRunning ?? false,
    bgAgents: src.bgAgents ?? 0,
    bgCommands: src.bgCommands ?? 0,
  };
}

function sameWork(a: SessionWork, b: SessionWork): boolean {
  return (
    a.bgRunning === b.bgRunning &&
    a.bgAgents === b.bgAgents &&
    a.bgCommands === b.bgCommands
  );
}

// applyPatch 把一次写入合进条目；没有字段变化时交回原对象（订阅者不动）。
// 新的一轮开始（running）时，上一次没保存的失败作废。
function applyPatch(
  prev: SessionStatusValue | undefined,
  patch: SessionStatusPatch,
): SessionStatusValue {
  let unsavedTurn =
    patch.agentStatus === "running" ? null : (prev?.unsavedTurn ?? null);
  if (unsavedTurn && unsavedTurn.savedStatus !== patch.agentStatus) {
    unsavedTurn = { ...unsavedTurn, savedStatus: patch.agentStatus };
  }
  const agentStatus = shownStatus(patch.agentStatus, unsavedTurn !== null);
  const work: SessionWork = {
    bgRunning: patch.bgRunning ?? prev?.bgRunning ?? false,
    bgAgents: patch.bgAgents ?? prev?.bgAgents ?? 0,
    bgCommands: patch.bgCommands ?? prev?.bgCommands ?? 0,
  };
  if (
    prev &&
    prev.agentStatus === agentStatus &&
    prev.needsAttention === patch.needsAttention &&
    (prev.permissionMode ?? "") === (patch.permissionMode ?? "") &&
    sameWork(work, sessionWorkOf(prev)) &&
    (prev.unsavedTurn ?? null) === unsavedTurn
  ) {
    return prev;
  }
  return {
    agentStatus,
    needsAttention: patch.needsAttention,
    permissionMode: patch.permissionMode,
    ...work,
    doneTick: prev?.doneTick ?? 0,
    turnDoneTick: prev?.turnDoneTick ?? 0,
    lastDoneEvent: prev?.lastDoneEvent ?? null,
    unsavedTurn,
  };
}

export const useSessionStatusStore = create<State & Actions>((set) => ({
  statuses: new Map(),

  upsert: (sessionId, patch) =>
    set((state) => {
      const prev = state.statuses.get(sessionId);
      const next = applyPatch(prev, patch);
      if (next === prev) return state;
      const statuses = new Map(state.statuses);
      statuses.set(sessionId, next);
      return { statuses };
    }),

  bulkUpsert: (entries) =>
    set((state) => {
      let changed = false;
      const statuses = new Map(state.statuses);
      for (const [sid, patch] of entries) {
        const prev = statuses.get(sid);
        const next = applyPatch(prev, patch);
        if (next === prev) continue;
        statuses.set(sid, next);
        changed = true;
      }
      return changed ? { statuses } : state;
    }),

  setWork: (sessionId, work) =>
    set((state) => {
      const prev = state.statuses.get(sessionId);
      if (!prev || sameWork(prev, work)) return state;
      const statuses = new Map(state.statuses);
      statuses.set(sessionId, { ...prev, ...work });
      return { statuses };
    }),

  remove: (sessionId) =>
    set((state) => {
      if (!state.statuses.has(sessionId)) return state;
      const statuses = new Map(state.statuses);
      statuses.delete(sessionId);
      return { statuses };
    }),

  bumpDone: (sessionId, ev, opts) =>
    set((state) => {
      const prev = state.statuses.get(sessionId);
      const next: SessionStatusValue = {
        agentStatus: prev?.agentStatus ?? "idle",
        needsAttention: prev?.needsAttention ?? false,
        permissionMode: prev?.permissionMode,
        ...sessionWorkOf(prev ?? NO_WORK),
        doneTick: (prev?.doneTick ?? 0) + 1,
        turnDoneTick: (prev?.turnDoneTick ?? 0) + (opts?.background ? 0 : 1),
        lastDoneEvent: ev,
        unsavedTurn: prev?.unsavedTurn ?? null,
      };
      const statuses = new Map(state.statuses);
      statuses.set(sessionId, next);
      return { statuses };
    }),

  noteUnsavedTurn: (sessionId, turn) =>
    set((state) => {
      const prev = state.statuses.get(sessionId);
      if (prev?.agentStatus === "running") return state;
      const savedStatus =
        prev?.unsavedTurn?.savedStatus ?? prev?.agentStatus ?? "idle";
      const statuses = new Map(state.statuses);
      statuses.set(sessionId, {
        needsAttention: false,
        ...NO_WORK,
        doneTick: 0,
        turnDoneTick: 0,
        lastDoneEvent: null,
        ...prev,
        agentStatus: shownStatus(savedStatus, true),
        unsavedTurn: { ...turn, savedStatus },
      });
      return { statuses };
    }),

  clearUnsavedTurn: (sessionId) =>
    set((state) => {
      const prev = state.statuses.get(sessionId);
      if (!prev?.unsavedTurn) return state;
      const statuses = new Map(state.statuses);
      statuses.set(sessionId, {
        ...prev,
        agentStatus: prev.unsavedTurn.savedStatus,
        unsavedTurn: null,
      });
      return { statuses };
    }),

  __reset: () => set({ statuses: new Map() }),
}));

// useSessionStatus 给单个 sid 订阅最小读路径。Map 整体变化但本 sid 对象引用
// 没变时不会触发本组件 re-render（依赖 zustand 的 Object.is 默认比较 + 我们
// upsert 内同值短路保证对象稳定）。
export function useSessionStatus(sessionId: number): SessionStatusValue | null {
  return useSessionStatusStore((s) =>
    sessionId > 0 ? (s.statuses.get(sessionId) ?? null) : null,
  );
}

// normalizeSessionSnapshot 在异步 RPC 快照进入运行态 store 前统一处理时序。
// LiveStream 已存在时，较早发起的 LoadChatSession/ListChatAgents 可能仍返回
// idle/error；这类快照不能覆盖实时事件已经写入的 running/waiting。其它字段仍取
// 快照，避免把 bgRunning 等独立状态一起冻结。
export function normalizeSessionSnapshot(
  sessionId: number,
  patch: SessionStatusPatch,
  hasActiveStream: boolean,
): SessionStatusPatch {
  if (!hasActiveStream) return patch;
  const live = useSessionStatusStore.getState().statuses.get(sessionId);
  if (live?.agentStatus !== "running" && live?.agentStatus !== "waiting") {
    return patch;
  }
  if (patch.agentStatus === "running" || patch.agentStatus === "waiting") {
    return patch;
  }
  return {
    ...patch,
    agentStatus: live.agentStatus,
    needsAttention: live.needsAttention,
  };
}
