import {
  noteDelivered,
  noteInterrupted,
  type ChatImageAttachment,
} from "@agentre-hub/agentre-ui";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { queueEntry, showQueue } from "@/__tests__/helpers/message-queue";

import {
  queuedIdsOf,
  queuedSurfaceReplies,
  useMessageQueueStore,
} from "../message-queue-store";

const store = () => useMessageQueueStore.getState();
const shot = { dataUrl: "data:image/png;base64,AQID" } as ChatImageAttachment;

beforeEach(() => store().__reset());

describe("message-queue-store", () => {
  it("Given two sessions, When one queue changes, Then the other keeps its state untouched", () => {
    showQueue(1, { queued: [queueEntry("a")] });
    showQueue("fp:conv", { queued: [queueEntry("b")] });
    const other = store().queues.get(1);

    showQueue("fp:conv", { queued: [queueEntry("c")] });

    expect(queuedIdsOf(1)).toEqual(["a"]);
    expect(queuedIdsOf("fp:conv")).toEqual(["c"]);
    expect(store().queues.get(1)).toBe(other);
  });

  it("Given nothing changes, When an update runs, Then subscribers are not told", () => {
    const listener = vi.fn();
    const off = useMessageQueueStore.subscribe(listener);
    store().update(1, noteInterrupted);
    store().update(1, (state) => noteDelivered(state, []));
    off();

    expect(listener).not.toHaveBeenCalled();
    expect(store().queues.has(1)).toBe(false);
  });

  it("Given undelivered and delivered messages, Then only the waiting ones count as queued", () => {
    showQueue(1, {
      queued: [queueEntry("a"), queueEntry("b")],
      undelivered: [queueEntry("c")],
    });
    store().update(1, (state) => noteDelivered(state, ["a"]));

    expect(queuedIdsOf(1)).toEqual(["b"]);
  });

  it("Given two drafts come back while no composer shows the session, When one does, Then it gets both once, in order", () => {
    store().returnDraft(1, { text: "first", images: [shot] });
    store().returnDraft(1, { text: "second", images: [] });
    store().returnDraft(2, { text: "other", images: [] });

    expect(store().takeDraft(1)).toEqual({
      text: "first\n\nsecond",
      images: [shot],
    });
    expect(store().takeDraft(1)).toBeNull();
    expect(store().takeDraft(2)?.text).toBe("other");
  });

  it("Given a session is deleted, Then its queue and its waiting draft go with it", () => {
    showQueue(1, { undelivered: [queueEntry("a")] });
    showQueue(2, { queued: [queueEntry("b")] });
    store().returnDraft(1, { text: "x", images: [] });

    store().forget(1);

    expect(store().queues.has(1)).toBe(false);
    expect(store().takeDraft(1)).toBeNull();
    expect(queuedIdsOf(2)).toEqual(["b"]);
  });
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

  it("Given a reply queued from anywhere, When it is withdrawn, Then it leaves; other changes keep the same snapshot", () => {
    expect(queuedSurfaceReplies.getSnapshot(1)).toBe(
      queuedSurfaceReplies.getSnapshot(2),
    );
    const answered = queueEntry("b", {
      source: { device: "sha256:phone" },
      surfaceReplies: [reply],
    });
    showQueue(1, { queued: [answered] });
    const queued = queuedSurfaceReplies.getSnapshot(1);
    expect(queued).toEqual([reply]);

    showQueue(1, { queued: [answered, queueEntry("c")] });
    showQueue(2, { queued: [queueEntry("d")] });
    expect(queuedSurfaceReplies.getSnapshot(1)).toBe(queued);

    showQueue(1, { undelivered: [answered] });
    expect(queuedSurfaceReplies.getSnapshot(1)).toEqual([reply]);

    showQueue(1);
    expect(queuedSurfaceReplies.getSnapshot(1)).toEqual([]);
  });
});
