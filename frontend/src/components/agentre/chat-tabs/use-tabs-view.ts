// frontend/src/components/agentre/chat-tabs/use-tabs-view.ts
import * as React from "react";
import { useTranslation } from "react-i18next";
import { tokenToCssColor } from "@agentre-hub/agentre-ui";

import { useProjectTree } from "@/hooks/use-project-tree";
import { reasonToPillText } from "@/lib/attention-display";
import { findProjectColorToken, projectChain } from "@/lib/project-chain";
import { clampSessionTitle } from "@/lib/session-title";
import {
  useSessionAttentionList,
  type AttentionReason,
} from "@/stores/attention-store";
import { useChatAgentsStore } from "@/stores/chat-agents-store";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionStatusStore } from "@/stores/session-status-store";

import { avatarFromMeta, type SessionAvatar } from "../session-avatar";
import { agentIdentityOf, type AgentIdentity } from "../use-agent-identity";
import type { TabStatus } from "./tab";

export type TabView = {
  id: string;
  title: string;
  /** 从别的对话分出来的。 */
  forked: boolean;
  kind: "session" | "new" | "terminal" | "peer";
  avatar: SessionAvatar;
  isPreview: boolean;
  isPinned: boolean;
  status: TabStatus;
  projectColor: string | null;
  worktree: boolean;
  pillText: string | null;
  /**
   * 这个 tab 为什么需要你（与侧栏同一个判定）；pillText 是它的文案。窄到放不下 pill
   * 时 Tab 据此在身份方块角上画记号，溢出菜单据此加深标题、计数。出错的会话即使已读
   * 也算 error —— 与 pill 同口径。
   */
  reason: AttentionReason | null;
  /** 还在跑的子代理 / 后台命令数，悬停卡写出来。 */
  bgAgents: number;
  bgCommands: number;
  sessionId: number;
  projectChain: string[] | null;
  worktreeBranch: string | null;
  lastMessageAt: number;
};

function sameStringArray(
  a: readonly string[] | null,
  b: readonly string[] | null,
): boolean {
  if (a === b) return true;
  if (!a || !b || a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

function reconcileTabViews(
  prevById: ReadonlyMap<string, TabView>,
  candidates: readonly TabView[],
): { out: TabView[]; nextById: Map<string, TabView>; changed: boolean } {
  const nextById = new Map<string, TabView>();
  let changed = candidates.length !== prevById.size;
  const out: TabView[] = [];
  for (const candidate of candidates) {
    const prev = prevById.get(candidate.id);
    if (prev && sameTabView(prev, candidate)) {
      nextById.set(candidate.id, prev);
      out.push(prev);
    } else {
      changed = true;
      nextById.set(candidate.id, candidate);
      out.push(candidate);
    }
  }
  return { out, nextById, changed };
}

function sameTabView(a: TabView, b: TabView): boolean {
  return (
    a.id === b.id &&
    a.title === b.title &&
    a.forked === b.forked &&
    a.kind === b.kind &&
    a.avatar.letter === b.avatar.letter &&
    a.avatar.color === b.avatar.color &&
    a.avatar.avatarDataUrl === b.avatar.avatarDataUrl &&
    a.avatar.avatarIcon === b.avatar.avatarIcon &&
    a.isPreview === b.isPreview &&
    a.isPinned === b.isPinned &&
    a.status === b.status &&
    a.projectColor === b.projectColor &&
    a.worktree === b.worktree &&
    a.pillText === b.pillText &&
    a.reason === b.reason &&
    a.bgAgents === b.bgAgents &&
    a.bgCommands === b.bgCommands &&
    a.sessionId === b.sessionId &&
    sameStringArray(a.projectChain, b.projectChain) &&
    a.worktreeBranch === b.worktreeBranch &&
    a.lastMessageAt === b.lastMessageAt
  );
}

export function useTabsView(): TabView[] {
  const { t } = useTranslation();
  const tabs = useChatTabsStore((s) => s.tabs);
  const statuses = useSessionStatusStore((s) => s.statuses);
  const metas = useSessionMetaStore((s) => s.metas);
  const agents = useChatAgentsStore((s) => s.agents);
  const { tree } = useProjectTree();

  // 会话 meta 只有 agentId / agentName / agentColor；图标与上传图片在 agents 列表里
  // （规格 2026-11-02 决策 17）。按 id 建一张表，避免每个 tab 各扫一遍。
  const agentByID = React.useMemo(() => {
    const m = new Map<number, AgentIdentity>();
    for (const a of agents) {
      const identity = agentIdentityOf(a);
      if (identity) m.set(a.id, identity);
    }
    return m;
  }, [agents]);

  const sessionTabIds = React.useMemo(
    () => tabs.map((t) => sessionIdOf(t.meta)).filter((sid) => sid > 0),
    [tabs],
  );
  // 恢复出来、还没激活过的标签没有面板替它拉详情，也未必落在会话列表已加载的那一页
  // 里：缺元数据的会话按 id 批量补一次，否则标题与头像一直停在占位。
  React.useEffect(() => {
    void useSessionMetaStore.getState().loadMissing(sessionTabIds);
  }, [sessionTabIds]);
  const attentionItems = useSessionAttentionList(sessionTabIds);
  const attentionBySid = React.useMemo(() => {
    const m = new Map<number, AttentionReason>();
    for (const x of attentionItems) m.set(x.sessionId, x.reason);
    return m;
  }, [attentionItems]);

  const candidates: TabView[] = tabs.map((tab): TabView => {
    const sid = sessionIdOf(tab.meta);
    const live = sid ? statuses.get(sid) : undefined;
    const reason = sid ? (attentionBySid.get(sid) ?? null) : null;
    const agentStatus = live?.agentStatus;
    const status: TabStatus =
      agentStatus === "running"
        ? "running"
        : agentStatus === "waiting"
          ? "waiting"
          : agentStatus === "error"
            ? "error"
            : "idle";
    const shownReason: AttentionReason | null =
      status === "error" ? "error" : reason;
    const pillText =
      status === "error"
        ? t("chatTabs.status.errorLabel")
        : reasonToPillText(reason);
    const meta = sid ? (metas.get(sid) ?? null) : null;
    const pid = meta?.projectId ?? 0;
    // Peer Tab 不落本地 session/meta store：标题与状态都从 tab 自带元数据取，
    // 项目色 / 来源 / 注意力一律不参与（R22：单端零变化）。
    if (tab.meta.kind === "peer") {
      return {
        id: tab.id,
        title: tab.title ?? t("chatTabs.peer.title"),
        forked: false,
        kind: "peer",
        avatar: {
          letter: "⌁",
          color: "var(--status-waiting)",
        },
        isPreview: tab.isPreview,
        isPinned: tab.isPinned,
        status: "idle",
        projectColor: null,
        worktree: false,
        pillText: null,
        reason: null,
        bgAgents: 0,
        bgCommands: 0,
        sessionId: 0,
        projectChain: null,
        worktreeBranch: null,
        lastMessageAt: 0,
      };
    }
    const projectColor =
      pid > 0 ? tokenToCssColor(findProjectColorToken(tree, pid)) : null;
    const chain = pid > 0 ? projectChain(tree, pid) : [];
    // Agent 在 store 里时以它的完整身份为准；不在时 avatarFromMeta 回落 meta。
    const agentId = tab.meta.kind === "new" ? tab.meta.agentId : meta?.agentId;
    const identity = agentId ? agentByID.get(agentId) : undefined;
    return {
      id: tab.id,
      title: clampSessionTitle(
        meta?.title ?? tab.title ?? t("chatTabs.fallbackSession"),
      ),
      forked: meta?.forked ?? false,
      kind: tab.meta.kind,
      avatar: avatarFromMeta(meta, identity),
      isPreview: tab.isPreview,
      isPinned: tab.isPinned,
      status,
      projectColor,
      worktree: false,
      pillText,
      reason: shownReason,
      bgAgents: live?.bgAgents ?? 0,
      bgCommands: live?.bgCommands ?? 0,
      sessionId: sid,
      projectChain: chain.length > 0 ? chain : null,
      worktreeBranch: null,
      lastMessageAt: meta?.lastMessageAt ?? 0,
    };
  });

  // 按 tabId 稳定每项引用：某个 tab 状态变化时，其余未变化的 TabView 保持原对象引用，
  // 让 TabBody 的 React.memo 生效，避免无关 tab 重绘。
  const [prevById, setPrevById] = React.useState<Map<string, TabView>>(
    () => new Map(candidates.map((c) => [c.id, c])),
  );
  const { out, nextById, changed } = reconcileTabViews(prevById, candidates);
  if (changed) {
    setPrevById(nextById);
  }
  return out;
}

function sessionIdOf(meta: { kind: string; sessionId?: number }): number {
  if (meta.kind !== "session") return 0;
  return meta.sessionId ?? 0;
}
