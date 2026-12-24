import type { ChatImageAttachment } from "@agentre-hub/agentre-ui";
import { beforeEach, describe, expect, it } from "vitest";

import {
  queuedSurfaceReplies,
  useQueuedMessagesStore,
} from "../queued-messages-store";

const items = (key: number | string) =>
  (useQueuedMessagesStore.getState().queuedBySession.get(key)?.items ?? []).map(
    (q) => q.id,
  );
const dropped = (key: number | string) =>
  (useQueuedMessagesStore.getState().droppedBySession.get(key) ?? []).map(
    (q) => q.id,
  );
const shot = {
  id: "img",
  name: "shot.png",
  mime: "image/png",
  dataUrl: "data:image/png;base64,AQID",
} as unknown as ChatImageAttachment;

describe("queued-messages-store", () => {
  beforeEach(() => useQueuedMessagesStore.getState().__reset());

  it("append / consume all / clear", () => {
    useQueuedMessagesStore
      .getState()
      .append(1, { id: "a", text: "hello", cancellable: true });
    useQueuedMessagesStore
      .getState()
      .append(1, { id: "b", text: "world", cancellable: false });
    expect(
      useQueuedMessagesStore.getState().queuedBySession.get(1)?.items.length,
    ).toBe(2);

    const consumed = useQueuedMessagesStore.getState().consume(1);
    expect(consumed.map((m) => m.id)).toEqual(["a", "b"]);
    expect(useQueuedMessagesStore.getState().queuedBySession.has(1)).toBe(
      false,
    );
  });

  it("consume with ids removes matching entries", () => {
    useQueuedMessagesStore
      .getState()
      .append(1, { id: "a", text: "1", cancellable: true });
    useQueuedMessagesStore
      .getState()
      .append(1, { id: "b", text: "2", cancellable: true });
    useQueuedMessagesStore
      .getState()
      .append(1, { id: "c", text: "3", cancellable: false });

    const removed = useQueuedMessagesStore.getState().consume(1, ["a", "c"]);
    expect(removed.map((m) => m.id)).toEqual(["a", "c"]);
    const remaining = useQueuedMessagesStore.getState().queuedBySession.get(1);
    expect(remaining?.items.map((m) => m.id)).toEqual(["b"]);
  });

  it("clear removes all entries for session", () => {
    useQueuedMessagesStore
      .getState()
      .append(2, { id: "x", text: "x", cancellable: true });
    useQueuedMessagesStore.getState().clear(2);
    expect(useQueuedMessagesStore.getState().queuedBySession.has(2)).toBe(
      false,
    );
  });

  it("per-session isolation", () => {
    useQueuedMessagesStore
      .getState()
      .append(1, { id: "a", text: "1", cancellable: true });
    useQueuedMessagesStore
      .getState()
      .append(2, { id: "b", text: "2", cancellable: true });
    useQueuedMessagesStore.getState().clear(1);
    expect(useQueuedMessagesStore.getState().queuedBySession.has(1)).toBe(
      false,
    );
    expect(
      useQueuedMessagesStore.getState().queuedBySession.get(2)?.items.length,
    ).toBe(1);
  });

  it("clear on non-existent session is a no-op (referential stability)", () => {
    useQueuedMessagesStore
      .getState()
      .append(1, { id: "a", text: "1", cancellable: true });
    const before = useQueuedMessagesStore.getState().queuedBySession;
    useQueuedMessagesStore.getState().clear(999);
    expect(useQueuedMessagesStore.getState().queuedBySession).toBe(before);
  });

  it("settleTurn moves a failed turn's queue into dropped and clears it", () => {
    useQueuedMessagesStore
      .getState()
      .append(1, { id: "a", text: "hello", cancellable: true });
    useQueuedMessagesStore
      .getState()
      .append(1, { id: "b", text: "world", cancellable: false });

    useQueuedMessagesStore.getState().settleTurn(1, false);

    expect(useQueuedMessagesStore.getState().queuedBySession.has(1)).toBe(
      false,
    );
    expect(dropped(1)).toEqual(["a", "b"]);
  });

  it("settleTurn on an empty queue is a no-op (nothing to drop)", () => {
    const before = useQueuedMessagesStore.getState().queuedBySession;
    useQueuedMessagesStore.getState().settleTurn(1, false);
    expect(useQueuedMessagesStore.getState().queuedBySession).toBe(before);
    expect(dropped(1)).toEqual([]);
  });

  it("discarding the dropped messages clears the record", () => {
    useQueuedMessagesStore
      .getState()
      .append(1, { id: "a", text: "hello", cancellable: true });
    useQueuedMessagesStore.getState().settleTurn(1, false);
    expect(dropped(1)).toEqual(["a"]);

    useQueuedMessagesStore.getState().takeDropped(1, ["a"]);

    expect(dropped(1)).toEqual([]);
    expect(useQueuedMessagesStore.getState().queuedBySession.has(1)).toBe(
      false,
    );
  });

  it("Given dropped items, When some are taken, Then their texts and images come back in order and the rest stay", () => {
    const store = useQueuedMessagesStore.getState();
    store.append(1, {
      id: "a",
      text: "first",
      cancellable: true,
      images: [shot],
    });
    store.append(1, { id: "b", text: "second", cancellable: true });
    store.append(1, { id: "c", text: "third", cancellable: true });
    store.settleTurn(1, false);
    store.append(2, { id: "z", text: "other", cancellable: true });

    expect(store.takeDropped(1, ["a", "b"])).toEqual({
      text: "first\n\nsecond",
      images: [shot],
    });
    expect(dropped(1)).toEqual(["c"]);
    expect(items(1)).toEqual([]);
    expect(items(2)).toEqual(["z"]);
  });

  it("Given two turns left messages undelivered, Then neither session's nor the earlier batch's are lost", () => {
    const store = useQueuedMessagesStore.getState();
    store.append(1, { id: "a", text: "a", cancellable: true });
    store.settleTurn(1, false);
    store.append(2, { id: "b", text: "b", cancellable: true });
    store.settleTurn(2, false);
    store.append(1, { id: "c", text: "c", cancellable: true });
    store.settleTurn(1, false);

    expect(dropped(1)).toEqual(["a", "c"]);
    expect(dropped(2)).toEqual(["b"]);
  });

  it("Given a queued item, When its move-back starts and is refused, Then the withdrawing mark is set and then cleared on that item only", () => {
    useQueuedMessagesStore
      .getState()
      .append(1, { id: "a", text: "first", cancellable: true });
    useQueuedMessagesStore
      .getState()
      .append(1, { id: "b", text: "second", cancellable: true });

    useQueuedMessagesStore.getState().setWithdrawing(1, "a", true);
    expect(
      useQueuedMessagesStore
        .getState()
        .queuedBySession.get(1)
        ?.items.map((m) => [m.id, m.withdrawing ?? false]),
    ).toEqual([
      ["a", true],
      ["b", false],
    ]);

    useQueuedMessagesStore.getState().setWithdrawing(1, "a", false);
    expect(
      useQueuedMessagesStore.getState().queuedBySession.get(1)?.items[0]
        ?.withdrawing,
    ).toBeFalsy();
  });

  it("Given dropped items, When the AI takes some of them after all, Then only the rest stay dropped", () => {
    const store = useQueuedMessagesStore.getState();
    store.append(1, { id: "a", text: "1", cancellable: true });
    store.append(1, { id: "b", text: "2", cancellable: true });
    store.settleTurn(1, false);

    store.consume(2, ["a"]);
    expect(dropped(1)).toEqual(["a", "b"]);

    store.consume(1, ["a"]);
    expect(dropped(1)).toEqual(["b"]);

    store.consume(1, ["b"]);
    expect(useQueuedMessagesStore.getState().droppedBySession.has(1)).toBe(
      false,
    );
  });

  it("taking dropped messages when there are none is a referential no-op", () => {
    const before = useQueuedMessagesStore.getState().droppedBySession;
    expect(useQueuedMessagesStore.getState().takeDropped(1, ["a"])).toEqual({
      text: "",
      images: [],
    });
    expect(useQueuedMessagesStore.getState().droppedBySession).toBe(before);
  });

  it("__reset clears dropped too", () => {
    useQueuedMessagesStore
      .getState()
      .append(1, { id: "a", text: "x", cancellable: true });
    useQueuedMessagesStore.getState().settleTurn(1, false);
    useQueuedMessagesStore.getState().__reset();
    expect(dropped(1)).toEqual([]);
  });

  it("Given the AI took a message before the enqueue answer reached the page, When it is appended afterwards, Then it is not shown as queued", () => {
    const store = useQueuedMessagesStore.getState();
    store.consume(1, ["early"]);
    store.append(1, { id: "early", text: "already read", cancellable: true });
    store.append(1, { id: "later", text: "waiting", cancellable: true });

    expect(
      useQueuedMessagesStore
        .getState()
        .queuedBySession.get(1)
        ?.items.map((m) => m.id),
    ).toEqual(["later"]);
  });

  it("Given a message was just submitted, When the receipt arrives, Then the entry takes the engine's id and state", () => {
    const store = useQueuedMessagesStore.getState();
    store.enqueue("fp:conv", {
      id: "local",
      text: "look",
      mode: "insert",
      images: [shot],
    });
    expect(
      useQueuedMessagesStore.getState().queuedBySession.get("fp:conv")
        ?.items[0],
    ).toMatchObject({ id: "local", pending: true, mode: "insert" });

    store.adopt("fp:conv", "local", {
      queuedId: "q1",
      cancellable: true,
      mode: "after_turn",
      state: "after_turn",
      canSendNow: true,
    });

    expect(
      useQueuedMessagesStore.getState().queuedBySession.get("fp:conv")?.items,
    ).toEqual([
      expect.objectContaining({
        id: "q1",
        text: "look",
        images: [shot],
        pending: false,
        mode: "after_turn",
        state: "after_turn",
        canSendNow: true,
      }),
    ]);
  });

  it("Given the AI read it before the receipt arrived, When the receipt is adopted, Then nothing stays queued, not even as undelivered", () => {
    const store = useQueuedMessagesStore.getState();
    const receipt = { queuedId: "q1", cancellable: true };
    store.enqueue(1, { id: "l1", text: "x", mode: "insert" });
    store.consume(1, ["q1"]);
    store.adopt(1, "l1", receipt);
    expect(items(1)).toEqual([]);

    store.enqueue(1, { id: "l2", text: "x", mode: "insert" });
    store.consume(1, ["q2"]);
    store.settleTurn(1, false);
    expect(dropped(1)).toEqual(["l2"]);
    store.adopt(1, "l2", { ...receipt, queuedId: "q2" });
    expect(dropped(1)).toEqual([]);
  });

  it("Given the turn failed before the receipt arrived, When it is adopted, Then the undelivered entry answers to the engine's id", () => {
    const store = useQueuedMessagesStore.getState();
    store.enqueue(1, { id: "l1", text: "x", mode: "insert" });
    store.settleTurn(1, false);
    store.adopt(1, "l1", { queuedId: "q1", cancellable: true });

    expect(items(1)).toEqual([]);
    expect(dropped(1)).toEqual(["q1"]);
    store.consume(1, ["q1"]);
    expect(dropped(1)).toEqual([]);
  });

  it("Given a refused message that will never be reported, When the turn ends normally, Then it leaves the bar although nothing is undelivered", () => {
    const store = useQueuedMessagesStore.getState();
    store.append(1, {
      id: "a",
      text: "x",
      cancellable: true,
      mode: "insert",
      state: "waiting_step",
    });
    store.markTaken(1, "a");
    store.settleTurn(1, true);

    expect(items(1)).toEqual([]);
    expect(dropped(1)).toEqual([]);
  });

  it("Given one queued message, When it is marked undelivered, Then it moves to the undelivered ones", () => {
    const store = useQueuedMessagesStore.getState();
    store.append(1, { id: "a", text: "a", cancellable: true });
    store.append(1, { id: "b", text: "b", cancellable: true });
    store.undeliver(1, "a");

    expect(items(1)).toEqual(["b"]);
    expect(dropped(1)).toEqual(["a"]);
  });

  describe("queuedSurfaceReplies", () => {
    const reply = {
      message: 0,
      surface: "tag:quiz",
      index: 0,
      digest: "dig",
      values: { tb: 8 },
      text: "8 TB",
    };

    it("Given a queued reply, When it is withdrawn, Then it leaves; other messages do not change the snapshot", () => {
      const store = useQueuedMessagesStore.getState();
      store.append(1, { id: "a", text: "hello", cancellable: true });
      expect(queuedSurfaceReplies.getSnapshot(1)).toEqual([]);
      expect(queuedSurfaceReplies.getSnapshot(1)).toBe(
        queuedSurfaceReplies.getSnapshot(1),
      );

      store.append(1, {
        id: "b",
        text: "8 TB",
        cancellable: true,
        surfaceReply: reply,
      });
      const queued = queuedSurfaceReplies.getSnapshot(1);
      expect(queued).toEqual([reply]);
      store.append(2, { id: "c", text: "elsewhere", cancellable: true });
      expect(queuedSurfaceReplies.getSnapshot(1)).toBe(queued);
      expect(queuedSurfaceReplies.getSnapshot(2)).toEqual([]);

      store.withdraw(1, ["b"]);
      expect(queuedSurfaceReplies.getSnapshot(1)).toEqual([]);
    });

    it("Given a queued reply, When it is taken, Then it still counts until the turn ends, because its message shows up later", () => {
      const store = useQueuedMessagesStore.getState();
      store.append(1, {
        id: "a",
        text: "8 TB",
        cancellable: true,
        surfaceReply: reply,
      });
      store.consume(1, ["a"]);
      expect(items(1)).toEqual([]);
      expect(queuedSurfaceReplies.getSnapshot(1)).toEqual([reply]);

      store.settleTurn(1, true);
      expect(queuedSurfaceReplies.getSnapshot(1)).toEqual([]);
      expect(useQueuedMessagesStore.getState().queuedBySession.has(1)).toBe(
        false,
      );
    });

    it("Given a reply was listed as undelivered, When the engine takes it after all, Then it still counts until that turn ends", () => {
      const store = useQueuedMessagesStore.getState();
      store.append(1, {
        id: "a",
        text: "8 TB",
        cancellable: false,
        surfaceReply: reply,
      });
      store.settleTurn(1, false);
      store.consume(1, ["a"]);
      expect(dropped(1)).toEqual([]);
      expect(queuedSurfaceReplies.getSnapshot(1)).toEqual([reply]);

      store.settleTurn(1, true);
      expect(queuedSurfaceReplies.getSnapshot(1)).toEqual([]);
    });

    it("Given a reply was not delivered, When the user discards it, Then it leaves", () => {
      const store = useQueuedMessagesStore.getState();
      store.append(1, {
        id: "a",
        text: "8 TB",
        cancellable: false,
        surfaceReply: reply,
      });
      store.settleTurn(1, true);
      expect(queuedSurfaceReplies.getSnapshot(1)).toEqual([reply]);

      store.takeDropped(1, ["a"]);
      expect(queuedSurfaceReplies.getSnapshot(1)).toEqual([]);
    });
  });
});
