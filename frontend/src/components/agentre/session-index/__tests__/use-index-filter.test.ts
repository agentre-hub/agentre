import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";

import { useSessionIndexFilterStore } from "@/stores/session-index-filter-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionStatusStore } from "@/stores/session-status-store";

import {
  sessionMatchesSearch,
  useIndexFilter,
  useIndexSearch,
} from "../use-index-filter";

describe("useIndexFilter · 运行中", () => {
  beforeEach(() => {
    useSessionIndexFilterStore.getState().__reset();
    useSessionStatusStore.getState().__reset();
    useSessionMetaStore.getState().__reset();
    const seed = (id: number, status: "running" | "idle", agents: number) => {
      useSessionMetaStore.getState().bulkUpsert([
        [
          id,
          {
            agentId: 1,
            agentName: "Eng",
            agentColor: "agent-1",
            title: `s${id}`,
          },
        ],
      ]);
      useSessionStatusStore.getState().upsert(id, {
        agentStatus: status,
        needsAttention: false,
        bgRunning: agents > 0,
        bgAgents: agents,
        bgCommands: 1,
      });
    };
    seed(1, "running", 0);
    seed(2, "idle", 1);
    seed(3, "idle", 0);
  });

  it("主对话在跑、只剩子代理在跑的都命中；只剩后台命令的不命中", () => {
    const { result } = renderHook(() =>
      useIndexFilter({ sessionIDs: [1, 2, 3] }),
    );
    act(() => result.current.setStatusFilter("running"));
    expect([...(result.current.visibleSessionIDs ?? [])]).toEqual([1, 2]);
  });

  it("Given statusFilter and query are lifted to session-index-filter-store, When set externally, Then hooks reflect them immediately", () => {
    const filterHook = renderHook(() =>
      useIndexFilter({ sessionIDs: [1, 2, 3] }),
    );
    const searchHook = renderHook(() => useIndexSearch());

    act(() => {
      useSessionIndexFilterStore.getState().setStatusFilter("running");
      useSessionIndexFilterStore.getState().setQuery("deploy");
    });

    expect(filterHook.result.current.statusFilter).toBe("running");
    expect([...(filterHook.result.current.visibleSessionIDs ?? [])]).toEqual([
      1, 2,
    ]);
    expect(searchHook.result.current.query).toBe("deploy");
    expect(searchHook.result.current.searching).toBe(true);

    // 清空搜索词时 keyword 立即归空，不滞留旧搜索词。
    act(() => {
      useSessionIndexFilterStore.getState().setQuery("");
    });
    expect(searchHook.result.current.keyword).toBe("");
    expect(searchHook.result.current.searching).toBe(false);
  });

  it("Given multi-word search queries, When sessionMatchesSearch runs, Then every word must match title, agent, project, conversationId or sess-id", () => {
    const meta = {
      agentId: 1,
      agentName: "Codex",
      agentColor: "agent-1",
      projectId: 2,
      title: "Fix deploy pipeline",
      conversationId: "conv-xyz",
    };
    expect(sessionMatchesSearch(55, meta, "Codex", "shop-server", "")).toBe(
      true,
    );
    expect(
      sessionMatchesSearch(55, meta, "Codex", "shop-server", "server codex"),
    ).toBe(true);
    expect(
      sessionMatchesSearch(55, meta, "Codex", "shop-server", "sess-55 deploy"),
    ).toBe(true);
    expect(
      sessionMatchesSearch(55, meta, "Codex", "shop-server", "55 codex"),
    ).toBe(true);
    expect(
      sessionMatchesSearch(55, meta, "Codex", "shop-server", "server claude"),
    ).toBe(false);
  });
});
