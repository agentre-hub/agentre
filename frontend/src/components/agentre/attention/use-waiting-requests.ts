/**
 * 每条等待中的对话此刻卡在哪一件事上（规格 2026-12-23-home-redesign「待处理卡片」）。
 *
 * 内容按会话读 PendingSessionWaiters；哪些对话在等由调用方给（状态栏的口径）。组件挂着
 * 就读，卸载就停。
 */
import * as React from "react";
import {
  isAskExpiredError,
  type AttentionDetail,
  type AttentionOutcome,
} from "@agentre-hub/agentre-ui";

import { useChatAgentsStore } from "@/stores/chat-agents-store";
import { useSessionStatusStore } from "@/stores/session-status-store";

import { PendingSessionWaiters } from "../../../../wailsjs/go/app/App";
import type { chat_svc } from "../../../../wailsjs/go/models";

/**
 * 提交成功到状态离开「等待中」之间，清单会先空下来。过了这么久还在等，就不是同一件事了：
 * 重读状态，照实列出来。
 */
const SETTLE_MS = 2_000;

type Read = chat_svc.PendingSessionWaitersResponse | "failed";

function withEntry<K, V>(map: ReadonlyMap<K, V>, key: K, value: V) {
  return new Map(map).set(key, value);
}
function withoutKeys<K, V>(map: ReadonlyMap<K, V>, drop: (key: K) => boolean) {
  const kept = [...map].filter(([key]) => !drop(key));
  return kept.length === map.size ? map : new Map(kept);
}

export function useWaitingRequests(sessionIds: readonly number[]) {
  const [reads, setReads] = React.useState<ReadonlyMap<number, Read>>(
    new Map(),
  );
  // 已经处理掉的请求号；请求号不重复使用，不必清。
  const [answered, setAnswered] = React.useState<ReadonlySet<string>>(
    new Set(),
  );
  // 刚处理完、状态还没跟上的会话。
  const [settling, setSettling] = React.useState<ReadonlySet<number>>(
    new Set(),
  );

  const mounted = React.useRef(true);
  const tracked = React.useRef<ReadonlySet<number>>(new Set());
  // 每次读取的先后：晚到的旧结果不算数。
  const readSeq = React.useRef(new Map<number, number>());
  // 每条会话离开过几次「等待中」：提交途中就已离开的，不再当成「刚处理完」。
  const resumed = React.useRef(new Map<number, number>());
  const timers = React.useRef(new Map<number, number>());

  const read = React.useCallback((id: number) => {
    const seq = (readSeq.current.get(id) ?? 0) + 1;
    readSeq.current.set(id, seq);
    const commit = (value: Read) => {
      if (!mounted.current || readSeq.current.get(id) !== seq) return;
      setReads((prev) => withEntry(prev, id, value));
    };
    PendingSessionWaiters(id).then(commit, () => commit("failed"));
  }, []);

  const stopSettling = React.useCallback((id: number) => {
    window.clearTimeout(timers.current.get(id));
    timers.current.delete(id);
    setSettling((prev) => {
      if (!prev.has(id)) return prev;
      const next = new Set(prev);
      next.delete(id);
      return next;
    });
  }, []);

  // 开始等的读一次；不再等的连同在途的读取一起作废。
  const key = [...sessionIds].sort((a, b) => a - b).join(",");
  React.useEffect(() => {
    const next = new Set(key ? key.split(",").map(Number) : []);
    const before = tracked.current;
    tracked.current = next;
    for (const id of next) if (!before.has(id)) read(id);
    for (const id of before) {
      if (next.has(id)) continue;
      readSeq.current.set(id, (readSeq.current.get(id) ?? 0) + 1);
      stopSettling(id);
    }
    setReads((prev) => withoutKeys(prev, (id) => !next.has(id)));
  }, [key, read, stopSettling]);

  // 状态一变就重读。直接订阅 store：「跑起来又停下」两次写入会被合成一次渲染。
  React.useEffect(
    () =>
      useSessionStatusStore.subscribe((state, prev) => {
        for (const id of tracked.current) {
          const now = state.statuses.get(id);
          if (now === prev.statuses.get(id)) continue;
          if (now?.agentStatus !== "waiting") {
            resumed.current.set(id, (resumed.current.get(id) ?? 0) + 1);
            stopSettling(id);
          } else {
            read(id);
          }
        }
      }),
    [read, stopSettling],
  );
  // 列表重新拉过：状态没变、等的却可能换了一件。
  React.useEffect(
    () =>
      useChatAgentsStore.subscribe((state, prev) => {
        if (state.agents === prev.agents) return;
        for (const id of tracked.current) read(id);
      }),
    [read],
  );

  React.useEffect(() => {
    mounted.current = true;
    const pending = timers.current;
    return () => {
      mounted.current = false;
      for (const timer of pending.values()) window.clearTimeout(timer);
      pending.clear();
    };
  }, []);

  const detailOf = React.useCallback(
    /** null = 刚处理完，先不列。 */
    (id: number): AttentionDetail | null => {
      const value = reads.get(id);
      if (value === undefined) return { kind: "loading" };
      if (value === "failed") return { kind: "failed" };
      const permissions = value.toolPermissions ?? [];
      const asks = value.askUserQuestions ?? [];
      const permission = permissions.find((p) => !answered.has(p.requestId));
      if (permission) {
        return {
          kind: "permission",
          requestId: permission.requestId,
          toolName: permission.toolName,
          toolInput: permission.toolInput ?? {},
        };
      }
      const ask = asks.find((q) => !answered.has(q.requestId));
      if (ask) {
        return {
          kind: "question",
          requestId: ask.requestId,
          questions: ask.questions ?? [],
        };
      }
      // 清单里还剩的都是处理过的：它还没来得及更新。
      if (settling.has(id) || permissions.length + asks.length > 0) return null;
      return { kind: "inConversation" };
    },
    [answered, reads, settling],
  );

  const submit = React.useCallback(
    async (
      id: number,
      requestId: string,
      send: () => Promise<void>,
    ): Promise<AttentionOutcome> => {
      const resumedBefore = resumed.current.get(id) ?? 0;
      let outcome: AttentionOutcome = "done";
      try {
        await send();
      } catch (error) {
        if (!isAskExpiredError(error)) throw error;
        outcome = "gone";
      }
      if (!mounted.current) return outcome;
      setAnswered((prev) => new Set(prev).add(requestId));
      if (
        !tracked.current.has(id) ||
        (resumed.current.get(id) ?? 0) !== resumedBefore
      ) {
        return outcome;
      }
      stopSettling(id);
      setSettling((prev) => new Set(prev).add(id));
      const timer = window.setTimeout(() => {
        void useChatAgentsStore
          .getState()
          .reload()
          .then(() => {
            // 重读途中又处理了一件（或已不再等待）：由后来的那一次收尾。
            if (!mounted.current || timers.current.get(id) !== timer) return;
            stopSettling(id);
            read(id);
          });
      }, SETTLE_MS);
      timers.current.set(id, timer);
      read(id);
      return outcome;
    },
    [read, stopSettling],
  );

  /** 重读一条。没读到的先回到「正在读」；内容还在的留在原处等新的。 */
  const retry = React.useCallback(
    (id: number) => {
      setReads((prev) =>
        prev.get(id) === "failed" ? withoutKeys(prev, (k) => k === id) : prev,
      );
      read(id);
    },
    [read],
  );

  return { detailOf, submit, retry };
}
