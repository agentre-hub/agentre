import {
  queueView,
  type MessageQueueViewer,
  type QueuedItem,
} from "@agentre-hub/agentre-ui";
import { useMemo } from "react";

import { useMessageQueue, type QueueKey } from "@/stores/message-queue-store";

import {
  useLocalDeviceFingerprint,
  useResolveSourceDeviceName,
} from "./use-source-device";

/**
 * 一条会话的排队条要画的两份；不是从这台设备发出的带着来源。看别的设备上的会话时传执行端
 * `host`。
 */
export function useMessageQueueView(
  key: QueueKey,
  host?: MessageQueueViewer["host"],
): {
  queued: QueuedItem[];
  undelivered: QueuedItem[];
} {
  const queue = useMessageQueue(key);
  const localFingerprint = useLocalDeviceFingerprint();
  const resolveDeviceName = useResolveSourceDeviceName();
  const viewer = useMemo<MessageQueueViewer>(
    () => ({ localFingerprint, resolveDeviceName, host }),
    [localFingerprint, resolveDeviceName, host],
  );
  return useMemo(() => queueView(queue, viewer), [queue, viewer]);
}
