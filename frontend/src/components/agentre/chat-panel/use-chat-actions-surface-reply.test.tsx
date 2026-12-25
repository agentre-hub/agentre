import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { SurfaceReply } from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";
import { useQueuedMessagesStore } from "@/stores/queued-messages-store";
import type { ChatMessage } from "@/hooks/use-chat-session";

import { useChatActions } from "./use-chat-actions";

const api = vi.hoisted(() => ({
  enqueue: vi.fn(),
  send: vi.fn(),
  stop: vi.fn(),
}));
vi.mock("../../../../wailsjs/go/app/App", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  EnqueueChatMessage: api.enqueue,
  SendChatMessage: api.send,
  StopChatMessage: api.stop,
}));

function renderActions(
  overrides: { streaming?: boolean; canSteer?: boolean } = {},
) {
  const setNotice = vi.fn();
  const messages: ChatMessage[] = [];
  const setMessages = vi.fn((updater) => {
    const next = typeof updater === "function" ? updater(messages) : updater;
    messages.splice(0, messages.length, ...next);
  });
  const openStream = vi.fn();
  const composer = {
    appendDraft: vi.fn(),
    restoreDraft: vi.fn(),
    clearDraft: vi.fn(),
    insertText: vi.fn(),
  };
  const hook = renderHook(() =>
    useChatActions({
      sessionId: 42,
      session: { id: 42, agentId: 7 } as never,
      setMessages,
      reloadSession: vi.fn(() => Promise.resolve()),
      openStream,
      followTranscriptBottom: vi.fn(),
      composerRef: { current: composer as never },
      setSendInFlight: vi.fn(),
      setNotice,
      streaming: overrides.streaming ?? false,
      canStop: overrides.streaming ?? false,
      activeBackendType: "claudecode",
      canSteer: overrides.canSteer ?? true,
      isModeSwitchable: false,
      permissionModeValue: "",
      supportsImageInput: true,
      supportsCompactRPC: false,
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
  return { ...hook, setNotice, composer, messages, openStream };
}

beforeEach(() => {
  useQueuedMessagesStore.getState().__reset();
  api.enqueue.mockReset();
  api.send.mockReset();
});

const reply: SurfaceReply = {
  message: 0,
  surface: "tag:quiz",
  index: 1,
  digest: "dig-1",
  values: { tb: 8 },
  text: "每月读取 8 TB",
};

describe("useChatActions · doSendSurfaceReply", () => {
  it("Given an idle session, When a surface sends, Then one message starts a turn and both the request and the shown message carry the reply", async () => {
    api.send.mockResolvedValue({
      sessionId: 42,
      userMessageId: 101,
      assistantMessageId: 102,
      stream: "chat:event:42:102",
    });
    const { result, messages, openStream } = renderActions();

    await act(() =>
      result.current.doSendSurfaceReply({ sessionId: 42, reply }),
    );

    expect(api.send).toHaveBeenCalledTimes(1);
    expect(api.send).toHaveBeenCalledWith(
      expect.objectContaining({
        sessionId: 42,
        agentId: 7,
        text: "每月读取 8 TB",
        surfaceReplies: [expect.objectContaining(reply)],
      }),
    );
    expect(messages[0]).toMatchObject({
      id: 101,
      role: "user",
      blocks: [{ type: "text", text: "每月读取 8 TB" }],
      surfaceReplies: [reply],
    });
    expect(openStream).toHaveBeenCalledTimes(1);
  });

  it("Given a running turn that accepts messages, When a surface sends, Then the message is queued together with the reply", async () => {
    api.enqueue.mockResolvedValue({ queuedId: "q-1", cancellable: true });
    const { result } = renderActions({ streaming: true });

    await act(() =>
      result.current.doSendSurfaceReply({ sessionId: 42, reply }),
    );

    expect(api.send).not.toHaveBeenCalled();
    expect(api.enqueue).toHaveBeenCalledWith(
      expect.objectContaining({
        sessionId: 42,
        text: "每月读取 8 TB",
        surfaceReplies: [expect.objectContaining(reply)],
      }),
    );
    expect(
      useQueuedMessagesStore.getState().queuedBySession.get(42)?.items,
    ).toEqual([
      expect.objectContaining({
        id: "q-1",
        text: "每月读取 8 TB",
        surfaceReply: reply,
      }),
    ]);
  });

  it("Given the turn ended just before the message was queued, When a surface sends, Then the message starts a new turn instead", async () => {
    api.enqueue.mockRejectedValue(
      new Error(i18n.t("chatPanel.errors.noActiveConversation")),
    );
    api.send.mockResolvedValue({
      sessionId: 42,
      userMessageId: 101,
      assistantMessageId: 102,
      stream: "chat:event:42:102",
    });
    const { result, messages } = renderActions({ streaming: true });

    await act(() =>
      result.current.doSendSurfaceReply({ sessionId: 42, reply }),
    );

    expect(api.send).toHaveBeenCalledTimes(1);
    expect(messages[0]?.surfaceReplies).toEqual([reply]);
    expect(useQueuedMessagesStore.getState().queuedBySession.has(42)).toBe(
      false,
    );
  });

  it("Given a running turn that takes no messages, When a surface sends, Then it rejects and nothing is sent", async () => {
    const { result } = renderActions({ streaming: true, canSteer: false });

    await act(async () => {
      await expect(
        result.current.doSendSurfaceReply({ sessionId: 42, reply }),
      ).rejects.toThrow();
    });

    expect(api.enqueue).not.toHaveBeenCalled();
    expect(api.send).not.toHaveBeenCalled();
  });

  it("Given sending fails, When a surface sends, Then it rejects, no message is shown and the composer draft stays", async () => {
    api.send.mockRejectedValue(new Error("network down"));
    const { result, composer, messages } = renderActions();

    await act(async () => {
      await expect(
        result.current.doSendSurfaceReply({ sessionId: 42, reply }),
      ).rejects.toThrow();
    });

    expect(messages).toEqual([]);
    expect(composer.restoreDraft).not.toHaveBeenCalled();
    expect(composer.appendDraft).not.toHaveBeenCalled();
  });

  it("Given the user stops while the answer is on its way, When the engine has no turn left for it, Then the surface recovers and nothing is sent or left in the bar", async () => {
    let refuse!: (e: Error) => void;
    api.enqueue.mockReturnValue(
      new Promise((_, reject) => {
        refuse = reject;
      }),
    );
    api.stop.mockResolvedValue({});
    const { result } = renderActions({ streaming: true });

    let answer!: Promise<void>;
    act(() => {
      answer = result.current.doSendSurfaceReply({ sessionId: 42, reply });
      answer.catch(() => {});
    });
    await act(() => result.current.doStop(42));
    await act(async () => refuse(new Error("没有进行中的对话可以插入消息")));

    await expect(answer).rejects.toThrow();
    expect(api.send).not.toHaveBeenCalled();
    const { queuedBySession, droppedBySession } =
      useQueuedMessagesStore.getState();
    expect(queuedBySession.size + droppedBySession.size).toBe(0);
  });
});
