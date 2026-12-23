import * as React from "react";

import type { AgentSlim } from "@/hooks/use-chat-agents";
import type { IndexAxis } from "@/lib/session-axis";
import {
  useSessionLocateStore,
  type LocateSessionRequest,
} from "@/stores/session-locate-store";
import {
  useSessionMetaStore,
  type SessionMeta,
} from "@/stores/session-meta-store";
import { useSessionReadStore } from "@/stores/session-read-store";
import { useSessionStatusStore } from "@/stores/session-status-store";
import { useToolWindowLayout } from "@/stores/tool-window-layout-store";

import type { app } from "../../../../wailsjs/go/models";

import {
  sessionMatchesSearch,
  sessionMatchesStatusFilter,
  type StatusFilter,
} from "./use-index-filter";
import type { IndexGroup } from "./use-index-groups";
import {
  EXPAND_SETTLE_MS,
  GIVE_UP_MS,
  HIGHLIGHT_MS,
  ancestorsOf,
  expandSidebarGroup,
  scrollElementIntoView,
} from "./use-project-reveal";

/** 给定当前轴与会话元数据，返回该会话所属的组键；元数据不足以确定时返回 null。 */
export function resolveSessionGroupKey(
  axis: IndexAxis,
  meta: SessionMeta,
): string | null {
  if (axis === "time") return "flat";
  if (axis === "agent") {
    return meta.agentId > 0 ? `agent:${meta.agentId}` : null;
  }
  if (axis === "machine") {
    return meta.execDeviceId !== undefined
      ? `machine:${meta.execDeviceId}`
      : null;
  }
  if (meta.projectId === undefined) return null;
  return meta.projectId > 0 ? `project:${meta.projectId}` : "free";
}

function expandGroupsForSession(
  axis: IndexAxis,
  meta: SessionMeta,
  tree: app.ProjectTreeNode[],
): void {
  if (axis === "time") return;
  if (axis === "agent") {
    if (meta.agentId > 0) expandSidebarGroup(`agent:${meta.agentId}`, false);
    return;
  }
  if (axis === "machine") {
    if (meta.execDeviceId !== undefined) {
      expandSidebarGroup(`machine:${meta.execDeviceId}`, true);
    }
    return;
  }
  const projectId = meta.projectId ?? 0;
  if (projectId <= 0) {
    expandSidebarGroup("free", true);
    return;
  }
  for (const ancestorID of ancestorsOf(tree, projectId) ?? []) {
    expandSidebarGroup(`project:${ancestorID}`, true);
  }
  expandSidebarGroup(`project:${projectId}`, true);
  // 父项目同时有子项目时，自己的会话下沉进 `<key>:sessions` 子分组，也需按需展开。
  expandSidebarGroup(`project:${projectId}:sessions`, true);
}

type UseSessionLocateOptions = {
  axis: IndexAxis;
  tree: app.ProjectTreeNode[];
  groupByKey: ReadonlyMap<string, IndexGroup>;
  metas: ReadonlyMap<number, SessionMeta>;
  agentByID: ReadonlyMap<number, AgentSlim>;
  projectByID: ReadonlyMap<number, app.ProjectItem>;
  selectedSessionID: number;
  needle: string;
  keyword: string;
  searching: boolean;
  statusFilter: StatusFilter;
  setQuery: React.Dispatch<React.SetStateAction<string>>;
  setStatusFilter: React.Dispatch<React.SetStateAction<StatusFilter>>;
  listRef: React.RefObject<HTMLDivElement | null>;
};

type SettledLocate = {
  id: number;
  sessionId: number;
};

/**
 * 消费 session-locate-store 的定位请求：
 *   - 显式定位（clearFilters=true）展开收起的左侧栏、清掉会挡住它的搜索词/状态筛选；
 *   - 被动定位（clearFilters=false）不强开收起的左侧栏、不改筛选，被挡住则安静放弃；
 *   - 展开所属分组及全部上级分组（不动轴）、等展开动画落稳后滚入视图（不抢焦点）并短亮。
 */
export function useSessionLocate({
  axis,
  tree,
  groupByKey,
  metas,
  agentByID,
  projectByID,
  selectedSessionID,
  needle,
  keyword,
  searching,
  statusFilter,
  setQuery,
  setStatusFilter,
  listRef,
}: UseSessionLocateOptions): number {
  const pending = useSessionLocateStore((s) => s.request);
  const [active, setActive] = React.useState<LocateSessionRequest | null>(null);
  const [settled, setSettled] = React.useState<SettledLocate | null>(null);
  const [revealedSessionID, setRevealedSessionID] = React.useState(0);

  // 1. 接入并消费 store 中的新请求。
  React.useEffect(() => {
    if (!pending) return;
    useSessionLocateStore.getState().consume(pending.id);
    const layout = useToolWindowLayout.getState();
    if (pending.clearFilters) {
      if (layout.sessionListCollapsed) layout.toggleSessionList();
    } else if (layout.sessionListCollapsed) {
      setActive(null);
      setSettled(null);
      setRevealedSessionID(0);
      return;
    }
    setActive(pending);
    setSettled(null);
    setRevealedSessionID(0);
  }, [pending]);

  // 2. 等待期间如果缺元数据（或机器轴缺 execDeviceId），主动补拉一次。
  React.useEffect(() => {
    if (!active) return;
    void useSessionMetaStore.getState().loadMissing([active.sessionId], {
      requireExecDevice: axis === "machine",
    });
  }, [active, axis]);

  // 3. 超过 5 秒仍未等齐元数据或目标分组时放弃，不留延迟突然触发的高亮。
  const activeID = active?.id ?? 0;
  React.useEffect(() => {
    if (activeID <= 0) return;
    const giveUp = setTimeout(() => {
      setActive((cur) => (cur?.id === activeID ? null : cur));
    }, GIVE_UP_MS);
    return () => clearTimeout(giveUp);
  }, [activeID]);

  // 4. 目标就绪后评估筛选：显式定位只清挡路项，被动定位被挡即放弃；放行后展开分组并进入高亮阶段。
  React.useEffect(() => {
    if (!active) return;
    const meta = metas.get(active.sessionId);
    if (!meta) return;
    const groupKey = resolveSessionGroupKey(axis, meta);
    if (!groupKey) return;
    const group = groupByKey.get(groupKey);
    if (!group) return;

    const agentName = agentByID.get(meta.agentId)?.name ?? meta.agentName ?? "";
    const projectName =
      meta.projectId && meta.projectId > 0
        ? (projectByID.get(meta.projectId)?.name ?? "")
        : "";
    // 只有去抖后的 keyword 已追上当前 needle 时，group.sessionIDs 才代表当前搜索词的后端命中；
    // 输入刚变化、去抖尚未落定时组里仍是上一轮结果，不能据此放行。
    const searchMatchedByPage =
      keyword === needle && group.sessionIDs.includes(active.sessionId);
    const searchBlocked =
      searching &&
      !searchMatchedByPage &&
      !sessionMatchesSearch(
        active.sessionId,
        meta,
        agentName,
        projectName,
        needle,
      );
    const status = useSessionStatusStore
      .getState()
      .statuses.get(active.sessionId);
    const readOverride = useSessionReadStore
      .getState()
      .overrides.get(active.sessionId);
    const statusBlocked =
      statusFilter !== null &&
      !sessionMatchesStatusFilter(meta, status, readOverride, statusFilter);

    if (searchBlocked || statusBlocked) {
      if (!active.clearFilters) {
        setActive(null);
        return;
      }
      if (searchBlocked) setQuery("");
      if (statusBlocked) setStatusFilter(null);
      return;
    }

    // 既不在已加载页里、也不是当前对话（因此没有首屏外补行）时继续等待页面加载，直到 5s 放弃。
    const hasRow =
      group.sessionIDs.includes(active.sessionId) ||
      active.sessionId === selectedSessionID;
    if (!hasRow) return;

    expandGroupsForSession(axis, meta, tree);
    setSettled({ id: active.id, sessionId: active.sessionId });
    setActive(null);
  }, [
    active,
    axis,
    tree,
    groupByKey,
    metas,
    agentByID,
    projectByID,
    selectedSessionID,
    needle,
    keyword,
    searching,
    statusFilter,
    setQuery,
    setStatusFilter,
  ]);

  // 5. 高亮 + 展开过渡后滚入可见范围，1.8s 后自然退去（不受无关渲染打断）。
  React.useEffect(() => {
    if (!settled) return;
    setRevealedSessionID(settled.sessionId);
    const scroll = setTimeout(() => {
      scrollElementIntoView(
        `[data-session-id="${settled.sessionId}"]`,
        listRef.current,
      );
    }, EXPAND_SETTLE_MS);
    const done = setTimeout(() => {
      setRevealedSessionID(0);
      setSettled((cur) => (cur?.id === settled.id ? null : cur));
    }, HIGHLIGHT_MS);
    return () => {
      clearTimeout(scroll);
      clearTimeout(done);
    };
  }, [settled, listRef]);

  return revealedSessionID;
}
