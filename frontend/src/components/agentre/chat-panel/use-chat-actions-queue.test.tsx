import {
  queueView,
  settleMissing,
  type ChatImageAttachment,
} from "@agentre-hub/agentre-ui";
import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { queueEntry, showQueue } from "@/__tests__/helpers/message-queue";
import i18n from "@/i18n";
import {
  messageQueueStore,
  useMessageQueueStore,
} from "@/stores/message-queue-store";
import { useSessionConnStore } from "@/stores/session-conn-store";

import { toDeliveryProfile } from "../capability/types";
import { useChatActions } from "./use-chat-actions";

const api = vi.hoisted(() => ({
  changeMode: vi.fn(),
  claim: vi.fn(),
  compact: vi.fn(),
  enqueue: vi.fn(),
  send: vi.fn(),
  stop: vi.fn(),
}));
vi.mock("../../../../wailsjs/go/app/App", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  ChangeQueuedChatMessageMode: api.changeMode,
  ClaimQueuedChatMessages: api.claim,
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
    sessionId?: number;
    messages?: { seq: number }[];
    supportsCompactRPC?: boolean;
    supportsImageInput?: boolean;
    delivery?: Parameters<typeof toDeliveryProfile>[0];
  } = {},
) {
  const delivery = toDeliveryProfile(overrides.delivery ?? CLAUDE);
  const setNotice = vi.fn();
  const refreshDelivery = vi.fn(async () => delivery);
  const composer = { appendDraft: vi.fn(), restoreDraft: vi.fn() };
  const hook = renderHook(() =>
    useChatActions({
      sessionId: overrides.sessionId ?? 42,
      session: null,
      messages: (overrides.messages ?? []) as never,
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
      refreshDelivery,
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
  return { ...hook, setNotice, composer, refreshDelivery };
}

const queued = () => queueView(messageQueueStore(42).get()).queued;
const undelivered = (sid = 42) =>
  queueView(messageQueueStore(sid).get()).undelivered;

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
const shotImage = { name: "", dataUrl: shot.dataUrl, mediaType: "image/png" };

/** 执行端收下了刚发出去的那一条，照它的编号列出来。 */
const listSent = (over: Parameters<typeof queueEntry>[1] = {}) => {
  const { queuedId, text } = api.enqueue.mock.lastCall![0];
  showQueue(42, { queued: [queueEntry(queuedId, { text, ...over })] });
};

beforeEach(() => {
  useMessageQueueStore.getState().__reset();
  useSessionConnStore.getState().__reset();
  Object.values(api).forEach((fn) => fn.mockReset());
});

describe("useChatActions · undelivered messages", () => {
  const dropTwo = () =>
    showQueue(42, {
      undelivered: [
        queueEntry("a", { text: "first", imageCount: 1 }),
        queueEntry("b", { text: "seco…", source: { device: "sha256:phone" } }),
      ],
    });

  it("Given undelivered messages from anywhere, When they are restored, Then the full text and images are claimed once and reach the composer in order", async () => {
    dropTwo();
    api.claim.mockResolvedValue({
      messages: [
        { id: "a", text: "first", images: [{ dataUrl: shot.dataUrl }] },
        { id: "b", text: "second", images: [] },
      ],
    });
    const { result, composer } = renderActions();

    await act(async () => {
      void result.current.doSettleDropped(true);
      await result.current.doSettleDropped(true);
    });

    expect(api.claim).toHaveBeenCalledExactlyOnceWith({
      sessionId: 42,
      claimId: expect.stringMatching(/.+/),
      scope: "undelivered",
      ids: ["a", "b"],
    });
    expect(composer.appendDraft).toHaveBeenCalledExactlyOnceWith(
      "first\n\nsecond",
      [shotImage],
    );
    expect(undelivered()).toEqual([]);
  });

  it("Given undelivered messages, When they are discarded, Then the host drops them and nothing reaches the composer", async () => {
    dropTwo();
    api.claim.mockResolvedValue({ messages: [] });
    const { result, composer } = renderActions();

    await act(() => result.current.doSettleDropped(false));

    expect(api.claim).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ ids: ["a", "b"], discard: true }),
    );
    expect(composer.appendDraft).not.toHaveBeenCalled();
  });

  it("Given another interface took them first, When restoring, Then nothing reaches the composer and no error shows", async () => {
    dropTwo();
    api.claim.mockImplementation(async () => {
      showQueue(42);
      return { messages: [] };
    });
    const { result, composer, setNotice } = renderActions();

    await act(() => result.current.doSettleDropped(true));

    expect(composer.appendDraft).not.toHaveBeenCalled();
    expect(setNotice).not.toHaveBeenCalled();
    expect(undelivered()).toEqual([]);
  });

  it("Given the claim itself fails, When restoring, Then the banner stays and the error shows", async () => {
    dropTwo();
    api.claim.mockRejectedValue(new Error("daemon unreachable"));
    const { result, composer, setNotice } = renderActions();

    await act(() => result.current.doSettleDropped(true));

    expect(composer.appendDraft).not.toHaveBeenCalled();
    expect(undelivered().map((q) => q.id)).toEqual(["a", "b"]);
    expect(setNotice).toHaveBeenCalledWith(
      expect.objectContaining({ kind: "error" }),
    );
  });

  it("Given another session's messages are undelivered, When this panel settles its banner, Then they are left alone", async () => {
    showQueue(7, { undelivered: [queueEntry("x")] });
    const { result } = renderActions();

    await act(() => result.current.doSettleDropped(false));

    expect(api.claim).not.toHaveBeenCalled();
    expect(undelivered(7).map((q) => q.id)).toEqual(["x"]);
  });

  it("Given the tab was closed while the claim was in flight, When the session is shown again, Then its composer gets the text and another session's does not", async () => {
    dropTwo();
    const answer = deferred<unknown>();
    api.claim.mockReturnValue(answer.promise);
    const closed = renderActions();
    act(() => void closed.result.current.doSettleDropped(true));
    closed.unmount();
    const other = renderActions({ sessionId: 7 });
    await act(async () =>
      answer.resolve({ messages: [{ id: "a", text: "first", images: [] }] }),
    );
    expect(other.composer.appendDraft).not.toHaveBeenCalled();

    const reopened = renderActions();
    expect(reopened.composer.appendDraft).toHaveBeenCalledExactlyOnceWith(
      "first",
      [],
    );
  });
});

describe("useChatActions · a withdrawal whose answer was lost", () => {
  const LOST = new Error("agentre-code:20502 connection lost");
  const setConn = (state: "connected" | "reconnecting") =>
    act(async () => useSessionConnStore.getState().setConnState(42, state));

  async function loseWithdrawal() {
    showQueue(42, { queued: [queueEntry("a", { text: "first" })] });
    api.claim.mockRejectedValue(LOST);
    const panel = renderActions();
    await act(() => panel.result.current.doWithdrawQueued(42, "a"));
    expect(queued().map((q) => q.id)).toEqual(["a"]);
    expect(panel.setNotice).toHaveBeenCalledTimes(1);
    const [request] = api.claim.mock.calls[0];
    api.claim.mockReset();
    return { ...panel, request };
  }

  it("Given another interface deleted the message, When the host's queue arrives, Then the row leaves by itself without another error", async () => {
    const { composer, setNotice, request } = await loseWithdrawal();
    api.claim.mockRejectedValue(READ);

    await act(async () => showQueue(42));

    expect(api.claim).toHaveBeenCalledExactlyOnceWith(request);
    expect(queued()).toEqual([]);
    expect(composer.appendDraft).not.toHaveBeenCalled();
    expect(setNotice).toHaveBeenCalledTimes(1);
  });

  it("Given the host had handed the content over, When the connection comes back without a newer queue, Then it reaches the composer", async () => {
    showQueue(42, { queued: [queueEntry("a", { text: "first" })] });
    api.claim.mockImplementation(async () => {
      showQueue(42);
      throw LOST;
    });
    const { result, composer } = renderActions();
    await setConn("reconnecting");
    await act(() => result.current.doWithdrawQueued(42, "a"));
    api.claim.mockReset();
    api.claim.mockResolvedValue({
      messages: [{ id: "a", text: "first", images: [] }],
    });

    await setConn("connected");

    expect(api.claim).toHaveBeenCalledTimes(1);
    expect(composer.appendDraft).toHaveBeenCalledExactlyOnceWith("first", []);
    expect(queued()).toEqual([]);
  });

  it("Given the repeated claim gets no answer either, When the panel keeps rendering, Then it is asked again only after the next reconnect", async () => {
    const { rerender, setNotice, request } = await loseWithdrawal();
    api.claim.mockRejectedValue(LOST);
    await act(async () => showQueue(42));
    await act(async () => rerender());
    await act(async () => rerender());
    expect(api.claim).toHaveBeenCalledTimes(1);
    expect(queued().map((q) => q.id)).toEqual(["a"]);

    await setConn("reconnecting");
    expect(api.claim).toHaveBeenCalledTimes(1);
    api.claim.mockResolvedValue({ messages: [] });
    await setConn("connected");
    expect(api.claim).toHaveBeenCalledTimes(2);
    expect(api.claim).toHaveBeenLastCalledWith(request);
    expect(queued()).toEqual([]);
    expect(setNotice).toHaveBeenCalledTimes(1);
  });

  it("Given the user moved to another session while it was repeated, When the content comes back, Then only the original session gets it", async () => {
    const { unmount } = await loseWithdrawal();
    const answer = deferred<unknown>();
    api.claim.mockReturnValue(answer.promise);
    await act(async () => showQueue(42));
    unmount();
    const other = renderActions({ sessionId: 7 });
    await act(async () =>
      answer.resolve({ messages: [{ id: "a", text: "first", images: [] }] }),
    );
    expect(other.composer.appendDraft).not.toHaveBeenCalled();
    expect(renderActions().composer.appendDraft).toHaveBeenCalledWith(
      "first",
      [],
    );
  });
});

describe("useChatActions · queueing", () => {
  it("Given a turn is running on a backend with its own compaction call, When /compact is submitted, Then it is queued", async () => {
    api.enqueue.mockResolvedValue({});
    const { result, setNotice } = renderActions();

    await act(async () => result.current.handleComposerSubmit(" /compact "));

    expect(api.enqueue).toHaveBeenCalledWith({
      sessionId: 42,
      queuedId: expect.stringMatching(/.+/),
      text: "/compact",
    });
    expect(api.compact).not.toHaveBeenCalled();
    expect(setNotice).not.toHaveBeenCalled();
    expect(queued()).toEqual([
      expect.objectContaining({ text: "/compact", mode: "after_turn" }),
    ]);
  });

  it("Given the AI reads the message before the host answers, When the queue and the answer arrive, Then nothing is left being sent", async () => {
    api.enqueue.mockImplementation(async () => {
      showQueue(42);
      const { snapshot } = messageQueueStore(42).get();
      return { queueRevision: snapshot!.revision };
    });
    const { result } = renderActions();

    await act(async () => result.current.handleComposerSubmit("quick"));

    expect(api.enqueue).toHaveBeenCalledTimes(1);
    expect(queued()).toEqual([]);
  });

  it("Given the turn just ended, When /compact could not be queued, Then it compacts instead of being sent as text", async () => {
    api.enqueue.mockRejectedValue(NO_TURN);
    api.compact.mockResolvedValue({ sessionId: 42, assistantMessageId: 9 });
    const { result } = renderActions();

    await act(async () => result.current.handleComposerSubmit("/compact"));

    expect(api.compact).toHaveBeenCalledTimes(1);
    expect(api.send).not.toHaveBeenCalled();
  });

  it("Given a turn is running, When text and an image are submitted, Then the page's id goes along, the message shows at once and only once after the host lists it", async () => {
    const answer = deferred<unknown>();
    api.enqueue.mockReturnValue(answer.promise);
    const { result, setNotice } = renderActions();

    act(() =>
      result.current.handleComposerSubmit({ text: "look", images: [shot] }),
    );

    expect(api.enqueue).toHaveBeenCalledWith({
      sessionId: 42,
      queuedId: expect.stringMatching(/.+/),
      text: "look",
      images: [{ name: "shot.png", dataUrl: shot.dataUrl }],
    });
    const { queuedId } = api.enqueue.mock.lastCall![0];
    expect(queued()).toEqual([
      expect.objectContaining({
        id: queuedId,
        text: "look",
        images: [shot],
        pending: true,
        mode: "insert",
      }),
    ]);

    act(() => listSent({ imageCount: 1 }));
    await act(async () => answer.resolve({}));

    expect(queued()).toEqual([
      expect.objectContaining({
        id: queuedId,
        imageCount: 1,
        own: true,
        state: "waiting_step",
        cancellable: true,
      }),
    ]);
    expect(queued()[0].pending).toBeUndefined();
    expect(setNotice).not.toHaveBeenCalled();
  });

  it("Given an engine whose running turn takes no images, When an image is submitted, Then it shows as waiting for the turn right away", () => {
    api.enqueue.mockReturnValue(new Promise(() => {}));
    const { result } = renderActions({ delivery: HERMES });

    act(() =>
      result.current.handleComposerSubmit({ text: "", images: [shot] }),
    );

    expect(queued()[0]).toMatchObject({ mode: "after_turn", pending: true });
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

  it("Given the user stops while a message is still on its way, When the engine has no turn left for it, Then it is undelivered instead of starting a turn, and comes back whole", async () => {
    const answer = deferred<unknown>();
    api.enqueue.mockReturnValue(answer.promise);
    api.stop.mockResolvedValue({});
    const { result, composer } = renderActions();
    act(() =>
      result.current.handleComposerSubmit({ text: "too late", images: [shot] }),
    );

    await act(() => result.current.doStop(42));
    await act(async () => answer.reject(NO_TURN));

    expect(api.send).not.toHaveBeenCalled();
    expect(composer.appendDraft).not.toHaveBeenCalled();
    expect(queued()).toEqual([]);
    expect(undelivered()).toEqual([
      expect.objectContaining({ text: "too late" }),
    ]);

    await act(() => result.current.doSettleDropped(true));
    expect(api.claim).not.toHaveBeenCalled();
    expect(composer.appendDraft).toHaveBeenCalledExactlyOnceWith("too late", [
      shot,
    ]);
    expect(undelivered()).toEqual([]);
  });

  it("Given queueing fails, Then text and image both go back to the composer and the error shows", async () => {
    api.enqueue.mockRejectedValue(new Error("rpc broken"));
    const { result, composer, setNotice } = renderActions();

    await act(async () =>
      result.current.handleComposerSubmit({ text: "look", images: [shot] }),
    );

    expect(composer.appendDraft).toHaveBeenCalledExactlyOnceWith("look", [
      shot,
    ]);
    expect(setNotice).toHaveBeenCalledWith(
      expect.objectContaining({ kind: "error" }),
    );
    expect(queued()).toEqual([]);
  });

  it("Given the turn was just started with the same words, When the host restarts and forgets the queued message, Then that earlier row does not count as its delivery", async () => {
    api.enqueue.mockResolvedValue({});
    // 刚发起的一轮（提问与回复占位）还没有 seq，落库后是 4 和 5。
    const { result } = renderActions({
      messages: [{ seq: 3 }, { seq: 0 }, { seq: 0 }],
    });
    await act(async () => result.current.handleComposerSubmit("go on"));
    act(() => listSent());
    act(() => showQueue(42, { hostRunId: "run-2" }));

    messageQueueStore(42).update((queue) =>
      settleMissing(queue, [{ seq: 4, text: "go on" }]),
    );
    expect(undelivered().map((q) => q.text)).toEqual(["go on"]);
    messageQueueStore(42).update((queue) =>
      settleMissing(queue, [{ seq: 6, text: "go on" }]),
    );
    expect(undelivered()).toEqual([]);
  });

  it("Given the engine only learns its CLI version once it runs, When a message is queued, Then the delivery profile is asked again", async () => {
    api.enqueue.mockResolvedValue({});
    const { result, refreshDelivery } = renderActions();

    await act(async () => result.current.handleComposerSubmit("look"));

    expect(refreshDelivery).toHaveBeenCalledTimes(1);
  });
});

describe("useChatActions · acting on a queued message", () => {
  const waiting = () =>
    showQueue(42, { queued: [queueEntry("q1", { text: "look" })] });

  it.each([
    ["after_turn", "mode"],
    ["now", "now"],
  ] as const)(
    "Given a waiting message, When it is changed to %s twice in a row, Then one request goes out and the bar follows the host's queue",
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

      act(() => showQueue(42, { queued: [queueEntry("q1", { mode })] }));
      await act(async () => answer.resolve({}));
      expect(queued()[0]).toMatchObject({ mode, changing: undefined });
      expect(setNotice).not.toHaveBeenCalled();
    },
  );

  it.each(["change", "withdraw", "delete", "clear"] as const)(
    "Given the AI read the message meanwhile, When the user asks to %s, Then the bar follows the host without an error or a draft",
    async (action) => {
      waiting();
      const read = async () => {
        showQueue(42);
        throw READ;
      };
      api.changeMode.mockImplementation(read);
      api.claim.mockImplementation(read);
      const { result, setNotice, composer } = renderActions();

      await act(() => request(result.current, action));

      expect(setNotice).not.toHaveBeenCalled();
      expect(composer.appendDraft).not.toHaveBeenCalled();
      expect(queued()).toEqual([]);
    },
  );

  it.each(["change", "withdraw", "delete", "clear"] as const)(
    "Given the request to %s fails for another reason, Then the error shows and the message can be used again",
    async (action) => {
      waiting();
      const before = queued();
      api.changeMode.mockRejectedValue(new Error("daemon unreachable"));
      api.claim.mockRejectedValue(new Error("daemon unreachable"));
      const { result, setNotice } = renderActions();

      await act(() => request(result.current, action));

      expect(setNotice).toHaveBeenCalledWith(
        expect.objectContaining({
          kind: "error",
          text: expect.stringContaining("daemon unreachable"),
        }),
      );
      expect(queued()).toEqual(before);
    },
  );

  it("Given a message someone else sent, When it is withdrawn twice in a row, Then the whole message comes back once", async () => {
    showQueue(42, {
      queued: [
        queueEntry("q1", {
          text: "lo…",
          imageCount: 1,
          source: { origin: { kind: "agrctl", name: "" } },
        }),
      ],
    });
    const answer = deferred<unknown>();
    api.claim.mockReturnValue(answer.promise);
    const { result, composer } = renderActions();

    act(() => {
      void result.current.doWithdrawQueued(42, "q1");
      void result.current.doWithdrawQueued(42, "q1");
    });
    expect(queued()[0].withdrawing).toBe(true);
    await act(async () =>
      answer.resolve({
        messages: [
          { id: "q1", text: "look", images: [{ dataUrl: shot.dataUrl }] },
        ],
      }),
    );

    expect(api.claim).toHaveBeenCalledExactlyOnceWith({
      sessionId: 42,
      claimId: expect.stringMatching(/.+/),
      scope: "queued",
      ids: ["q1"],
    });
    expect(composer.appendDraft).toHaveBeenCalledExactlyOnceWith("look", [
      shotImage,
    ]);
    expect(queued()).toEqual([]);
  });

  it("Given waiting messages, When one is deleted and the rest are cleared, Then the host is told to drop them", async () => {
    showQueue(42, { queued: [queueEntry("q1"), queueEntry("q2")] });
    api.claim.mockResolvedValue({ messages: [] });
    const { result, composer } = renderActions();

    await act(() => request(result.current, "delete"));
    await act(() => request(result.current, "clear"));

    const claimed = api.claim.mock.calls.map(([{ claimId: _, ...req }]) => req);
    expect(claimed).toEqual([
      { sessionId: 42, scope: "queued", ids: ["q1"], discard: true },
      { sessionId: 42, scope: "queued", discard: true },
    ]);
    expect(composer.appendDraft).not.toHaveBeenCalled();
  });
});

function request(
  actions: ReturnType<typeof useChatActions>,
  action: "change" | "withdraw" | "delete" | "clear",
): Promise<void> {
  switch (action) {
    case "change":
      return actions.doChangeQueuedMode(42, "q1", "after_turn");
    case "withdraw":
      return actions.doWithdrawQueued(42, "q1");
    case "delete":
      return actions.doCancelQueued(42, "q1");
    case "clear":
      return actions.doClearQueued(42);
  }
}
