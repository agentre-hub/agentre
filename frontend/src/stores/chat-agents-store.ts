// frontend/src/stores/chat-agents-store.ts
//
// chat-agents-store 是「左侧 sidebar 的 agents 列表」唯一数据源。所有消费方
// (ChatPage / 命令面板 / App / 顶层 indicator) 共享同一份 state, 任何一处触发
// reload 都让其他订阅者立刻看到最新数据。
//
// 这个 store 取代了原先 hook 内的 useState —— hook 之间各自维护一份会造成
// 「sidebar 拉过、命令面板没拉」的不一致, 且 ChatPanelHost 这种「不直接调
// hook 的组件」根本没办法触发刷新 (这是新建会话不进左栏的根因)。改成 store
// 之后 ChatPanelHost 直接 useChatAgentsStore.getState().reload() 即可。
//
// reload 串行化: 同一时刻只跑一个 ListChatAgents。在飞的那一轮读的是「发起这一刻」
// 的数据, 所以期间再来的 reload() 不能只把在飞的 promise 还回去 —— 刚写完配置的页面
// 会一直停在旧快照上; 它排一轮后续读取, 期间的任意多次调用都并到那一轮上。
// 组件挂载没有「刚变了什么」, 用 load(): 并到已有的那一轮, 同时挂载只读一次。

import { create } from "zustand";

import { samePayload } from "@/lib/same-payload";

import { ListChatAgents } from "../../wailsjs/go/app/App";
import type { chat_svc } from "../../wailsjs/go/models";

import { hasSessionStream, useChatStreamsStore } from "./chat-streams-store";
import {
  normalizeSessionSnapshot,
  sessionWorkOf,
  useSessionStatusStore,
  type SessionStatusPatch,
} from "./session-status-store";
import { useSessionMetaStore, type SessionMeta } from "./session-meta-store";
import type { AgentStatus } from "./types";

// AgentSlim: chat-agents-store 对外暴露的 agent 行形态 —— 在 Wails 原生 ChatAgentItem
// 基础上附加 sessionIds（去重的全量 id 列表）。
//
// 实现细节: reload 时直接 Object.assign 把 sessionIds 挂到 Wails class 实例上(原地修改),
// 不用 spread。这样既保留 class 方法 (convertValues 等), 也让既有 ChatAgentItem[] 消费方
// 不用改类型 —— AgentSlim is-a ChatAgentItem。
//
// 后端 ChatAgentItem 已经带上, 但 wailsjs codegen 只有 make dev / wails build 时才刷新,
// 这里手工 mirror 让 TS 在 codegen 未运行的 worktree 也能编译通过 (运行时仍走 Wails
// 序列化的真实 JSON, 不影响数据流)。
export type AgentSlim = chat_svc.ChatAgentItem & {
  sessionIds: number[];
  deviceID?: string;
  deviceName?: string;
  online?: boolean;
};

type State = {
  agents: AgentSlim[];
  loading: boolean;
  error: string | null;
};

type Actions = {
  // 组件挂载时用: 已有一轮在读或在排就并上去, 几处同时挂载只读一次。
  load: () => Promise<void>;
  // 数据变了之后用: 交回的一定是这次调用之后读到的。
  reload: () => Promise<void>;
  // 测试隔离用, 生产代码不该调。
  __reset: () => void;
};

// 在飞的读取; 以及「在飞期间又来了一次 reload」排好的那一轮后续读取(只有一份)。
let inflight: Promise<void> | null = null;
let followUp: Promise<void> | null = null;

function listKnownSessions(a: chat_svc.ChatAgentItem) {
  const out: chat_svc.ChatSessionLite[] = [];
  const seen = new Set<number>();
  for (const s of [...(a.sessions ?? []), ...(a.attentionSessions ?? [])]) {
    if (seen.has(s.id)) continue;
    seen.add(s.id);
    out.push(s);
  }
  return out;
}

function listSessionIds(a: AgentSlim | chat_svc.ChatAgentItem) {
  const provided = (a as { sessionIds?: unknown }).sessionIds;
  if (Array.isArray(provided)) {
    return provided.filter(
      (id): id is number => typeof id === "number" && id > 0,
    );
  }
  const ids = new Set<number>();
  for (const s of listKnownSessions(a)) ids.add(s.id);
  return Array.from(ids);
}

// 初始 loading=true: 反映「还没拉过, 别把空 agents 当成最终态」, 与原 hook 行为对齐
// (原 useState(true))。这样命令面板在 useChatAgents 首次 mount 的那一帧不会闪「无结果」。
export const useChatAgentsStore = create<State & Actions>((set) => {
  // 读一轮快照。
  const start = (): Promise<void> => {
    // 这里刻意不写 loading=true。loading 的语义是「首屏还没拉过, 别把空 agents 当成
    // 最终态」(初值就是 true), 不是「有个请求在飞」—— 侧栏每轮对话起手 / 落定各刷一次,
    // 把它翻上去再翻回来会拖着所有订阅者(索引页 / 命令面板三个 source / 空态)白走两趟
    // 渲染。error 同理: 留着上一次的直到新结果落定, 不在重拉开始时先抹掉。
    const p = (async () => {
      try {
        const resp = await ListChatAgents();
        const agents = resp.agents ?? [];
        // 把快照里所有 session 的 status 灌进 session-status-store, 让 tab /
        // sidebar / toolbar 通过同一个 store 读到「running / waiting / idle」。
        // bulkUpsert 内部逐条同值短路, 一刷只在真有差异时才换 Map 引用。
        const entries: [number, SessionStatusPatch][] = [];
        // 诊断: ListChatAgents 是远 DB 异步快照, 与 stream 内乐观写 / session_status
        // 推帧之间存在 race。命中以下两类时打 warn, 是排查状态时序的关键线索:
        //   (a) sid 有活跃 LiveStream 但快照说 status="error" / "idle" —— 说明
        //       响应是 Send 把 DB 翻 "running" 之前抓的旧快照；统一归一化入口会
        //       忽略它对实时运行态的覆盖。
        //   (b) sid 没有活跃 stream 但快照与 store 现值不一致, 仅 dev 调试观察用。
        const streamsState = useChatStreamsStore.getState();
        const statusesState = useSessionStatusStore.getState();
        for (const a of agents) {
          for (const s of listKnownSessions(a)) {
            const snapshotStatus = (s.status as AgentStatus) || "idle";
            const hasActiveStream = hasSessionStream(streamsState, s.id);
            if (hasActiveStream) {
              const prev = statusesState.statuses.get(s.id);
              if (
                prev &&
                prev.agentStatus !== snapshotStatus &&
                snapshotStatus !== "running" &&
                snapshotStatus !== "waiting"
              ) {
                console.warn(
                  "[chat-agents-store] ignored stale agentStatus snapshot while LiveStream is active",
                  {
                    sessionId: s.id,
                    prevAgentStatus: prev.agentStatus,
                    snapshotAgentStatus: snapshotStatus,
                  },
                );
              }
            }
            entries.push([
              s.id,
              normalizeSessionSnapshot(
                s.id,
                {
                  agentStatus: snapshotStatus,
                  needsAttention: s.needsAttention ?? false,
                  ...sessionWorkOf(s),
                },
                hasActiveStream,
              ),
            ]);
          }
        }
        useSessionStatusStore.getState().bulkUpsert(entries);

        // 把 sessions 的静态字段分发到 session-meta-store。
        //
        // projectId 现在由 ChatSessionLite 直接带上（0 = 未挂项目）。此前它只有
        // ChatSessionDetail 才有 —— 也就是「这条会话被打开过」之后才知道自己属于哪个
        // 项目，侧栏因此永远拿不到；单一会话索引按项目分组、以及按 Agent 分组时行首
        // 那个项目色字形（决策 4）都要它。
        //
        // 载荷**没提到** projectId 时（旧快照 / 半截数据）不写这个键，而不是补一个 0：
        // 0 是「随手对话」这个有意义的取值，凭空写进去会把一条挂着项目的会话搬到别的组。
        const metaEntries: [number, Partial<SessionMeta>][] = [];
        for (const a of agents) {
          for (const s of listKnownSessions(a)) {
            const { origin: rowOrigin, forked } = s as Pick<
              SessionMeta,
              "origin" | "forked"
            >;
            metaEntries.push([
              s.id,
              {
                agentId: a.id,
                agentName: a.name,
                agentColor: a.avatarColor || "agent-1",
                ...(s.projectId === undefined
                  ? {}
                  : { projectId: s.projectId }),
                ...(rowOrigin === undefined ? {} : { origin: rowOrigin }),
                ...(forked === undefined ? {} : { forked }),
                title: s.title || "",
                lastMessageAt: s.lastMessageAt ?? 0,
                lastReadAt: s.lastReadAt ?? 0,
              },
            ]);
          }
        }
        useSessionMetaStore.getState().bulkUpsert(metaEntries);

        // 构造 AgentSlim: 原地 Object.assign 给 Wails class 实例挂 sessionIds 字段,
        // 不用 spread —— spread 会丢失 class 方法 (convertValues), 触发 TS 错误。
        const slimAgents = agents.map((a) => {
          return Object.assign(a, {
            sessionIds: listSessionIds(a),
          }) as AgentSlim;
        });

        // 同值短路: 快照没变就保住 agents 的数组引用, 订阅者一动不动
        // (与 session-status-store 的 bulkUpsert 同一口径)。
        set((s) => {
          if (!samePayload(s.agents, slimAgents)) {
            return { agents: slimAgents, loading: false, error: null };
          }
          if (s.loading || s.error !== null)
            return { loading: false, error: null };
          return s;
        });
      } catch (e: unknown) {
        const msg = e instanceof Error ? e.message : String(e);
        set({ loading: false, error: msg });
      }
    })();
    inflight = p;
    void p.finally(() => {
      if (inflight === p) inflight = null;
    });
    return p;
  };

  return {
    agents: [],
    loading: true,
    error: null,
    load: () => followUp ?? inflight ?? start(),
    reload: () => {
      // 已经排了一轮、还没开始读: 并到它上面。要先看它 —— 上一轮刚结束、它还没开始的
      // 那一刻 inflight 已经是空的, 直接读就会与它并行。
      if (followUp) return followUp;
      if (!inflight) return start();
      // 在飞的那一轮读的是这次调用之前的数据, 所以排一轮后续读取。
      const queued: Promise<void> = inflight.then(next, next);
      function next(): Promise<void> | undefined {
        if (followUp !== queued) return undefined; // __reset 过
        followUp = null;
        return start();
      }
      followUp = queued;
      return queued;
    },
    __reset: () => {
      inflight = null;
      followUp = null;
      set({ agents: [], loading: true, error: null });
    },
  };
});
