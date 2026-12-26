import type {
  MessageQueueEntry,
  MessageQueueSnapshot,
} from "@agentre-hub/agentre-ui";
import { applyQueueSnapshot } from "@agentre-hub/agentre-ui";

import {
  useMessageQueueStore,
  type QueueKey,
} from "@/stores/message-queue-store";

/** 执行端快照里的一条，默认还等得到、撤得回。 */
export function queueEntry(
  id: string,
  over: Partial<MessageQueueEntry> = {},
): MessageQueueEntry {
  return {
    id,
    text: id,
    imageCount: 0,
    source: {},
    mode: "insert",
    state: "waiting_step",
    cancellable: true,
    canSendNow: true,
    canSwitchMode: true,
    nowKeepsCommands: true,
    imagesBlockInsert: false,
    ...over,
  };
}

let revision = 0;

export function queueSnapshot(
  over: Partial<MessageQueueSnapshot> = {},
): MessageQueueSnapshot {
  return {
    hostRunId: "run-1",
    revision: ++revision,
    queued: [],
    undelivered: [],
    ...over,
  };
}

/** 执行端发来一份新的快照。 */
export function showQueue(
  key: QueueKey,
  over: Partial<MessageQueueSnapshot> = {},
): void {
  const snapshot = queueSnapshot(over);
  useMessageQueueStore
    .getState()
    .update(key, (state) => applyQueueSnapshot(state, snapshot));
}
