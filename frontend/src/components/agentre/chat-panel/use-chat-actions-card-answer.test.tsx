import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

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

describe("useChatActions · doSendCardAnswer", () => {
  it("Given an idle session, When doSendCardAnswer runs, Then SendChatMessage carries cardAnswer and optimistic user message carries cardAnswer", async () => {
    api.send.mockResolvedValue({
      sessionId: 42,
      userMessageId: 101,
      assistantMessageId: 102,
      stream: "chat:event:42:102",
    });
    const { result, messages, openStream } = renderActions({
      streaming: false,
    });

    await act(() =>
      result.current.doSendCardAnswer({
        sessionId: 42,
        digest: "dig-1",
        index: 0,
        action: "confirm",
        buttonText: "确认",
        values: { tb: 8 },
        text: "存储换算：每月读取 8 TB · 确认",
      }),
    );

    expect(api.send).toHaveBeenCalledWith(
      expect.objectContaining({
        sessionId: 42,
        agentId: 7,
        text: "存储换算：每月读取 8 TB · 确认",
        cardAnswer: expect.objectContaining({
          digest: "dig-1",
          index: 0,
          action: "confirm",
          buttonText: "确认",
          valuesJson: { tb: 8 },
        }),
      }),
    );
    expect(messages[0]?.cardAnswer).toEqual({
      digest: "dig-1",
      index: 0,
      action: "confirm",
      buttonText: "确认",
      valuesJson: { tb: 8 },
    });
    expect(openStream).toHaveBeenCalledTimes(1);
  });

  it("Given a streaming session that supports steer, When doSendCardAnswer runs, Then EnqueueChatMessage carries cardAnswer", async () => {
    api.enqueue.mockResolvedValue({ queuedId: "q-card-1", cancellable: true });
    const { result } = renderActions({ streaming: true, canSteer: true });

    await act(() =>
      result.current.doSendCardAnswer({
        sessionId: 42,
        digest: "dig-2",
        index: 1,
        action: "apply",
        values: { env: "staging" },
        text: "环境 staging",
      }),
    );

    expect(api.enqueue).toHaveBeenCalledWith(
      expect.objectContaining({
        sessionId: 42,
        text: "环境 staging",
        cardAnswer: expect.objectContaining({
          digest: "dig-2",
          index: 1,
          action: "apply",
          valuesJson: { env: "staging" },
        }),
      }),
    );
    expect(
      useQueuedMessagesStore.getState().queuedBySession.get(42)?.items,
    ).toEqual([
      expect.objectContaining({ id: "q-card-1", text: "环境 staging" }),
    ]);
  });

  it("Given SendChatMessage fails, When doSendCardAnswer runs, Then it rejects so the card recovers and does not clobber composer draft", async () => {
    api.send.mockRejectedValue(new Error("network down"));
    const { result, composer } = renderActions({ streaming: false });

    await expect(
      act(() =>
        result.current.doSendCardAnswer({
          sessionId: 42,
          digest: "dig-3",
          index: 0,
          action: "submit",
          values: { tb: 4 },
          text: "4 TB",
        }),
      ),
    ).rejects.toThrow();

    expect(composer.restoreDraft).not.toHaveBeenCalled();
    expect(composer.appendDraft).not.toHaveBeenCalled();
  });

  it("Given the user stops while the answer is on its way, When the engine has no turn left for it, Then the card recovers and nothing is sent or left in the bar", async () => {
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
      answer = result.current.doSendCardAnswer({
        sessionId: 42,
        digest: "dig-4",
        index: 0,
        action: "submit",
        values: {},
        text: "4 TB",
      });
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
