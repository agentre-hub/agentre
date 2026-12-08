// 面板级的流订阅:只取「这个会话此刻有没有一轮在跑」那几项粗粒度读数。
//
// 文字 delta(liveDelta / liveThinking)每 90ms 落一次 store,面板若订阅整条流就会随
// 每次落库把头部、工具窗外壳、composer 外围整片重渲染一遍 —— 而真正在变的只有转录区
// 里那几行。流式正文由 LiveChatTranscript 自己订阅;这里的选择器只返回文字 delta 不会
// 改变的值(浅比相等就不触发重渲染)。

import type { ChatStreamUsage } from "@/hooks/use-chat-stream";
import {
  primaryTurnStream,
  useChatStreamsStore,
  type ChatBlockData,
} from "@/stores/chat-streams-store";
import { useShallow } from "zustand/react/shallow";

export type PanelStreamSummary = {
  /** 有一轮(非后台活动流)在跑。 */
  streaming: boolean;
  /** 主轮次流的读数(usage 事件 / runtime_status 驱动,不随文字 delta 变)。 */
  liveUsage: ChatStreamUsage | null;
  liveContextWindow: number;
  liveCompacting: boolean;
};

/** 本会话主轮次流的会话级读数;文字 delta 不改变返回值。 */
export function usePanelStreamSummary(sessionId: number): PanelStreamSummary {
  return useChatStreamsStore(
    useShallow((s): PanelStreamSummary => {
      const cur = primaryTurnStream(
        sessionId ? s.streams.get(sessionId) : undefined,
      );
      return {
        streaming: cur !== null,
        liveUsage: cur?.liveUsage ?? null,
        liveContextWindow: cur?.liveContextWindow ?? 0,
        liveCompacting: cur?.liveCompacting ?? false,
      };
    }),
  );
}

const NO_LIVE_BLOCKS: ReadonlyMap<number, ChatBlockData[]> = new Map();

/**
 * 本会话每条在流各自的 liveBlocks,按 assistant 消息 id 索引(含后台活动流)。块集合只在
 * 工具 / 审批 / 提问这类事件时变,文字 delta 不动它;Map 按条目浅比,内容不变就沿用上一份。
 */
export function useLiveBlocksByMessage(
  sessionId: number,
): ReadonlyMap<number, ChatBlockData[]> {
  return useChatStreamsStore(
    useShallow((s): ReadonlyMap<number, ChatBlockData[]> => {
      const perMessage = sessionId ? s.streams.get(sessionId) : undefined;
      if (!perMessage || perMessage.size === 0) return NO_LIVE_BLOCKS;
      return new Map(
        Array.from(perMessage, ([id, stream]) => [id, stream.liveBlocks]),
      );
    }),
  );
}
