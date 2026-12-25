/**
 * queued-turn.test.tsx — 引擎为排着的消息自己开的一轮（autonomous_started 带 queuedIds），
 * 在前端就是用户的一轮：提问先于回复、排队条收掉它回答的那几条，还等着的留着。
 */
import { queueView } from "@agentre-hub/agentre-ui";
import { act, renderHook } from "@testing-library/react";
import * as React from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const bus = vi.hoisted(() => ({
  handlers: new Map<string, (ev: unknown) => void>(),
}));
vi.mock("../../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: (name: string, handler: (ev: unknown) => void) => {
    bus.handlers.set(name, handler);
    return () => bus.handlers.delete(name);
  },
  EventsOff: vi.fn(),
}));

import { queueEntry, showQueue } from "@/__tests__/helpers/message-queue";
import { useChatStreamsStore } from "@/stores/chat-streams-store";
import {
  messageQueueStore,
  queuedIdsOf,
  useMessageQueueStore,
} from "@/stores/message-queue-store";

import type { chat_svc } from "../../../../../wailsjs/go/models";

import { useAutonomousTurnEvents } from "../use-autonomous-turn-events";

const SID = 42;

function message(id: number, role: string, text = "") {
  return {
    id,
    sessionId: SID,
    role,
    blocks: text ? [{ type: "text", text }] : [],
  } as unknown as chat_svc.ChatMessage;
}

function setup() {
  return renderHook(() => {
    const [messages, setMessages] = React.useState<chat_svc.ChatMessage[]>([
      message(1, "user", "hi"),
      message(2, "assistant", "first"),
    ]);
    const openStream = useChatStreamsStore((s) => s.openStream);
    useAutonomousTurnEvents({
      sessionId: SID,
      openStream,
      setMessages,
      setNotice: vi.fn(),
    });
    return messages;
  });
}

const started = {
  kind: "autonomous_started",
  stream: "chat:event:42:4",
  queuedIds: ["a"],
  userMessages: [message(3, "user", "a")],
  assistantMessage: message(4, "assistant"),
};

function emit(ev: unknown) {
  act(() => bus.handlers.get(`chat:autonomous:${SID}`)?.(ev));
}

beforeEach(() => {
  bus.handlers.clear();
  useMessageQueueStore.getState().__reset();
  useChatStreamsStore.setState({ streams: new Map() });
});

describe("a turn the engine opens for queued messages", () => {
  it("shows the question before the reply and only takes its own messages off the queue", () => {
    showQueue(SID, { queued: [queueEntry("a"), queueEntry("b")] });
    const { result } = setup();

    emit(started);

    expect(result.current.map((m) => m.id)).toEqual([1, 2, 3, 4]);
    expect(queuedIdsOf(SID)).toEqual(["b"]);
    expect(useChatStreamsStore.getState().streams.get(SID)?.has(4)).toBe(true);
  });

  it("clears a message that was already listed as undelivered", () => {
    showQueue(SID, { undelivered: [queueEntry("a")] });
    setup();

    emit(started);

    expect(queueView(messageQueueStore(SID).get()).undelivered).toEqual([]);
  });

  it("leaves the queue alone for a background-task turn", () => {
    showQueue(SID, { queued: [queueEntry("a")] });
    setup();

    emit({ ...started, queuedIds: undefined, userMessages: undefined });

    expect(queuedIdsOf(SID)).toEqual(["a"]);
  });
});
