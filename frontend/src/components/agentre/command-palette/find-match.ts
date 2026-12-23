// ⌘P 查找模式的纯函数：多词匹配、评分、待处理排序、项目子树展开、@ 过滤、只看推荐与高亮切段。

import {
  filterScopeRows,
  scoreSuggestion,
  splitMatch,
  type ScopeRow,
} from "@agentre-hub/agentre-ui";

import type { AgentSlim } from "@/hooks/use-chat-agents";
import type { AttentionReason } from "@/stores/attention-store";

import { sessionMatchesSearch } from "../session-index/use-index-filter";
import type {
  FindFilterOption,
  FindFilterTag,
  FindSessionItem,
} from "./find-types";

const SESSION_ID_QUERY_RE = /^(?:sess-)?\d+$/i;
const ONLY_MIN_SCORE = 60;
const ONLY_MAX_ITEMS = 2;
const REMOTE_MATCH_FALLBACK_SCORE = 10;

export function splitQueryWords(query: string): string[] {
  return query.trim().split(/\s+/).filter(Boolean);
}

/** 只有查询本身是 `sess-<id>` 或纯数字时才在行里显示 `sess-<id>`。 */
export function isSessionIdQuery(query: string): boolean {
  return SESSION_ID_QUERY_RE.test(query.trim());
}

/** 「需要处理」只含等审批、出错、未读；运行中与后台任务归「最近」。 */
export function isPendingReason(reason: AttentionReason | null): boolean {
  return (
    reason === "needs_attention" || reason === "error" || reason === "unread"
  );
}

/** 「需要处理」组内排序优先级：等审批 → 出错 → 未读。 */
export function pendingReasonRank(reason: AttentionReason | null): number {
  switch (reason) {
    case "needs_attention":
      return 0;
    case "error":
      return 1;
    case "unread":
      return 2;
    default:
      return 99;
  }
}

/** 展开项目筛选对应的全部 projectId：无项目为 [0]，父项目包含自身及全部后代。 */
export function collectProjectScopeIds(
  scopeRows: readonly ScopeRow[],
  projectId: number,
): number[] {
  if (projectId === 0) return [0];
  const idx = scopeRows.findIndex((row) => row.node.id === projectId);
  if (idx < 0) return [projectId];
  return scopeRows
    .slice(idx, idx + 1 + scopeRows[idx].descendantCount)
    .map((row) => row.node.id);
}

function matchesSingleWord(word: string, item: FindSessionItem): boolean {
  if (
    sessionMatchesSearch(
      item.sessionId,
      {
        title: item.title,
        agentName: item.agentName,
        conversationId: item.conversationId,
      },
      item.agentName,
      item.projectName,
      word,
    )
  ) {
    return true;
  }
  return (
    !!item.providerSessionId &&
    item.providerSessionId.toLowerCase().includes(word.toLowerCase())
  );
}

/**
 * 与后端 chat_repo.indexScope 及索引页 sessionMatchesSearch 一致的本地多词匹配：
 * 每个空白分隔的词都必须命中标题、项目、Agent 或 ID 之一；单词保留拼音标题匹配。
 */
export function matchesSessionQuery(
  query: string,
  item: FindSessionItem,
  activeRequestKey?: string,
): boolean {
  const words = splitQueryWords(query);
  if (words.length === 0) return true;

  if (words.every((word) => matchesSingleWord(word, item))) {
    return true;
  }
  // 单词保留既有本地拼音标题匹配（如 ndbg → 年度报告）。
  if (
    words.length === 1 &&
    scoreSuggestion({ query: words[0], title: item.title }) > 0
  ) {
    return true;
  }
  if (activeRequestKey && item.remoteMatchKey === activeRequestKey) {
    return true;
  }
  return false;
}

function scoreIdentifierMatch(ql: string, candidate?: string): number {
  if (!candidate) return 0;
  const cl = candidate.toLowerCase();
  if (ql === cl) return 115;
  if (cl.startsWith(ql)) return 95;
  if (cl.includes(ql)) return 70;
  return 0;
}

function scoreWordAgainstSession(word: string, item: FindSessionItem): number {
  const wl = word.toLowerCase();
  const sid = String(item.sessionId);
  const idScore =
    wl === sid || wl === `sess-${sid}`
      ? 120
      : Math.max(
          scoreIdentifierMatch(wl, item.conversationId),
          scoreIdentifierMatch(wl, item.providerSessionId),
        );
  const titleScore = scoreSuggestion({ query: word, title: item.title });
  const projectScore = item.projectName
    ? Math.round(
        scoreSuggestion({ query: word, title: item.projectName }) * 0.8,
      )
    : 0;
  const agentScore = item.agentName
    ? Math.round(scoreSuggestion({ query: word, title: item.agentName }) * 0.7)
    : 0;
  return Math.max(idScore, titleScore, projectScore, agentScore);
}

export function scoreFindSession(
  query: string,
  item: FindSessionItem,
  activeRequestKey?: string,
): number {
  const words = splitQueryWords(query);
  if (words.length === 0) return 1;
  if (!matchesSessionQuery(query, item, activeRequestKey)) return 0;

  let total = 0;
  for (const word of words) {
    total += scoreWordAgainstSession(word, item);
  }
  const base = total > 0 ? Math.round(total / words.length) : 0;
  return base > 0 ? base : REMOTE_MATCH_FALLBACK_SCORE;
}

/** `@` 模式下的「项目」候选：无项目排第一，随后严格沿用 useProjectList 的树顺序。 */
export function filterAtProjects(
  scopeRows: readonly ScopeRow[],
  needle: string,
  noneLabel: string,
): FindFilterOption[] {
  const trimmed = needle.trim();
  const out: FindFilterOption[] = [];

  if (
    !trimmed ||
    noneLabel.toLowerCase().includes(trimmed.toLowerCase()) ||
    scoreSuggestion({ query: trimmed, title: noneLabel }) >= 40
  ) {
    out.push({
      key: "find-filter-project-0",
      tag: { kind: "project", projectId: 0 },
      label: noneLabel,
      project: null,
      ancestorOnly: false,
    });
  }

  const matched = filterScopeRows(scopeRows as ScopeRow[], trimmed);
  for (const row of matched) {
    out.push({
      key: `find-filter-project-${row.node.id}`,
      tag: { kind: "project", projectId: row.node.id },
      label: row.node.name,
      parentPath: row.path.length > 0 ? row.path.join(" / ") : undefined,
      project: {
        name: row.node.name,
        color: row.node.color,
        icon: row.node.icon,
      },
      ancestorOnly: row.ancestorOnly,
    });
  }

  return out;
}

/** `@` 模式下的「Agent」候选：沿用 useChatAgents 顺序，按 scoreSuggestion 过滤。 */
export function filterAtAgents(
  agents: readonly AgentSlim[],
  needle: string,
): FindFilterOption[] {
  const trimmed = needle.trim();
  return agents
    .filter(
      (agent) =>
        !trimmed || scoreSuggestion({ query: trimmed, title: agent.name }) > 0,
    )
    .map((agent) => ({
      key: `find-filter-agent-${agent.id}`,
      tag: { kind: "agent", agentId: agent.id },
      label: agent.name,
      agent,
    }));
}

/** 无 `@` 且输入为单个词时，生成末尾「只看」组（score >= 60，最多两条，过滤掉已占用的维度）。 */
export function suggestOnlyFilters(
  query: string,
  scopeRows: readonly ScopeRow[],
  agents: readonly AgentSlim[],
  tags: readonly FindFilterTag[],
): FindFilterOption[] {
  const words = splitQueryWords(query);
  if (words.length !== 1) return [];
  const word = words[0];

  const hasProject = tags.some((t) => t.kind === "project");
  const hasAgent = tags.some((t) => t.kind === "agent");
  const scored: Array<{ option: FindFilterOption; score: number }> = [];

  if (!hasProject) {
    for (const row of scopeRows) {
      const score = scoreSuggestion({ query: word, title: row.node.name });
      if (score >= ONLY_MIN_SCORE) {
        scored.push({
          score,
          option: {
            key: `find-only-project-${row.node.id}`,
            tag: { kind: "project", projectId: row.node.id },
            label: row.node.name,
            parentPath: row.path.length > 0 ? row.path.join(" / ") : undefined,
            project: {
              name: row.node.name,
              color: row.node.color,
              icon: row.node.icon,
            },
          },
        });
      }
    }
  }

  if (!hasAgent) {
    for (const agent of agents) {
      const score = scoreSuggestion({ query: word, title: agent.name });
      if (score >= ONLY_MIN_SCORE) {
        scored.push({
          score,
          option: {
            key: `find-only-agent-${agent.id}`,
            tag: { kind: "agent", agentId: agent.id },
            label: agent.name,
            agent,
          },
        });
      }
    }
  }

  scored.sort((a, b) => b.score - a.score);
  return scored.slice(0, ONLY_MAX_ITEMS).map((entry) => entry.option);
}

export type HighlightSegment = ReturnType<typeof splitMatch>[number];

/** 用共享包的 splitMatch 对每个查询词切段高亮，保证多词查询也能逐词标亮。 */
export function highlightSegments(
  text: string,
  query: string,
): HighlightSegment[] {
  const words = splitQueryWords(query);
  if (!text || words.length === 0) return [{ text, match: false }];

  let segments: HighlightSegment[] = [{ text, match: false }];
  for (const word of words) {
    segments = segments.flatMap((seg) =>
      seg.match ? [seg] : splitMatch(seg.text, word),
    );
  }
  return segments;
}
