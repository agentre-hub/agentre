import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";

import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionStatusStore } from "@/stores/session-status-store";

import { useIndexFilter } from "../use-index-filter";

describe("useIndexFilter · 运行中", () => {
  beforeEach(() => {
    useSessionStatusStore.getState().__reset();
    useSessionMetaStore.getState().__reset();
    const seed = (id: number, status: "running" | "idle", agents: number) => {
      useSessionMetaStore
        .getState()
        .bulkUpsert([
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
});
