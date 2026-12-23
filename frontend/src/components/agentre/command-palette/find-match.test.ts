import { describe, expect, it } from "vitest";
import { buildScopeRows } from "@agentre-hub/agentre-ui";

import type { AgentSlim } from "@/hooks/use-chat-agents";

import {
  collectProjectScopeIds,
  filterAtAgents,
  filterAtProjects,
  highlightSegments,
  isPendingReason,
  isSessionIdQuery,
  matchesSessionQuery,
  pendingReasonRank,
  scoreFindSession,
  suggestOnlyFilters,
} from "./find-match";
import type { FindSessionItem } from "./find-types";

function mkSessionItem(over: Partial<FindSessionItem> = {}): FindSessionItem {
  return {
    key: "chat-session-5530",
    sessionId: 5530,
    projectId: 11,
    projectName: "shop-server",
    agentId: 1,
    agentName: "Codex",
    agentColor: "agent-1",
    title: "订单超时排查",
    status: "idle",
    needsAttention: false,
    bgRunning: false,
    lastMessageAt: 1000,
    attentionReason: null,
    ...over,
  };
}

function mkAgent(id: number, name: string): AgentSlim {
  return {
    id,
    name,
    avatarColor: "agent-1",
    avatarIcon: "",
    avatarDataUrl: "",
    backendType: "",
    chattable: true,
    pinned: false,
    activeCount: 0,
    recentCount: 0,
    totalSessions: 0,
    sessions: [],
    attentionSessions: [],
    sessionIds: [],
  } as unknown as AgentSlim;
}

describe("find-match pure helpers", () => {
  it("recognizes sess-<id> and plain numbers only for isSessionIdQuery", () => {
    expect(isSessionIdQuery("5530")).toBe(true);
    expect(isSessionIdQuery("sess-5530")).toBe(true);
    expect(isSessionIdQuery("SESS-5530")).toBe(true);
    expect(isSessionIdQuery("  5530 ")).toBe(true);
    expect(isSessionIdQuery("5530 codex")).toBe(false);
    expect(isSessionIdQuery("timeout")).toBe(false);
    expect(isSessionIdQuery("")).toBe(false);
  });

  it("classifies pending reasons (approval -> error -> unread) separately from running / bg_running", () => {
    expect(isPendingReason("needs_attention")).toBe(true);
    expect(isPendingReason("error")).toBe(true);
    expect(isPendingReason("unread")).toBe(true);
    expect(isPendingReason("running")).toBe(false);
    expect(isPendingReason("bg_running")).toBe(false);
    expect(isPendingReason(null)).toBe(false);
    expect(pendingReasonRank("needs_attention")).toBeLessThan(
      pendingReasonRank("error"),
    );
    expect(pendingReasonRank("error")).toBeLessThan(
      pendingReasonRank("unread"),
    );
  });

  it("expands a parent project into itself plus all descendants, and maps No project to [0]", () => {
    const rows = buildScopeRows([
      { id: 1, name: "shop", depth: 0 },
      { id: 2, name: "shop-server", depth: 1 },
      { id: 3, name: "shop-server-v2", depth: 2 },
      { id: 4, name: "shop-web", depth: 1 },
      { id: 5, name: "billing", depth: 0 },
    ]);

    expect(collectProjectScopeIds(rows, 0)).toEqual([0]);
    expect(collectProjectScopeIds(rows, 1)).toEqual([1, 2, 3, 4]);
    expect(collectProjectScopeIds(rows, 2)).toEqual([2, 3]);
    expect(collectProjectScopeIds(rows, 5)).toEqual([5]);
  });

  it("matches every whitespace-separated word across title, project, agent, id and preserves single-word pinyin", () => {
    const item = mkSessionItem({
      conversationId: "019b8a1c-1234-7000-8000-abcdef000042",
      providerSessionId: "codex-thread-998877",
    });

    expect(matchesSessionQuery("server codex", item)).toBe(true);
    expect(matchesSessionQuery("5530 codex", item)).toBe(true);
    expect(matchesSessionQuery("sess-5530 超时", item)).toBe(true);
    expect(matchesSessionQuery("codex-thread-998877", item)).toBe(true);
    expect(matchesSessionQuery("server claude", item)).toBe(false);
    // Single-word pinyin match
    expect(matchesSessionQuery("ddcs", item)).toBe(true);
    // Exact ID ranks higher than title mention
    const mention = mkSessionItem({
      sessionId: 6000,
      title: "回顾 sess-5530",
    });
    expect(scoreFindSession("sess-5530", item)).toBeGreaterThan(
      scoreFindSession("sess-5530", mention),
    );
  });

  it("preserves tree order for @ projects and agent list order for @ agents", () => {
    const rows = buildScopeRows([
      { id: 1, name: "shop", depth: 0 },
      { id: 2, name: "web", depth: 1 },
      { id: 3, name: "billing", depth: 0 },
      { id: 4, name: "web", depth: 1 },
    ]);
    const agents = [mkAgent(2, "Codex"), mkAgent(1, "Claude")];

    const allProjects = filterAtProjects(rows, "", "No project");
    expect(allProjects.map((o) => [o.label, o.parentPath])).toEqual([
      ["No project", undefined],
      ["shop", undefined],
      ["web", "shop"],
      ["billing", undefined],
      ["web", "billing"],
    ]);

    const filteredProjects = filterAtProjects(rows, "web", "No project");
    expect(
      filteredProjects.map((o) => [o.label, o.parentPath, o.ancestorOnly]),
    ).toEqual([
      ["shop", undefined, true],
      ["web", "shop", false],
      ["billing", undefined, true],
      ["web", "billing", false],
    ]);

    expect(filterAtAgents(agents, "").map((o) => o.label)).toEqual([
      "Codex",
      "Claude",
    ]);
    expect(filterAtAgents(agents, "cl").map((o) => o.label)).toEqual([
      "Claude",
    ]);
  });

  it("suggests up to 2 Only entries with score >= 60 for single-word queries and excludes tagged dimensions", () => {
    const rows = buildScopeRows([
      { id: 1, name: "shop", depth: 0 },
      { id: 2, name: "shop-server", depth: 1 },
      { id: 3, name: "shop-web", depth: 1 },
    ]);
    const agents = [mkAgent(1, "Codex"), mkAgent(2, "shop-bot")];

    const single = suggestOnlyFilters("shop", rows, agents, []);
    expect(single).toHaveLength(2);
    expect(single[0].label).toBe("shop");

    // Multi-word produces no Only suggestions
    expect(suggestOnlyFilters("shop server", rows, agents, [])).toEqual([]);

    // Project tag already set → only agent candidates remain
    const withProjectTag = suggestOnlyFilters("shop", rows, agents, [
      { kind: "project", projectId: 1 },
    ]);
    expect(withProjectTag.map((o) => o.label)).toEqual(["shop-bot"]);
  });

  it("highlights multiple whitespace-separated query words using splitMatch", () => {
    expect(highlightSegments("shop-server order", "server order")).toEqual([
      { text: "shop-", match: false },
      { text: "server", match: true },
      { text: " ", match: false },
      { text: "order", match: true },
    ]);
  });
});
