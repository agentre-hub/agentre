import * as React from "react";

import {
  useRelations,
  type RelationDispatchedByItem,
  type RelationDispatchedItem,
  type RelationLinkedTask,
  type RelationSharingItem,
  type RelationsPort,
  type RelationsState,
} from "@agentre-hub/agentre-ui";
import {
  IssueListBySession,
  ListSessionDispatches,
  ListSessionsSharingRoot,
} from "@/../wailsjs/go/app/App";
import { EventsOn } from "@/../wailsjs/runtime/runtime";
import { useSessionRootStore } from "@/stores/session-root-store";
import {
  useSessionStatus,
  useSessionStatusStore,
} from "@/stores/session-status-store";

/**
 * 关联工具窗的四组数据（spec「关联工具窗」）：本会话关联的看板任务、派发我的、我派发的、
 * 同一份代码上在跑的其它会话。
 *
 * 数据在对话页的工具窗骨架里取一次（窗口收起时图标条也要数量与提醒圆点），窗口只读它。
 */
export type SessionRelations = RelationsState;

type Params = {
  sessionId: number;
  /** 新建会话提示页等不显示工具窗的场合不取数。 */
  enabled?: boolean;
};

const NO_STIRRED: ReadonlySet<number> = new Set();

/**
 * 与 `chat_svc.RunStateEvent` 同名：本桌面端上某条会话开始 / 不再运行（轮次起止、后台
 * 活动集合空与非空翻转、停止翻回 idle、删除），载荷是会话 id。
 */
const RUN_STATE_EVENT = "chat:run-state";

/** 与 `sync_svc.AppliedEvent` 同名；仅涉及任务 / 会话关联 / 派发记录时才触发重读。 */
const SYNC_APPLIED_EVENT = "sync:applied";

const RELATIONS_SYNC_KINDS = new Set([
  "issue",
  "session_issue_link",
  "session_dispatch",
]);

export function isRelationsSyncRelevant(payload: unknown): boolean {
  if (payload === undefined) return true;
  if (!Array.isArray(payload) || payload.length === 0) return false;
  return payload.some(
    (k) => typeof k === "string" && RELATIONS_SYNC_KINDS.has(k),
  );
}

/** 正在跑（含等待用户、后台活动）的其它会话 id，升序拼成键：集合变了键才变。 */
function runningPeersKey(
  statuses: ReadonlyMap<number, { agentStatus: string; bgRunning: boolean }>,
  selfId: number,
): string {
  const ids: number[] = [];
  statuses.forEach((v, id) => {
    if (
      id !== selfId &&
      (v.agentStatus === "running" ||
        v.agentStatus === "waiting" ||
        v.bgRunning)
    ) {
      ids.push(id);
    }
  });
  return ids.sort((a, b) => a - b).join(",");
}

function createDesktopReadPort(sessionId: number): RelationsPort {
  let inflightDispatches: ReturnType<typeof ListSessionDispatches> | null =
    null;

  const fetchDispatches = (): ReturnType<typeof ListSessionDispatches> => {
    if (inflightDispatches) return inflightDispatches;
    const p = Promise.resolve()
      .then(() => ListSessionDispatches(sessionId))
      .finally(() => {
        if (inflightDispatches === p) inflightDispatches = null;
      });
    inflightDispatches = p;
    return p;
  };

  return {
    supportsFileOverlap: true,
    async listTasks(): Promise<RelationLinkedTask[]> {
      const rows = (await IssueListBySession(sessionId)) ?? [];
      return rows.map((issue) => ({
        id: String(issue.id),
        displayNumber: String(issue.id),
        title: issue.title,
        stage: issue.stage,
        otherSessionCount: issue.otherSessionCount,
      }));
    },
    async listDispatchedBy(): Promise<RelationDispatchedByItem[]> {
      const res = await fetchDispatches();
      return (res?.dispatchedBy ?? []).map((item) => ({
        dispatchId: String(item.dispatchId),
        sessionId: String(item.sessionId),
        title: item.title,
        agentName: item.agentName,
        method: item.method,
        createdAt: item.createdAt,
        savedToAccount: true,
      }));
    },
    async listDispatched(): Promise<RelationDispatchedItem[]> {
      const res = await fetchDispatches();
      return (res?.dispatched ?? []).map((item) => ({
        dispatchId: String(item.dispatchId),
        sessionId: item.sessionId ? String(item.sessionId) : undefined,
        title: item.task,
        agentName: item.agentName,
        method: item.method,
        status: item.status,
        durationMs: item.durationMs,
        isolated: item.isolated,
        lastReply: item.lastReply,
        createdAt: item.createdAt,
        savedToAccount: true,
      }));
    },
    async listSharing(): Promise<RelationSharingItem[]> {
      const rows = (await ListSessionsSharingRoot(sessionId)) ?? [];
      return rows.map((item) => ({
        sessionId: String(item.sessionId),
        title: item.title,
        agentName: item.agentName,
        status: item.status,
        rootName: item.rootName,
        overlapFirst: item.overlapFirst,
        overlapCount: item.overlapCount,
        savedToAccount: true,
      }));
    },
    // 导航与写操作由 RelationsToolWindow 的桌面端口提供。
    openTask() {},
    openSession() {},
    async searchTasks() {
      return [];
    },
    async linkTask() {},
    async createLinkedTask() {},
    async unlinkTask() {},
  };
}

export function useSessionRelations({
  sessionId,
  enabled = true,
}: Params): SessionRelations {
  const [refreshSignal, setRefreshSignal] = React.useState(0);
  const bump = React.useCallback(() => setRefreshSignal((n) => n + 1), []);

  // 经 RUN_STATE_EVENT 得知运行态变过的其它会话（按本会话记）：运行态 store 里不一定有
  // 它们（没挂对话面板），也要听它们的工作根推送，它们走进本会话的根时才重取得到。
  const [stirred, setStirred] = React.useState<{
    sessionId: number;
    ids: ReadonlySet<number>;
  }>({ sessionId, ids: new Set() });

  const doneTick = useSessionStatus(sessionId)?.doneTick ?? 0;
  const runningKey = useSessionStatusStore((s) =>
    runningPeersKey(s.statuses, sessionId),
  );

  // 本会话 AI 所在的工作根：它的变化来自会话根 store（useSessionRootSync 订阅了
  // chat:workroots:<本会话> 并写进去），在这里读 store 而不是再订阅一遍同名事件。
  const selfAiRoot = useSessionRootStore(
    (s) => s.bySession[sessionId]?.roots.find((r) => r.aiHere)?.path ?? "",
  );

  const active = enabled && sessionId > 0;
  const port = React.useMemo(
    () => createDesktopReadPort(sessionId),
    [sessionId],
  );

  const prevTriggersRef = React.useRef({
    sessionId,
    doneTick,
    runningKey,
    selfAiRoot,
  });
  React.useEffect(() => {
    const prev = prevTriggersRef.current;
    prevTriggersRef.current = { sessionId, doneTick, runningKey, selfAiRoot };
    if (!active || prev.sessionId !== sessionId) return;
    if (
      prev.doneTick !== doneTick ||
      prev.runningKey !== runningKey ||
      prev.selfAiRoot !== selfAiRoot
    ) {
      bump();
    }
  }, [active, sessionId, doneTick, runningKey, selfAiRoot, bump]);

  const relations = useRelations({
    port,
    scopeKey: active ? String(sessionId) : "",
    enabled: active,
    refreshSignal,
  });

  // 其它会话开始 / 不再运行：重取。
  React.useEffect(() => {
    if (!active) return;
    return EventsOn(RUN_STATE_EVENT, (payload: unknown) => {
      const id = Number(payload);
      if (!Number.isInteger(id) || id <= 0 || id === sessionId) return;
      setStirred((prev) => {
        const base =
          prev.sessionId === sessionId ? prev.ids : new Set<number>();
        if (prev.sessionId === sessionId && base.has(id)) return prev;
        return { sessionId, ids: new Set(base).add(id) };
      });
      bump();
    });
  }, [active, sessionId, bump]);

  // 控制台或其它设备同步落地了任务 / 会话关联 / 派发记录时重读关联；无关 sync:applied 不发请求。
  React.useEffect(() => {
    if (!active) return;
    return EventsOn(SYNC_APPLIED_EVENT, (payload: unknown) => {
      if (isRelationsSyncRelevant(payload)) bump();
    });
  }, [active, bump]);

  const stirredIds = stirred.sessionId === sessionId ? stirred.ids : NO_STIRRED;

  // 订阅其它会话的工作根推送：列表里的同伴、此刻正在跑的会话——任何一个换了所在的根，
  // 「谁和我在同一份代码上」都可能变。
  const watchKey = React.useMemo(() => {
    const ids = new Set<number>(stirredIds);
    for (const part of runningKey.split(",")) {
      if (part !== "") ids.add(Number(part));
    }
    for (const s of relations.sharing.items) {
      const id = Number(s.sessionId);
      if (Number.isInteger(id) && id > 0) ids.add(id);
    }
    return [...ids].sort((a, b) => a - b).join(",");
  }, [runningKey, relations.sharing.items, stirredIds]);

  React.useEffect(() => {
    if (!active) return;
    const offs = watchKey
      .split(",")
      .filter((part) => part !== "")
      .map((id) => EventsOn(`chat:workroots:${id}`, () => bump()));
    return () => {
      for (const off of offs) off();
    };
  }, [active, watchKey, bump]);

  return relations;
}
