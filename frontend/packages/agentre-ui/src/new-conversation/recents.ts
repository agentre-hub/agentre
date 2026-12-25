export type RecentCombo = { agentId: string; projectId: string };

const STORAGE_KEY = "agentre.newConversation.recents";
const MAX_RECENTS = 12;

function isCombo(value: unknown): value is RecentCombo {
  if (!value || typeof value !== "object") return false;
  const record = value as Record<string, unknown>;
  return (
    typeof record.agentId === "string" &&
    record.agentId !== "" &&
    typeof record.projectId === "string"
  );
}

function normalize(list: unknown): RecentCombo[] {
  if (!Array.isArray(list)) return [];
  const out: RecentCombo[] = [];
  const seen = new Set<string>();
  for (const item of list) {
    if (!isCombo(item)) continue;
    const combo = { agentId: item.agentId, projectId: item.projectId };
    const key = `${combo.agentId}\u0000${combo.projectId}`;
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(combo);
    if (out.length >= MAX_RECENTS) break;
  }
  return out;
}

export function loadRecentCombos(): RecentCombo[] {
  try {
    if (typeof localStorage === "undefined") return [];
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) return [];
    return normalize(JSON.parse(raw));
  } catch {
    return [];
  }
}

export function recordRecentCombo(combo: RecentCombo): void {
  if (!isCombo(combo)) return;
  const next = normalize([combo, ...loadRecentCombos()]);
  try {
    if (typeof localStorage === "undefined") return;
    localStorage.setItem(STORAGE_KEY, JSON.stringify(next));
  } catch {
    // 本地存储不可用（隐私模式 / 配额）时不阻塞发消息
  }
}
