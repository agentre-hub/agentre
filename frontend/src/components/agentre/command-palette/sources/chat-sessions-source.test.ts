import { act, render, renderHook, waitFor } from "@testing-library/react";
import { describe, beforeEach, expect, it, vi } from "vitest";

import type { AgentSlim } from "@/hooks/use-chat-agents";
import { useChatAgentsStore } from "@/stores/chat-agents-store";

const appMocks = vi.hoisted(() => ({
  ListChatAgents: vi.fn(),
  ListChatIndexSessions: vi.fn(),
}));

vi.mock("../../../../../wailsjs/go/app/App", () => appMocks);

import {
  chatSessionsSource,
  flattenSessions,
  useItems,
} from "./chat-sessions-source";

type SessionLite = AgentSlim["sessions"][number];

function mkSession(over: Partial<SessionLite> = {}): SessionLite {
  return {
    id: 1,
    title: "session-1",
    status: "idle",
    needsAttention: false,
    lastMessageAt: 1700000000000,
    ...over,
  } as SessionLite;
}

function mkAgent(over: Partial<AgentSlim> = {}): AgentSlim {
  return {
    id: 1,
    name: "Agent",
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
    ...over,
  } as AgentSlim;
}

describe("flattenSessions", () => {
  it("flattens agents.sessions into base items with active=false (attention computed separately in useItems)", () => {
    const agents: AgentSlim[] = [
      mkAgent({
        id: 1,
        name: "CEO 助手",
        sessions: [
          mkSession({ id: 11, title: "闲", status: "idle", lastMessageAt: 5 }),
          mkSession({
            id: 12,
            title: "跑",
            status: "running",
            lastMessageAt: 1,
          }),
        ],
      }),
      mkAgent({
        id: 2,
        name: "Other",
        sessions: [
          mkSession({
            id: 21,
            title: "等",
            status: "waiting",
            lastMessageAt: 2,
          }),
          mkSession({
            id: 22,
            title: "旧",
            status: "idle",
            lastMessageAt: 10,
          }),
        ],
      }),
    ];
    const items = flattenSessions(agents);
    // flattenSessions 不再做 attention 排序；只做展开 + 字段映射
    expect(items.map((i) => i.sessionId)).toEqual([11, 12, 21, 22]);
    // active=false for all (attention computed in useItems via useSessionAttentionList)
    expect(items.every((i) => i.active === false)).toBe(true);
    expect(items.every((i) => i.attentionReason === null)).toBe(true);
  });

  it("fallback title for empty string", () => {
    const items = flattenSessions([
      mkAgent({ sessions: [mkSession({ id: 7, title: "" })] }),
    ]);
    expect(items[0].title).toBe("(Untitled session)");
  });

  it("carries conversationId and providerSessionId for ID-based search", () => {
    const items = flattenSessions([
      mkAgent({
        sessions: [
          mkSession({
            id: 5530,
            conversationId: "019b8a1c-0000-7000-8000-000000005530",
            providerSessionId: "claude-sess-xyz",
          }),
        ],
      }),
    ]);
    expect(items[0].conversationId).toBe(
      "019b8a1c-0000-7000-8000-000000005530",
    );
    expect(items[0].providerSessionId).toBe("claude-sess-xyz");
  });
});

describe("chatSessionsSource.getScore", () => {
  it("boosts active sessions by +5", () => {
    const idleItem = {
      key: "k1",
      sessionId: 1,
      agentId: 1,
      title: "年度报告",
      agentName: "CEO",
      agentColor: "agent-1" as const,
      status: "idle" as const,
      lastMessageAt: 0,
      active: false,
      attentionReason: null as null,
    };
    const activeItem = {
      ...idleItem,
      active: true,
      attentionReason: "running" as const,
    };
    expect(chatSessionsSource.getScore("年度", idleItem)).toBe(80);
    expect(chatSessionsSource.getScore("年度", activeItem)).toBe(85);
  });

  it("zero score never gets boosted (still 0)", () => {
    const item = {
      key: "k",
      sessionId: 1,
      agentId: 1,
      title: "年度报告",
      agentName: "CEO",
      agentColor: "agent-1" as const,
      status: "running" as const,
      lastMessageAt: 0,
      active: true,
      attentionReason: "running" as const,
    };
    expect(chatSessionsSource.getScore("zzzz", item)).toBe(0);
  });

  it("matches sess-<id> (case-insensitive) and plain numeric id, ranking the target session above title mentions", () => {
    const target = {
      key: "chat-session-5530",
      sessionId: 5530,
      agentId: 1,
      title: "上下文压缩排查",
      agentName: "Dev",
      agentColor: "agent-1" as const,
      status: "idle" as const,
      lastMessageAt: 0,
      active: false,
      attentionReason: null as null,
    };
    const mentionInTitle = {
      ...target,
      key: "chat-session-6000",
      sessionId: 6000,
      title: "回顾 sess-5530 问题",
    };
    const unrelated = {
      ...target,
      key: "chat-session-55301",
      sessionId: 55301,
      title: "别的任务",
    };

    expect(chatSessionsSource.getScore("sess-5530", target)).toBeGreaterThan(
      chatSessionsSource.getScore("sess-5530", mentionInTitle),
    );
    expect(chatSessionsSource.getScore("SESS-5530", target)).toBeGreaterThan(0);
    expect(chatSessionsSource.getScore("5530", target)).toBeGreaterThan(0);
    expect(chatSessionsSource.getScore("sess-5530", unrelated)).toBe(0);
    expect(chatSessionsSource.getScore("5530", unrelated)).toBe(0);
  });

  it("matches conversationId and providerSessionId by exact, prefix, and substring", () => {
    const item = {
      key: "chat-session-42",
      sessionId: 42,
      conversationId: "019b8a1c-1234-7000-8000-abcdef000042",
      providerSessionId: "codex-thread-998877",
      agentId: 1,
      title: "普通标题",
      agentName: "Dev",
      agentColor: "agent-1" as const,
      status: "idle" as const,
      lastMessageAt: 0,
      active: false,
      attentionReason: null as null,
    };

    const exactConv = chatSessionsSource.getScore(
      "019b8a1c-1234-7000-8000-abcdef000042",
      item,
    );
    const prefixConv = chatSessionsSource.getScore("019B8A1C", item);
    const subConv = chatSessionsSource.getScore("abcdef000042", item);
    expect(exactConv).toBeGreaterThan(prefixConv);
    expect(prefixConv).toBeGreaterThan(subConv);
    expect(subConv).toBeGreaterThan(0);

    expect(
      chatSessionsSource.getScore("codex-thread-998877", item),
    ).toBeGreaterThan(0);
    expect(chatSessionsSource.getScore("998877", item)).toBeGreaterThan(0);
  });

  it("keeps backend-matched remote sessions visible when matched by project name, ranked below direct hits", async () => {
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [mkAgent({ id: 1, name: "Dev", sessions: [] })],
    });
    appMocks.ListChatIndexSessions.mockResolvedValue({
      sessions: [
        mkSession({
          id: 700,
          agentId: 1,
          title: "排查白屏",
          lastMessageAt: 100,
        }),
      ],
      total: 1,
      hasMore: false,
    });

    const { result } = renderHook(() => useItems("agentre"));
    await waitFor(() => {
      expect(
        result.current.items.find((i) => i.sessionId === 700),
      ).toBeDefined();
    });

    const hit = result.current.items.find((i) => i.sessionId === 700)!;
    const remoteScore = chatSessionsSource.getScore("agentre", hit);
    expect(remoteScore).toBeGreaterThan(0);
    expect(remoteScore).toBeLessThan(
      chatSessionsSource.getScore("agentre", { ...hit, title: "agentre 构建" }),
    );
    // 查询词变化后不再靠旧的远程命中兜底
    expect(chatSessionsSource.getScore("unrelated", hit)).toBe(0);
  });
});

describe("chatSessionsSource.renderItem", () => {
  it("displays sess-<id> in the row metadata so users can verify the target session", () => {
    const item = {
      key: "chat-session-5530",
      sessionId: 5530,
      agentId: 1,
      title: "上下文压缩排查",
      agentName: "Dev",
      agentColor: "agent-1" as const,
      status: "idle" as const,
      lastMessageAt: 0,
      active: false,
      attentionReason: null as null,
    };
    const { container } = render(
      chatSessionsSource.renderItem(item, {
        active: false,
      }) as React.ReactElement,
    );
    expect(container.textContent).toContain("sess-5530");
  });
});

describe("chatSessionsSource.onSelect", () => {
  it("opens the session tab, closes palette, then navigates to /chat", () => {
    const openSession = vi.fn();
    const openNewSession = vi.fn();
    const close = vi.fn();
    const navigate = vi.fn();
    const item = {
      key: "k",
      sessionId: 99,
      agentId: 7,
      title: "x",
      agentName: "a",
      agentColor: "agent-1" as const,
      status: "idle" as const,
      lastMessageAt: 0,
      active: false,
      attentionReason: null as null,
    };
    chatSessionsSource.onSelect(item, {
      openSession,
      openNewSession,
      close,
      openNotChattableDialog: vi.fn(),
      navigate: navigate as never,
    });
    expect(openSession).toHaveBeenCalledWith(99);
    expect(openNewSession).not.toHaveBeenCalled();
    expect(close).toHaveBeenCalled();
    expect(navigate).toHaveBeenCalledWith("/chat");
  });

  it("swallows navigate errors without throwing", () => {
    const item = {
      key: "k",
      sessionId: 1,
      agentId: 1,
      title: "x",
      agentName: "a",
      agentColor: "agent-1" as const,
      status: "idle" as const,
      lastMessageAt: 0,
      active: false,
      attentionReason: null as null,
    };
    const navigate = vi.fn(() => {
      throw new Error("boom");
    });
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    expect(() =>
      chatSessionsSource.onSelect(item, {
        openSession: vi.fn(),
        openNewSession: vi.fn(),
        close: vi.fn(),
        openNotChattableDialog: vi.fn(),
        navigate: navigate as never,
      }),
    ).not.toThrow();
    expect(warn).toHaveBeenCalled();
    warn.mockRestore();
  });
});

describe("chatSessionsSource.useItems — no hard cap of 10", () => {
  beforeEach(() => {
    appMocks.ListChatAgents.mockReset();
    appMocks.ListChatIndexSessions.mockReset();
    appMocks.ListChatIndexSessions.mockResolvedValue({
      sessions: [],
      total: 0,
      hasMore: false,
    });
    useChatAgentsStore.getState().__reset();
  });

  it("returns ALL sorted sessions even beyond the first 10, so a later session is still findable", async () => {
    // 12 个会话：lastMessageAt 递减 → 排序后 session-11（id 211）落第 12 位（最旧），
    // 旧实现 slice(0, TOP_N) 会把它截掉，精确查询也永远命中不到。
    const sessions = Array.from({ length: 12 }, (_, i) =>
      mkSession({
        id: 200 + i,
        title: `session-${i}`,
        lastMessageAt: 1000 - i,
      }),
    );
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [mkAgent({ id: 1, name: "Agent", sessions })],
    });

    const { result } = renderHook(() => useItems());
    await waitFor(() => {
      expect(result.current.loading).toBe(false);
    });

    // 全量返回，不再截到 10 条
    expect(result.current.items).toHaveLength(12);
    // 最旧的会话（排序第 12 位）仍在列表里 —— 旧实现 slice(0, TOP_N) 会把它截掉
    const target = result.current.items.find((i) => i.sessionId === 211);
    expect(target).toBeDefined();
    // 且精确查询能命中它（getScore > 0）
    expect(chatSessionsSource.getScore("session-11", target!)).toBeGreaterThan(
      0,
    );
    // 排序仍按 lastMessageAt 降序（最近消息在前：id 200 的 lastMessageAt=1000）
    expect(result.current.items[0]!.sessionId).toBe(200);
    // 空查询不应发起服务端索引搜索
    expect(appMocks.ListChatIndexSessions).not.toHaveBeenCalled();
  });

  it("queries ListChatIndexSessions for non-empty query so older sessions outside recent cache are found by sess-<id> or UUID", async () => {
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [
        mkAgent({
          id: 2,
          name: "Backend",
          avatarColor: "agent-3",
          sessions: [
            mkSession({ id: 100, title: "最近一条", lastMessageAt: 2000 }),
          ],
        }),
      ],
    });
    appMocks.ListChatIndexSessions.mockResolvedValue({
      sessions: [
        mkSession({
          id: 5530,
          agentId: 2,
          conversationId: "019b8a1c-0000-7000-8000-000000005530",
          title: "两周前的旧会话",
          lastMessageAt: 500,
        }),
      ],
      total: 1,
      hasMore: false,
    });

    const { result, rerender } = renderHook(
      ({ q }: { q: string }) => useItems(q),
      { initialProps: { q: "sess-5530" } },
    );

    await waitFor(() => {
      expect(appMocks.ListChatIndexSessions).toHaveBeenCalledWith({
        scope: "recent",
        keyword: "sess-5530",
        offset: 0,
        limit: 50,
      });
    });

    await waitFor(() => {
      const hit = result.current.items.find((i) => i.sessionId === 5530);
      expect(hit).toBeDefined();
      expect(hit?.agentName).toBe("Backend");
      expect(hit?.agentColor).toBe("agent-3");
      expect(hit?.conversationId).toBe("019b8a1c-0000-7000-8000-000000005530");
    });

    // 清空 query 后移除远程结果
    rerender({ q: "" });
    await waitFor(() => {
      expect(
        result.current.items.find((i) => i.sessionId === 5530),
      ).toBeUndefined();
    });
  });

  it("ignores stale ListChatIndexSessions response when query changes mid-flight", async () => {
    appMocks.ListChatAgents.mockResolvedValue({
      agents: [mkAgent({ id: 1, name: "Agent", sessions: [] })],
    });

    let resolveFirst!: (v: unknown) => void;
    const firstPromise = new Promise((r) => {
      resolveFirst = r;
    });
    appMocks.ListChatIndexSessions.mockReturnValueOnce(
      firstPromise,
    ).mockResolvedValueOnce({
      sessions: [mkSession({ id: 9999, agentId: 1, title: "新查询结果" })],
      total: 1,
      hasMore: false,
    });

    const { result, rerender } = renderHook(
      ({ q }: { q: string }) => useItems(q),
      { initialProps: { q: "sess-1111" } },
    );

    await waitFor(() => {
      expect(appMocks.ListChatIndexSessions).toHaveBeenCalledTimes(1);
    });

    rerender({ q: "sess-9999" });

    await waitFor(() => {
      expect(appMocks.ListChatIndexSessions).toHaveBeenCalledTimes(2);
      expect(
        result.current.items.find((i) => i.sessionId === 9999),
      ).toBeDefined();
    });

    await act(async () => {
      resolveFirst({
        sessions: [mkSession({ id: 1111, agentId: 1, title: "旧查询结果" })],
        total: 1,
        hasMore: false,
      });
      await Promise.resolve();
    });

    expect(
      result.current.items.find((i) => i.sessionId === 1111),
    ).toBeUndefined();
    expect(
      result.current.items.find((i) => i.sessionId === 9999),
    ).toBeDefined();
  });
});
