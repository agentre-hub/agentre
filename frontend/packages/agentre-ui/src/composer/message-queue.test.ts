import { describe, expect, it } from "vitest";

import type { SurfaceReply } from "../surfaces/history";
import {
  addSending,
  applyQueueSnapshot,
  createMessageQueue,
  noteDelivered,
  noteInterrupted,
  noteTurnEnded,
  ownMessageIds,
  queuedReplies,
  queueView,
  settleMissing,
  settleSending,
  type MessageQueueEntry,
  type MessageQueueSnapshot,
  type MessageQueueSource,
  type MessageQueueState,
  type OutgoingMessage,
} from "./message-queue";

const shot = {
  dataUrl: "data:image/png;base64,AAAA",
  mediaType: "image/png",
  name: "shot.png",
};

function entry(
  id: string,
  over: Partial<MessageQueueEntry> = {},
): MessageQueueEntry {
  return {
    id,
    text: `text ${id}`,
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
  };
}

function snap(
  revision: number,
  queued: MessageQueueEntry[] = [],
  undelivered: MessageQueueEntry[] = [],
  hostRunId = "run-1",
): MessageQueueSnapshot {
  return { hostRunId, revision, queued, undelivered };
}

const outgoing = (
  id: string,
  over: Partial<OutgoingMessage> = {},
): OutgoingMessage => ({
  id,
  text: `text ${id}`,
  images: [],
  mode: "insert",
  afterSeq: 10,
  ...over,
});

const reply = (text: string): SurfaceReply => ({
  message: 0,
  surface: "form",
  index: 0,
  digest: "d",
  text,
});

const queuedIds = (state: MessageQueueState) =>
  queueView(state).queued.map((q) => q.id);
const undeliveredIds = (state: MessageQueueState) =>
  queueView(state).undelivered.map((q) => q.id);

/** 依次作用一串迁移。 */
const run = (
  state: MessageQueueState,
  ...steps: ((s: MessageQueueState) => MessageQueueState)[]
) => steps.reduce((s, step) => step(s), state);
const snapshot = (s: MessageQueueSnapshot) => (state: MessageQueueState) =>
  applyQueueSnapshot(state, s);
const send =
  (id: string, over?: Partial<OutgoingMessage>) => (state: MessageQueueState) =>
    addSending(state, outgoing(id, over));
const settle =
  (
    id: string,
    outcome: Parameters<typeof settleSending>[2],
    queueRevision?: number,
  ) =>
  (state: MessageQueueState) =>
    settleSending(state, id, outcome, queueRevision);

describe("排队消息：快照", () => {
  it("Given a snapshot, When viewed, Then every message shows in the host's order with its operations and image count", () => {
    const { queued, undelivered } = queueView(
      applyQueueSnapshot(
        createMessageQueue(),
        snap(
          1,
          [
            entry("a", { imageCount: 2 }),
            entry("b", {
              mode: "after_turn",
              state: "after_turn",
              cancellable: false,
              canSendNow: false,
            }),
          ],
          [entry("c", { state: "", cancellable: false })],
        ),
      ),
    );

    expect(queued).toEqual([
      expect.objectContaining({
        id: "a",
        text: "text a",
        imageCount: 2,
        mode: "insert",
        state: "waiting_step",
        cancellable: true,
        canSendNow: true,
        canSwitchMode: true,
      }),
      expect.objectContaining({
        id: "b",
        mode: "after_turn",
        cancellable: false,
        canSendNow: false,
      }),
    ]);
    expect(undelivered).toEqual([
      expect.objectContaining({ id: "c", cancellable: false }),
    ]);
  });

  it.each([
    ["older", 4],
    ["duplicate", 5],
  ])(
    "Given an %s revision from the same host run, When it arrives late, Then nothing changes",
    (_name, revision) => {
      const current = applyQueueSnapshot(
        createMessageQueue(),
        snap(5, [entry("a")]),
      );
      expect(applyQueueSnapshot(current, snap(revision, [entry("b")]))).toBe(
        current,
      );
    },
  );

  it("Given the host restarted, When its first snapshot has a lower revision, Then it replaces everything and the old run can no longer speak", () => {
    const restarted = run(
      createMessageQueue(),
      snapshot(snap(9, [entry("a")], [entry("b")])),
      snapshot(snap(1, [entry("c")], [], "run-2")),
    );
    expect(queuedIds(restarted)).toEqual(["c"]);
    expect(undeliveredIds(restarted)).toEqual([]);

    expect(applyQueueSnapshot(restarted, snap(10, [entry("a")]))).toBe(
      restarted,
    );
  });
});

describe("排队消息：正在发送的一条", () => {
  it("Given a message just submitted, When viewed, Then it shows after the queued ones as being sent, with its images", () => {
    const state = run(
      createMessageQueue(),
      snapshot(snap(1, [entry("a")])),
      send("mine", { images: [shot] }),
    );
    expect(queuedIds(state)).toEqual(["a", "mine"]);
    expect(queueView(state).queued[1]).toMatchObject({
      pending: true,
      cancellable: false,
      images: [shot],
      mode: "insert",
      own: true,
    });
  });

  it("Given the host's snapshot arrives before the submit reply, When viewed before and after the reply, Then it shows once, as the host has it", () => {
    const early = run(
      createMessageQueue(),
      send("mine"),
      snapshot(snap(1, [entry("mine")])),
    );
    const replied = settleSending(early, "mine", "accepted");
    for (const state of [early, replied]) {
      expect(queueView(state).queued).toEqual([
        expect.objectContaining({ id: "mine", cancellable: true, own: true }),
      ]);
      expect(queueView(state).queued[0].pending).toBeFalsy();
    }
  });

  it("Given the reply arrives first, When no snapshot has mentioned it yet, Then it stays until one does", () => {
    const replied = run(
      createMessageQueue(),
      snapshot(snap(1)),
      send("mine"),
      settle("mine", "accepted"),
    );
    expect(queuedIds(replied)).toEqual(["mine"]);
    expect(
      queueView(applyQueueSnapshot(replied, snap(2, [entry("mine")]))).queued,
    ).toEqual([expect.objectContaining({ id: "mine", cancellable: true })]);
  });

  it("Given an older snapshot arrives while a message is still being sent, Then the message is kept", () => {
    const state = run(
      createMessageQueue(),
      send("mine"),
      snapshot(snap(1, [entry("a")])),
    );
    expect(queuedIds(state)).toEqual(["a", "mine"]);
  });

  it("Given the AI read it before the reply, When the reply arrives, Then it does not come back", () => {
    const bySnapshots = run(
      createMessageQueue(),
      send("mine"),
      snapshot(snap(1, [entry("mine")])),
      snapshot(snap(2)),
      settle("mine", "accepted"),
    );
    const byEvent = run(
      createMessageQueue(),
      send("mine"),
      (s) => noteDelivered(s, ["mine"]),
      settle("mine", "accepted"),
    );
    expect(queuedIds(bySnapshots)).toEqual([]);
    expect(queuedIds(byEvent)).toEqual([]);
  });

  it("Given a snapshot from before the host took the message arrives after the reply, When the next one lists it, Then it never left the bar", () => {
    const behind = run(
      createMessageQueue(),
      snapshot(snap(1)),
      send("mine", { images: [shot] }),
      settle("mine", "accepted", 3),
      snapshot(snap(2, [entry("a")])),
    );
    expect(queueView(behind).queued).toEqual([
      expect.objectContaining({ id: "a" }),
      expect.objectContaining({ id: "mine", pending: true, images: [shot] }),
    ]);
    const listed = applyQueueSnapshot(
      behind,
      snap(3, [entry("a"), entry("mine")]),
    );
    expect(queuedIds(listed)).toEqual(["a", "mine"]);
    expect(queueView(listed).queued[1].pending).toBeFalsy();
  });

  it("Given the AI read the message before the host could list it, When the reply and the snapshot without it arrive in either order, Then it stops showing as being sent", () => {
    const replyFirst = run(
      createMessageQueue(),
      snapshot(snap(1)),
      send("mine"),
      settle("mine", "accepted", 2),
    );
    expect(queuedIds(replyFirst)).toEqual(["mine"]);
    expect(queuedIds(applyQueueSnapshot(replyFirst, snap(2)))).toEqual([]);

    for (const revision of [2, 5]) {
      const snapshotFirst = run(
        createMessageQueue(),
        snapshot(snap(1)),
        send("mine"),
        snapshot(snap(revision)),
      );
      expect(queuedIds(snapshotFirst)).toEqual(["mine"]);
      expect(
        queuedIds(settleSending(snapshotFirst, "mine", "accepted", 2)),
      ).toEqual([]);
    }
  });

  it("Given the snapshot that came while sending is older than the acceptance, When the reply arrives, Then the message waits for a newer one", () => {
    const state = run(
      createMessageQueue(),
      send("mine"),
      snapshot(snap(2, [entry("a")])),
      settle("mine", "accepted", 3),
    );
    expect(queuedIds(state)).toEqual(["a", "mine"]);
  });

  it("Given an accepted message, When the host restarted, Then a lower revision still says it is unknown there", () => {
    const state = run(
      createMessageQueue(),
      snapshot(snap(8)),
      send("mine"),
      settle("mine", "accepted", 9),
      snapshot(snap(1, [], [], "run-2")),
      (s) => settleMissing(s, []),
    );
    expect(queuedIds(state)).toEqual([]);
    expect(undeliveredIds(state)).toEqual(["mine"]);
  });

  it("Given a message is reported delivered, When the snapshot still lists it, Then it no longer shows as queued or undelivered", () => {
    const state = run(
      createMessageQueue(),
      snapshot(snap(1, [entry("a"), entry("b")], [entry("c")])),
      (s) => noteDelivered(s, ["a", "c"]),
    );
    expect(queuedIds(state)).toEqual(["b"]);
    expect(undeliveredIds(state)).toEqual([]);
  });

  it("Given the host refused it, When settled, Then it is gone; and When the host already lists it, Then a late refusal changes nothing", () => {
    expect(
      queuedIds(
        run(createMessageQueue(), send("mine"), settle("mine", "refused")),
      ),
    ).toEqual([]);
    expect(
      queuedIds(
        run(
          createMessageQueue(),
          send("mine"),
          snapshot(snap(1, [entry("mine")])),
          settle("mine", "refused"),
        ),
      ),
    ).toEqual(["mine"]);
  });
});

describe("排队消息：应答丢了", () => {
  const lost = run(
    createMessageQueue(),
    snapshot(snap(3)),
    send("mine", { images: [shot] }),
    settle("mine", "lost"),
  );

  it("Given the reply was lost, When a later snapshot lists the message, Then it is queued once", () => {
    const state = applyQueueSnapshot(lost, snap(4, [entry("mine")]));
    expect(queueView(state).queued).toEqual([
      expect.objectContaining({ id: "mine", cancellable: true }),
    ]);
    expect(settleMissing(state, [])).toBe(state);
  });

  it("Given the reply was lost, When the reconnect repeats the same revision without it, Then the transcript decides", () => {
    const state = applyQueueSnapshot(lost, snap(3));
    expect(queuedIds(state)).toEqual(["mine"]);
    expect(undeliveredIds(state)).toEqual([]);

    const undelivered = settleMissing(state, []);
    expect(queuedIds(undelivered)).toEqual([]);
    expect(queueView(undelivered).undelivered).toEqual([
      expect.objectContaining({
        id: "mine",
        text: "text mine",
        images: [shot],
      }),
    ]);

    const delivered = settleMissing(state, [{ seq: 11, text: "text mine" }]);
    expect(queuedIds(delivered)).toEqual([]);
    expect(undeliveredIds(delivered)).toEqual([]);
  });

  it("Given it was listed as undelivered here, When the host turns out to have it after all, Then only the host's copy shows", () => {
    const state = run(
      lost,
      snapshot(snap(3)),
      (s) => settleMissing(s, []),
      snapshot(snap(4, [entry("mine")])),
    );
    expect(queuedIds(state)).toEqual(["mine"]);
    expect(undeliveredIds(state)).toEqual([]);
  });
});

describe("排队消息：执行端重启", () => {
  const restart = (...ids: string[]) =>
    run(
      createMessageQueue(),
      ...ids.map((id) => send(id)),
      snapshot(
        snap(5, [
          ...ids.map((id) => entry(id)),
          entry("theirs", { source: { device: "sha256:other" } }),
        ]),
      ),
      ...ids.map((id) => settle(id, "accepted")),
      snapshot(snap(1, [], [], "run-2")),
    );

  it("Given own messages without a delivery record, When the transcript is checked, Then they become undelivered here in full, and others' messages do not", () => {
    const state = settleMissing(
      run(
        createMessageQueue(),
        send("mine", { text: "the whole text", images: [shot] }),
        snapshot(snap(5, [entry("mine", { text: "the who", imageCount: 1 })])),
        snapshot(snap(1, [], [], "run-2")),
      ),
      [{ seq: 10, text: "the whole text" }],
    );
    expect(queueView(state).undelivered).toEqual([
      expect.objectContaining({
        id: "mine",
        text: "the whole text",
        images: [shot],
        own: true,
      }),
    ]);
    expect(undeliveredIds(settleMissing(restart("a"), []))).toEqual(["a"]);
  });

  it("Given an own message was already undelivered on the host, When the host restarts, Then it is not lost", () => {
    const state = run(
      createMessageQueue(),
      send("mine"),
      snapshot(snap(5, [], [entry("mine")])),
      snapshot(snap(1, [], [], "run-2")),
      (s) => settleMissing(s, []),
    );
    expect(undeliveredIds(state)).toEqual(["mine"]);
  });

  it.each([
    ["one message on its own", ["text a"], ["b"]],
    ["adjacent messages merged into one", ["text a\n\ntext b"], []],
    [
      "own messages merged with another sender's",
      ["text a\n\ntext b\n\ntext theirs"],
      [],
    ],
    ["text that only contains the message", ["see text a please"], ["a", "b"]],
  ])(
    "Given the transcript shows %s, When checked, Then only the unmatched ones are undelivered",
    (_name, texts, expected) => {
      const rows = texts.map((text, i) => ({ seq: 11 + i, text }));
      expect(undeliveredIds(settleMissing(restart("a", "b"), rows))).toEqual(
        expected,
      );
    },
  );

  it("Given the same text was sent twice, When the transcript has it once, Then one of them is undelivered, also after checking again", () => {
    const state = run(
      createMessageQueue(),
      send("a", { text: "continue" }),
      send("b", { text: "continue" }),
      snapshot(snap(5, [entry("a"), entry("b")])),
      snapshot(snap(1, [], [], "run-2")),
    );
    const rows = [{ seq: 11, text: "continue" }];
    const once = settleMissing(state, rows);
    expect(undeliveredIds(once)).toEqual(["b"]);
    expect(undeliveredIds(settleMissing(once, rows))).toEqual(["b"]);
  });

  it("Given it was listed as undelivered, When its row reaches the transcript later, Then it is withdrawn from the list", () => {
    const state = settleMissing(restart("a"), []);
    expect(
      undeliveredIds(settleMissing(state, [{ seq: 12, text: "text a" }])),
    ).toEqual([]);
  });

  it("Given messages the host already finished with, When it restarts, Then they are not brought back", () => {
    const state = run(
      createMessageQueue(),
      send("mine"),
      snapshot(snap(1, [entry("mine")])),
      snapshot(snap(2)),
      snapshot(snap(1, [], [], "run-2")),
      (s) => settleMissing(s, []),
    );
    expect(undeliveredIds(state)).toEqual([]);
  });
});

describe("排队消息：被停下时还在发送", () => {
  it("Given the turn was cut short while a message was being sent, When it is settled as undelivered, Then it stays here and a transcript check does not remove it", () => {
    const state = run(
      createMessageQueue(),
      send("mine"),
      noteInterrupted,
      settle("mine", "undelivered"),
      (s) => settleMissing(s, [{ seq: 12, text: "text mine" }]),
    );
    expect(undeliveredIds(state)).toEqual(["mine"]);
  });
});

describe("排队消息：本页发出的编号", () => {
  it("Given ids kept across a reload, When the host lists them as undelivered, Then only those count as this page's own", () => {
    const before = run(createMessageQueue(), send("mine"));
    const state = applyQueueSnapshot(
      createMessageQueue(ownMessageIds(before)),
      snap(1, [], [entry("mine"), entry("theirs")]),
    );
    expect(queueView(state).undelivered.map((q) => [q.id, !!q.own])).toEqual([
      ["mine", true],
      ["theirs", false],
    ]);
  });
});

describe("排队消息：来源", () => {
  const viewer = {
    localFingerprint: "sha256:me",
    host: { fingerprint: "sha256:host", name: "Studio" },
    resolveDeviceName: (fp: string) =>
      fp === "sha256:known" ? "Laptop" : undefined,
  };
  const sourceOf = (source: MessageQueueSource, by = viewer) =>
    queueView(
      applyQueueSnapshot(
        createMessageQueue(),
        snap(1, [entry("a", { source })]),
      ),
      by,
    ).queued[0].source;

  const long = `sha256:${"0123456789abcdef".repeat(4)}`;
  it.each<[string, MessageQueueSource, unknown]>([
    [
      "another device with a name",
      { device: "sha256:x", name: "Phone" },
      { device: "Phone" },
    ],
    [
      "a device only this side can name",
      { device: "sha256:known" },
      { device: "Laptop" },
    ],
    [
      "a device nobody can name",
      { device: long },
      { device: "sha256:0123456789ab" },
    ],
    [
      "this interface's own identity",
      { device: "sha256:me", name: "Me" },
      undefined,
    ],
    ["the host device's own window", {}, { device: "Studio" }],
    [
      "an app running on this same device",
      { device: "sha256:me", origin: { kind: "app", name: "Board" } },
      { origin: { kind: "app", name: "Board" } },
    ],
  ])(
    "Given a message from %s, When viewed, Then the source says so",
    (_n, source, expected) => {
      expect(sourceOf(source)).toEqual(expected);
    },
  );

  it("Given the viewer is the executing device, When a message has no device, Then no source is shown", () => {
    expect(
      sourceOf(
        {},
        { ...viewer, host: { ...viewer.host, fingerprint: "sha256:me" } },
      ),
    ).toBeUndefined();
    expect(
      queueView(applyQueueSnapshot(createMessageQueue(), snap(1, [entry("a")])))
        .queued[0].source,
    ).toBeUndefined();
  });

  it("Given a message this page sent, When the host does not say which device it came from, Then no source is shown", () => {
    const state = run(
      createMessageQueue(),
      send("mine"),
      snapshot(snap(1, [entry("mine")])),
    );
    expect(queueView(state, viewer).queued[0].source).toBeUndefined();
  });
});

describe("排队消息：界面插件的回话", () => {
  it("Given replies queued, undelivered and still being sent, When read, Then the ones being sent are left out", () => {
    const state = run(
      createMessageQueue(),
      send("mine", { surfaceReply: reply("sending") }),
      snapshot(
        snap(
          1,
          [entry("a", { surfaceReplies: [reply("queued")] })],
          [entry("b", { surfaceReplies: [reply("undelivered")] })],
        ),
      ),
    );
    expect(queuedReplies(state).map((r) => r.text)).toEqual([
      "queued",
      "undelivered",
    ]);
  });

  it("Given a listed reply was delivered, When the host still lists it, Then it keeps counting until a snapshot drops it", () => {
    let state = applyQueueSnapshot(
      createMessageQueue(),
      snap(1, [entry("a", { surfaceReplies: [reply("queued")] })]),
    );
    state = noteDelivered(state, ["a"]);
    expect(queuedIds(state)).toEqual([]);
    expect(queuedReplies(state).map((r) => r.text)).toEqual(["queued"]);
    // 轮结束不算数：列过的要等快照不再列它。
    state = noteTurnEnded(state);
    state = applyQueueSnapshot(
      state,
      snap(2, [entry("a", { surfaceReplies: [reply("queued")] })]),
    );
    expect(queuedReplies(state).map((r) => r.text)).toEqual(["queued"]);
    state = applyQueueSnapshot(state, snap(3));
    expect(queuedReplies(state)).toEqual([]);
  });

  it("Given a reply was delivered before any snapshot listed it, When the turn ends, Then it stops counting", () => {
    let state = addSending(
      createMessageQueue(),
      outgoing("a", { surfaceReply: reply("mine") }),
    );
    state = noteDelivered(settleSending(state, "a", "accepted"), ["a"]);
    expect(queuedReplies(state).map((r) => r.text)).toEqual(["mine"]);
    state = applyQueueSnapshot(state, snap(1));
    expect(queuedReplies(state).map((r) => r.text)).toEqual(["mine"]);
    expect(queuedReplies(noteTurnEnded(state))).toEqual([]);
  });

  it("Given a delivered reply was never listed, When a later snapshot lists then drops it, Then it stops counting", () => {
    let state = addSending(
      createMessageQueue(),
      outgoing("a", { surfaceReply: reply("mine") }),
    );
    state = noteDelivered(state, ["a"]);
    state = applyQueueSnapshot(state, snap(1, [entry("a")]));
    expect(queuedReplies(state).map((r) => r.text)).toEqual(["mine"]);
    expect(queuedReplies(applyQueueSnapshot(state, snap(2)))).toEqual([]);
  });

  it("Given a delivered reply, When the host restarts, Then it stops counting", () => {
    let state = applyQueueSnapshot(
      createMessageQueue(),
      snap(1, [entry("a", { surfaceReplies: [reply("queued")] })]),
    );
    state = noteDelivered(state, ["a"]);
    expect(
      queuedReplies(applyQueueSnapshot(state, snap(1, [], [], "run-2"))),
    ).toEqual([]);
  });

  it("Given a change that touches no reply, When read again, Then the same array comes back", () => {
    const first = applyQueueSnapshot(
      createMessageQueue(),
      snap(1, [entry("a", { surfaceReplies: [reply("queued")] })]),
    );
    const second = applyQueueSnapshot(
      first,
      snap(2, [
        entry("a", { surfaceReplies: [reply("queued")], mode: "after_turn" }),
        entry("b"),
      ]),
    );
    expect(queuedReplies(second)).toBe(queuedReplies(first));
    expect(queuedReplies(createMessageQueue())).toBe(
      queuedReplies(applyQueueSnapshot(createMessageQueue(), snap(1))),
    );
  });
});
