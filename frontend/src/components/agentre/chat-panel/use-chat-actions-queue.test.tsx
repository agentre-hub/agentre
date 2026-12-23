import type { ChatImageAttachment } from "@agentre-hub/agentre-ui";
import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import i18n from "@/i18n";
import { useQueuedMessagesStore } from "@/stores/queued-messages-store";

import { toDeliveryProfile } from "../capability/types";
import { useChatActions } from "./use-chat-actions";

const api = vi.hoisted(() => ({
  cancel: vi.fn(),
  changeMode: vi.fn(),
  compact: vi.fn(),
  enqueue: vi.fn(),
  send: vi.fn(),
  stop: vi.fn(),
}));
vi.mock("../../../../wailsjs/go/app/App", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  CancelQueuedChatMessage: api.cancel,
  ChangeQueuedChatMessageMode: api.changeMode,
  CompactChatSession: api.compact,
  EnqueueChatMessage: api.enqueue,
  SendChatMessage: api.send,
  StopChatMessage: api.stop,
}));

const CLAUDE = {
  modes: ["insert", "after_turn", "now"],
  nowKeepsCommands: true,
  withdrawInserted: true,
  receipts: true,
  imagesMidTurn: true,
};
const HERMES = {
  modes: ["insert", "after_turn", "now"],
};
const shot = {
  id: "img",
  name: "shot.png",
  dataUrl: "data:image/png;base64,AQID",
} as unknown as ChatImageAttachment;

function renderActions(
  overrides: {
    supportsCompactRPC?: boolean;
    supportsImageInput?: boolean;
    delivery?: Parameters<typeof toDeliveryProfile>[0];
  } = {},
) {
  const delivery = toDeliveryProfile(overrides.delivery ?? CLAUDE);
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
      supportsImageInput: overrides.supportsImageInput ?? true,
      delivery,
      loadDelivery: async () => delivery,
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
const queued = () => queue().queuedBySession.get(42)?.items ?? [];
const dropped = (sid = 42) =>
  (queue().droppedBySession.get(sid) ?? []).map((q) => q.id);

const receipt = (id: string, over: Record<string, unknown> = {}) => ({
  sessionId: 42,
  queued: true,
  queuedId: id,
  mode: "insert",
  state: "waiting_step",
  cancellable: true,
  canSendNow: true,
  ...over,
});

/** 一次挂着不回的调用；用完由用例决定它怎么收场。 */
function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

const READ = new Error("排队消息已被处理或不存在");
const NO_TURN = new Error("没有进行中的对话可以插入消息");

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
      [],
    );
    expect(dropped()).toEqual([]);
  });

  it("Given undelivered messages, When they are discarded, Then the backend copies go too and nothing reaches the composer", async () => {
    dropTwo();
    api.cancel.mockResolvedValue({ removed: [] });
    const { result, composer } = renderActions();

    await act(() => result.current.doSettleDropped(false));

    expect(api.cancel).toHaveBeenCalledTimes(2);
    expect(composer.appendDraft).not.toHaveBeenCalled();
    expect(dropped()).toEqual([]);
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

      expect(composer.appendDraft).toHaveBeenCalledWith("first\n\nsecond", []);
      expect(setNotice).not.toHaveBeenCalled();
    },
  );

  it("Given the withdrawal itself fails, When restoring, Then the banner stays so nothing is sent twice", async () => {
    dropTwo();
    api.cancel.mockRejectedValue(new Error("daemon unreachable"));
    const { result, composer, setNotice } = renderActions();

    await act(() => result.current.doSettleDropped(true));

    expect(composer.appendDraft).not.toHaveBeenCalled();
    expect(dropped()).toEqual(["a", "b"]);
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

    expect(composer.appendDraft).toHaveBeenCalledExactlyOnceWith("second", []);
  });

  it("Given another session's messages are undelivered, When this panel settles its banner, Then they are left alone", async () => {
    queue().append(7, { id: "x", text: "other", cancellable: true });
    queue().settleTurn(7, false);
    const { result } = renderActions();

    await act(() => result.current.doSettleDropped(false));

    expect(api.cancel).not.toHaveBeenCalled();
    expect(dropped(7)).toEqual(["x"]);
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

    expect(composer.appendDraft).toHaveBeenCalledExactlyOnceWith("keep me", []);
    expect(setNotice).toHaveBeenCalledWith(
      expect.objectContaining({ kind: "error" }),
    );
  });

  it("Given a turn is running, When text and an image are submitted, Then they go out without a mode, sit in the bar at once and take the engine's receipt", async () => {
    const answer = deferred<unknown>();
    api.enqueue.mockReturnValue(answer.promise);
    const { result, setNotice } = renderActions();

    act(() =>
      result.current.handleComposerSubmit({ text: "look", images: [shot] }),
    );

    expect(api.enqueue).toHaveBeenCalledWith({
      sessionId: 42,
      text: "look",
      images: [{ name: "shot.png", dataUrl: shot.dataUrl }],
    });
    expect(queued()).toEqual([
      expect.objectContaining({
        text: "look",
        images: [shot],
        pending: true,
        mode: "insert",
      }),
    ]);

    await act(async () => answer.resolve(receipt("q1")));

    expect(queued()).toEqual([
      expect.objectContaining({
        id: "q1",
        text: "look",
        images: [shot],
        pending: false,
        mode: "insert",
        state: "waiting_step",
        cancellable: true,
        canSendNow: true,
        canSwitchMode: true,
        nowKeepsCommands: true,
      }),
    ]);
    expect(setNotice).not.toHaveBeenCalled();
  });

  it("Given an engine whose running turn takes no images, When an image is submitted, Then it waits for the turn and says why", async () => {
    api.enqueue.mockResolvedValue(
      receipt("q1", { mode: "after_turn", state: "after_turn" }),
    );
    const { result } = renderActions({ delivery: HERMES });

    await act(async () =>
      result.current.handleComposerSubmit({ text: "", images: [shot] }),
    );

    expect(queued()[0]).toMatchObject({
      mode: "after_turn",
      imagesBlockInsert: true,
      canSwitchMode: false,
    });
  });

  it("Given an engine that takes no images at all, When an image is submitted, Then nothing is sent and the notice is today's", async () => {
    const { result, setNotice } = renderActions({ supportsImageInput: false });

    await act(async () =>
      result.current.handleComposerSubmit({ text: "look", images: [shot] }),
    );

    expect(api.enqueue).not.toHaveBeenCalled();
    expect(setNotice).toHaveBeenCalledWith({
      kind: "error",
      text: i18n.t("chatPanel.errors.imageUnsupported"),
    });
  });

  it("Given /compact waits for the turn, Then it can neither be inserted nor sent now", async () => {
    api.enqueue.mockResolvedValue(
      receipt("c", {
        mode: "after_turn",
        state: "after_turn",
        canSendNow: false,
      }),
    );
    const { result } = renderActions();

    await act(async () => result.current.handleComposerSubmit("/compact"));

    expect(queued()).toEqual([
      expect.objectContaining({
        mode: "after_turn",
        canSwitchMode: false,
        canSendNow: false,
      }),
    ]);
  });

  it("Given the turn ended normally before the message got in, Then it starts the next turn with its image and leaves the bar", async () => {
    api.enqueue.mockRejectedValue(NO_TURN);
    api.send.mockResolvedValue({ sessionId: 42, assistantMessageId: 9 });
    const { result } = renderActions();

    await act(async () =>
      result.current.handleComposerSubmit({ text: "look", images: [shot] }),
    );

    expect(api.send).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({
        text: "look",
        images: [{ name: "shot.png", dataUrl: shot.dataUrl }],
      }),
    );
    expect(queued()).toEqual([]);
  });

  it("Given the user stops while a message is still on its way, When the engine has no turn left for it, Then it is handed back instead of starting a turn", async () => {
    const answer = deferred<unknown>();
    api.enqueue.mockReturnValue(answer.promise);
    api.stop.mockResolvedValue({});
    const { result } = renderActions();
    act(() => result.current.handleComposerSubmit("too late"));

    await act(() => result.current.doStop(42));
    await act(async () => answer.reject(NO_TURN));

    expect(api.send).not.toHaveBeenCalled();
    expect(queued()).toEqual([]);
    expect(queue().droppedBySession.get(42)).toEqual([
      expect.objectContaining({ text: "too late" }),
    ]);
  });

  it("Given the turn failed while a message was still on its way, Then it is only in the undelivered ones", async () => {
    const answer = deferred<unknown>();
    api.enqueue.mockReturnValue(answer.promise);
    const { result, composer } = renderActions();
    act(() => result.current.handleComposerSubmit("too late"));

    act(() => queue().settleTurn(42, false));
    await act(async () => answer.reject(NO_TURN));

    expect(api.send).not.toHaveBeenCalled();
    expect(composer.appendDraft).not.toHaveBeenCalled();
    expect(queue().droppedBySession.get(42)).toHaveLength(1);
  });

  it("Given queueing an image fails, Then text and image both go back to the composer", async () => {
    api.enqueue.mockRejectedValue(new Error("rpc broken"));
    const { result, composer } = renderActions();

    await act(async () =>
      result.current.handleComposerSubmit({ text: "look", images: [shot] }),
    );

    expect(composer.appendDraft).toHaveBeenCalledExactlyOnceWith("look", [
      shot,
    ]);
    expect(queued()).toEqual([]);
  });
});

describe("useChatActions · acting on a queued message", () => {
  const waiting = (id = "q1") =>
    queue().append(42, {
      id,
      text: "look",
      images: [shot],
      cancellable: true,
      canSendNow: true,
      canSwitchMode: true,
      mode: "insert",
      state: "waiting_step",
    });

  it.each([
    ["after_turn", "mode"],
    ["now", "now"],
  ] as const)(
    "Given a waiting message, When it is changed to %s twice in a row, Then one request goes out and its receipt lands",
    async (mode, changing) => {
      waiting();
      const answer = deferred<unknown>();
      api.changeMode.mockReturnValue(answer.promise);
      const { result, setNotice } = renderActions();

      act(() => {
        void result.current.doChangeQueuedMode(42, "q1", mode);
        void result.current.doChangeQueuedMode(42, "q1", mode);
      });

      expect(api.changeMode).toHaveBeenCalledExactlyOnceWith({
        sessionId: 42,
        queuedId: "q1",
        mode,
      });
      expect(queued()[0].changing).toBe(changing);

      await act(async () =>
        answer.resolve(
          receipt("q1", { mode, state: "sent", canSendNow: false }),
        ),
      );
      expect(queued()[0]).toMatchObject({
        mode,
        state: "sent",
        canSendNow: false,
        canSwitchMode: true,
        images: [shot],
      });
      expect(queued()[0].changing).toBeUndefined();
      expect(setNotice).not.toHaveBeenCalled();
    },
  );

  it("Given a request is in flight on a message, When it is withdrawn or deleted meanwhile, Then the withdrawal does not go out", async () => {
    waiting();
    api.changeMode.mockReturnValue(new Promise(() => {}));
    const { result } = renderActions();

    act(() => void result.current.doChangeQueuedMode(42, "q1", "now"));
    await act(() => result.current.doWithdrawQueued(42, "q1"));

    expect(api.cancel).not.toHaveBeenCalled();
  });

  it.each(["change", "withdraw", "delete", "clear"] as const)(
    "Given the AI read the message meanwhile, When the user asks to %s, Then it settles as read without an error",
    async (action) => {
      waiting();
      api.changeMode.mockRejectedValue(READ);
      api.cancel.mockRejectedValue(READ);
      const { result, setNotice, composer } = renderActions();

      await act(() =>
        action === "change"
          ? result.current.doChangeQueuedMode(42, "q1", "now")
          : action === "withdraw"
            ? result.current.doWithdrawQueued(42, "q1")
            : result.current.doCancelQueued(42, action === "clear" ? "" : "q1"),
      );

      expect(setNotice).not.toHaveBeenCalled();
      expect(composer.appendDraft).not.toHaveBeenCalled();
      expect(queued()[0]).toMatchObject({
        id: "q1",
        state: "sent",
        cancellable: false,
        canSendNow: false,
      });
      expect(queued()[0].changing).toBeUndefined();
      expect(queued()[0].withdrawing).toBeUndefined();
    },
  );

  it.each(["change", "withdraw", "delete"] as const)(
    "Given the request to %s fails for another reason, Then the error shows and the message can be used again",
    async (action) => {
      waiting();
      api.changeMode.mockRejectedValue(new Error("daemon unreachable"));
      api.cancel.mockRejectedValue(new Error("daemon unreachable"));
      const { result, setNotice } = renderActions();
      const before = queued()[0];

      await act(() =>
        action === "change"
          ? result.current.doChangeQueuedMode(42, "q1", "after_turn")
          : action === "withdraw"
            ? result.current.doWithdrawQueued(42, "q1")
            : result.current.doCancelQueued(42, "q1"),
      );

      expect(setNotice).toHaveBeenCalledWith(
        expect.objectContaining({
          kind: "error",
          text: expect.stringContaining("daemon unreachable"),
        }),
      );
      expect(queued()).toEqual([before]);
    },
  );

  it("Given a waiting message with an image, When it is withdrawn twice in a row, Then text and image come back once", async () => {
    waiting();
    const answer = deferred<unknown>();
    api.cancel.mockReturnValue(answer.promise);
    const { result, composer } = renderActions();

    act(() => {
      void result.current.doWithdrawQueued(42, "q1");
      void result.current.doWithdrawQueued(42, "q1");
    });
    expect(composer.appendDraft).not.toHaveBeenCalled();
    await act(async () => answer.resolve({ removed: ["q1"] }));

    expect(api.cancel).toHaveBeenCalledTimes(1);
    expect(composer.appendDraft).toHaveBeenCalledExactlyOnceWith("look", [
      shot,
    ]);
    expect(queued()).toEqual([]);
  });

  it("Given a waiting message, When delete is clicked twice in a row, Then one request goes out", async () => {
    waiting();
    api.cancel.mockResolvedValue({ removed: ["q1"] });
    const { result } = renderActions();

    await act(async () => {
      void result.current.doCancelQueued(42, "q1");
      await result.current.doCancelQueued(42, "q1");
    });

    expect(api.cancel).toHaveBeenCalledTimes(1);
    expect(queued()).toEqual([]);
  });

  it("Given undelivered messages with images, When they are restored, Then the images come back too", async () => {
    waiting();
    act(() => queue().settleTurn(42, false));
    api.cancel.mockRejectedValue(READ);
    const { result, composer } = renderActions();

    await act(() => result.current.doSettleDropped(true));

    expect(composer.appendDraft).toHaveBeenCalledExactlyOnceWith("look", [
      shot,
    ]);
    expect(dropped()).toEqual([]);
  });
});
