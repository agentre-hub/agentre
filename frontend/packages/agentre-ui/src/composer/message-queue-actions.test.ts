import { describe, expect, it, vi } from "vitest";

import {
  applyQueueSnapshot,
  createMessageQueue,
  noteDelivered,
  noteInterrupted,
  queueView,
  settleMissing,
  type MessageQueueEntry,
  type MessageQueueState,
} from "./message-queue";
import {
  messageQueueActions,
  type ClaimedMessage,
  type MessageQueueFailure,
  type MessageQueuePorts,
} from "./message-queue-actions";

const shot = {
  dataUrl: "data:image/png;base64,AAAA",
  mediaType: "image/png",
  name: "shot.png",
};

class PortError extends Error {
  constructor(readonly failure: MessageQueueFailure) {
    super(failure.kind);
  }
}
const fail = (kind: MessageQueueFailure["kind"], note?: string) =>
  new PortError({ kind, note });

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (err: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

const entry = (
  id: string,
  over: Partial<MessageQueueEntry> = {},
): MessageQueueEntry => ({
  id,
  text: `short ${id}`,
  imageCount: 0,
  source: {},
  mode: "insert",
  state: "waiting_step",
  cancellable: true,
  canSendNow: true,
  canSwitchMode: true,
  nowKeepsCommands: false,
  imagesBlockInsert: false,
  ...over,
});

const claimed = (id: string, images: ClaimedMessage["images"] = []) => ({
  id,
  text: `full ${id}`,
  images,
});

function setup(
  queued: MessageQueueEntry[] = [],
  undelivered: MessageQueueEntry[] = [],
) {
  let state: MessageQueueState = createMessageQueue();
  let revision = 0;
  const store = {
    get: () => state,
    update: (fn: (s: MessageQueueState) => MessageQueueState) => {
      state = fn(state);
    },
  };
  const host = (
    queuedNow: MessageQueueEntry[],
    undeliveredNow: MessageQueueEntry[] = [],
    hostRunId = "run-1",
  ) =>
    store.update((s) =>
      applyQueueSnapshot(s, {
        hostRunId,
        revision: ++revision,
        queued: queuedNow,
        undelivered: undeliveredNow,
      }),
    );
  host(queued, undelivered);
  const ports = {
    steer: vi.fn<MessageQueuePorts["steer"]>(async () => undefined),
    changeMode: vi.fn<MessageQueuePorts["changeMode"]>(async () => {}),
    claim: vi.fn<MessageQueuePorts["claim"]>(async () => []),
    failure: (err: unknown): MessageQueueFailure =>
      err instanceof PortError ? err.failure : { kind: "rejected" },
  };
  return {
    actions: messageQueueActions(store, ports),
    ports,
    store,
    host,
    queued: () => queueView(state).queued,
    undelivered: () => queueView(state).undelivered,
  };
}

const message = { text: "hello", images: [shot], afterSeq: 1 };

describe("排队动作：发进正在跑的一轮", () => {
  it("Given a running turn, When a message is submitted, Then it shows at once and goes out under the id it shows with", async () => {
    const { actions, ports, queued } = setup();
    const answer = deferred<undefined>();
    ports.steer.mockReturnValue(answer.promise);

    const sent = actions.submit({ ...message, mode: "after_turn" });
    const [shown] = queued();
    expect(shown).toMatchObject({
      text: "hello",
      pending: true,
      mode: "after_turn",
    });
    expect(ports.steer).toHaveBeenCalledExactlyOnceWith({
      queuedId: shown.id,
      text: "hello",
      images: [shot],
    });

    answer.resolve(undefined);
    expect(await sent).toEqual({ id: shown.id, status: "accepted" });
  });

  it("Given the turn ended by itself first, When the host refuses the message, Then the caller is told to start a new turn and nothing is left behind", async () => {
    const { actions, ports, queued, undelivered } = setup();
    ports.steer.mockRejectedValue(fail("no_turn"));

    expect((await actions.submit(message)).status).toBe("turn_ended");
    expect(queued()).toEqual([]);
    expect(undelivered()).toEqual([]);
  });

  it("Given the user pressed stop meanwhile, When the host refuses the message, Then it is kept as undelivered instead of starting a turn", async () => {
    const { actions, ports, store, queued, undelivered } = setup();
    const answer = deferred<undefined>();
    ports.steer.mockReturnValue(answer.promise);
    const sent = actions.submit(message);
    store.update(noteInterrupted);
    answer.reject(fail("no_turn"));

    expect((await sent).status).toBe("undelivered");
    expect(queued()).toEqual([]);
    expect(undelivered()).toEqual([
      expect.objectContaining({ text: "hello", images: [shot] }),
    ]);
  });

  it("Given a caller that restores the text itself, When the turn was stopped meanwhile, Then the refusal is thrown and nothing is kept", async () => {
    const { actions, ports, store, undelivered } = setup();
    const answer = deferred<undefined>();
    ports.steer.mockReturnValue(answer.promise);
    const sent = actions.submit(message, { keepUndelivered: false });
    store.update(noteInterrupted);
    answer.reject(fail("no_turn"));

    await expect(sent).rejects.toThrow("no_turn");
    expect(undelivered()).toEqual([]);
  });

  it("Given the AI read the message before the host answered, When the reply names the queue revision already seen, Then nothing is left being sent", async () => {
    const { actions, ports, host, queued } = setup();
    ports.steer.mockImplementation(async () => {
      host([]);
      return { queueRevision: 2 };
    });
    expect((await actions.submit(message)).status).toBe("accepted");
    expect(queued()).toEqual([]);
  });

  it("Given another refusal, When submitting, Then the error reaches the caller and the message leaves the bar", async () => {
    const { actions, ports, queued } = setup();
    ports.steer.mockRejectedValue(fail("rejected"));
    await expect(actions.submit(message)).rejects.toThrow("rejected");
    expect(queued()).toEqual([]);
  });

  it("Given the host already has the message, When the request then fails, Then it counts as accepted", async () => {
    const { actions, ports, host, queued } = setup();
    ports.steer.mockImplementation(async ({ queuedId }) => {
      host([entry(queuedId)]);
      throw fail("rejected");
    });
    expect((await actions.submit(message)).status).toBe("accepted");
    expect(queued()).toHaveLength(1);
  });

  it("Given the connection dropped, When the reply is lost, Then the message stays shown and the caller is told its fate is unknown", async () => {
    const { actions, ports, host, queued } = setup();
    ports.steer.mockRejectedValue(fail("lost"));
    const { id, status } = await actions.submit(message);
    expect(status).toBe("unknown");
    expect(queued()).toEqual([expect.objectContaining({ id, pending: true })]);

    host([entry(id)]);
    expect(queued()).toEqual([
      expect.objectContaining({ id, cancellable: true }),
    ]);
  });

  it("Given the queue was reset while sending, When the request fails, Then the error is not swallowed", async () => {
    const { actions, ports, store } = setup();
    ports.steer.mockImplementation(async () => {
      store.update(() => createMessageQueue());
      throw fail("rejected");
    });
    await expect(actions.submit(message)).rejects.toThrow("rejected");
  });
});

describe("排队动作：撤回与删除", () => {
  it("Given a queued message from anyone, When it is withdrawn, Then the full text and images come back once and it leaves the bar", async () => {
    const { actions, ports, queued } = setup([entry("a", { imageCount: 1 })]);
    ports.claim.mockResolvedValue([
      claimed("a", [{ dataUrl: "data:image/jpeg;base64,BBBB" }]),
    ]);

    const [draft, again] = await Promise.all([
      actions.withdraw("a"),
      actions.withdraw("a"),
    ]);
    expect(draft).toEqual({
      text: "full a",
      images: [
        {
          dataUrl: "data:image/jpeg;base64,BBBB",
          mediaType: "image/jpeg",
          name: "",
        },
      ],
    });
    expect(again).toBeNull();
    expect(ports.claim).toHaveBeenCalledExactlyOnceWith({
      claimId: expect.any(String),
      scope: "queued",
      ids: ["a"],
    });
    expect(queued()).toEqual([]);
  });

  it("Given an own message, When it is withdrawn, Then its images keep their names", async () => {
    const { actions, ports, host, queued } = setup();
    await actions.submit(message);
    const [{ id }] = queued();
    host([entry(id, { imageCount: 1 })]);
    ports.claim.mockResolvedValue([claimed(id, [{ dataUrl: shot.dataUrl }])]);
    expect((await actions.withdraw(id))?.images).toEqual([shot]);
  });

  it("Given a withdrawal in flight, When viewed, Then the row says so and no other operation goes out for it", async () => {
    const { actions, ports, queued } = setup([entry("a")]);
    const answer = deferred<ClaimedMessage[]>();
    ports.claim.mockReturnValue(answer.promise);
    const withdrawing = actions.withdraw("a");
    expect(queued()[0].withdrawing).toBe(true);

    await actions.changeMode("a", "now");
    await actions.remove("a");
    expect(ports.changeMode).not.toHaveBeenCalled();
    expect(ports.claim).toHaveBeenCalledOnce();

    answer.reject(fail("rejected"));
    await expect(withdrawing).rejects.toThrow("rejected");
    expect(queued()[0].withdrawing).toBeFalsy();
  });

  it.each([
    ["someone else got it", async () => []],
    [
      "the AI just read it",
      async () => {
        throw fail("gone");
      },
    ],
  ])(
    "Given %s first, When withdrawing, Then there is no draft and no error",
    async (_name, claim) => {
      const { actions, ports } = setup([entry("a")]);
      ports.claim.mockImplementation(claim);
      expect(await actions.withdraw("a")).toBeNull();
    },
  );

  it("Given a message still being sent or locked, When withdrawing, Then nothing goes out", async () => {
    const { actions, ports, queued } = setup([
      entry("locked", { cancellable: false }),
    ]);
    ports.steer.mockReturnValue(new Promise(() => {}));
    void actions.submit(message);
    for (const { id } of queued()) {
      expect(await actions.withdraw(id)).toBeNull();
    }
    expect(ports.claim).not.toHaveBeenCalled();
  });

  it("Given the host explains why it refuses, When withdrawing, Then the row locks with that reason until the host's next update", async () => {
    const { actions, ports, host, queued } = setup([entry("a")]);
    ports.claim.mockRejectedValue(fail("rejected", "已经送出"));
    expect(await actions.withdraw("a")).toBeNull();
    expect(queued()[0]).toMatchObject({ cancellable: false, note: "已经送出" });

    host([entry("a")]);
    expect(queued()[0].cancellable).toBe(true);
    expect(queued()[0].note).toBeUndefined();
  });

  it("Given a queued message, When delete is clicked twice, Then one request goes out and it asks for no content", async () => {
    const { actions, ports } = setup([entry("a")]);
    await Promise.all([actions.remove("a"), actions.remove("a")]);
    expect(ports.claim).toHaveBeenCalledExactlyOnceWith({
      claimId: expect.any(String),
      scope: "queued",
      ids: ["a"],
      discard: true,
    });
  });

  it("Given several messages, When cleared twice in a row, Then one request empties the whole queue", async () => {
    const { actions, ports } = setup([entry("a"), entry("b")]);
    await Promise.all([actions.clear(), actions.clear()]);
    expect(ports.claim).toHaveBeenCalledExactlyOnceWith({
      claimId: expect.any(String),
      scope: "queued",
      discard: true,
    });
  });
});

describe("排队动作：改送达方式", () => {
  it.each([
    ["after_turn", "mode"],
    ["now", "now"],
  ] as const)(
    "Given a queued message, When it is changed to %s twice, Then one request goes out and the row says so meanwhile",
    async (mode, changing) => {
      const { actions, ports, queued } = setup([entry("a")]);
      const answer = deferred<void>();
      ports.changeMode.mockReturnValue(answer.promise);
      const first = actions.changeMode("a", mode);
      expect(queued()[0].changing).toBe(changing);
      await actions.changeMode("a", mode);
      answer.resolve();
      await first;
      expect(ports.changeMode).toHaveBeenCalledExactlyOnceWith("a", mode);
      expect(queued()[0].changing).toBeUndefined();
    },
  );

  it("Given it was taken elsewhere, When changing its mode, Then no error; Given another failure, Then it is thrown and the row can be tried again", async () => {
    const { actions, ports, queued } = setup([entry("a")]);
    ports.changeMode.mockRejectedValueOnce(fail("gone"));
    await expect(actions.changeMode("a", "now")).resolves.toBeUndefined();

    ports.changeMode.mockRejectedValueOnce(fail("lost"));
    await expect(actions.changeMode("a", "now")).rejects.toThrow("lost");
    expect(queued()[0].changing).toBeUndefined();
  });
});

describe("排队动作：未发送的", () => {
  it("Given undelivered messages, When restored, Then they come back as one draft in order and the banner empties", async () => {
    const { actions, ports, undelivered } = setup([], [entry("a"), entry("b")]);
    ports.claim.mockResolvedValue([
      claimed("a", [{ dataUrl: shot.dataUrl }]),
      claimed("b"),
    ]);
    const [draft, again] = await Promise.all([
      actions.restore(),
      actions.restore(),
    ]);
    expect(draft?.text).toBe("full a\n\nfull b");
    expect(draft?.images).toHaveLength(1);
    expect(again).toBeNull();
    expect(ports.claim).toHaveBeenCalledExactlyOnceWith({
      claimId: expect.any(String),
      scope: "undelivered",
      ids: ["a", "b"],
    });
    expect(undelivered()).toEqual([]);
  });

  it("Given another interface was first, When restored, Then there is no draft and no error", async () => {
    const { actions } = setup([], [entry("a")]);
    expect(await actions.restore()).toBeNull();
  });

  it("Given only this page's own are wanted, When restored by id, Then the others stay", async () => {
    const { actions, ports, undelivered } = setup(
      [],
      [entry("mine"), entry("theirs")],
    );
    ports.claim.mockResolvedValue([claimed("mine")]);
    expect((await actions.restore(["mine"]))?.text).toBe("full mine");
    expect(undelivered().map((q) => q.id)).toEqual(["theirs"]);
  });

  it("Given a message kept only on this page, When restored or discarded, Then nothing is asked of the host", async () => {
    const { actions, ports, store, undelivered } = setup();
    ports.steer.mockImplementation(async () => {
      store.update(noteInterrupted);
      throw fail("no_turn");
    });
    await actions.submit(message);
    expect(await actions.restore()).toEqual({ text: "hello", images: [shot] });
    expect(undelivered()).toEqual([]);

    await actions.submit(message);
    await actions.discard();
    expect(undelivered()).toEqual([]);
    expect(ports.claim).not.toHaveBeenCalled();
  });

  it("Given undelivered messages, When discarded, Then the host is asked to drop exactly those shown", async () => {
    const { actions, ports } = setup([], [entry("a")]);
    await actions.discard();
    expect(ports.claim).toHaveBeenCalledExactlyOnceWith({
      claimId: expect.any(String),
      scope: "undelivered",
      ids: ["a"],
      discard: true,
    });
  });
});

describe("排队动作：领取的应答丢了", () => {
  it("Given the reply is lost once, When restoring, Then the same claim is retried and gives one draft", async () => {
    const { actions, ports } = setup([], [entry("a")]);
    ports.claim
      .mockRejectedValueOnce(fail("lost"))
      .mockResolvedValueOnce([claimed("a")]);
    expect((await actions.restore())?.text).toBe("full a");
    const [[first], [second]] = ports.claim.mock.calls;
    expect(second).toEqual(first);
  });

  it("Given the connection stays down, When the host's queue no longer lists the messages afterwards, Then they can still be fetched with the same claim, along with newer ones", async () => {
    const { actions, ports, host, undelivered } = setup([], [entry("a")]);
    ports.claim.mockRejectedValue(fail("lost"));
    await expect(actions.restore()).rejects.toThrow("lost");
    const claimId = ports.claim.mock.calls[0][0].claimId;

    host([], [entry("b")]);
    expect(undelivered().map((q) => q.id)).toEqual(["b", "a"]);

    ports.claim.mockReset();
    ports.claim.mockImplementation(async (request) =>
      request.claimId === claimId ? [claimed("a")] : [claimed("b")],
    );
    expect((await actions.restore())?.text).toBe("full b\n\nfull a");
    expect(undelivered()).toEqual([]);
  });

  it("Given one of two claims fails, When restoring, Then what was already handed over stays here in full", async () => {
    const { actions, ports, host, undelivered } = setup([], [entry("a")]);
    ports.claim.mockRejectedValue(fail("lost"));
    await expect(actions.restore()).rejects.toThrow();
    host([], [entry("b")]);

    ports.claim.mockReset();
    ports.claim
      .mockResolvedValueOnce([claimed("a")])
      .mockRejectedValue(fail("rejected"));
    await expect(actions.restore()).rejects.toThrow("rejected");
    expect(undelivered().map((q) => q.text)).toEqual(["short b", "full a"]);

    // 迟到的旧快照不能把已经领到手的内容抹掉。
    host([], [entry("a"), entry("b")]);
    host([], [entry("b")]);
    expect(undelivered().map((q) => q.text)).toEqual(["short b", "full a"]);
  });

  it("Given a withdrawal whose reply was lost, When the message left the host's queue, Then clicking again yields it; and once read by the AI it is gone", async () => {
    const lose = async () => {
      const ctx = setup([entry("a")]);
      ctx.ports.claim.mockRejectedValue(fail("lost"));
      await expect(ctx.actions.withdraw("a")).rejects.toThrow("lost");
      ctx.host([]);
      expect(ctx.queued().map((q) => q.id)).toEqual(["a"]);
      return ctx;
    };
    const { actions, ports, queued } = await lose();
    ports.claim.mockReset();
    ports.claim.mockResolvedValue([claimed("a")]);
    expect((await actions.withdraw("a"))?.text).toBe("full a");
    expect(queued()).toEqual([]);

    const read = await lose();
    read.store.update((s) => noteDelivered(s, ["a"]));
    expect(read.queued()).toEqual([]);
  });

  it("Given a withdrawal whose reply was lost, When the queue is cleared, Then that message goes too", async () => {
    const { actions, ports, host, queued, undelivered } = setup([entry("a")]);
    ports.claim.mockRejectedValue(fail("lost"));
    await expect(actions.withdraw("a")).rejects.toThrow("lost");
    host([]);
    ports.claim.mockReset();
    ports.claim.mockImplementation(async ({ discard }) =>
      discard ? [] : [claimed("a")],
    );
    await actions.clear();
    expect(queued()).toEqual([]);
    expect(undelivered()).toEqual([]);
  });

  it("Given a withdrawal whose reply was lost, When the host then lists the message as undelivered and another interface takes it, Then it does not reappear as queued", async () => {
    const { actions, ports, host, queued, undelivered } = setup([entry("a")]);
    ports.claim.mockRejectedValue(fail("lost"));
    await expect(actions.withdraw("a")).rejects.toThrow("lost");
    host([], [entry("a")]);
    expect(queued()).toEqual([]);
    host([], []);
    expect(queued()).toEqual([]);
    expect(undelivered()).toEqual([]);
  });

  it("Given a lost claim on an own message, When the host restarts before a retry, Then the original content is still here", async () => {
    const { actions, ports, host, queued } = setup();
    await actions.submit(message);
    const [{ id }] = queued();
    host([entry(id)]);
    ports.claim.mockRejectedValue(fail("lost"));
    await expect(actions.withdraw(id)).rejects.toThrow("lost");
    host([]);
    host([], [], "run-2");
    expect(queued()).toEqual([
      expect.objectContaining({ id, text: "hello", images: [shot] }),
    ]);
  });
});

describe("排队动作：重连后自动了结没有应答的领取", () => {
  /** 断着线点了一次、没有应答；`left` 是重连后执行端的队列。 */
  async function lost(
    act: (actions: ReturnType<typeof setup>["actions"]) => Promise<unknown>,
    queued: MessageQueueEntry[],
    undelivered: MessageQueueEntry[] = [],
  ) {
    const ctx = setup(queued, undelivered);
    ctx.ports.claim.mockRejectedValue(fail("lost"));
    await expect(act(ctx.actions)).rejects.toThrow("lost");
    const [request] = ctx.ports.claim.mock.calls[0];
    ctx.ports.claim.mockReset();
    const drafts: string[] = [];
    const settle = () =>
      ctx.actions.settleClaims((draft) => drafts.push(draft.text));
    return { ...ctx, request, drafts, settle };
  }
  const withdrawA = () => lost((a) => a.withdraw("a"), [entry("a")]);

  it("Given another interface deleted the message meanwhile, When the queue arrives, Then the same claim is repeated once and the row leaves without a draft or an error", async () => {
    const { ports, host, queued, request, drafts, settle } = await withdrawA();
    ports.claim.mockRejectedValue(fail("gone"));
    await settle();
    expect(ports.claim).not.toHaveBeenCalled();

    host([]);
    expect(queued()).toHaveLength(1);
    await Promise.all([settle(), settle()]);
    expect(ports.claim).toHaveBeenCalledExactlyOnceWith(request);
    expect(queued()).toEqual([]);
    expect(drafts).toEqual([]);
    await settle();
    expect(ports.claim).toHaveBeenCalledOnce();
  });

  it("Given the claim did reach the host, When the queue arrives, Then the content comes back once", async () => {
    const { ports, host, queued, undelivered, drafts, settle } =
      await withdrawA();
    host([]);
    ports.claim.mockResolvedValue([claimed("a")]);
    await settle();
    await settle();
    expect(drafts).toEqual(["full a"]);
    expect([...queued(), ...undelivered()]).toEqual([]);
  });

  it("Given the connection only came back without a newer queue, When the host sends the same one again, Then the claim is settled", async () => {
    const ctx = setup([entry("a")]);
    const { actions, ports, host, store, queued } = ctx;
    ports.claim.mockImplementation(async () => {
      host([]);
      throw fail("lost");
    });
    await expect(actions.withdraw("a")).rejects.toThrow("lost");
    ports.claim.mockReset();
    ports.claim.mockResolvedValue([]);
    await actions.settleClaims(() => {});
    expect(ports.claim).not.toHaveBeenCalled();

    store.update((s) => applyQueueSnapshot(s, { ...s.snapshot! }));
    await actions.settleClaims(() => {});
    expect(ports.claim).toHaveBeenCalledOnce();
    expect(queued()).toEqual([]);
  });

  it("Given the host still lists the message, When settling, Then nothing is executed and the row stays usable", async () => {
    const { actions, ports, host, queued, drafts, settle } = await withdrawA();
    host([entry("a")]);
    await settle();
    expect(ports.claim).not.toHaveBeenCalled();
    expect(queued()).toEqual([
      expect.objectContaining({ id: "a", cancellable: true }),
    ]);
    expect(drafts).toEqual([]);

    ports.claim.mockResolvedValue([claimed("a")]);
    expect((await actions.withdraw("a"))?.text).toBe("full a");
  });

  it("Given the repeated claim gets no answer either, When settling again, Then it waits for the host's next queue", async () => {
    const { ports, host, queued, request, drafts, settle } = await withdrawA();
    host([]);
    ports.claim.mockRejectedValue(fail("lost"));
    await settle();
    await settle();
    expect(ports.claim).toHaveBeenCalledOnce();
    expect(queued()).toHaveLength(1);

    host([entry("b")]);
    ports.claim.mockReset();
    ports.claim.mockResolvedValue([claimed("a")]);
    await settle();
    expect(ports.claim).toHaveBeenCalledExactlyOnceWith(request);
    expect(drafts).toEqual(["full a"]);
    expect(queued().map((q) => q.id)).toEqual(["b"]);
  });

  it.each([
    ["delete", (a: ReturnType<typeof setup>["actions"]) => a.remove("a")],
    ["clear", (a: ReturnType<typeof setup>["actions"]) => a.clear()],
  ])(
    "Given the withdrawn row was then asked to go by %s without an answer, When the content comes back, Then it goes nowhere",
    async (_name, act) => {
      const { actions, ports, host, queued, undelivered, drafts, settle } =
        await withdrawA();
      host([]);
      ports.claim.mockRejectedValue(fail("lost"));
      await expect(act(actions)).rejects.toThrow("lost");
      host([]);
      ports.claim.mockReset();
      ports.claim.mockResolvedValue([claimed("a")]);
      await settle();
      expect(ports.claim).toHaveBeenCalledOnce();
      expect(drafts).toEqual([]);
      expect([...queued(), ...undelivered()]).toEqual([]);
    },
  );

  it("Given a delete or clear got no answer, When the queue arrives, Then the rows simply follow it and nothing is repeated", async () => {
    for (const act of [
      (a: ReturnType<typeof setup>["actions"]) => a.remove("a"),
      (a: ReturnType<typeof setup>["actions"]) => a.clear(),
    ]) {
      const { ports, host, queued, settle } = await lost(act, [entry("a")]);
      expect(queued()).toHaveLength(1);
      host([]);
      expect(queued()).toEqual([]);
      await settle();
      expect(ports.claim).not.toHaveBeenCalled();
    }
  });

  it("Given a mode change got no answer, When the queue arrives, Then the row shows the mode in force and nothing is repeated", async () => {
    const { actions, ports, host, queued } = setup([entry("a")]);
    ports.changeMode.mockRejectedValue(fail("lost"));
    await expect(actions.changeMode("a", "after_turn")).rejects.toThrow("lost");
    host([entry("a", { mode: "after_turn" })]);
    await actions.settleClaims(() => {});
    expect(queued()[0].mode).toBe("after_turn");
    expect(ports.changeMode).toHaveBeenCalledOnce();
    expect(ports.claim).not.toHaveBeenCalled();
  });

  it("Given several were being restored and only some left the host, When settling, Then only those are asked for and the rest stay usable", async () => {
    const { actions, ports, host, request, undelivered, drafts, settle } =
      await lost((a) => a.restore(), [], [entry("a"), entry("b"), entry("c")]);
    host([], [entry("b")]);
    ports.claim.mockResolvedValue([claimed("a"), claimed("c")]);
    await settle();
    expect(ports.claim).toHaveBeenCalledExactlyOnceWith({
      ...request,
      ids: ["a", "c"],
    });
    expect(drafts).toEqual(["full a\n\nfull c"]);
    expect(undelivered().map((q) => q.id)).toEqual(["b"]);

    ports.claim.mockReset();
    ports.claim.mockResolvedValue([claimed("b")]);
    expect((await actions.restore())?.text).toBe("full b");
    expect(ports.claim.mock.calls[0][0].claimId).not.toBe(request.claimId);
  });

  it.each(["automatic", "manual"])(
    "Given the user clicks again while the claim is being repeated, When the %s answer is first, Then the content comes back exactly once",
    async (first) => {
      const { actions, ports, host, queued, undelivered, drafts, settle } =
        await withdrawA();
      host([]);
      const answers = [
        deferred<ClaimedMessage[]>(),
        deferred<ClaimedMessage[]>(),
      ];
      ports.claim
        .mockReturnValueOnce(answers[0].promise)
        .mockReturnValueOnce(answers[1].promise);
      const settling = settle();
      const clicking = actions.withdraw("a");
      const order = first === "automatic" ? [0, 1] : [1, 0];
      for (const i of order) {
        answers[i].resolve([claimed("a")]);
        await (i === 0 ? settling : clicking);
      }
      const clicked = await clicking;
      expect([...drafts, ...(clicked ? [clicked.text] : [])]).toEqual([
        "full a",
      ]);
      expect([...queued(), ...undelivered()]).toEqual([]);
    },
  );

  it("Given the user deletes the row while the claim is being repeated, When the content comes back, Then it goes nowhere", async () => {
    const { actions, ports, host, queued, undelivered, drafts, settle } =
      await withdrawA();
    host([]);
    const answer = deferred<ClaimedMessage[]>();
    ports.claim.mockReturnValue(answer.promise);
    const settling = settle();
    const removing = actions.remove("a");
    answer.resolve([claimed("a")]);
    await Promise.all([settling, removing]);
    expect(drafts).toEqual([]);
    expect([...queued(), ...undelivered()]).toEqual([]);
  });

  it("Given the host restarted, When its new queue arrives, Then nothing is repeated and the own message keeps its content", async () => {
    const { actions, ports, host, store, undelivered } = setup();
    await actions.submit(message);
    const [{ id }] = queueView(store.get()).queued;
    host([entry(id)]);
    ports.claim.mockRejectedValue(fail("lost"));
    await expect(actions.withdraw(id)).rejects.toThrow("lost");
    ports.claim.mockReset();
    host([], [], "run-2");
    await actions.settleClaims(() => {});
    expect(ports.claim).not.toHaveBeenCalled();
    store.update((s) => settleMissing(s, []));
    expect(undelivered()).toEqual([
      expect.objectContaining({ id, text: "hello", images: [shot] }),
    ]);
  });

  it("Given the host restarts while the claim is being repeated, When it answers that the message is gone, Then the own message keeps its content", async () => {
    const { actions, ports, host, store, undelivered } = setup();
    await actions.submit(message);
    const [{ id }] = queueView(store.get()).queued;
    host([entry(id)]);
    ports.claim.mockRejectedValue(fail("lost"));
    await expect(actions.withdraw(id)).rejects.toThrow("lost");
    host([]);
    const answer = deferred<ClaimedMessage[]>();
    ports.claim.mockReturnValue(answer.promise);
    const settling = actions.settleClaims(() => {});
    answer.reject(fail("gone"));
    await settling;
    host([], [], "run-2");
    store.update((s) => settleMissing(s, []));
    expect(undelivered()).toEqual([
      expect.objectContaining({ id, text: "hello" }),
    ]);
  });

  it("Given an own message was gone, When the same host sends its queue again and restarts later, Then the message does not come back", async () => {
    const { actions, ports, host, store, queued, undelivered } = setup();
    await actions.submit(message);
    const [{ id }] = queued();
    host([entry(id)]);
    ports.claim.mockRejectedValue(fail("lost"));
    await expect(actions.withdraw(id)).rejects.toThrow("lost");
    host([]);
    ports.claim.mockRejectedValue(fail("gone"));
    await actions.settleClaims(() => {});
    store.update((s) => applyQueueSnapshot(s, { ...s.snapshot! }));
    host([], [], "run-2");
    store.update((s) => settleMissing(s, []));
    expect([...queued(), ...undelivered()]).toEqual([]);
  });

  it("Given the AI read the message instead, When its delivery is noted, Then the claim is dropped", async () => {
    const { ports, host, store, settle } = await withdrawA();
    store.update((s) => noteDelivered(s, ["a"]));
    host([]);
    await settle();
    expect(ports.claim).not.toHaveBeenCalled();
    expect(store.get().unanswered).toEqual([]);
  });
});
