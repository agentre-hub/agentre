import { describe, expect, it } from "vitest";

import type { ChatImageAttachment } from "./chat-composer";
import {
  adoptSteerHandle,
  applySteerReceipt,
  clearSteerQueue,
  consumeSteers,
  dropSteers,
  emptySteerQueue,
  enqueueSteer,
  markSteerChanging,
  markSteerNotCancellable,
  markSteerTaken,
  markSteerWithdrawing,
  type QueuedItem,
  type SteerDeliveryProfile,
  type SteerQueueState,
  settleSteerTurn,
  steerSurfaceReplies,
  enqueueSettledSteer,
  expectedSteerMode,
  steerDeliveryTraits,
  toSteerReceipt,
  steerDraft,
  withdrawSteer,
} from "./steer-queue";

/** 攒一条已经拿到权威句柄的排队消息（宿主发送成功之后的常态）。 */
function settled(
  id: string,
  text: string,
  cancellable = true,
): SteerQueueState {
  return adoptSteerHandle(
    enqueueSteer(emptySteerQueue, { id: `local-${id}`, text }),
    `local-${id}`,
    { queuedId: id, cancellable },
  );
}

describe("steer queue", () => {
  it("给定刚提交的一条插话，当入队，则它先以本地句柄挂着且不可撤销", () => {
    // 提交那一刻就要挂 chip：输入框已经被清空，这一段字此刻只存在于队列里。
    // 权威句柄要等应答，所以撤回键先不给 —— 拿本地号去撤是撤不到任何东西的。
    const state = enqueueSteer(emptySteerQueue, {
      id: "local-1",
      text: "等一下",
    });

    expect(state.items).toEqual([
      { id: "local-1", text: "等一下", cancellable: false, pending: true },
    ]);
  });

  it("给定应答带回权威句柄，当认领，则句柄与可撤销随之落定", () => {
    const state = settled("desktop-42", "等一下");

    expect(state.items).toEqual([
      { id: "desktop-42", text: "等一下", cancellable: true, pending: false },
    ]);
  });

  it("给定消费事件先于应答到达，当认领那个已被消费的句柄，则这条不复活", () => {
    // 对端取得快时事件会插到应答前面。不记这一笔的话，认领会把一条已经进了转录的
    // 消息重新挂回队列，而此后再没有任何东西能把它清掉。
    const enqueued = enqueueSteer(emptySteerQueue, {
      id: "local-1",
      text: "等一下",
    });
    const consumed = consumeSteers(enqueued, [
      { queuedId: "desktop-42", text: "等一下" },
    ]);

    const state = adoptSteerHandle(consumed, "local-1", {
      queuedId: "desktop-42",
      cancellable: true,
    });

    expect(state.items).toEqual([]);
  });

  it("给定后端取走了一条，当按句柄消费，则对应的那条消失", () => {
    const state = consumeSteers(settled("desktop-42", "等一下"), [
      { queuedId: "desktop-42", text: "等一下" },
    ]);

    expect(state.items).toEqual([]);
  });

  it("给定别的端排的消息被消费，当句柄对不上，则本地这条一动不动", () => {
    // 同一条会话上别的端也能插话，它的消费事件同样扇给这一屏。按文本猜会把自己
    // 那条清掉 —— 屏幕上那句话没了，可它还排在对端的队列里。
    const state = consumeSteers(settled("desktop-42", "等一下"), [
      { queuedId: "other-7", text: "等一下" },
    ]);

    expect(state.items).toHaveLength(1);
    expect(state.items[0].id).toBe("desktop-42");
  });

  it("给定没落定的两条同文本，当消费到达，则只抵消最早那一条", () => {
    const two = enqueueSteer(
      enqueueSteer(emptySteerQueue, { id: "local-1", text: "等一下" }),
      { id: "local-2", text: "等一下" },
    );

    const state = consumeSteers(two, [
      { queuedId: "desktop-42", text: "等一下" },
    ]);

    expect(state.items.map((q) => q.id)).toEqual(["local-2"]);
  });

  it("给定同一条消费事件到达两次，当再消费一次，则什么都不发生", () => {
    // 同一条 steer_consumed 会以预览与持久两种形态各到一次。
    const once = consumeSteers(settled("desktop-42", "等一下"), [
      { queuedId: "desktop-42", text: "等一下" },
    ]);
    const twice = consumeSteers(once, [
      { queuedId: "desktop-42", text: "等一下" },
    ]);

    expect(twice.items).toEqual([]);
  });

  it("给定用户撤回了一条，当按对端返回的句柄移除，则它从队列里消失", () => {
    const state = dropSteers(settled("desktop-42", "等一下"), ["desktop-42"]);

    expect(state.items).toEqual([]);
  });

  it("给定撤回被对端拒了，当标记这条撤不掉，则它留在原位、转成锁住并带上对端那句话", () => {
    // 撤不掉最常见的原因就是它刚好被取走了 —— 那时紧接着的消费事件会把它清掉。
    // 所以这里不弹全局提示、也不乐观清掉：那条字还排着，它只是撤不动了。
    const state = markSteerNotCancellable(
      settled("desktop-42", "等一下"),
      "desktop-42",
      "这条已经被取走了",
    );

    expect(state.items).toEqual([
      {
        id: "desktop-42",
        text: "等一下",
        cancellable: false,
        pending: false,
        note: "这条已经被取走了",
      },
    ]);
  });

  it("给定一轮结束，当清空队列，则连同已消费的记录一起归零", () => {
    const state = clearSteerQueue(settled("desktop-42", "等一下"));

    expect(state).toEqual(emptySteerQueue);
  });
});

describe("steer queue · 撤回到输入框", () => {
  it("给定一条可撤回的插话，当标记撤回中，则只有这一条带 withdrawing，其余不动", () => {
    const base = adoptSteerHandle(
      enqueueSteer(settled("a", "第一条"), { id: "local-b", text: "第二条" }),
      "local-b",
      { queuedId: "b", cancellable: true },
    );

    const state = markSteerWithdrawing(base, "a", true);

    expect(state.items.map((q) => [q.id, q.withdrawing ?? false])).toEqual([
      ["a", true],
      ["b", false],
    ]);
  });

  it("给定一条撤回中的插话，当撤回被拒，则撤回中标记被清掉、条目留在原位", () => {
    const pending = markSteerWithdrawing(settled("a", "第一条"), "a", true);

    const state = markSteerWithdrawing(pending, "a", false);

    expect(state.items).toHaveLength(1);
    expect(state.items[0].withdrawing).toBeFalsy();
  });

  it("给定队列里没有这一条（已被取走），当标记撤回中，则原样返回", () => {
    const base = settled("a", "第一条");

    expect(markSteerWithdrawing(base, "gone", true)).toBe(base);
  });
});

describe("settleSteerTurn", () => {
  const mixed = () =>
    enqueueSteer(
      enqueueSettledSteer(
        enqueueSettledSteer(emptySteerQueue, {
          id: "held",
          text: "还扣在宿主这边",
          cancellable: true,
        }),
        { id: "sent", text: "已经送进 CLI", cancellable: false },
      ),
      { id: "local", text: "还没拿到句柄" },
    );

  it("给定一轮正常结束，则撤得掉的仍排着（后端会按批接着送），其余算没送达", () => {
    const { queue, undelivered } = settleSteerTurn(mixed(), true);

    expect(queue.items.map((q) => q.id)).toEqual(["held"]);
    expect(undelivered.map((q) => q.id)).toEqual(["sent", "local"]);
  });

  it("给定一轮出错或被停止，则一条都不会再送，全部算没送达", () => {
    const { queue, undelivered } = settleSteerTurn(mixed(), false);

    expect(queue).toBe(emptySteerQueue);
    expect(undelivered.map((q) => q.id)).toEqual(["held", "sent", "local"]);
  });

  it("给定正常结束且全都还排着，则队列原样不动", () => {
    const state = enqueueSettledSteer(emptySteerQueue, {
      id: "held",
      text: "x",
      cancellable: true,
    });

    expect(settleSteerTurn(state, true)).toEqual({
      queue: state,
      undelivered: [],
    });
  });
});

const shot: ChatImageAttachment = {
  dataUrl: "data:image/png;base64,AAAA",
  mediaType: "image/png",
  name: "shot.png",
};
const shot2: ChatImageAttachment = { ...shot, name: "shot2.png" };

function queueOf(...items: QueuedItem[]): SteerQueueState {
  return items.reduce(enqueueSettledSteer, emptySteerQueue);
}

describe("steer queue · 送达方式", () => {
  it("给定带图片的插话按「插入」提交，当回执说改成了完成后发送，则以回执为准、图片还在", () => {
    const sent = enqueueSteer(emptySteerQueue, {
      id: "local-1",
      text: "对一下间距",
      mode: "insert",
      images: [shot],
    });
    expect(sent.items[0]).toMatchObject({
      mode: "insert",
      images: [shot],
      pending: true,
    });

    const state = adoptSteerHandle(sent, "local-1", {
      queuedId: "q1",
      cancellable: true,
      mode: "after_turn",
      state: "after_turn",
      canSendNow: true,
    });

    expect(state.items[0]).toMatchObject({
      id: "q1",
      mode: "after_turn",
      state: "after_turn",
      canSendNow: true,
      cancellable: true,
      images: [shot],
      pending: false,
    });
  });

  it("给定改送达方式在途，当回执到达，则只有这一条换成实际采用的方式，在途标记清掉", () => {
    const base = queueOf(
      {
        id: "a",
        text: "一",
        cancellable: true,
        mode: "insert",
        state: "waiting_step",
        canSwitchMode: true,
      },
      { id: "b", text: "二", cancellable: true, mode: "insert" },
    );
    const inFlight = markSteerChanging(base, "a", "mode");
    expect(inFlight.items.map((q) => q.changing)).toEqual(["mode", undefined]);

    const state = applySteerReceipt(inFlight, "a", {
      cancellable: false,
      mode: "after_turn",
      state: "sent",
      canSendNow: false,
    });

    expect(state.items[0]).toEqual({
      id: "a",
      text: "一",
      cancellable: false,
      pending: false,
      mode: "after_turn",
      state: "sent",
      canSendNow: false,
      canSwitchMode: true,
    });
    expect(state.items[1]).toBe(inFlight.items[1]);
  });

  it("给定改送达方式没成功（与消息无关的错误），当摘掉在途标记，则这一条原样还能再点", () => {
    const base = queueOf({
      id: "a",
      text: "一",
      cancellable: true,
      mode: "insert",
      state: "waiting_step",
    });

    const state = markSteerChanging(
      markSteerChanging(base, "a", "now"),
      "a",
      null,
    );

    expect(state).toEqual(base);
  });

  it("给定改送达方式被拒（已经被读走），则这一条留在原位等消费事件，不再给任何操作", () => {
    const base = markSteerChanging(
      queueOf({
        id: "a",
        text: "一",
        cancellable: true,
        mode: "insert",
        state: "waiting_step",
        canSendNow: true,
      }),
      "a",
      "now",
    );

    const state = markSteerTaken(base, "a", "这条已经处理了");

    expect(state.items[0]).toMatchObject({
      id: "a",
      cancellable: false,
      canSendNow: false,
      state: "sent",
      note: "这条已经处理了",
    });
    expect(state.items[0].changing).toBeUndefined();
    expect(consumeSteers(state, [{ queuedId: "a" }]).items).toEqual([]);
  });

  it("给定撤回被拒的一条带着送达状态，则状态随之变成已送出", () => {
    const state = markSteerNotCancellable(
      queueOf({
        id: "a",
        text: "一",
        cancellable: true,
        mode: "after_turn",
        state: "after_turn",
      }),
      "a",
    );

    expect(state.items[0].state).toBe("sent");
  });

  it("给定这一条在应答途中被读走了，当回执、在途或拒绝到达，则都原样返回", () => {
    const base = queueOf({ id: "a", text: "一", cancellable: true });

    expect(applySteerReceipt(base, "gone", { cancellable: true })).toBe(base);
    expect(markSteerChanging(base, "gone", "now")).toBe(base);
    expect(markSteerTaken(base, "gone")).toBe(base);
  });

  it("给定撤回得到确认，则交回那条的文字和图片；已经不在队列里的交回空", () => {
    const base = queueOf(
      { id: "a", text: "一", cancellable: true, images: [shot] },
      { id: "b", text: "二", cancellable: true },
    );

    const { queue, draft } = withdrawSteer(base, "a");
    expect(draft).toEqual({ text: "一", images: [shot] });
    expect(queue.items.map((q) => q.id)).toEqual(["b"]);

    const missed = withdrawSteer(base, "gone");
    expect(missed.draft).toBeNull();
    expect(missed.queue).toBe(base);
  });

  it("给定几条要一起放回输入框，则文字按顺序隔一空行、图片按顺序接上，只有图片的不多出空行", () => {
    expect(
      steerDraft([
        { id: "a", text: "一", cancellable: true, images: [shot] },
        { id: "b", text: "", cancellable: true, images: [shot2] },
        { id: "c", text: "三", cancellable: true },
      ]),
    ).toEqual({ text: "一\n\n三", images: [shot, shot2] });
  });
});

describe("settleSteerTurn · 按状态判", () => {
  const items: QueuedItem[] = [
    {
      id: "next",
      text: "完成后发送",
      cancellable: true,
      mode: "after_turn",
      state: "after_turn",
      images: [shot],
    },
    // Codex：送出就撤不回，但没赶上这一轮的会作为下一轮发出。
    {
      id: "sent",
      text: "插入，还没读到",
      cancellable: false,
      mode: "insert",
      state: "sent",
    },
    {
      id: "missed",
      text: "插入，没赶上",
      cancellable: false,
      mode: "insert",
      state: "waiting_step",
    },
  ];

  it("给定正常结束，则还没送达的都仍排着：引擎接着送，送达时自有消费事件清掉", () => {
    const { queue, undelivered } = settleSteerTurn(queueOf(...items), true);

    expect(queue.items.map((q) => q.id)).toEqual(["next", "sent", "missed"]);
    expect(undelivered).toEqual([]);
  });

  it("给定停止或出错，则剩下的都算没送达，已送出的也算，图片一并交还", () => {
    const { queue, undelivered } = settleSteerTurn(queueOf(...items), false);

    expect(queue.items).toEqual([]);
    expect(undelivered.map((q) => q.id)).toEqual(["next", "sent", "missed"]);
    expect(undelivered[0].images).toEqual([shot]);
  });

  it.each([true, false])(
    "给定引擎说已经没有这一条了（读走或在别处撤回），当一轮结束（正常：%s），则它离开队列、也不算没送达",
    (ok) => {
      const state = markSteerTaken(queueOf(...items), "missed");

      const { queue, undelivered } = settleSteerTurn(state, ok);

      expect([...queue.items, ...undelivered].map((q) => q.id)).toEqual([
        "next",
        "sent",
      ]);
    },
  );

  it("给定发出的一条还没等到回执，当正常结束，则它仍排着等那句应答", () => {
    const state = enqueueSteer(emptySteerQueue, {
      id: "local",
      text: "刚发",
      mode: "insert",
    });

    expect(settleSteerTurn(state, true)).toEqual({
      queue: state,
      undelivered: [],
    });
    expect(settleSteerTurn(state, false).undelivered).toHaveLength(1);
  });
});

describe("steerDeliveryTraits", () => {
  const profile: SteerDeliveryProfile = {
    modes: ["insert", "after_turn", "now"],
    nowKeepsCommands: true,
    imagesMidTurn: false,
  };

  it.each(["insert", "after_turn"] as const)(
    "给定按「%s」送成了的一条，则能改成另一种，「立即」照能力说",
    (mode) => {
      expect(
        steerDeliveryTraits(profile, {
          requested: mode,
          used: mode,
          hasImages: false,
        }),
      ).toEqual({
        canSwitchMode: true,
        nowKeepsCommands: true,
        imagesBlockInsert: false,
      });
    },
  );

  it("给定引擎的当前轮收不了图片，则带图片的一条不能切换，并记下是图片的缘故", () => {
    expect(
      steerDeliveryTraits(profile, {
        requested: "insert",
        used: "after_turn",
        hasImages: true,
      }),
    ).toMatchObject({ canSwitchMode: false, imagesBlockInsert: true });
  });

  it("给定要插入却被排到了轮末（如 /compact），则不能再改回插入", () => {
    expect(
      steerDeliveryTraits(profile, {
        requested: "insert",
        used: "after_turn",
        hasImages: false,
      }),
    ).toMatchObject({ canSwitchMode: false, imagesBlockInsert: false });
  });

  it("给定不支持插入的引擎，则不能切换，也不怪到图片头上", () => {
    expect(
      steerDeliveryTraits(
        { ...profile, modes: ["after_turn", "now"] },
        { requested: "after_turn", used: "after_turn", hasImages: true },
      ),
    ).toMatchObject({
      canSwitchMode: false,
      imagesBlockInsert: false,
    });
  });
});

describe("expectedSteerMode", () => {
  const profile: SteerDeliveryProfile = {
    modes: ["insert", "after_turn", "now"],
    nowKeepsCommands: true,
    imagesMidTurn: false,
  };
  const image = { name: "a.png", dataUrl: "data:image/png;base64,AQ==" };

  it("给定还不知道能力，则按插入当前轮显示", () => {
    expect(expectedSteerMode(null, { text: "a", images: [image] })).toBe(
      "insert",
    );
  });

  it("给定能插入的引擎，则普通消息插入，带图片而当前轮收不了图片的等轮末", () => {
    expect(expectedSteerMode(profile, { text: "a" })).toBe("insert");
    expect(expectedSteerMode(profile, { text: "a", images: [image] })).toBe(
      "after_turn",
    );
    expect(
      expectedSteerMode(
        { ...profile, imagesMidTurn: true },
        { text: "a", images: [image] },
      ),
    ).toBe("insert");
  });

  it("给定不能插入的引擎，则等轮末", () => {
    expect(
      expectedSteerMode({ ...profile, modes: ["after_turn"] }, { text: "a" }),
    ).toBe("after_turn");
  });

  it("压缩命令自己占一轮；只是以它开头的一句话不算", () => {
    expect(expectedSteerMode(null, { text: " /compact " })).toBe("after_turn");
    expect(expectedSteerMode(profile, { text: "/compact 之前先记下" })).toBe(
      "insert",
    );
  });
});

describe("toSteerReceipt", () => {
  const profile: SteerDeliveryProfile = {
    modes: ["insert", "after_turn", "now"],
    nowKeepsCommands: false,
    imagesMidTurn: true,
  };

  it("给定没点名方式的一条被排到轮末，则按默认方式（插入）没成算，不能切换", () => {
    expect(
      toSteerReceipt(
        { cancellable: true, mode: "after_turn", state: "after_turn" },
        profile,
        { hasImages: false },
      ),
    ).toEqual({
      cancellable: true,
      mode: "after_turn",
      state: "after_turn",
      canSendNow: false,
      canSwitchMode: false,
      nowKeepsCommands: false,
      imagesBlockInsert: false,
    });
  });

  it("给定点名改成轮末发送，则还能改回插入", () => {
    expect(
      toSteerReceipt(
        {
          cancellable: true,
          mode: "after_turn",
          state: "after_turn",
          canSendNow: true,
        },
        profile,
        { requested: "after_turn", hasImages: false },
      ),
    ).toMatchObject({ canSwitchMode: true, canSendNow: true });
  });

  it("给定应答不分送达方式，则只留撤不撤得回；能力不明时不编造切换与「立即」的说法", () => {
    expect(
      toSteerReceipt({ cancellable: true, mode: "" }, profile, {
        hasImages: false,
      }),
    ).toEqual({ cancellable: true });
    expect(
      toSteerReceipt(
        { cancellable: false, mode: "insert", state: "sent" },
        null,
        { hasImages: false },
      ),
    ).toEqual({
      cancellable: false,
      mode: "insert",
      state: "sent",
      canSendNow: false,
    });
  });
});

describe("steerSurfaceReplies", () => {
  const reply = {
    message: 0,
    surface: "tag:quiz",
    index: 0,
    digest: "dig",
    values: { tb: 8 },
    text: "8 TB",
  };
  const queued = enqueueSettledSteer(emptySteerQueue, {
    id: "a",
    text: "8 TB",
    cancellable: true,
    surfaceReply: reply,
  });

  it("给定答复被取走，则到这一轮结束之前仍算已答复：那条用户消息要晚一会儿才出现", () => {
    const taken = consumeSteers(queued, [{ queuedId: "a" }]);
    expect(taken.items).toEqual([]);
    expect(steerSurfaceReplies(taken, [])).toEqual([reply]);

    for (const ok of [true, false]) {
      const { queue, undelivered } = settleSteerTurn(taken, ok);
      expect(steerSurfaceReplies(queue, [])).toEqual([]);
      expect(undelivered).toEqual([]);
    }
  });

  it("给定答复被撤回，则立刻不算", () => {
    expect(steerSurfaceReplies(dropSteers(queued, ["a"]), [])).toEqual([]);
  });

  it("给定还没等到应答的不算、没送达的算", () => {
    const pending = enqueueSteer(emptySteerQueue, {
      id: "local",
      text: "8 TB",
      surfaceReply: reply,
    });
    expect(steerSurfaceReplies(pending, [])).toEqual([]);
    expect(steerSurfaceReplies(emptySteerQueue, queued.items)).toEqual([reply]);
  });
});
