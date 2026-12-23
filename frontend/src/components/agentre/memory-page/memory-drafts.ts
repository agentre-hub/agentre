// 记忆页没写完的内容：每个归属存「改到一半的条目」和「添加」框里没提交的字。
//
// 与界面插件、审阅共用同一份本机草稿存储（键以 memory: 开头，不会撞上），一起受上限约束。

import type { MemoryDraft } from "@agentre-hub/agentre-ui";

import {
  listLocalDraftKeys,
  loadLocalDraft,
  saveLocalDraft,
} from "@/lib/local-drafts";

const PREFIX = "memory:";

export type OwnerMemoryDraft = {
  /** 最后在改的那一条；回到这个归属时接着打开它。 */
  editingId: number | null;
  /** 条目 id → 改到一半的内容。 */
  edits: Record<number, MemoryDraft>;
  add: string;
};

function parseEdits(raw: unknown): Record<number, MemoryDraft> {
  if (typeof raw !== "object" || raw === null) return {};
  const edits: Record<number, MemoryDraft> = {};
  for (const [id, value] of Object.entries(raw)) {
    const { summary, detail } = (value ?? {}) as Partial<MemoryDraft>;
    if (typeof summary === "string" && typeof detail === "string") {
      edits[Number(id)] = { summary, detail };
    }
  }
  return edits;
}

export function loadMemoryDraft(ownerKey: string): OwnerMemoryDraft {
  const raw = loadLocalDraft(PREFIX + ownerKey) ?? {};
  const edits = parseEdits(raw.edits);
  const editingId = raw.editingId;
  return {
    editingId:
      typeof editingId === "number" && edits[editingId] ? editingId : null,
    edits,
    add: typeof raw.add === "string" ? raw.add : "",
  };
}

function isEmpty(draft: OwnerMemoryDraft): boolean {
  return draft.add === "" && Object.keys(draft.edits).length === 0;
}

/**
 * 在存着的那一份上改，而不是在调用方手里的副本上改：保存还没回来时人可能已经切走又
 * 切回来，旧副本会把新写的盖掉。
 */
export function updateMemoryDraft(
  ownerKey: string,
  update: (draft: OwnerMemoryDraft) => OwnerMemoryDraft,
): { next: OwnerMemoryDraft; presenceChanged: boolean } {
  const prev = loadMemoryDraft(ownerKey);
  const next = update(prev);
  saveLocalDraft(PREFIX + ownerKey, isEmpty(next) ? null : next);
  return { next, presenceChanged: isEmpty(prev) !== isEmpty(next) };
}

/** 留着没写完内容的归属。 */
export function memoryDraftOwners(): ReadonlySet<string> {
  return new Set(
    listLocalDraftKeys(PREFIX).map((key) => key.slice(PREFIX.length)),
  );
}
