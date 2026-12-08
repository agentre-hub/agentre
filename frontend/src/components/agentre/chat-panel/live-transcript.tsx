// LiveChatTranscript:转录区外面那一层流订阅。
//
// 文字 delta 每次落 store 时,真正变的只有转录区里的在流行。面板(头部 / 工具窗外壳 /
// composer)只订阅粗粒度读数(见 use-panel-stream-summary),逐帧的流式正文由这一层自己
// 订阅、摊成「assistant 消息 id → 流式内容」喂给 ChatTranscript —— 于是每个 delta 只
// 重渲染这一层与它下面的行。
//
// 贴底跟随原本挂在面板的 liveRevision 上(面板随每个 delta 重渲染,effect 跟着跑);
// 面板不再重渲染之后,改由这一层在新内容提交进 DOM 后调 onLiveContentCommitted
// (= useTranscriptScroll 的 followLiveContent),每个 delta 一次。

import * as React from "react";

import {
  useChatStreamsStore,
  type LiveStream,
} from "@/stores/chat-streams-store";

import { ChatTranscript, type ChatTranscriptHandle } from "../chat";
import { liveContentByMessageId } from "./stream-view";

type SessionStreams = Map<number, LiveStream>;

// 本会话在流的 assistantMessageId 集合，编码成原始值，只在流起停时变化。
function streamIdsKey(streams: SessionStreams | undefined): string {
  return streams ? Array.from(streams.keys()).join(",") : "";
}

/**
 * 本会话的全部在流。活动 tab 逐帧订阅；非活动 tab 只订阅「有哪些流」(起停)这一粗粒度
 * 变化,流内容(文字 delta 等)不触发重渲染 —— 它此刻看不见,读的是起停那一刻的快照。
 * 重新激活时换回逐帧订阅,那一帧直接读到 store 里的最新内容。
 */
function usePanelSessionStreams(
  sessionId: number,
  active: boolean,
): SessionStreams | null {
  const live = useChatStreamsStore((s) =>
    active && sessionId ? (s.streams.get(sessionId) ?? null) : null,
  );
  const idsKey = useChatStreamsStore((s) =>
    sessionId ? streamIdsKey(s.streams.get(sessionId)) : "",
  );
  const snapshot = React.useMemo(
    () =>
      !active && sessionId
        ? (useChatStreamsStore.getState().streams.get(sessionId) ?? null)
        : null,
    // idsKey 只作重取信号：流起停时重新拍一张快照。
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [active, sessionId, idsKey],
  );
  return active ? live : snapshot;
}

type LiveChatTranscriptProps = Omit<
  React.ComponentPropsWithoutRef<typeof ChatTranscript>,
  "liveByMessageId"
> & {
  /** 订阅哪个会话的在流(面板的 sessionId;新会话态为 0)。 */
  liveSessionId: number;
  /** 面板是否是前台 tab;非前台只跟流的起停,不跟内容。 */
  liveActive: boolean;
  /** 流式内容提交进 DOM 之后调一次(每个 delta 一次),用来推进贴底跟随。 */
  onLiveContentCommitted: () => void;
};

export const LiveChatTranscript = React.forwardRef<
  ChatTranscriptHandle,
  LiveChatTranscriptProps
>(function LiveChatTranscript(
  { liveSessionId, liveActive, onLiveContentCommitted, ...transcriptProps },
  ref,
) {
  const sessionStreams = usePanelSessionStreams(liveSessionId, liveActive);
  // 逐条 assistant 消息的流式内容表 —— 多条流并存时各渲各的。不能只喂主流:后台任务
  // 完成的自主续轮与用户轮会重叠,只喂一条会让另一条瞬间掉回持久化态(用户可见症状:
  // 「已输出内容清空回退」,sess-1950)。
  const liveByMessageId = React.useMemo(
    () => liveContentByMessageId(sessionStreams),
    [sessionStreams],
  );
  // 回调放 ref:它的身份变化不该额外触发一次跟随,只有流式内容变才算。
  const committedRef = React.useRef(onLiveContentCommitted);
  React.useLayoutEffect(() => {
    committedRef.current = onLiveContentCommitted;
  });
  // 子树(ChatTranscript 与它的行)的 layout effect 先于这里跑:到这一步新内容已在 DOM
  // 里,滚动容器的 scrollHeight 是新的。
  React.useLayoutEffect(() => {
    committedRef.current();
  }, [liveByMessageId]);

  return (
    <ChatTranscript
      ref={ref}
      {...transcriptProps}
      liveByMessageId={liveByMessageId}
    />
  );
});
