import {
  classifySessionAttention,
  deriveSessionClassifications,
  type PendingTier,
  type SessionAttentionInput,
  type StatusBarAgent,
  type StatusBarSessionMeta,
  type StatusBarSessionStatus,
} from "./app-status-bar";

export type { PendingTier, SessionAttentionInput };

/** ⇧⌘A 与 ⌘P「需要处理」分组共用的档位顺序：等审批 > 出错 > 未读。 */
export const PENDING_TIER_RANK: Readonly<Record<PendingTier, number>> = {
  approval: 0,
  error: 1,
  unread: 2,
};

export type PendingSessionEntry = {
  id: number;
  tier: PendingTier;
  lastMessageAt: number;
};

/** 判定单条会话属于哪一档待处理；运行中与后台任务返回 null。 */
export function classifyPendingSession(
  input: SessionAttentionInput,
): PendingTier | null {
  return classifySessionAttention(input).pendingTier;
}

/** 待处理排序：等审批 > 出错 > 未读；同档按最近活动倒序，同时间按 id 降序。 */
export function comparePendingSessions(
  a: PendingSessionEntry,
  b: PendingSessionEntry,
): number {
  const tierDiff = PENDING_TIER_RANK[a.tier] - PENDING_TIER_RANK[b.tier];
  if (tierDiff !== 0) return tierDiff;
  const timeDiff = b.lastMessageAt - a.lastMessageAt;
  if (timeDiff !== 0) return timeDiff;
  return b.id - a.id;
}

/** 从与状态栏同一批会话池导出按优先级排好序的待处理对话列表。 */
export function derivePendingSessions(
  agents: readonly StatusBarAgent[],
  statuses: ReadonlyMap<number, StatusBarSessionStatus>,
  metas: ReadonlyMap<number, StatusBarSessionMeta>,
  readOverrides: ReadonlyMap<number, number>,
): PendingSessionEntry[] {
  const entries: PendingSessionEntry[] = [];
  for (const item of deriveSessionClassifications(
    agents,
    statuses,
    metas,
    readOverrides,
  )) {
    if (item.pendingTier === null) continue;
    entries.push({
      id: item.id,
      tier: item.pendingTier,
      lastMessageAt: item.lastMessageAt,
    });
  }
  entries.sort(comparePendingSessions);
  return entries;
}

/**
 * 与 nextPending 相同，但记得上次跳到哪：上次跳到的对话打开后变为已读、退出列表时，
 * 从它原来的排序位置继续往后，走完才回到第一个；否则每看一条都要重新绕过所有等审批的。
 */
export function nextPendingAfterJump(
  ordered: readonly PendingSessionEntry[],
  currentId: number | null | undefined,
  lastJump: PendingSessionEntry | null,
): number | null {
  const ids = ordered.map((entry) => entry.id);
  if (lastJump && lastJump.id === currentId && !ids.includes(currentId)) {
    const after = ordered.find(
      (entry) => comparePendingSessions(lastJump, entry) < 0,
    );
    if (after) return after.id;
  }
  return nextPending(ids, currentId);
}

/**
 * 选出下一个待处理的会话 id：
 * - 当前会话在列表里时取它的下一个（末尾折回第一个）；
 * - 不在列表里（或无当前会话）时取第一个；
 * - 没有「其它」待处理会话时返回 null。
 */
export function nextPending(
  orderedIds: readonly number[],
  currentId: number | null | undefined,
): number | null {
  if (orderedIds.length === 0) return null;
  if (currentId == null) return orderedIds[0];
  const idx = orderedIds.indexOf(currentId);
  if (idx === -1) return orderedIds[0];
  for (let offset = 1; offset < orderedIds.length; offset += 1) {
    const candidate = orderedIds[(idx + offset) % orderedIds.length];
    if (candidate !== currentId) return candidate;
  }
  return null;
}
