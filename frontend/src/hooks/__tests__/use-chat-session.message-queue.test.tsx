import { act, renderHook, waitFor } from "@testing-library/react";
import {
  addSending,
  applyQueueSnapshot,
  queueView,
  settleSending,
} from "@agentre-hub/agentre-ui";
import { beforeEach, describe, expect, it, vi } from "vitest";

import {
  queueEntry,
  queueSnapshot,
  showQueue,
} from "@/__tests__/helpers/message-queue";
import { useChatStreamsStore } from "@/stores/chat-streams-store";
import {
  messageQueueStore,
  queuedIdsOf,
  useMessageQueueStore,
} from "@/stores/message-queue-store";
import { useSessionConnStore } from "@/stores/session-conn-store";

import { useChatSession } from "../use-chat-session";

const api = vi.hoisted(() => ({
  LoadChatSession: vi.fn(),
  LoadChatMessageBlocks: vi.fn(),
  LoadChatSessionBlocksByType: vi.fn(),
}));
vi.mock("../../../wailsjs/go/app/App", () => api);

const SID = 42;

const userRow = (seq: number, text: string) => ({
  id: seq,
  sessionId: SID,
  role: "user",
  seq,
  blocks: [{ type: "text", text }],
});

function serve(over: { messages?: unknown[]; messageQueue?: unknown } = {}) {
  api.LoadChatSession.mockResolvedValue({
    session: { id: SID, agentId: 1, agentStatus: "idle" },
    messages: [],
    ...over,
  });
}

const view = () => queueView(messageQueueStore(SID).get());

beforeEach(() => {
  useMessageQueueStore.getState().__reset();
  useSessionConnStore.getState().__reset();
  useChatStreamsStore.setState({ streams: new Map() });
  api.LoadChatSession.mockReset();
});

describe("useChatSession · queued messages", () => {
  it("Given the window was reloaded, When the session loads, Then what waits on the host and what was not sent come back", async () => {
    serve({
      messageQueue: queueSnapshot({
        queued: [queueEntry("a")],
        undelivered: [queueEntry("b")],
      }),
    });
    renderHook(() => useChatSession(SID));

    await waitFor(() => expect(queuedIdsOf(SID)).toEqual(["a"]));
    expect(view().undelivered.map((q) => q.id)).toEqual(["b"]);
  });

  it("Given a newer queue arrived while the session was loading, Then the reply does not bring the old one back", async () => {
    const old = queueSnapshot({ queued: [queueEntry("a")] });
    showQueue(SID, { queued: [queueEntry("b")] });
    serve({ messageQueue: old });

    const { result } = renderHook(() => useChatSession(SID));

    await waitFor(() => expect(result.current.session).not.toBeNull());
    expect(queuedIdsOf(SID)).toEqual(["b"]);
  });

  it("Given a message's answer was lost and the host has not been back since, When the session reloads, Then it is not called undelivered until the host is back", async () => {
    showQueue(SID, {});
    messageQueueStore(SID).update((queue) =>
      settleSending(
        addSending(queue, { id: "m", text: "hello", images: [], afterSeq: 1 }),
        "m",
        "lost",
      ),
    );
    const { snapshot } = messageQueueStore(SID).get();
    serve({
      messages: [userRow(1, "hi")],
      // The backend does not vouch for a queue it could not check.
      messageQueue: { hostRunId: "", revision: 0, queued: [], undelivered: [] },
    });
    const { result } = renderHook(() => useChatSession(SID));
    await waitFor(() => expect(result.current.session).not.toBeNull());
    await act(() => result.current.reload());

    expect(queuedIdsOf(SID)).toEqual(["m"]);
    expect(view().undelivered).toEqual([]);

    await act(async () =>
      messageQueueStore(SID).update((queue) =>
        applyQueueSnapshot(queue, snapshot!),
      ),
    );
    await waitFor(() =>
      expect(view().undelivered.map((q) => q.id)).toEqual(["m"]),
    );
  });

  describe("Given the device running the session restarted", () => {
    const listThenRestart = () => {
      messageQueueStore(SID).update((queue) =>
        addSending(queue, { id: "m", text: "hello", images: [], afterSeq: 1 }),
      );
      showQueue(SID, { queued: [queueEntry("m", { text: "hello" })] });
      return () => showQueue(SID, { hostRunId: "run-2" });
    };

    it.each([
      ["not in the conversation", [userRow(1, "hello")], ["m"]],
      ["in the conversation", [userRow(1, "hi"), userRow(2, "hello")], []],
    ])(
      "When this page's message is %s, Then only a message that is not there is undelivered",
      async (_name, messages, undelivered) => {
        serve();
        const restart = listThenRestart();
        const { result } = renderHook(() => useChatSession(SID));
        await waitFor(() => expect(result.current.session).not.toBeNull());

        serve({ messages });
        await act(async () => restart());

        await waitFor(() => expect(queuedIdsOf(SID)).toEqual([]));
        expect(view().undelivered.map((q) => q.id)).toEqual(undelivered);
      },
    );

    it("When the connection is still being restored, Then nothing is decided until it is back", async () => {
      serve();
      const restart = listThenRestart();
      const { result } = renderHook(() => useChatSession(SID));
      await waitFor(() => expect(result.current.session).not.toBeNull());
      act(() =>
        useSessionConnStore.getState().setConnState(SID, "reconnecting"),
      );

      await act(async () => restart());
      await act(() => result.current.reload());
      expect(queuedIdsOf(SID)).toEqual(["m"]);

      await act(async () =>
        useSessionConnStore.getState().setConnState(SID, "connected"),
      );
      await waitFor(() =>
        expect(view().undelivered.map((q) => q.id)).toEqual(["m"]),
      );
    });
  });
});
