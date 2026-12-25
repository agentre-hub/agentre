// 流式会话的 store:一帧一帧到达的正文/思考/工具调用攒成 LiveStream,按会话与消息
// 索引,供聊天面板一行一行地读。
//
// 词汇在 chat-streams/types.ts,那份账的纯函数在 chat-streams/live.ts。
//
// 下面那段再导出是**有意的**:25 个消费者一直从 "@/stores/chat-streams-store" 取那些
// 类型与取值函数,拆文件不该让它们跟着改 import 路径。

import {
  noteDelivered,
  noteInterrupted,
  noteTurnEnded,
} from "@agentre-hub/agentre-ui";
import { useMemo } from "react";
import { create } from "zustand";
import { useShallow } from "zustand/react/shallow";

import {
  appendCompactBoundaryBlock,
  appendPluginNoticeBlock,
  appendPluginPageBlock,
  appendToolApprovalBlock,
  appendToolPermissionRequestBlock,
  appendToolResultBlock,
  appendToolUseBlock,
  collapsePlanUpdateBlocks,
  markAskUserQuestionAnsweredBlocks,
  markExecApprovalResolvedBlocks,
  markToolApprovalResolvedBlocks,
  markToolPermissionResolvedBlocks,
  isDuplicateNestedBlock,
  mergeSubagentMetaBlocks,
  upsertExecApprovalBlock,
  upsertPlanBlock,
  findLastBlockIndex,
} from "./chat-block-reducers";
import {
  sessionWorkOf,
  useSessionStatusStore,
  type DoneEvent,
} from "./session-status-store";
import { useMessageQueueStore } from "./message-queue-store";
import type { AgentStatus } from "./types";

import {
  noteVisibleToken,
  noteFirstToken,
  suspendClock,
  resumeClock,
  flushLiveSegment,
  primaryTurnStream,
  sessionStreamMap,
  streamForMessage,
  updateStream,
  dropStream,
  markTurnEnded,
  turnEnded,
} from "./chat-streams/live";
import {
  type ChatBlockData,
  type State,
  type StreamsState,
  Actions,
} from "./chat-streams/types";

// ── delta 提交节流 ──────────────────────────────────────────────────────────────
// 流式正文/思考每 ~30ms 一帧,每帧一次 set = Map 重建 + 订阅者重渲染 + 增长中文本
// 节点的排版(WebKit 文本测量是 O(文本长度),活体采样里就是 FontCascade::width)。
// 同一窗口内的 text/thinking delta 先进缓冲,合并成一次提交:首帧 leading 立即刷
// (首 token 即刻可见),窗口内后续走 trailing 定时器。其它 action 先 flush 再应用,
// 流序不变;firstTokenAt/burst 重开时刻取**首个 delta 的到达时刻**,不是刷写时刻。
const DELTA_FLUSH_MS_DEFAULT = 90;
let deltaFlushMs = DELTA_FLUSH_MS_DEFAULT;
let lastDeltaFlushAt = 0;
let deltaTrailingTimer: ReturnType<typeof setTimeout> | null = null;
type PendingDelta = {
  sessionId: number;
  assistantMessageId: number;
  text: string;
  thinking: string;
  firstAt: number;
};
const pendingDeltas = new Map<string, PendingDelta>();

function bufferDelta(
  sessionId: number,
  assistantMessageId: number,
  text: string,
  thinking: string,
): void {
  const key = `${sessionId}:${assistantMessageId}`;
  const cur = pendingDeltas.get(key);
  if (cur) {
    cur.text += text;
    cur.thinking += thinking;
  } else {
    pendingDeltas.set(key, {
      sessionId,
      assistantMessageId,
      text,
      thinking,
      firstAt: Date.now(),
    });
  }
  if (deltaFlushMs <= 0 || Date.now() - lastDeltaFlushAt >= deltaFlushMs) {
    flushLiveDeltasImpl(); // leading:窗口已过,立刻落库
    return;
  }
  if (deltaTrailingTimer == null && deltaFlushMs > 0) {
    const wait = Math.max(0, deltaFlushMs - (Date.now() - lastDeltaFlushAt));
    deltaTrailingTimer = globalThis.setTimeout(() => {
      deltaTrailingTimer = null;
      flushLiveDeltasImpl();
    }, wait);
  }
}

// 真身拿得到 create 里的 set,在 create 时接上;模块级先给个空实现让 bufferDelta 可引。
let flushLiveDeltasImpl: () => void = () => {};

/** 一轮收场：出错或被停下的，还在路上的消息不能自己开启下一轮。 */
function settleQueueAtTurnEnd(sessionId: number, kind: string): void {
  useMessageQueueStore
    .getState()
    .update(sessionId, (queue) =>
      noteTurnEnded(kind === "done" ? queue : noteInterrupted(queue)),
    );
}

export const useChatStreamsStore = create<State & Actions>((set, get) => {
  const rawSet = set;
  flushLiveDeltasImpl = (): void => {
    if (pendingDeltas.size === 0) return;
    const entries = [...pendingDeltas.values()];
    pendingDeltas.clear();
    lastDeltaFlushAt = Date.now();
    rawSet((state) => {
      let acc: StreamsState = state;
      for (const p of entries) {
        if (!p.text && !p.thinking) continue;
        acc = updateStream(acc, p.sessionId, p.assistantMessageId, (cur) =>
          noteVisibleToken(
            {
              ...cur,
              liveDelta: cur.liveDelta + p.text,
              liveThinking: cur.liveThinking + p.thinking,
            },
            p.firstAt,
          ),
        );
      }
      return { streams: acc.streams };
    });
  };
  // 除 append 系(自己管窗口,走 bufferDelta)外的每个变更点都先 flush 缓冲 delta,
  // 保证「文字 → 工具 → 文字」的流序与逐帧提交时一致。本文件所有变更都走
  // updater 函数形态,这里只收窄到那一种。
  const flushingSet = (
    fn: (state: State & Actions) => State | Partial<State & Actions>,
  ): void => {
    flushLiveDeltasImpl();
    set(fn);
  };
  return {
    streams: new Map(),
    endedTurns: new Map(),

    openStream: (s) =>
      flushingSet((state) => {
        // 这一轮已经收口：晚到的开流不接。后台活动是重开一条早已收尾的消息，不受它管。
        if (
          !s.background &&
          turnEnded(state, s.sessionId, s.assistantMessageId)
        ) {
          return state;
        }
        const streams = new Map(state.streams);
        // 只 set 自己那条 —— 同会话其它流(自主续轮 / 后台 subagent 活动轮)原样保留。
        const perMessage = new Map(streams.get(s.sessionId) ?? []);
        perMessage.set(s.assistantMessageId, {
          ...s,
          liveDelta: "",
          liveThinking: "",
          liveBlocks: [],
          liveRetry: null,
          liveUsage: null,
          liveContextWindow: 0,
          liveCompacting: false,
          firstTokenAt: null,
          // turn 开始即开表（工具空档由 tool 事件停/开）。
          burstStartedAt: Date.now(),
          generationMs: 0,
          pendingTools: [],
          turnCompletionTokens: 0,
          turnReasoningTokens: 0,
        });
        streams.set(s.sessionId, perMessage);
        return { streams };
      }),

    closeStream: (sessionId, assistantMessageId) =>
      flushingSet((state) => dropStream(state, sessionId, assistantMessageId)),

    __setDeltaFlushMs: (ms) => {
      flushLiveDeltasImpl();
      if (deltaTrailingTimer != null) {
        globalThis.clearTimeout(deltaTrailingTimer);
        deltaTrailingTimer = null;
      }
      deltaFlushMs = ms;
      // 换窗即换基线:测试会倒拨系统时间,旧基线若落在「未来」会让 leading 永不触发。
      lastDeltaFlushAt = Date.now();
    },

    appendLiveText: (sessionId, assistantMessageId, delta) => {
      // 只缓冲,不直接 set —— 窗口与 leading/trailing 见文件顶「delta 提交节流」。
      if (delta) bufferDelta(sessionId, assistantMessageId, delta, "");
    },

    appendLiveThinking: (sessionId, assistantMessageId, delta) => {
      if (delta) bufferDelta(sessionId, assistantMessageId, "", delta);
    },

    patchLiveUsage: (sessionId, assistantMessageId, usage) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) => {
          // 同值短路：所有 token 字段一致就不重建 Map，避免 zustand 触发多余重渲染。
          // 消息 id 也比一下 —— turn 内换 assistant 段（steer_consumed）时它会变。
          const prev = cur.liveUsage;
          const contextWindow = usage.contextWindow ?? 0;
          const nextContextWindow =
            contextWindow > 0 ? contextWindow : cur.liveContextWindow;
          if (
            prev &&
            prev.messageId === usage.messageId &&
            prev.promptTokens === usage.promptTokens &&
            prev.completionTokens === usage.completionTokens &&
            prev.cachedTokens === usage.cachedTokens &&
            prev.cacheCreationTokens === usage.cacheCreationTokens &&
            prev.reasoningTokens === usage.reasoningTokens &&
            prev.totalInputTokens === usage.totalInputTokens &&
            prev.contextWindow === usage.contextWindow &&
            cur.liveContextWindow === nextContextWindow
          ) {
            return null;
          }
          // 不停表：usage 是某次内部 API call 的收尾，模型紧接着就发工具调用或
          // 下一段正文。停表的唯一理由是工具开始执行（见 appendLiveToolUse）。
          return {
            ...cur,
            liveUsage: usage,
            liveContextWindow: nextContextWindow,
            turnCompletionTokens:
              cur.turnCompletionTokens + (usage.completionTokens ?? 0),
            turnReasoningTokens:
              cur.turnReasoningTokens + (usage.reasoningTokens ?? 0),
          };
        }),
      ),

    patchLiveContextWindow: (sessionId, assistantMessageId, contextWindow) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) =>
          contextWindow > 0 && cur.liveContextWindow !== contextWindow
            ? { ...cur, liveContextWindow: contextWindow }
            : null,
        ),
      ),

    setLiveCompacting: (sessionId, assistantMessageId, compacting) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) =>
          cur.liveCompacting === compacting
            ? null
            : { ...cur, liveCompacting: compacting },
        ),
      ),

    setLiveRetry: (sessionId, assistantMessageId, retry) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) => ({
          ...cur,
          liveRetry: retry,
        })),
      ),

    clearLiveRetry: (sessionId, assistantMessageId) => {
      // host 在每个 chunk/thinking/tool 事件前都会调它;没有重试提示在显示时它必须
      // 是纯空操作 —— 走 flushingSet 会每帧冲掉 delta 缓冲,让 90ms 合帧形同虚设。
      const showing =
        get().streams.get(sessionId)?.get(assistantMessageId)?.liveRetry !=
        null;
      if (!showing) return;
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) =>
          cur.liveRetry === null ? null : { ...cur, liveRetry: null },
        ),
      );
    },

    noteOutputActivity: (sessionId, assistantMessageId) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) =>
          cur.firstTokenAt == null ? noteFirstToken(cur, Date.now()) : null,
        ),
      ),

    appendLiveToolUse: (sessionId, assistantMessageId, block) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) => {
          if (isDuplicateNestedBlock(cur.liveBlocks, "tool_use", block))
            return null;
          // 内层（subagent 内部）工具不碰表 —— 派遣它的那个外层 Task 调用已经把表
          // 按住了，内层再加减一遍只会在孤儿帧上留下按死表的挂账。
          //
          // 停表前先兜底记一次首 token：工具调用摆在这里，模型显然早就在产出 token
          // 了。claudecode 有更早更准的 output_activity 事件，先到先得；没有等价帧的
          // 后端（codex / piagent）靠这一条（sess-3241）。
          const now = Date.now();
          const segment = flushLiveSegment(cur);
          const flushed =
            block.parentToolUseId || !block.toolUseId
              ? segment
              : suspendClock(
                  noteFirstToken(segment, now),
                  block.toolUseId,
                  now,
                );
          return {
            ...flushed,
            liveBlocks: appendToolUseBlock(flushed.liveBlocks, block),
          };
        }),
      ),

    appendLiveToolResult: (sessionId, assistantMessageId, block) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) => {
          if (isDuplicateNestedBlock(cur.liveBlocks, "tool_result", block))
            return null;
          // 工具跑完，模型要接着生成了 → 重新开表（并行工具全部回齐才真开）。
          const resumed =
            block.parentToolUseId || !block.toolUseId
              ? cur
              : resumeClock(cur, block.toolUseId, Date.now());
          return {
            // 故意不 flush liveDelta:tool_use→tool_result 之间通常没有用户可见的文字,
            // 把累积的 liveDelta 留给"下一段文字 + 下次 tool_use"那个 flush 时机。
            ...resumed,
            liveBlocks: appendToolResultBlock(resumed.liveBlocks, block),
          };
        }),
      ),

    appendLiveCompactBoundary: (sessionId, assistantMessageId, compact) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) => {
          const flushed = flushLiveSegment(cur);
          return {
            ...flushed,
            liveBlocks: appendCompactBoundaryBlock(flushed.liveBlocks, compact),
            // compact_boundary 到达 = 压缩流程结束 → 自动清 liveCompacting,
            // 不依赖 CLI 显式再推一帧 status:"" 清旗。
            liveCompacting: false,
          };
        }),
      ),

    appendLivePlanUpdate: (sessionId, assistantMessageId, text, canonical) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) => {
          const hasPlanPayload = text || canonical?.kind === "plan.update";
          const planText = hasPlanPayload
            ? (canonical?.planUpdate?.text ?? text)
            : text;
          if (!planText && canonical?.kind !== "plan.update") return null;
          const flushed = flushLiveSegment(cur);
          return {
            ...flushed,
            liveBlocks: upsertPlanBlock(
              flushed.liveBlocks,
              planText,
              canonical,
            ),
          };
        }),
      ),

    appendLiveAskUserQuestion: (
      sessionId,
      assistantMessageId,
      payload,
      canonical,
    ) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) => {
          if (!payload || !payload.requestId) return null;
          const flushed = flushLiveSegment(cur);
          return {
            ...flushed,
            liveBlocks: [
              ...flushed.liveBlocks,
              {
                type: "ask_user_question",
                askUserQuestion: payload,
                canonical,
              },
            ],
          };
        }),
      ),

    markAskUserQuestionAnswered: (
      sessionId,
      assistantMessageId,
      payload,
      canonical,
    ) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) => {
          const liveBlocks = markAskUserQuestionAnsweredBlocks(
            cur.liveBlocks,
            payload,
            canonical,
          );
          return liveBlocks ? { ...cur, liveBlocks } : null;
        }),
      ),

    appendLiveToolPermissionRequest: (
      sessionId,
      assistantMessageId,
      payload,
      canonical,
    ) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) => {
          if (!payload || !payload.requestId) return null;
          const flushed = flushLiveSegment(cur);
          return {
            ...flushed,
            liveBlocks: appendToolPermissionRequestBlock(
              flushed.liveBlocks,
              payload,
              canonical,
            ),
          };
        }),
      ),

    markToolPermissionResolved: (
      sessionId,
      assistantMessageId,
      payload,
      canonical,
    ) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) => {
          const liveBlocks = markToolPermissionResolvedBlocks(
            cur.liveBlocks,
            payload,
            canonical,
          );
          return liveBlocks ? { ...cur, liveBlocks } : null;
        }),
      ),

    appendLiveToolApproval: (sessionId, assistantMessageId, payload) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) => {
          if (!payload || !payload.requestId) return null;
          const flushed = flushLiveSegment(cur);
          return {
            ...flushed,
            liveBlocks: appendToolApprovalBlock(flushed.liveBlocks, payload),
          };
        }),
      ),

    markToolApprovalResolved: (sessionId, assistantMessageId, payload) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) => {
          const liveBlocks = markToolApprovalResolvedBlocks(
            cur.liveBlocks,
            payload,
          );
          return liveBlocks ? { ...cur, liveBlocks } : null;
        }),
      ),

    appendLivePluginPage: (sessionId, assistantMessageId, payload) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) => {
          if (!payload) return null;
          const flushed = flushLiveSegment(cur);
          return {
            ...flushed,
            liveBlocks: appendPluginPageBlock(flushed.liveBlocks, payload),
          };
        }),
      ),

    appendLiveNotice: (sessionId, assistantMessageId, notice) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) => {
          const flushed = flushLiveSegment(cur);
          return { ...flushed, liveBlocks: [...flushed.liveBlocks, notice] };
        }),
      ),

    appendLivePluginNotice: (sessionId, assistantMessageId, payload) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) => {
          if (!payload) return null;
          const flushed = flushLiveSegment(cur);
          return {
            ...flushed,
            liveBlocks: appendPluginNoticeBlock(flushed.liveBlocks, payload),
          };
        }),
      ),

    appendLiveExecApproval: (sessionId, assistantMessageId, payload) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) => {
          if (!payload?.id) return null;
          const existingIdx = findLastBlockIndex(
            cur.liveBlocks,
            (block) =>
              block.type === "exec_approval" &&
              block.execApproval?.id === payload.id,
          );
          // 只有真的要追加新卡片(找不到既有条目)才 flush:更新既有卡片状态不该把
          // 尚未流完的正文提前冻结成 block。
          const base = existingIdx >= 0 ? cur : flushLiveSegment(cur);
          const liveBlocks = upsertExecApprovalBlock(base.liveBlocks, payload);
          return liveBlocks ? { ...base, liveBlocks } : null;
        }),
      ),

    markExecApprovalResolved: (sessionId, assistantMessageId, payload) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) => {
          const liveBlocks = markExecApprovalResolvedBlocks(
            cur.liveBlocks,
            payload,
          );
          return liveBlocks ? { ...cur, liveBlocks } : null;
        }),
      ),

    mergeSubagentMeta: (sessionId, assistantMessageId, toolUseId, meta) =>
      flushingSet((state) =>
        updateStream(state, sessionId, assistantMessageId, (cur) => {
          const liveBlocks = mergeSubagentMetaBlocks(
            cur.liveBlocks,
            toolUseId,
            meta,
          );
          return liveBlocks ? { ...cur, liveBlocks } : null;
        }),
      ),

    applyLiveSnapshot: (sessionId, assistantMessageId, event) => {
      const snapshot = event.liveSnapshot;
      if (!snapshot || !get().streams.get(sessionId)?.has(assistantMessageId)) {
        return;
      }
      const row = event.assistantMessage;
      const messageId = row?.id ?? assistantMessageId;
      if (messageId !== assistantMessageId) {
        // 换行的事件发在订阅之前,没收到:按收到它处理 —— 流挪到新的一行,转录重取。
        get().consumeSteer(sessionId, assistantMessageId, {
          kind: "steer_consumed",
          assistantMessage: row,
        });
      }
      // 缓冲里还没落表的文字都在快照之前、已含在里面:flushingSet 先让它们落下,再整体替换。
      flushingSet((state) =>
        updateStream(state, sessionId, messageId, (cur) => ({
          ...cur,
          liveBlocks: collapsePlanUpdateBlocks(snapshot.blocks),
          liveDelta: snapshot.text ?? "",
          liveThinking: snapshot.thinking ?? "",
          startsEmpty: true,
          needsSnapshot: false,
        })),
      );
    },

    finishStream: (sessionId, assistantMessageId, event) =>
      flushingSet((state) => {
        const next = dropStream(state, sessionId, assistantMessageId);
        // 应用级终态已经收过口、流也不在了：这一轮自己的流后到的终态不再收一次。
        if (next === state && turnEnded(state, sessionId, assistantMessageId)) {
          return state;
        }
        // 出错或被停下收场:还在路上的那条消息不能自己开启新的一轮。只有本会话再没有别的
        // 一轮在跑时才算;后台 subagent 活动流不是一轮(LiveStream.background):它还开着
        // 不耽误,它收尾也不算一轮结束。
        const finished = streamForMessage(state, sessionId, assistantMessageId);
        if (
          !finished?.background &&
          !primaryTurnStream(sessionStreamMap(next, sessionId))
        ) {
          settleQueueAtTurnEnd(sessionId, event.kind);
        }
        useSessionStatusStore
          .getState()
          .bumpDone(sessionId, event as DoneEvent, {
            background: finished?.background,
          });
        return next;
      }),

    endTurn: (event) => {
      const { sessionId, launchMessageId } = event;
      if (!launchMessageId) return;
      // 插话分段会换掉流挂的消息 id，流名不变：漏掉分段事件时靠它认出是同一轮。
      const turns = Array.from(
        get().streams.get(sessionId)?.values() ?? [],
      ).filter((s) => !s.background);
      const live = turns.find(
        (s) =>
          s.assistantMessageId === launchMessageId || s.name === event.stream,
      );
      const status = useSessionStatusStore.getState();
      // 更新的一轮已经结束：这是一条迟到的旧终态。
      const newerEnded = Array.from(get().endedTurns.get(sessionId) ?? []).some(
        (id) => id > launchMessageId,
      );
      // 收过口了：同一条终态又来一遍，或这一轮自己的流上的终态（带着收尾的行）已经收到。
      const lastDone = status.statuses.get(sessionId)?.lastDoneEvent as
        | { message?: { id?: number } }
        | null
        | undefined;
      const handled =
        turnEnded(get(), sessionId, launchMessageId) ||
        lastDone?.message?.id === launchMessageId;
      set((state) => ({
        endedTurns: [launchMessageId, live?.assistantMessageId].reduce<
          State["endedTurns"]
        >(
          (ended, id) => (id ? markTurnEnded(ended, sessionId, id) : ended),
          state.endedTurns,
        ),
      }));
      if (live) {
        get().finishStream(sessionId, live.assistantMessageId, event);
      } else if (!handled) {
        if (turns.length === 0 && !newerEnded) {
          settleQueueAtTurnEnd(sessionId, event.kind);
        }
        status.bumpDone(sessionId, event as DoneEvent);
      }

      // 还有别的轮在跑，或是迟到的旧终态：会话状态不归它写。
      if (turns.some((s) => s !== live) || (!live && newerEnded)) return;
      status.clearUnsavedTurn(sessionId);
      if (event.sessionStatus) {
        status.upsert(sessionId, {
          agentStatus: event.sessionStatus.agentStatus as AgentStatus,
          needsAttention: event.sessionStatus.needsAttention,
          permissionMode: status.statuses.get(sessionId)?.permissionMode,
          ...sessionWorkOf(event.sessionStatus),
        });
      }
    },

    consumeSteer: (sessionId, assistantMessageId, event) =>
      flushingSet((state) => {
        const perMessage = state.streams.get(sessionId);
        const cur = perMessage?.get(assistantMessageId);
        let streams = state.streams;
        if (perMessage && cur) {
          // steer 把本轮切到新的 assistant 占位 → 换 key 重挂,内容清零重来。
          const nextId = event.assistantMessage?.id ?? cur.assistantMessageId;
          const nextPerMessage = new Map(perMessage);
          nextPerMessage.delete(assistantMessageId);
          nextPerMessage.set(nextId, {
            ...cur,
            assistantMessageId: nextId,
            streamStartedAt: Date.now(),
            // 换到的是刚建出的一行:正文从空的开始,也从头看着,不需要快照。
            ...(event.assistantMessage
              ? { startsEmpty: true, needsSnapshot: false }
              : {}),
            liveDelta: "",
            liveThinking: "",
            liveBlocks: [],
            liveRetry: null,
            // 新 assistant 段开始 → 清掉上一段的 compacting chip。
            liveCompacting: false,
            firstTokenAt: null,
            // 新 assistant 段开始 → 计时重新开走。
            burstStartedAt: Date.now(),
            generationMs: 0,
            pendingTools: [],
            turnCompletionTokens: 0,
            turnReasoningTokens: 0,
          });
          streams = new Map(state.streams);
          streams.set(sessionId, nextPerMessage);
        }

        useMessageQueueStore
          .getState()
          .update(sessionId, (queue) =>
            noteDelivered(queue, event.queuedIds ?? []),
          );

        useSessionStatusStore
          .getState()
          .bumpDone(sessionId, event as DoneEvent);
        return { streams };
      }),
  };
});

// ── 会话级块集合的订阅 ──────────────────────────────────────────────────────────
//
// 后台任务 / 任务进度 / 「变更」页是**会话级**视图,要的只是本会话全部在流的块集合。
// 直接订阅整张 per-message Map 的话,每个文字 delta 都换一次 Map 身份,派生就跟着
// 每帧全量重扫。liveBlocks 数组只在块边界(工具 / 计划 / 审批 / 压缩 …)换身份,
// 文字 delta 原样保留它 —— 于是按「每条流的 liveBlocks 身份列表」浅比即可。
const EMPTY_BLOCK_LISTS: ChatBlockData[][] = [];
const EMPTY_LIVE_BLOCKS: ChatBlockData[] = [];

/** useSessionLiveBlocks 取本会话全部在流的 liveBlocks 拍平;只在块集合变化时换身份。 */
export function useSessionLiveBlocks(sessionId: number): ChatBlockData[] {
  const lists = useChatStreamsStore(
    useShallow((s): ChatBlockData[][] => {
      const perMessage = sessionId ? s.streams.get(sessionId) : undefined;
      if (!perMessage || perMessage.size === 0) return EMPTY_BLOCK_LISTS;
      return Array.from(perMessage.values(), (stream) => stream.liveBlocks);
    }),
  );
  return useMemo(
    () => (lists.length === 0 ? EMPTY_LIVE_BLOCKS : lists.flat()),
    [lists],
  );
}

// ── 原先住在本文件里的那些名字,在这里再导出一次 ──────────────────────────────
//
// 25 个消费者一直从 "@/stores/chat-streams-store" 取这些类型与取值函数。拆文件换的是
// 文件布局,不是 import 路径 —— 让 25 处调用方跟着改,是把搬运的成本转嫁给读者。
//
// 只再导出**本来就导出**的那些:`State` / `Actions` / `LiveToolUseInput` 从前是模块私有的,
// 现在仍只被本文件与 chat-streams/ 内部用。
export type {
  ChatBlockData,
  ChatBlockSubagentData,
  ExecApprovalData,
  LiveStream,
  RetryNotice,
  ToolApprovalData,
} from "./chat-streams/types";
export {
  hasSessionStream,
  primaryStream,
  primaryTurnStream,
  sessionStreamMap,
  streamForMessage,
  turnEnded,
} from "./chat-streams/live";
