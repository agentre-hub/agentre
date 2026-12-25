import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";

const mocks = vi.hoisted(() => ({
  PeerAttach: vi.fn(),
  PeerPull: vi.fn(),
  PeerSteer: vi.fn(),
  PeerRun: vi.fn(),
  PeerCapabilities: vi.fn(),
  PeerSubmitAnswer: vi.fn(),
  PeerSubmitToolPermission: vi.fn(),
  PeerDetach: vi.fn().mockResolvedValue(undefined),
  PeerMessageQueue: vi.fn(),
}));
vi.mock("../../../wailsjs/go/app/App", () => mocks);

type EventsOnHandler = (payload: unknown) => void;
const eventsOn = vi.hoisted(() => {
  const holder: {
    handler: EventsOnHandler | null;
    named: Record<string, EventsOnHandler>;
  } = { handler: null, named: {} };
  const fn = vi.fn((name: string, h: EventsOnHandler) => {
    holder.named[name] = h;
    if (name === "peer.event") holder.handler = h;
    return vi.fn();
  });
  return { holder, fn };
});
vi.mock("../../../wailsjs/runtime/runtime", () => ({
  EventsOn: eventsOn.fn,
}));

import {
  PeerAttach,
  PeerCapabilities,
  PeerPull,
  PeerRun,
  PeerSteer,
  PeerSubmitAnswer,
  PeerSubmitToolPermission,
  PeerDetach,
} from "../../../wailsjs/go/app/App";
import { usePeerSessionsStore, peerKeyOf } from "../peer-session-store";
import { queueEntry, queueSnapshot } from "@/__tests__/helpers/message-queue";
import { addSending, queueView, settleSending } from "@agentre-hub/agentre-ui";
import { queuedIdsOf, useMessageQueueStore } from "../message-queue-store";

// conv 是这些用例里第 n 条对话的身份 —— 一个 uuid 字符串。Peer Tab 按它寻址,
// 而不是按对端机器上那条会话的本地主键。
const conv = (n: number) =>
  `0198f4c1-a000-7c0d-8b21-${String(n).padStart(12, "0")}`;

const frame = (
  seq: number,
  kind: string,
  extra: Record<string, unknown> = {},
) => ({
  fingerprint: "sha256:peer-desktop",
  conversationId: conv(7),
  seq,
  event: { kind, ...extra },
});

// turn 是「这一轮开始 / 结束」那一条:没有事件。
const turn = (boundary: {
  ended?: boolean;
  ok?: boolean;
  queuedIds?: string[];
}) => ({
  fingerprint: "sha256:peer-desktop",
  conversationId: conv(7),
  turn: boundary,
});

beforeEach(() => {
  vi.clearAllMocks();
  mocks.PeerCapabilities.mockResolvedValue({ capabilities: [] });
  usePeerSessionsStore.setState({ sessions: {} });
  useMessageQueueStore.getState().__reset();
  mocks.PeerMessageQueue.mockResolvedValue(null);
});

afterEach(() => {
  usePeerSessionsStore.setState({ sessions: {} });
});

describe("peer-session-store", () => {
  it("attach then pull rebuilds history and enters ready", async () => {
    (PeerAttach as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      latestSeq: 2,
      lifecycleState: "idle",
    });
    (PeerPull as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      notifications: [
        {
          seq: 1,
          params: {
            conversationId: conv(7),
            event: { kind: "user_message", text: "hi" },
          },
        },
        {
          seq: 2,
          params: {
            conversationId: conv(7),
            event: { kind: "text_delta", text: "hello" },
          },
        },
      ],
      cursor: 2,
      hasMore: false,
      oldestSeq: 1,
    });

    await usePeerSessionsStore.getState().attach({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      title: "t",
      deviceName: "d",
    });

    const s =
      usePeerSessionsStore.getState().sessions[
        peerKeyOf("sha256:peer-desktop", conv(7))
      ];
    expect(s.status).toBe("ready");
    expect(s.transcript.messages).toHaveLength(2);
    expect(s.transcript.messages[0]).toMatchObject({
      role: "user",
      blocks: [{ type: "text", text: "hi" }],
    });
    expect(s.transcript.messages[1].blocks[0]).toMatchObject({
      type: "text",
      text: "hello",
    });
  });

  // agentred 每次重启都把非终态会话标成 interrupted,而 daemon 的 Attach 对
  // interrupted 一律回 ErrNoActiveTurn(那一轮的子进程随上一个 daemon 进程消亡了)
  // —— 它同一处注释也写明「历史仍可 Pull」。
  //
  // 此前 attach 失败即 status:"error" 并 return,历史一页都不拉:一条读得到的对话
  // 因为「接不回实时流」而整条打不开。存量一旦全沉淀成 interrupted(对端重启若干次
  // 之后就是),Peer Tab 里每一条都打不开。
  it("attach 被拒:历史照拉,不整条判死", async () => {
    (PeerAttach as unknown as ReturnType<typeof vi.fn>).mockRejectedValue(
      new Error("no active turn"),
    );
    (PeerPull as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      notifications: [
        {
          seq: 1,
          params: {
            conversationId: conv(7),
            event: { kind: "user_message", text: "hi" },
          },
        },
        {
          seq: 2,
          params: {
            conversationId: conv(7),
            event: { kind: "text_delta", text: "hello" },
          },
        },
      ],
      cursor: 2,
      hasMore: false,
      oldestSeq: 1,
    });

    await usePeerSessionsStore.getState().attach({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      title: "t",
      deviceName: "d",
    });

    const s =
      usePeerSessionsStore.getState().sessions[
        peerKeyOf("sha256:peer-desktop", conv(7))
      ];
    expect(s.status).toBe("ready");
    expect(s.transcript.messages).toHaveLength(2);
  });

  // attach 交回的高水位是翻页的停止判据之一。attach 被拒时那个数没有,不能拿 0
  // 当高水位用 —— `cursor >= 0` 第一页就成立,历史会被截成一页。没有高水位时
  // 唯一的停止判据是对端说 hasMore=false。
  it("attach 被拒且历史不止一页:翻到对端说没有更多为止", async () => {
    (PeerAttach as unknown as ReturnType<typeof vi.fn>).mockRejectedValue(
      new Error("no active turn"),
    );
    // 两页各用一种 kind：同一轮里连着两条 text_delta 会被归约成**一条**助手消息，
    // 那样数条数就分不出「翻了两页」还是「只翻了一页」。
    const page = (
      seq: number,
      kind: string,
      text: string,
      hasMore: boolean,
    ) => ({
      notifications: [
        {
          seq,
          params: { conversationId: conv(7), event: { kind, text } },
        },
      ],
      cursor: seq,
      hasMore,
      oldestSeq: 1,
    });
    // 用计数器驱动的 mockImplementation，而不是两次 mockResolvedValueOnce：
    // beforeEach 的 clearAllMocks 不清 once 队列，没被消费完的那几个会漏进下一个
    // 用例，把它的 PeerPull 桩顶掉。
    let served = 0;
    (PeerPull as unknown as ReturnType<typeof vi.fn>).mockImplementation(
      async () => {
        served += 1;
        return served === 1
          ? page(1, "user_message", "first", true)
          : page(2, "text_delta", "second", false);
      },
    );

    await usePeerSessionsStore.getState().attach({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      title: "t",
      deviceName: "d",
    });

    const s =
      usePeerSessionsStore.getState().sessions[
        peerKeyOf("sha256:peer-desktop", conv(7))
      ];
    expect(PeerPull).toHaveBeenCalledTimes(2);
    expect(s.status).toBe("ready");
    expect(s.transcript.messages).toHaveLength(2);
  });

  it("live frames after attach are reduced; frames covered by pull are dropped", async () => {
    (PeerAttach as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      latestSeq: 2,
      lifecycleState: "idle",
    });
    (PeerPull as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      notifications: [],
      cursor: 2,
      hasMore: false,
      oldestSeq: 1,
    });
    await usePeerSessionsStore.getState().attach({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      title: "t",
      deviceName: "d",
    });

    // 高水位(2)之后的实时帧正常归约
    eventsOn.holder.handler?.([frame(3, "text_delta", { text: "live" })]);
    let s =
      usePeerSessionsStore.getState().sessions[
        peerKeyOf("sha256:peer-desktop", conv(7))
      ];
    expect(s.transcript.messages[0].blocks[0]).toMatchObject({
      type: "text",
      text: "live",
    });

    // 重复帧（≤ 游标）被去重丢弃
    eventsOn.holder.handler?.([frame(3, "text_delta", { text: "live" })]);
    eventsOn.holder.handler?.([frame(2, "text_delta", { text: "dup" })]);
    s =
      usePeerSessionsStore.getState().sessions[
        peerKeyOf("sha256:peer-desktop", conv(7))
      ];
    expect(s.transcript.messages).toHaveLength(1);
    expect(s.transcript.messages[0].blocks[0]).toMatchObject({
      type: "text",
      text: "live",
    });
  });

  it("一批多帧只触发一次 store 更新,且逐帧按序归约", async () => {
    // 合帧的意义在这里:一批 N 帧过去只是 N 次 setState + N 次 Wails 广播。
    // 帧本身不合并(各自带 seq),所以归约结果必须与逐帧送达完全一致。
    (PeerAttach as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      latestSeq: 0,
      lifecycleState: "idle",
    });
    (PeerPull as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      notifications: [],
      cursor: 0,
      hasMore: false,
      oldestSeq: 0,
    });
    await usePeerSessionsStore.getState().attach({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      title: "t",
      deviceName: "d",
    });

    let updates = 0;
    const unsubscribe = usePeerSessionsStore.subscribe(() => {
      updates += 1;
    });

    eventsOn.holder.handler?.([
      frame(1, "text_delta", { text: "he" }),
      frame(2, "text_delta", { text: "ll" }),
      frame(3, "text_delta", { text: "o" }),
    ]);
    unsubscribe();

    expect(updates).toBe(1);
    const s =
      usePeerSessionsStore.getState().sessions[
        peerKeyOf("sha256:peer-desktop", conv(7))
      ];
    expect(s.transcript.messages[0].blocks[0]).toMatchObject({
      type: "text",
      text: "hello",
    });
  });

  it("一批里混着多条会话的帧,各自落到自己那条", async () => {
    // batcher 是全局的,一批里可以同时装着不同对端 / 不同会话的帧。
    for (const conversationId of [conv(7), conv(9)]) {
      (PeerAttach as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
        latestSeq: 0,
        lifecycleState: "idle",
      });
      (PeerPull as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
        notifications: [],
        cursor: 0,
        hasMore: false,
        oldestSeq: 0,
      });
      await usePeerSessionsStore.getState().attach({
        fingerprint: "sha256:peer-desktop",
        conversationId,
        title: "t",
        deviceName: "d",
      });
    }

    eventsOn.holder.handler?.([
      { ...frame(1, "text_delta", { text: "seven" }), conversationId: conv(7) },
      { ...frame(1, "text_delta", { text: "nine" }), conversationId: conv(9) },
    ]);

    const sessions = usePeerSessionsStore.getState().sessions;
    expect(
      sessions[peerKeyOf("sha256:peer-desktop", conv(7))].transcript.messages[0]
        .blocks[0],
    ).toMatchObject({ type: "text", text: "seven" });
    expect(
      sessions[peerKeyOf("sha256:peer-desktop", conv(9))].transcript.messages[0]
        .blocks[0],
    ).toMatchObject({ type: "text", text: "nine" });
  });

  it("Given a message that answers a surface, When it starts a turn, Then the reply goes along; without one the field is left out", async () => {
    (PeerAttach as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      latestSeq: 0,
    });
    (PeerPull as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      notifications: [],
      cursor: 0,
      hasMore: false,
    });
    const store = usePeerSessionsStore.getState();
    await store.attach({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      title: "t",
      deviceName: "d",
    });
    const surfaceReplies = [
      {
        message: 0,
        surface: "tag:quiz",
        index: 0,
        digest: "dig",
        values: { tb: 8 },
        text: "8 TB",
      },
    ];

    await store.run("sha256:peer-desktop", conv(7), "8 TB", [], surfaceReplies);
    await store.run("sha256:peer-desktop", conv(7), "plain");

    expect(PeerRun).toHaveBeenNthCalledWith(
      1,
      expect.objectContaining({ text: "8 TB", surfaceReplies }),
    );
    expect(
      (PeerRun as unknown as ReturnType<typeof vi.fn>).mock.calls[1]?.[0],
    ).not.toHaveProperty("surfaceReplies");
  });

  // ── 空闲会话上也要发得出去 ────────────────────────────────────────────────
  //
  // steer 只能给**正在进行的轮次**插话:对端会话闲着的时候它必然失败
  // (agentruntime: no active turn for session)。会话状态从 attach 回来,store 记着
  // 它,发送方据此分流 —— 不是靠匹配错误串事后补救。

  it("attach 把对端会话此刻的生命周期状态记下来", async () => {
    (PeerAttach as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      latestSeq: 0,
      lifecycleState: "running",
    });
    (PeerPull as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      notifications: [],
      cursor: 0,
      hasMore: false,
    });
    await usePeerSessionsStore.getState().attach({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      title: "t",
      deviceName: "d",
    });
    expect(
      usePeerSessionsStore.getState().sessions[
        peerKeyOf("sha256:peer-desktop", conv(7))
      ].lifecycleState,
    ).toBe("running");
  });

  it("Given 一轮里引擎分几段作答, When 每段结束(done), Then 仍在跑;对端宣告这一轮结束才落回 idle", async () => {
    (PeerAttach as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      latestSeq: 0,
      lifecycleState: "running",
    });
    (PeerPull as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      notifications: [],
      cursor: 0,
      hasMore: false,
    });
    await usePeerSessionsStore.getState().attach({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      title: "t",
      deviceName: "d",
    });
    const lifecycle = () =>
      usePeerSessionsStore.getState().sessions[
        peerKeyOf("sha256:peer-desktop", conv(7))
      ].lifecycleState;
    eventsOn.holder.handler!([frame(1, "done")]);
    expect(lifecycle()).toBe("running");
    eventsOn.holder.handler!([turn({ ended: true, ok: true })]);
    expect(lifecycle()).toBe("idle");
    eventsOn.holder.handler!([turn({})]);
    expect(lifecycle()).toBe("running");
    eventsOn.holder.handler!([turn({ ended: true })]);
    expect(lifecycle()).toBe("failed");
  });

  it("run 经 PeerRun 在同一条对话上起新一轮,并把本地状态推到 running", async () => {
    (PeerAttach as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      latestSeq: 0,
      lifecycleState: "idle",
    });
    (PeerPull as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      notifications: [],
      cursor: 0,
      hasMore: false,
    });
    (PeerRun as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      conversationId: conv(7),
    });
    await usePeerSessionsStore.getState().attach({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      title: "t",
      deviceName: "d",
    });

    const ok = await usePeerSessionsStore
      .getState()
      .run("sha256:peer-desktop", conv(7), "空闲时也要发得出去", [
        {
          mediaType: "image/png",
          name: "a.png",
          dataUrl: "data:image/png;base64,AA==",
        },
      ]);
    expect(ok).toBe(true);
    expect(PeerRun).toHaveBeenCalledWith({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      text: "空闲时也要发得出去",
      images: [{ name: "a.png", dataUrl: "data:image/png;base64,AA==" }],
    });
    expect(PeerSteer).not.toHaveBeenCalled();
    expect(
      usePeerSessionsStore.getState().sessions[
        peerKeyOf("sha256:peer-desktop", conv(7))
      ].lifecycleState,
    ).toBe("running");
  });

  it("run 失败时把对端说的原因记进 lastError(而不是吞掉)", async () => {
    (PeerAttach as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      latestSeq: 0,
      lifecycleState: "idle",
    });
    (PeerPull as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      notifications: [],
      cursor: 0,
      hasMore: false,
    });
    (PeerRun as unknown as ReturnType<typeof vi.fn>).mockRejectedValue(
      new Error("relay: Agentre App is not running on the target desktop"),
    );
    await usePeerSessionsStore.getState().attach({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      title: "t",
      deviceName: "d",
    });

    const ok = await usePeerSessionsStore
      .getState()
      .run("sha256:peer-desktop", conv(7), "发不出去");
    expect(ok).toBe(false);
    const s =
      usePeerSessionsStore.getState().sessions[
        peerKeyOf("sha256:peer-desktop", conv(7))
      ];
    expect(s.lastError).toContain("Agentre App is not running");
    expect(s.sending).toBe(false);
    expect(s.lifecycleState).not.toBe("running");
  });

  it("submitAnswer surfaces alreadyHandled (R10)", async () => {
    (PeerAttach as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      latestSeq: 0,
    });
    (PeerPull as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      notifications: [],
      cursor: 0,
      hasMore: false,
    });
    (PeerSubmitAnswer as unknown as ReturnType<typeof vi.fn>).mockResolvedValue(
      { alreadyHandled: true },
    );
    await usePeerSessionsStore.getState().attach({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      title: "t",
      deviceName: "d",
    });

    const res = await usePeerSessionsStore.getState().submitAnswer({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      requestId: "req-1",
      answers: [],
    });
    expect(res).toEqual({ alreadyHandled: true });
  });

  it("submitToolPermission surfaces alreadyHandled (R10)", async () => {
    (PeerAttach as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      latestSeq: 0,
    });
    (PeerPull as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      notifications: [],
      cursor: 0,
      hasMore: false,
    });
    (
      PeerSubmitToolPermission as unknown as ReturnType<typeof vi.fn>
    ).mockResolvedValue({ alreadyHandled: true });
    await usePeerSessionsStore.getState().attach({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      title: "t",
      deviceName: "d",
    });

    const res = await usePeerSessionsStore.getState().submitToolPermission({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      requestId: "p-1",
      allow: true,
    });
    expect(res).toEqual({ alreadyHandled: true });
  });

  it("detach removes the local session and calls PeerDetach — does not delete the remote session", async () => {
    (PeerAttach as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      latestSeq: 0,
    });
    (PeerPull as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({
      notifications: [],
      cursor: 0,
      hasMore: false,
    });
    await usePeerSessionsStore.getState().attach({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      title: "t",
      deviceName: "d",
    });

    usePeerSessionsStore.getState().detach("sha256:peer-desktop", conv(7));
    expect(
      usePeerSessionsStore.getState().sessions[
        peerKeyOf("sha256:peer-desktop", conv(7))
      ],
    ).toBeUndefined();
    expect(PeerDetach).toHaveBeenCalledWith("sha256:peer-desktop", conv(7));
  });

  // 对端整台机器都不在（Agentre 没在跑）：attach 与 pull **都**够不着。断言不变
  // ——这一档仍然要如实报错，不能摆一条空转录假装读到了。
  //
  // 桩补上 PeerPull 的拒绝，是因为此前它没被桩过：attach 一失败就 return，pull
  // 根本不会发出去，于是这条用例其实没说清「够不着」长什么样。而 attach 失败还有
  // 另一种来路（会话 interrupted，历史照样读得到），两者在这个桩下无从区分。
  it("attach failure marks the session error instead of leaving it half-open", async () => {
    (PeerAttach as unknown as ReturnType<typeof vi.fn>).mockRejectedValue(
      new Error("Agentre is not running on that computer"),
    );
    (PeerPull as unknown as ReturnType<typeof vi.fn>).mockRejectedValue(
      new Error("Agentre is not running on that computer"),
    );
    await usePeerSessionsStore.getState().attach({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      title: "t",
      deviceName: "d",
    });
    const s =
      usePeerSessionsStore.getState().sessions[
        peerKeyOf("sha256:peer-desktop", conv(7))
      ];
    expect(s.status).toBe("error");
    expect(s.error).toContain("not running");
  });

  // 接入失败页的「重试」。attach 对已有的那条会话是空操作（Tab 重渲染不该重复
  // 接入），所以失败之后再调它什么也不会发生 —— 重试要一条自己的路。
  describe("reattach", () => {
    const args = {
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      title: "t",
      deviceName: "d",
    };
    const key = peerKeyOf("sha256:peer-desktop", conv(7));

    it("Given 接入失败, When reattach, Then 重新接入并补齐历史,错误清掉", async () => {
      mocks.PeerAttach.mockRejectedValue(new Error("not running"));
      mocks.PeerPull.mockRejectedValue(new Error("not running"));
      await usePeerSessionsStore.getState().attach(args);
      expect(usePeerSessionsStore.getState().sessions[key].status).toBe(
        "error",
      );

      mocks.PeerAttach.mockResolvedValue({
        latestSeq: 1,
        lifecycleState: "idle",
      });
      mocks.PeerPull.mockResolvedValue({
        notifications: [
          {
            seq: 1,
            params: {
              conversationId: conv(7),
              event: { kind: "text_delta", text: "hello" },
            },
          },
        ],
        cursor: 1,
        hasMore: false,
        oldestSeq: 1,
      });
      await usePeerSessionsStore.getState().reattach(args.fingerprint, conv(7));

      const s = usePeerSessionsStore.getState().sessions[key];
      expect(s.status).toBe("ready");
      expect(s.error).toBeUndefined();
      expect(s.title).toBe("t");
      expect(s.deviceName).toBe("d");
      expect(s.transcript.messages).toHaveLength(1);
      expect(mocks.PeerAttach).toHaveBeenCalledTimes(2);
      // 重试是重新接入,不是关掉这枚 Tab。
      expect(mocks.PeerDetach).not.toHaveBeenCalled();
    });

    it("Given 会话已接入, When reattach, Then 什么都不做(不打断正在用的那条)", async () => {
      mocks.PeerAttach.mockResolvedValue({
        latestSeq: 0,
        lifecycleState: "idle",
      });
      mocks.PeerPull.mockResolvedValue({
        notifications: [],
        cursor: 0,
        hasMore: false,
        oldestSeq: 0,
      });
      await usePeerSessionsStore.getState().attach(args);
      const before = usePeerSessionsStore.getState().sessions[key];

      await usePeerSessionsStore.getState().reattach(args.fingerprint, conv(7));

      expect(usePeerSessionsStore.getState().sessions[key]).toBe(before);
      expect(mocks.PeerAttach).toHaveBeenCalledTimes(1);
    });
  });
});

describe("peer-session-store:排队的消息", () => {
  const key = peerKeyOf("sha256:peer-desktop", conv(7));
  const queue = () => useMessageQueueStore.getState().queues.get(key)!;
  const undeliveredIds = () =>
    queueView(queue()).undelivered.map((item) => item.id);
  const pushQueue = (over: Parameters<typeof queueSnapshot>[0]) =>
    eventsOn.holder.named["peer.message-queue"]({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      ...queueSnapshot(over),
    });
  const disconnect = () =>
    eventsOn.holder.named["peer.disconnected"]({
      fingerprint: "sha256:peer-desktop",
      conversationIds: [conv(7)],
    });
  const listed = (...ids: string[]) => ({
    queued: ids.map((id) => queueEntry(id)),
  });
  const sending = (id: string, text = id) =>
    useMessageQueueStore
      .getState()
      .update(key, (state) =>
        addSending(state, { id, text, images: [], afterSeq: 0 }),
      );
  const userFrame = (seq: number, text: string) => ({
    seq,
    params: {
      conversationId: conv(7),
      event: { kind: "user_message", text },
    },
  });
  const session = () => usePeerSessionsStore.getState().sessions[key];
  const attach = async (attached: Record<string, unknown> = {}) => {
    mocks.PeerAttach.mockResolvedValue({
      latestSeq: 0,
      lifecycleState: "running",
      backendType: "claudecode",
      ...attached,
    });
    mocks.PeerPull.mockResolvedValue({
      notifications: [],
      cursor: 0,
      hasMore: false,
    });
    await usePeerSessionsStore.getState().attach({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      title: "t",
      deviceName: "d",
    });
  };
  const push = (...frames: unknown[]) => eventsOn.holder.handler!(frames);

  it("Given 接入了对端会话, Then 问到它的送达方式与能不能带图;一轮开始时重问", async () => {
    mocks.PeerCapabilities.mockResolvedValue({
      capabilities: ["image_input"],
      delivery: { modes: ["insert", "after_turn", "now"] },
    });
    await attach();
    expect(PeerCapabilities).toHaveBeenCalledWith({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      backendType: "claudecode",
    });
    await vi.waitFor(() =>
      expect(session().caps?.delivery?.modes).toEqual([
        "insert",
        "after_turn",
        "now",
      ]),
    );
    expect(session().caps?.has("image_input")).toBe(true);

    mocks.PeerCapabilities.mockRejectedValueOnce(new Error("relay down"));
    push(turn({}));
    await vi.waitFor(() => expect(PeerCapabilities).toHaveBeenCalledTimes(2));
    expect(session().caps?.has("image_input")).toBe(true);
  });

  it("Given 打开前对端已经发过队列, Then 接入时取回它;之后以事件为准", async () => {
    mocks.PeerMessageQueue.mockResolvedValue({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      ...queueSnapshot(listed("q-1")),
    });
    await attach();
    expect(mocks.PeerMessageQueue).toHaveBeenCalledWith(
      "sha256:peer-desktop",
      conv(7),
    );
    await vi.waitFor(() => expect(queuedIdsOf(key)).toEqual(["q-1"]));
    pushQueue(listed("q-1", "q-2"));
    expect(queuedIdsOf(key)).toEqual(["q-1", "q-2"]);
  });

  it("Given 排着两条, When AI 读到其中一条, Then 那一条离开排队条", async () => {
    await attach();
    pushQueue(listed("q-1", "q-2"));
    push({
      ...frame(0, "steer_consumed", { steers: [{ QueuedID: "q-1" }] }),
      preview: true,
    });
    expect(queuedIdsOf(key)).toEqual(["q-2"]);
  });

  it("Given 一条还在发送, When 那一轮出错或被停止, Then 记下它被打断", async () => {
    await attach();
    sending("q-1");
    push(turn({ ended: true }));
    expect(queue().local[0].interrupted).toBe(true);
  });

  it("Given 连接断了, Then 留着最后看到的队列并重新接入,按已归约到的位置补拉", async () => {
    await attach();
    push(frame(1, "user_message", { text: "hi" }));
    pushQueue(listed("q-1"));
    mocks.PeerAttach.mockClear();
    mocks.PeerPull.mockClear();

    disconnect();
    expect(queuedIdsOf(key)).toEqual(["q-1"]);
    await vi.waitFor(() => expect(mocks.PeerPull).toHaveBeenCalled());
    expect(mocks.PeerAttach).toHaveBeenCalledTimes(1);
    expect(mocks.PeerPull.mock.calls[0][0]).toMatchObject({ cursor: 1 });
    expect(session().status).toBe("ready");
  });

  it("Given 重连一时不成, Then 过一会儿再试", async () => {
    await attach();
    vi.useFakeTimers();
    try {
      mocks.PeerAttach.mockClear();
      mocks.PeerPull.mockRejectedValueOnce(new Error("offline"));
      disconnect();
      await vi.advanceTimersByTimeAsync(0);
      expect(mocks.PeerAttach).toHaveBeenCalledTimes(1);
      await vi.advanceTimersByTimeAsync(1000);
      expect(mocks.PeerAttach).toHaveBeenCalledTimes(2);
      await vi.advanceTimersByTimeAsync(60000);
      expect(mocks.PeerAttach).toHaveBeenCalledTimes(2);
    } finally {
      vi.useRealTimers();
    }
  });

  it("Given 接入途中就断了, When 历史拉完, Then 再接一次实时流", async () => {
    vi.useFakeTimers();
    try {
      let answer!: (value: unknown) => void;
      mocks.PeerAttach.mockResolvedValue({ latestSeq: 0 });
      mocks.PeerPull.mockReturnValueOnce(new Promise((r) => (answer = r)));
      mocks.PeerPull.mockResolvedValue({ notifications: [], cursor: 0 });
      const attaching = usePeerSessionsStore.getState().attach({
        fingerprint: "sha256:peer-desktop",
        conversationId: conv(7),
        title: "t",
        deviceName: "d",
      });
      await vi.advanceTimersByTimeAsync(0);
      disconnect();
      await vi.advanceTimersByTimeAsync(0);
      answer({ notifications: [], cursor: 0 });
      await attaching;
      await vi.advanceTimersByTimeAsync(2000);
      expect(mocks.PeerAttach).toHaveBeenCalledTimes(2);
    } finally {
      vi.useRealTimers();
    }
  });

  it("Given 对端重启过, When 重连补齐, Then 对话里有的算送达,没有的列为未发送", async () => {
    await attach();
    sending("q-1");
    sending("q-2");
    pushQueue(listed("q-1", "q-2"));
    mocks.PeerAttach.mockImplementation(async () => {
      pushQueue({ hostRunId: "run-2", revision: 1 });
      return { latestSeq: 1, lifecycleState: "idle" };
    });
    mocks.PeerPull.mockResolvedValue({
      notifications: [userFrame(1, "q-1")],
      cursor: 1,
      hasMore: false,
    });

    disconnect();

    await vi.waitFor(() => expect(undeliveredIds()).toEqual(["q-2"]));
    expect(queuedIdsOf(key)).toEqual([]);
    expect(session().lifecycleState).toBe("idle");
  });

  it("Given 补拉还在路上, When 实时帧先到, Then 补拉的内容不因它而丢", async () => {
    await attach();
    let answer!: (value: unknown) => void;
    mocks.PeerPull.mockReturnValue(new Promise((r) => (answer = r)));
    disconnect();
    await vi.waitFor(() => expect(mocks.PeerPull).toHaveBeenCalledTimes(2));
    push(frame(2, "user_message", { text: "second" }));
    answer({
      notifications: [userFrame(1, "first")],
      cursor: 1,
      hasMore: false,
    });

    await vi.waitFor(() =>
      expect(session().transcript.messages).toHaveLength(2),
    );
  });

  it("Given 应答丢了的一条后来不在快照里, When 对话里找不到它, Then 补拉后列为未发送", async () => {
    await attach();
    sending("q-1");
    useMessageQueueStore
      .getState()
      .update(key, (state) => settleSending(state, "q-1", "lost"));
    mocks.PeerPull.mockClear();

    pushQueue({});

    await vi.waitFor(() => expect(undeliveredIds()).toEqual(["q-1"]));
    expect(mocks.PeerPull).toHaveBeenCalledTimes(1);
  });

  it("Given 接入的应答还没回来, When 对端宣告那一轮已经结束, Then 应答里的旧状态不把它写回在跑", async () => {
    let answer!: (value: unknown) => void;
    mocks.PeerAttach.mockReturnValue(new Promise((r) => (answer = r)));
    mocks.PeerPull.mockResolvedValue({ notifications: [], cursor: 0 });
    const attaching = usePeerSessionsStore.getState().attach({
      fingerprint: "sha256:peer-desktop",
      conversationId: conv(7),
      title: "t",
      deviceName: "d",
    });
    push(turn({ ended: true, ok: true }));
    answer({ latestSeq: 0, lifecycleState: "running" });
    await attaching;
    expect(session().lifecycleState).toBe("idle");
  });

  it("Given 标签页关掉, Then 它的排队条一起清掉", async () => {
    await attach();
    pushQueue(listed("q-1"));
    usePeerSessionsStore.getState().detach("sha256:peer-desktop", conv(7));
    expect(queuedIdsOf(key)).toEqual([]);
  });
});
