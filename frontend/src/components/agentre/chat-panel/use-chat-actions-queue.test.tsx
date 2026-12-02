import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { useQueuedMessagesStore } from "@/stores/queued-messages-store";

import { useChatActions } from "./use-chat-actions";

const api = vi.hoisted(() => ({
  cancel: vi.fn(),
  compact: vi.fn(),
  enqueue: vi.fn(),
  send: vi.fn(),
}));
vi.mock("../../../../wailsjs/go/app/App", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  CancelQueuedChatMessage: api.cancel,
  CompactChatSession: api.compact,
  EnqueueChatMessage: api.enqueue,
  SendChatMessage: api.send,
}));

function renderActions(overrides: { supportsCompactRPC?: boolean } = {}) {
  const setNotice = vi.fn();
  const composer = { appendDraft: vi.fn(), restoreDraft: vi.fn() };
  const hook = renderHook(() =>
    useChatActions({
      sessionId: 42,
      session: null,
      setMessages: vi.fn(),
      reloadSession: vi.fn(() => Promise.resolve()),
      openStream: vi.fn(),
      followTranscriptBottom: vi.fn(),
      composerRef: { current: composer as never },
      setSendInFlight: vi.fn(),
      setNotice,
      streaming: true,
      canStop: true,
      activeBackendType: "codex",
      canSteer: true,
      isModeSwitchable: false,
      permissionModeValue: "",
      supportsImageInput: true,
      supportsCompactRPC: overrides.supportsCompactRPC ?? true,
      newSessionTarget: null,
      execDevice: "",
      engineProfileId: 0,
      providerKey: "",
      modelKey: "",
      reasoningEffort: "",
      recordDraftTarget: vi.fn(),
      editing: false,
      confirmEdit: vi.fn(),
    }),
  );
  return { ...hook, setNotice, composer };
}

const queue = () => useQueuedMessagesStore.getState();

function dropTwo() {
  queue().append(42, { id: "a", text: "first", cancellable: true });
  queue().append(42, { id: "b", text: "second", cancellable: false });
  queue().settleTurn(42, false);
}

beforeEach(() => {
  queue().__reset();
  Object.values(api).forEach((fn) => fn.mockReset());
});

describe("useChatActions · undelivered messages", () => {
  it("Given undelivered messages, When they are restored, Then the backend copies are withdrawn before the text reaches the composer", async () => {
    dropTwo();
    api.cancel.mockImplementation(
      async ({ queuedId }: { queuedId: string }) => ({ removed: [queuedId] }),
    );
    const { result, composer } = renderActions();

    await act(() => result.current.doSettleDropped(true));

    expect(api.cancel.mock.calls.map(([req]) => req)).toEqual([
      { sessionId: 42, queuedId: "a" },
      { sessionId: 42, queuedId: "b" },
    ]);
    expect(composer.appendDraft).toHaveBeenCalledExactlyOnceWith(
      "first\n\nsecond",
    );
    expect(queue().dropped).toBeNull();
  });

  it("Given undelivered messages, When they are discarded, Then the backend copies go too and nothing reaches the composer", async () => {
    dropTwo();
    api.cancel.mockResolvedValue({ removed: [] });
    const { result, composer } = renderActions();

    await act(() => result.current.doSettleDropped(false));

    expect(api.cancel).toHaveBeenCalledTimes(2);
    expect(composer.appendDraft).not.toHaveBeenCalled();
    expect(queue().dropped).toBeNull();
  });

  it.each([
    "没有进行中的对话可以插入消息",
    "No in-flight conversation to enqueue into",
    "排队消息已被处理或不存在",
    "Queued message is already processed or does not exist",
    "当前后端不支持撤回排队消息",
    "This backend does not support canceling queued messages",
  ])(
    "Given the backend holds no copy (%s), When restoring, Then the text still comes back",
    async (message) => {
      dropTwo();
      api.cancel.mockRejectedValue(new Error(message));
      const { result, composer, setNotice } = renderActions();

      await act(() => result.current.doSettleDropped(true));

      expect(composer.appendDraft).toHaveBeenCalledWith("first\n\nsecond");
      expect(setNotice).not.toHaveBeenCalled();
    },
  );

  it("Given the withdrawal itself fails, When restoring, Then the banner stays so nothing is sent twice", async () => {
    dropTwo();
    api.cancel.mockRejectedValue(new Error("daemon unreachable"));
    const { result, composer, setNotice } = renderActions();

    await act(() => result.current.doSettleDropped(true));

    expect(composer.appendDraft).not.toHaveBeenCalled();
    expect(queue().dropped?.items.map((q) => q.id)).toEqual(["a", "b"]);
    expect(setNotice).toHaveBeenCalledWith(
      expect.objectContaining({ kind: "error" }),
    );
  });

  it("Given one message is delivered while restoring, Then only the other one comes back", async () => {
    dropTwo();
    api.cancel.mockImplementation(
      async ({ queuedId }: { queuedId: string }) => {
        if (queuedId === "a") queue().consume(42, ["a"]);
        return { removed: [] };
      },
    );
    const { result, composer } = renderActions();

    await act(() => result.current.doSettleDropped(true));

    expect(composer.appendDraft).toHaveBeenCalledExactlyOnceWith("second");
  });

  it("Given another session's messages are undelivered, When this panel settles its banner, Then they are left alone", async () => {
    queue().append(7, { id: "x", text: "other", cancellable: true });
    queue().settleTurn(7, false);
    const { result } = renderActions();

    await act(() => result.current.doSettleDropped(false));

    expect(api.cancel).not.toHaveBeenCalled();
    expect(queue().dropped?.sessionId).toBe(7);
  });
});

describe("useChatActions · queueing", () => {
  it("Given a turn is running on a backend with its own compaction call, When /compact is submitted, Then it is queued", async () => {
    api.enqueue.mockResolvedValue({ queuedId: "c", cancellable: true });
    const { result, setNotice } = renderActions();

    await act(async () => result.current.handleComposerSubmit(" /compact "));

    expect(api.enqueue).toHaveBeenCalledWith({
      sessionId: 42,
      text: "/compact",
    });
    expect(api.compact).not.toHaveBeenCalled();
    expect(setNotice).not.toHaveBeenCalled();
    expect(queue().queuedBySession.get(42)?.items).toHaveLength(1);
  });

  it("Given the turn just ended, When /compact could not be queued, Then it compacts instead of being sent as text", async () => {
    api.enqueue.mockRejectedValue(new Error("没有进行中的对话可以插入消息"));
    api.compact.mockResolvedValue({ sessionId: 42, assistantMessageId: 9 });
    const { result } = renderActions();

    await act(async () => result.current.handleComposerSubmit("/compact"));

    expect(api.compact).toHaveBeenCalledTimes(1);
    expect(api.send).not.toHaveBeenCalled();
  });

  it("Given queueing fails, Then the text goes back to the composer", async () => {
    api.enqueue.mockRejectedValue(new Error("rpc broken"));
    const { result, composer, setNotice } = renderActions();

    await act(async () => result.current.handleComposerSubmit("keep me"));

    expect(composer.appendDraft).toHaveBeenCalledExactlyOnceWith("keep me");
    expect(setNotice).toHaveBeenCalledWith(
      expect.objectContaining({ kind: "error" }),
    );
  });
});
