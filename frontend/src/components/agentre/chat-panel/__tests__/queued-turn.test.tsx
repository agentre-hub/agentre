/**
 * queued-turn.test.tsx — 引擎为排着的消息自己开的一轮（autonomous_started 带 queuedIds），
 * 在前端就是用户的一轮：提问先于回复、排队条收掉它回答的那几条，还等着的留着。
 */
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

import { useChatStreamsStore } from "@/stores/chat-streams-store";
import { useQueuedMessagesStore } from "@/stores/queued-messages-store";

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

function queued(id: string) {
  return { id, text: id, status: "queued", cancellable: true } as never;
}

function queueIds() {
  const { queuedBySession } = useQueuedMessagesStore.getState();
  return (queuedBySession.get(SID)?.items ?? []).map((item) => item.id);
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
  useQueuedMessagesStore.getState().__reset();
  useChatStreamsStore.setState({ streams: new Map() });
});

describe("a turn the engine opens for queued messages", () => {
  it("shows the question before the reply and only takes its own messages off the queue", () => {
    const { append } = useQueuedMessagesStore.getState();
    append(SID, queued("a"));
    append(SID, queued("b"));
    const { result } = setup();

    emit(started);

    expect(result.current.map((m) => m.id)).toEqual([1, 2, 3, 4]);
    expect(queueIds()).toEqual(["b"]);
    expect(useChatStreamsStore.getState().streams.get(SID)?.has(4)).toBe(true);
  });

  it("clears a message that was already handed back as undelivered", () => {
    const { append, settleTurn } = useQueuedMessagesStore.getState();
    append(SID, queued("a"));
    settleTurn(SID, false);
    expect(
      useQueuedMessagesStore.getState().droppedBySession.get(SID),
    ).toHaveLength(1);
    setup();

    emit(started);

    expect(useQueuedMessagesStore.getState().droppedBySession.size).toBe(0);
  });

  it("leaves the queue alone for a background-task turn", () => {
    useQueuedMessagesStore.getState().append(SID, queued("a"));
    setup();

    emit({ ...started, queuedIds: undefined, userMessages: undefined });

    expect(queueIds()).toEqual(["a"]);
  });
});
