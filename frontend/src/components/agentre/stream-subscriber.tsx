import { useEffect, useRef } from "react";

import { useChatStream } from "@/hooks/use-chat-stream";

type ChatStreamEvent = Parameters<Parameters<typeof useChatStream>[1]>[0];

// StreamSubscriber 是一个不可见的"订阅器"：把单个 Wails 事件流的生命周期
// （EventsOn / EventsOff）绑在自己 mount / unmount 上。
// ChatPage 用一组 <StreamSubscriber key={sessionId} ... /> 来并行订阅多个会话的流，
// 切会话不会丢订阅；某条流 done/closed 时把对应 entry 从父端 Map 删掉即可自动 EventsOff。
export function StreamSubscriber({
  streamName,
  onEvent,
  onSubscribed,
}: {
  streamName: string;
  onEvent: (ev: ChatStreamEvent) => void;
  /** 每次订阅上 streamName 之后调一次；此后的事件都收得到。 */
  onSubscribed?: () => void;
}): null {
  useChatStream(streamName, onEvent);
  const onSubscribedRef = useRef(onSubscribed);
  useEffect(() => {
    onSubscribedRef.current = onSubscribed;
  }, [onSubscribed]);
  // 声明在 useChatStream 之后，同一次提交里就排在它的 EventsOn 之后执行。
  useEffect(() => {
    onSubscribedRef.current?.();
  }, [streamName]);
  return null;
}
