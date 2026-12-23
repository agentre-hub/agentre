// frontend/src/stores/session-meta-store.ts
//
// session-meta-store 缓存「显示一个 session tab 所需的静态字段」: 标题 / agentId /
// agentName / agentColor / projectId / 活动与已读时间。三条路往里写:
//   - useChatSession 拉到 ChatSessionDetail (LoadChatSession) 后 setMeta —— 只有被激活、
//     mount 了 ChatPanel 的标签才走这条;
//   - 会话列表 (chat-agents-store / session-index-store) 把已加载那几页 bulkUpsert 进来;
//   - loadMissing 给剩下的 (典型是重启后恢复、从没激活过、又不在已加载页里的标签)
//     按 id 批量取索引行 (ListChatSessionsByIDs, 不带消息) 补上。
//
// 不持久化: 重启后由上面三条路重新填。

import { create } from "zustand";
import type { TranscriptTurnOrigin } from "@agentre-hub/agentre-ui";

import { ListChatSessionsByIDs } from "../../wailsjs/go/app/App";
import type { SessionMetaSnapshot } from "./types";

// SessionMeta 是 session-meta-store 持有的静态字段快照。
// 类型定义已统一到 @/stores/types（SessionMetaSnapshot），此处做别名 re-export。
export type SessionMeta = SessionMetaSnapshot;

type State = {
  metas: Map<number, SessionMeta>;
};

type Actions = {
  // setMeta 是 replace 语义: 调用方传完整 SessionMeta, 整条覆盖。
  // useChatSession 拉到 ChatSessionDetail 后用这个, 因为 detail 含完整字段(包括 projectId)。
  setMeta: (sessionId: number, meta: SessionMeta) => void;
  // bulkUpsert 是 merge 语义: 每条 patch 与已有 meta 合并, 未提供的字段保留。
  // chat-agents-store 从 ListChatAgents 批量灌的时候用 —— 它只有 ChatSessionLite 的子集,
  // 不能整条 replace, 否则会把 useChatSession 写好的 projectId 等字段擦掉。
  bulkUpsert: (entries: Iterable<[number, Partial<SessionMeta>]>) => void;
  // loadMissing 把缓存里还没有的那些 id 一次批量取回来。每个 id 一辈子只取一次:
  // 会话已不存在或读取失败时安静作罢, 标签保持占位, 不反复去取。
  // requireExecDevice=true 时，已有 meta 但缺少 execDeviceId（例如由 LoadChatSession
  // 写入的详情快照）也会补拉一次，并只合并 execDeviceId 而不覆盖更新的标题等字段。
  loadMissing: (
    sessionIds: Iterable<number>,
    options?: { requireExecDevice?: boolean },
  ) => Promise<void>;
  // reset 仅用于测试隔离, 生产代码不该调。
  __reset: () => void;
};

function isSameOrigin(
  a?: TranscriptTurnOrigin,
  b?: TranscriptTurnOrigin,
): boolean {
  if (!a && !b) return true;
  if (!a || !b) return false;
  return (
    a.kind === b.kind &&
    a.name === b.name &&
    (a.person ?? "") === (b.person ?? "")
  );
}

function isSameMeta(a: SessionMeta, b: SessionMeta): boolean {
  return (
    a.agentId === b.agentId &&
    a.agentName === b.agentName &&
    a.agentColor === b.agentColor &&
    (a.projectId ?? -1) === (b.projectId ?? -1) &&
    (a.execDeviceId ?? -1) === (b.execDeviceId ?? -1) &&
    a.title === b.title &&
    (a.lastMessageAt ?? 0) === (b.lastMessageAt ?? 0) &&
    (a.lastReadAt ?? 0) === (b.lastReadAt ?? 0) &&
    (a.conversationId ?? "") === (b.conversationId ?? "") &&
    isSameOrigin(a.origin, b.origin) &&
    (a.forked ?? false) === (b.forked ?? false) &&
    (a.permissionModeAtLaunch ?? "") === (b.permissionModeAtLaunch ?? "")
  );
}

/** 会话索引行（ListChatIndexSessions / ListChatSessionsByIDs 同一种行）里 meta 关心的字段。 */
export type IndexRowMeta = {
  agentId?: number;
  projectId?: number;
  execDeviceId?: number;
  title?: string;
  lastMessageAt?: number;
  lastReadAt?: number;
  origin?: TranscriptTurnOrigin;
  forked?: boolean;
};

/**
 * 一条索引行 → bulkUpsert 用的 meta 补丁，两处取索引行的入口共用这一份投影。
 * agentId / projectId / execDeviceId 是索引的分组维度：projectId=0（随手对话）与
 * execDeviceId=0（本机）都是有意义的取值，载荷没提到时不写这个键。
 */
export function metaPatchFromIndexRow(s: IndexRowMeta): Partial<SessionMeta> {
  return {
    ...(s.agentId === undefined ? {} : { agentId: s.agentId }),
    ...(s.projectId === undefined ? {} : { projectId: s.projectId }),
    ...(s.execDeviceId === undefined ? {} : { execDeviceId: s.execDeviceId }),
    ...(s.origin === undefined ? {} : { origin: s.origin }),
    ...(s.forked === undefined ? {} : { forked: s.forked }),
    title: s.title || "",
    lastMessageAt: s.lastMessageAt ?? 0,
    lastReadAt: s.lastReadAt ?? 0,
  };
}

// loadMissing 已经发出去过的 id。挂在模块上而不是 state 里: 它不驱动渲染, 只给几个
// 同时调 loadMissing 的投影 (标签条 / 溢出菜单 / 快捷键作用域) 去重。
const requested = new Set<number>();

export const useSessionMetaStore = create<State & Actions>((set, get) => ({
  metas: new Map(),
  setMeta: (sessionId, meta) =>
    set((state) => {
      const prev = state.metas.get(sessionId);
      if (prev && isSameMeta(prev, meta)) {
        return state;
      }
      const metas = new Map(state.metas);
      metas.set(sessionId, meta);
      return { metas };
    }),
  bulkUpsert: (entries) =>
    set((state) => {
      let changed = false;
      const metas = new Map(state.metas);
      for (const [sid, patch] of entries) {
        const prev = metas.get(sid);
        // merge: 已有 meta 在底, patch 字段覆盖在上。
        // 首次 upsert 时 prev=undefined, patch 必须自带必填字段(agentId/agentName/agentColor/title)。
        const merged = (prev ? { ...prev, ...patch } : patch) as SessionMeta;
        if (prev && isSameMeta(prev, merged)) continue;
        metas.set(sid, merged);
        changed = true;
      }
      return changed ? { metas } : state;
    }),
  loadMissing: async (sessionIds, options) => {
    const requireExecDevice = options?.requireExecDevice === true;
    const metas = get().metas;
    const ids: number[] = [];
    for (const sid of sessionIds) {
      if (sid <= 0 || requested.has(sid)) continue;
      const existing = metas.get(sid);
      if (
        existing &&
        (!requireExecDevice || existing.execDeviceId !== undefined)
      ) {
        continue;
      }
      requested.add(sid);
      ids.push(sid);
    }
    if (ids.length === 0) return;
    let sessions;
    try {
      ({ sessions } = await ListChatSessionsByIDs({ ids }));
    } catch {
      return;
    }
    // 取的途中面板可能已经 setMeta 了较新的详情: 只填仍然空着的, 不拿索引行盖它;
    // 若已有详情但缺 execDeviceId（LoadChatSession 不带该列），仅补上 execDeviceId。
    const current = get().metas;
    const entries: [number, Partial<SessionMeta>][] = [];
    for (const s of sessions ?? []) {
      const cur = current.get(s.id);
      if (!cur) {
        entries.push([s.id, metaPatchFromIndexRow(s)]);
      } else if (
        cur.execDeviceId === undefined &&
        s.execDeviceId !== undefined
      ) {
        entries.push([s.id, { execDeviceId: s.execDeviceId }]);
      }
    }
    if (entries.length > 0) {
      get().bulkUpsert(entries);
    }
  },
  __reset: () => {
    requested.clear();
    set({ metas: new Map() });
  },
}));
