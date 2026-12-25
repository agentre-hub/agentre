import { useEffect, useRef } from "react";

import {
  claimsToSettle,
  noteReconnected,
  type MessageQueueState,
} from "./message-queue";
import type {
  MessageQueueActions,
  MessageQueueStore,
} from "./message-queue-actions";
import type { SteerDraft } from "./steer-queue";

/**
 * 断线时点过撤回、恢复而没有应答的，接上执行端之后自动了结（规则见 `claimsToSettle`）。每个
 * 显示排队条的地方接一次；几处同时显示同一条会话时，内容也只交回一次。
 */
export function useUnansweredClaims({
  queue,
  store,
  connected,
  actions,
  giveBack,
}: {
  queue: MessageQueueState;
  store: MessageQueueStore;
  /** 连着，而且这条会话已经接上。 */
  connected: boolean;
  /** 按这一刻的连接建一份动作。 */
  actions: () => MessageQueueActions;
  /** 把要回来的内容放进这条会话的草稿；应答到时用户可能已经在看别的会话。 */
  giveBack: (draft: SteerDraft) => void;
}): void {
  const wasConnected = useRef(false);
  useEffect(() => {
    if (connected && !wasConnected.current) store.update(noteReconnected);
    wasConnected.current = connected;
  }, [connected, store]);

  // 开始要的那一刻就不再算在 `claimsToSettle` 里，每次渲染都跑也只要一次。
  useEffect(() => {
    if (connected && claimsToSettle(queue).length > 0) {
      void actions().settleClaims(giveBack);
    }
  });
}
