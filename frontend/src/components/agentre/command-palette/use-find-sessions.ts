// ⌘P 查找模式的会话数据源：合并本地缓存与 ListChatIndexSessions 组合筛选，
// 负责 150ms 去抖、丢弃过期响应、保留本地命中、错误重试以及默认态分组排序。

import * as React from "react";
import type { ScopeRow } from "@agentre-hub/agentre-ui";

import type { AgentSlim } from "@/hooks/use-chat-agents";
import type { ProjectFlat } from "@/hooks/use-project-list";
import i18n from "@/i18n";
import { attentionReasonFor } from "@/stores/attention-store";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionReadStore } from "@/stores/session-read-store";
import { useSessionStatusStore } from "@/stores/session-status-store";

import { ListChatIndexSessions } from "../../../../wailsjs/go/app/App";
import type { chat_svc } from "../../../../wailsjs/go/models";
import type { AgentColor, AgentStatus } from "../types";
import {
  collectProjectScopeIds,
  isPendingReason,
  pendingReasonRank,
  scoreFindSession,
} from "./find-match";
import type { FindFilterTag, FindSessionItem } from "./find-types";

const REMOTE_SEARCH_DEBOUNCE_MS = 150;
const FIND_SESSION_LIMIT = 50;

type RemoteState = {
  status: "idle" | "pending" | "success" | "error";
  requestKey: string;
  sessions: chat_svc.ChatSessionLite[];
};

export type UseFindSessionsInput = {
  enabled: boolean;
  query: string;
  tags: readonly FindFilterTag[];
  projects: readonly ProjectFlat[];
  scopeRows: readonly ScopeRow[];
  agents: readonly AgentSlim[];
  agentsLoading: boolean;
};

export type UseFindSessionsResult = {
  needsAttention: FindSessionItem[];
  recent: FindSessionItem[];
  sessions: FindSessionItem[];
  initialLoading: boolean;
  remotePending: boolean;
  remoteError: boolean;
  retry: () => void;
};

function collectLocalSessionLites(
  agents: readonly AgentSlim[],
): Array<{ session: chat_svc.ChatSessionLite; agent: AgentSlim }> {
  const out: Array<{ session: chat_svc.ChatSessionLite; agent: AgentSlim }> =
    [];
  const seen = new Set<number>();
  for (const agent of agents) {
    const list = [
      ...(agent.sessions ?? []),
      ...(agent.attentionSessions ?? []),
    ];
    for (const s of list) {
      if (seen.has(s.id)) continue;
      seen.add(s.id);
      out.push({ session: s, agent });
    }
  }
  return out;
}

export function useFindSessions({
  enabled,
  query,
  tags,
  projects,
  scopeRows,
  agents,
  agentsLoading,
}: UseFindSessionsInput): UseFindSessionsResult {
  const metas = useSessionMetaStore((s) => s.metas);
  const statuses = useSessionStatusStore((s) => s.statuses);
  const overrides = useSessionReadStore((s) => s.overrides);
  const activeSessionId = useChatTabsStore((s) => {
    const active = s.tabs.find((tab) => tab.id === s.activeTabId);
    return active?.meta.kind === "session" ? active.meta.sessionId : null;
  });

  const agentMap = React.useMemo(() => {
    const map = new Map<number, AgentSlim>();
    for (const agent of agents) map.set(agent.id, agent);
    return map;
  }, [agents]);

  const projectMap = React.useMemo(() => {
    const map = new Map<number, ProjectFlat>();
    for (const project of projects) map.set(project.id, project);
    return map;
  }, [projects]);

  const trimmedQuery = query.trim();
  const projectTag = tags.find(
    (t): t is Extract<FindFilterTag, { kind: "project" }> =>
      t.kind === "project",
  );
  const agentTag = tags.find(
    (t): t is Extract<FindFilterTag, { kind: "agent" }> => t.kind === "agent",
  );

  const projectIds = React.useMemo(
    () =>
      projectTag ? collectProjectScopeIds(scopeRows, projectTag.projectId) : [],
    [projectTag, scopeRows],
  );
  const projectIdSet = React.useMemo(
    () => (projectIds.length > 0 ? new Set(projectIds) : null),
    [projectIds],
  );

  const hasTags = tags.length > 0;
  // 空输入也要查：本地每个 Agent 只有最近几条，「最近」得从全部对话里取。
  const isDefaultList = !hasTags && !trimmedQuery;
  const needsRemote = enabled;
  const requestKey = needsRemote
    ? JSON.stringify({
        p: projectIds,
        a: agentTag?.agentId ?? 0,
        q: trimmedQuery,
      })
    : "";

  const [remoteState, setRemoteState] = React.useState<RemoteState>({
    status: "idle",
    requestKey: "",
    sessions: [],
  });
  const [retryNonce, setRetryNonce] = React.useState(0);
  const reqIdRef = React.useRef(0);
  const immediateRetryRef = React.useRef(false);

  const retry = React.useCallback(() => {
    immediateRetryRef.current = true;
    setRetryNonce((n) => n + 1);
  }, []);

  React.useEffect(() => {
    if (!needsRemote || typeof ListChatIndexSessions !== "function") {
      reqIdRef.current += 1;
      setRemoteState((prev) =>
        prev.status === "idle" && prev.requestKey === ""
          ? prev
          : { status: "idle", requestKey: "", sessions: [] },
      );
      return;
    }

    const reqId = ++reqIdRef.current;
    const immediate = immediateRetryRef.current;
    immediateRetryRef.current = false;

    setRemoteState({ status: "pending", requestKey, sessions: [] });

    const run = () => {
      const req: Partial<chat_svc.ListIndexSessionsRequest> =
        projectIds.length > 0 || agentTag
          ? {
              scope: "filtered",
              ...(projectIds.length > 0 ? { projectIds } : {}),
              ...(agentTag ? { agentId: agentTag.agentId } : {}),
              keyword: trimmedQuery,
              offset: 0,
              limit: FIND_SESSION_LIMIT,
            }
          : {
              scope: "recent",
              keyword: trimmedQuery,
              offset: 0,
              limit: FIND_SESSION_LIMIT,
            };

      Promise.resolve(
        ListChatIndexSessions(req as chat_svc.ListIndexSessionsRequest),
      )
        .then((res) => {
          if (reqId !== reqIdRef.current) return;
          setRemoteState({
            status: "success",
            requestKey,
            sessions: res?.sessions ?? [],
          });
        })
        .catch(() => {
          if (reqId !== reqIdRef.current) return;
          setRemoteState({
            status: "error",
            requestKey,
            sessions: [],
          });
        });
    };

    // 去抖只为连续打字；刚打开或清空输入时立刻查。
    if (immediate || isDefaultList) {
      run();
      return;
    }
    const timer = setTimeout(run, REMOTE_SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(timer);
    // requestKey 已编码 projectIds 的内容、agentTag.agentId 与 trimmedQuery（isDefaultList 由
    // 它们得出）：一次请求只按它（外加重试计数）发起。按 projectIds 的数组身份做依赖，项目列表
    // reload 落下同内容的新数组时会把屏上结果清空并重发一次。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [needsRemote, requestKey, retryNonce]);

  const canCallRemote = typeof ListChatIndexSessions === "function";
  const remotePending =
    needsRemote &&
    canCallRemote &&
    (remoteState.requestKey !== requestKey || remoteState.status === "pending");
  const remoteError =
    needsRemote &&
    canCallRemote &&
    remoteState.requestKey === requestKey &&
    remoteState.status === "error";

  const buildItem = React.useCallback(
    (
      s: chat_svc.ChatSessionLite,
      fallbackAgent?: AgentSlim,
      remoteMatchKey?: string,
    ): FindSessionItem => {
      const meta = metas.get(s.id);
      const liveStatus = statuses.get(s.id);
      const readOverride = overrides.get(s.id);
      const agentId = meta?.agentId ?? fallbackAgent?.id ?? s.agentId;
      const agent = agentMap.get(agentId) ?? fallbackAgent;
      const projectId = meta?.projectId ?? s.projectId ?? 0;
      const project = projectId > 0 ? projectMap.get(projectId) : undefined;
      const lastMessageAt = meta?.lastMessageAt ?? s.lastMessageAt ?? 0;
      const status = (liveStatus?.agentStatus ??
        s.status ??
        "idle") as AgentStatus;
      const needsAttention =
        liveStatus?.needsAttention ?? s.needsAttention ?? false;
      const bgRunning = liveStatus?.bgRunning ?? s.bgRunning ?? false;

      const attentionInputMeta = meta ?? {
        lastMessageAt,
        lastReadAt: s.lastReadAt ?? lastMessageAt,
      };
      const attentionReason = attentionReasonFor(
        attentionInputMeta,
        liveStatus ?? { agentStatus: status, needsAttention, bgRunning },
        readOverride,
      );

      return {
        key: `chat-session-${s.id}`,
        sessionId: s.id,
        projectId,
        projectName: project?.name ?? "",
        projectColor: project?.color || undefined,
        projectIcon: project?.icon || undefined,
        agentId,
        agentName: agent?.name ?? meta?.agentName ?? "",
        agentColor:
          ((agent?.avatarColor ?? meta?.agentColor) as AgentColor) || "agent-1",
        agentAvatarIcon: agent?.avatarIcon || undefined,
        agentAvatarDataUrl: agent?.avatarDataUrl || undefined,
        conversationId: meta?.conversationId || s.conversationId || undefined,
        providerSessionId: s.providerSessionId || undefined,
        title:
          meta?.title ||
          s.title ||
          i18n.t("commandPalette.chatSessions.untitled"),
        status,
        needsAttention,
        bgRunning,
        lastMessageAt,
        lastReadAt: meta?.lastReadAt ?? s.lastReadAt,
        attentionReason,
        remoteMatchKey,
      };
    },
    [agentMap, metas, overrides, projectMap, statuses],
  );

  const mergedItems = React.useMemo(() => {
    const byId = new Map<number, FindSessionItem>();
    for (const { session, agent } of collectLocalSessionLites(agents)) {
      byId.set(session.id, buildItem(session, agent));
    }

    if (
      needsRemote &&
      remoteState.status === "success" &&
      remoteState.requestKey === requestKey
    ) {
      for (const s of remoteState.sessions) {
        const existing = byId.get(s.id);
        if (existing) {
          byId.set(s.id, {
            ...existing,
            conversationId:
              existing.conversationId || s.conversationId || undefined,
            providerSessionId:
              existing.providerSessionId || s.providerSessionId || undefined,
            remoteMatchKey: requestKey,
          });
        } else {
          byId.set(s.id, buildItem(s, agentMap.get(s.agentId), requestKey));
        }
      }
    }

    return Array.from(byId.values());
  }, [
    agentMap,
    agents,
    buildItem,
    needsRemote,
    remoteState.requestKey,
    remoteState.sessions,
    remoteState.status,
    requestKey,
  ]);

  const { needsAttention, recent, sessions } = React.useMemo(() => {
    // 默认态（无输入、无标签）：排除当前激活标签对应的会话，分「需要处理」与「最近」两组。
    if (isDefaultList) {
      const visible = mergedItems.filter(
        (item) => activeSessionId == null || item.sessionId !== activeSessionId,
      );
      const pending: FindSessionItem[] = [];
      const rest: FindSessionItem[] = [];
      for (const item of visible) {
        if (isPendingReason(item.attentionReason)) {
          pending.push(item);
        } else {
          rest.push(item);
        }
      }
      pending.sort((a, b) => {
        const rankDiff =
          pendingReasonRank(a.attentionReason) -
          pendingReasonRank(b.attentionReason);
        if (rankDiff !== 0) return rankDiff;
        return b.lastMessageAt - a.lastMessageAt;
      });
      rest.sort((a, b) => b.lastMessageAt - a.lastMessageAt);

      const cappedPending = pending.slice(0, FIND_SESSION_LIMIT);
      const cappedRest = rest.slice(
        0,
        Math.max(0, FIND_SESSION_LIMIT - cappedPending.length),
      );
      return {
        needsAttention: cappedPending,
        recent: cappedRest,
        sessions: [] as FindSessionItem[],
      };
    }

    // 先按标签范围收窄，再按关键词打分或按最近活动倒序。
    const scoped = mergedItems.filter((item) => {
      if (projectIdSet && !projectIdSet.has(item.projectId)) return false;
      if (agentTag && item.agentId !== agentTag.agentId) return false;
      return true;
    });

    if (!trimmedQuery) {
      scoped.sort((a, b) => b.lastMessageAt - a.lastMessageAt);
      return {
        needsAttention: [] as FindSessionItem[],
        recent: [] as FindSessionItem[],
        sessions: scoped.slice(0, FIND_SESSION_LIMIT),
      };
    }

    const scored = scoped
      .map((item) => ({
        item,
        score: scoreFindSession(trimmedQuery, item, requestKey),
      }))
      .filter((entry) => entry.score > 0);

    scored.sort((a, b) => {
      if (b.score !== a.score) return b.score - a.score;
      return b.item.lastMessageAt - a.item.lastMessageAt;
    });

    return {
      needsAttention: [] as FindSessionItem[],
      recent: [] as FindSessionItem[],
      sessions: scored.slice(0, FIND_SESSION_LIMIT).map((entry) => entry.item),
    };
  }, [
    activeSessionId,
    agentTag,
    isDefaultList,
    mergedItems,
    projectIdSet,
    requestKey,
    trimmedQuery,
  ]);

  return {
    needsAttention,
    recent,
    sessions,
    initialLoading: isDefaultList && (agentsLoading || remotePending),
    remotePending,
    remoteError,
    retry,
  };
}
