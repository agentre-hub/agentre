import { attentionReasonFor } from "@/stores/attention-store";
import type { AgentStatus } from "@/stores/types";

type StatusBarSession = {
  id?: number;
  title?: string;
  lastMessageAt?: number;
  lastReadAt?: number;
  needsAttention?: boolean;
  status?: string;
  bgRunning?: boolean;
  projectId?: number;
  /** 执行设备的配对行号；0 = 本机。 */
  execDeviceId?: number;
};

export type StatusBarAgent = {
  name?: string;
  avatarColor?: string;
  avatarIcon?: string;
  avatarDataUrl?: string;
  sessions?: StatusBarSession[];
  /** attention 池：不在常规 5 条里的 running / waiting / error 会话只出现在这里。 */
  attentionSessions?: StatusBarSession[];
};

export type StatusBarSessionStatus = {
  agentStatus: AgentStatus;
  needsAttention: boolean;
  bgRunning?: boolean;
};

export type StatusBarSessionMeta = {
  lastMessageAt?: number;
  lastReadAt?: number;
};

/** 状态栏「待处理」里的一行：哪个会话、属于哪个 agent（头像用）。 */
export type AttentionItem = {
  id: number;
  title: string;
  agentName: string;
  avatarColor?: string;
  avatarIcon?: string;
  avatarDataUrl?: string;
};

export type AppStatusBarState = {
  agentCount: number;
  runningCount: number;
  approvalIds: number[];
  unreadIds: number[];
  approvals: AttentionItem[];
  unread: AttentionItem[];
  indicatorStatus: AgentStatus;
};

function normalizeAgentStatus(status: string | undefined): AgentStatus {
  switch (status) {
    case "running":
    case "waiting":
    case "error":
    case "idle":
      return status;
    default:
      return "idle";
  }
}

export type PendingTier = "approval" | "error" | "unread";

export type SessionAttentionInput = {
  agentStatus?: string;
  needsAttention?: boolean;
  bgRunning?: boolean;
  lastMessageAt?: number;
  lastReadAt?: number;
};

export type SessionClassification = {
  isRunning: boolean;
  pendingTier: PendingTier | null;
};

export type ClassifiedSession = {
  id: number;
  session: StatusBarSession;
  owner: StatusBarAgent;
  lastMessageAt: number;
  isRunning: boolean;
  pendingTier: PendingTier | null;
};

/**
 * 单个会话的运行态与待处理分档判定（状态栏、⇧⌘A、⌘P「需要处理」共用）。
 *
 * 与 attentionReasonFor / computeAttention 保持同一口径：
 * - 等审批（needsAttention 或 waiting）最高，归 "approval"；
 * - 主对话或后台子代理运行中不算待处理，返回 null；
 * - 未读的 error 归 "error"（已读 error 不算待处理）；
 * - 未读的 idle 归 "unread"。
 */
export function classifySessionAttention(
  input: SessionAttentionInput,
): SessionClassification {
  const agentStatus = normalizeAgentStatus(input.agentStatus);
  const needsAttention = input.needsAttention ?? false;
  const lastMessageAt = input.lastMessageAt ?? 0;
  const lastReadAt = input.lastReadAt ?? 0;
  const isWaitingForUser = needsAttention || agentStatus === "waiting";
  const reason = attentionReasonFor(
    { lastMessageAt, lastReadAt },
    {
      agentStatus,
      needsAttention,
      bgRunning: input.bgRunning,
    },
    undefined,
  );
  // 主对话已结束、子代理还在跑的会话也在运行，与 Tab、侧栏同一个判定。
  const isRunning =
    agentStatus === "running" || (!isWaitingForUser && reason === "bg_running");

  if (isWaitingForUser) {
    return { isRunning, pendingTier: "approval" };
  }
  if (isRunning) {
    return { isRunning, pendingTier: null };
  }
  if (reason === "error") {
    return { isRunning: false, pendingTier: "error" };
  }
  if (reason === "unread") {
    return { isRunning: false, pendingTier: "unread" };
  }
  return { isRunning: false, pendingTier: null };
}

export function deriveSessionClassifications(
  agents: readonly StatusBarAgent[],
  statuses: ReadonlyMap<number, StatusBarSessionStatus>,
  metas: ReadonlyMap<number, StatusBarSessionMeta>,
  readOverrides: ReadonlyMap<number, number>,
): ClassifiedSession[] {
  const sessionsById = new Map<number, StatusBarSession>();
  const ownerById = new Map<number, StatusBarAgent>();

  for (const agent of agents) {
    // 常规列表只有每个 agent 最近 5 条：更早的等审批 / 出错会话只在 attention 池里，
    // 两个池都过一遍（按 id 落进同一个 Map，重叠的那条自然只算一次）。
    for (const session of [
      ...(agent.sessions ?? []),
      ...(agent.attentionSessions ?? []),
    ]) {
      const sessionId = session.id ?? 0;
      if (sessionId > 0) {
        sessionsById.set(sessionId, session);
        ownerById.set(sessionId, agent);
      }
    }
  }

  const out: ClassifiedSession[] = [];
  for (const [sessionId, session] of sessionsById) {
    const liveStatus = statuses.get(sessionId);
    const meta = metas.get(sessionId);
    const agentStatus =
      liveStatus?.agentStatus ?? normalizeAgentStatus(session.status);
    const needsAttention =
      liveStatus?.needsAttention ?? session.needsAttention ?? false;
    const lastMessageAt = meta?.lastMessageAt ?? session.lastMessageAt ?? 0;
    const lastReadAt = Math.max(
      meta?.lastReadAt ?? session.lastReadAt ?? 0,
      readOverrides.get(sessionId) ?? 0,
    );
    const { isRunning, pendingTier } = classifySessionAttention({
      agentStatus,
      needsAttention,
      bgRunning: liveStatus?.bgRunning ?? session.bgRunning,
      lastMessageAt,
      lastReadAt,
    });

    out.push({
      id: sessionId,
      session,
      owner: ownerById.get(sessionId)!,
      lastMessageAt,
      isRunning,
      pendingTier,
    });
  }
  return out;
}

export function deriveAppStatusBarState(
  agents: readonly StatusBarAgent[],
  statuses: ReadonlyMap<number, StatusBarSessionStatus>,
  metas: ReadonlyMap<number, StatusBarSessionMeta>,
  readOverrides: ReadonlyMap<number, number>,
): AppStatusBarState {
  const classified = deriveSessionClassifications(
    agents,
    statuses,
    metas,
    readOverrides,
  );

  let runningCount = 0;
  const approvalIds: number[] = [];
  const unreadIds: number[] = [];
  const approvals: AttentionItem[] = [];
  const unread: AttentionItem[] = [];
  const toItem = (entry: ClassifiedSession): AttentionItem => ({
    id: entry.id,
    title: entry.session.title ?? "",
    agentName: entry.owner.name ?? "",
    avatarColor: entry.owner.avatarColor,
    avatarIcon: entry.owner.avatarIcon,
    avatarDataUrl: entry.owner.avatarDataUrl,
  });

  for (const entry of classified) {
    if (entry.isRunning) {
      runningCount += 1;
    }

    if (entry.pendingTier === "approval") {
      approvalIds.push(entry.id);
      approvals.push(toItem(entry));
      continue;
    }

    // 状态栏没有独立的 error 档位，未读 error 沿用现有口径折进未读。
    if (entry.pendingTier === "error" || entry.pendingTier === "unread") {
      unreadIds.push(entry.id);
      unread.push(toItem(entry));
    }
  }

  return {
    agentCount: agents.length,
    runningCount,
    approvalIds,
    unreadIds,
    approvals,
    unread,
    // 只有待审批才染琥珀：未读不是「有人在等你」，保持 running / idle。
    indicatorStatus:
      approvalIds.length > 0
        ? "waiting"
        : runningCount > 0
          ? "running"
          : "idle",
  };
}

/** 不在对话页时，图标栏「对话」按钮才需要提示待审批；在对话页里 tab 条已经在说了。 */
export function railApprovalCount(
  approvalCount: number,
  onChatPage: boolean,
): number {
  return onChatPage ? 0 : approvalCount;
}
