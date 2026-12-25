import { act, render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { SurfaceReply } from "../surfaces/history";
import { useKeepMountedRows } from "../surfaces/keep-mounted";
import type { SurfaceRepliesPort } from "../surfaces/port";
import { TooltipProvider } from "../ui/tooltip";

import { makeTestPorts } from "./__testing__/ports";
import {
  connectPage,
  FakeIntersectionObserver,
  fakeSurfaces,
  surfacePlugin,
} from "./__testing__/surfaces";
import type { TranscriptBlock, TranscriptMessage } from "./dto";
import { TranscriptPortsProvider } from "./ports-context";
import {
  TranscriptRenderContext,
  TranscriptRowView,
} from "./transcript-row-view";
import {
  buildTranscriptRows,
  type LiveRowContent,
  type TranscriptRow,
} from "./transcript-rows";
import { TranscriptUIStateProvider } from "./transcript-ui-state";

// 全部用例走真实路径：消息 → buildTranscriptRows → TranscriptRowView → 端口，再把发出去的
// 回话放回消息里。

const POLL = surfacePlugin("acme.poll", [{ placement: "tag", name: "poll" }], {
  ref: { actions: ["message"] },
});
const PLOT = surfacePlugin(
  "acme.plot",
  [{ placement: "fence", name: "plot" }],
  {
    ref: { actions: ["message"] },
  },
);
const TEA = "<poll>tea or coffee</poll>";

function message(
  id: number,
  role: "assistant" | "user",
  blocks: TranscriptBlock[],
  surfaceReplies?: SurfaceReply[],
): TranscriptMessage {
  return {
    id,
    sessionId: 1,
    role,
    blocks,
    ...(surfaceReplies ? { surfaceReplies } : {}),
    model: "",
    promptTokens: 0,
    completionTokens: 0,
    cachedTokens: 0,
    cacheCreationTokens: 0,
    reasoningTokens: 0,
    totalInputTokens: 0,
    durationMs: 0,
    errorText: "",
    seq: id,
    createtime: 0,
  } as TranscriptMessage;
}

const answer = (id: number, ...texts: string[]) =>
  message(
    id,
    "assistant",
    texts.flatMap((text, i) =>
      i === 0
        ? [{ type: "text", text }]
        : [
            { type: "thinking", text: "…" },
            { type: "text", text },
          ],
    ),
  );
/** 排队中的别的一段的回话。 */
const answeredElsewhere: SurfaceReply = {
  message: 0,
  surface: "tag:poll",
  index: 9,
  digest: "00000000000000",
  text: "other",
};
const user = (id: number, text: string, ...replies: SurfaceReply[]) =>
  message(id, "user", [{ type: "text", text }], replies);

interface ScreenProps {
  messages: TranscriptMessage[];
  live?: ReadonlyMap<number, LiveRowContent>;
  hiddenRows?: readonly string[];
  readOnly?: boolean;
  replies?: SurfaceRepliesPort;
}

function Conversation({
  messages,
  live,
  hiddenRows = [],
  readOnly,
  cache,
}: Omit<ScreenProps, "replies"> & {
  cache: WeakMap<TranscriptMessage, TranscriptRow[]>;
}) {
  const { rows } = buildTranscriptRows({
    displayMessages: messages,
    autonomousIds: new Set(),
    liveByMessageId: live,
    cache,
  });
  const keep = useKeepMountedRows(rows);
  const mounted = new Set(
    keep(rows.flatMap((r, i) => (hiddenRows.includes(r.key) ? [] : [i]))),
  );
  return (
    <TooltipProvider>
      <TranscriptUIStateProvider>
        <TranscriptRenderContext.Provider
          value={{
            agentName: "Agentre",
            agentAvatar: <span />,
            sessionId: 42,
            readOnly,
          }}
        >
          {rows.map((row, i) =>
            mounted.has(i) ? (
              <TranscriptRowView
                key={row.key}
                row={row}
                liveTail=""
                liveBlocks={undefined}
                liveRetry={null}
                showIndicator={false}
                compacting={false}
                reconnecting={false}
              />
            ) : null,
          )}
        </TranscriptRenderContext.Provider>
      </TranscriptUIStateProvider>
    </TooltipProvider>
  );
}

const surfaces = () => fakeSurfaces([POLL, PLOT]).port;

async function open(props: ScreenProps) {
  const cache = new WeakMap<TranscriptMessage, TranscriptRow[]>();
  const port = surfaces();
  const wrap = ({ replies, ...rest }: ScreenProps) => (
    <TranscriptPortsProvider
      ports={makeTestPorts({ surfaces: port, surfaceReplies: replies })}
    >
      <Conversation {...rest} cache={cache} />
    </TranscriptPortsProvider>
  );
  const view = render(wrap(props));
  await act(async () => {});
  let current = props;
  const frames = () => [...view.container.querySelectorAll("iframe")];
  return {
    container: view.container,
    unmount: view.unmount,
    frames,
    /** 第几段内容的页面，已经就绪。 */
    async page(index = 0) {
      const page = connectPage(frames()[index]!);
      await page.ready();
      return page;
    },
    async update(next: Partial<ScreenProps>) {
      current = { ...current, ...next };
      view.rerender(wrap(current));
      await act(async () => {});
    },
  };
}

type Screen = Awaited<ReturnType<typeof open>>;

/** 每段内容此刻显示的已提交值；没有定格为 null。 */
async function settled(view: Screen) {
  const out: unknown[] = [];
  for (let i = 0; i < view.frames().length; i += 1) {
    const page = await view.page(i);
    const reply = page.reply() as { values: unknown } | null;
    out.push(reply && reply.values);
  }
  return out;
}

function accepting() {
  const send = vi.fn(
    async (_input: { sessionId: number; reply: SurfaceReply }) => {},
  );
  return { port: { send } satisfies SurfaceRepliesPort, send };
}

/** 点一次并交回宿主保存的那份回话。 */
async function replyFrom(messages: TranscriptMessage[], index: number) {
  const { port, send } = accepting();
  const view = await open({ messages, replies: port });
  const page = await view.page(index);
  expect((await page.send("tea", { drink: "tea" }))()).toBe("ok");
  view.unmount();
  expect(send).toHaveBeenCalledTimes(1);
  return send.mock.calls[0]![0].reply;
}

describe("界面插件的回话", () => {
  beforeEach(() => FakeIntersectionObserver.install());
  afterEach(() => vi.unstubAllGlobals());

  it("Given a surface, When its page sends once, Then one message goes out and that surface alone settles with the submitted values", async () => {
    const { port, send } = accepting();
    const messages = [answer(2, `${TEA}\n\n<poll>cups</poll>`)];
    const view = await open({ messages, replies: port });
    const page = await view.page(0);
    const other = await view.page(1);
    expect(page.interaction()).toEqual({ canSend: true });

    const outcome = await page.send("Tea, two cups", { drink: "tea" });

    expect(outcome()).toBe("ok");
    expect(send).toHaveBeenCalledExactlyOnceWith({
      sessionId: 42,
      reply: {
        message: 0,
        surface: "tag:poll",
        index: 0,
        digest: expect.stringMatching(/^[0-9a-f]{14}$/),
        values: { drink: "tea" },
        text: "Tea, two cups",
      },
    });
    expect(page.reply()).toEqual({ values: { drink: "tea" } });
    expect(other.reply()).toBeNull();
    expect((await page.send("again"))()).toBe("already_sent");
    expect(send).toHaveBeenCalledTimes(1);
  });

  it("Given a settled surface whose message has not reached the transcript yet, When its row is unmounted and mounted again, Then it is still settled", async () => {
    const { port, send } = accepting();
    const messages = [answer(2, TEA)];
    const view = await open({ messages, replies: port });
    await (await view.page()).send("tea", { drink: "tea" });

    await view.update({ hiddenRows: ["message:2:text:0"] });
    expect(view.frames()).toHaveLength(0);
    await view.update({ hiddenRows: [] });

    const page = await view.page();
    expect(page.reply()).toEqual({ values: { drink: "tea" } });
    expect((await page.send("again"))()).toBe("already_sent");
    expect(send).toHaveBeenCalledTimes(1);
  });

  it("Given a send is pending, When the page sends again and the row scrolls away, Then the row stays and only one message goes out", async () => {
    let accept = () => {};
    const send = vi.fn(
      () => new Promise<void>((resolve) => (accept = resolve)),
    );
    const view = await open({ messages: [answer(2, TEA)], replies: { send } });
    const page = await view.page();

    const first = await page.send("tea", { drink: "tea" });
    const second = await page.send("tea", { drink: "tea" });
    await view.update({ hiddenRows: ["message:2:text:0"] });

    expect(first()).toBeUndefined();
    expect(second()).toBe("send_in_progress");
    expect(view.frames()).toHaveLength(1);

    await act(async () => accept());
    expect(send).toHaveBeenCalledTimes(1);
    expect(view.frames()).toHaveLength(0);
    await view.update({ hiddenRows: [] });
    expect(await settled(view)).toEqual([{ drink: "tea" }]);
  });

  it("Given the host rejects the message, When the page sends, Then it gets send_failed, nothing settles and a retry works", async () => {
    const send = vi
      .fn<SurfaceRepliesPort["send"]>()
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValue(undefined);
    const view = await open({ messages: [answer(2, TEA)], replies: { send } });
    const page = await view.page();

    expect((await page.send("tea", { drink: "tea" }))()).toBe("send_failed");
    expect(page.reply()).toBeNull();
    expect((await page.send("tea", { drink: "tea" }))()).toBe("ok");
    expect(page.reply()).toEqual({ values: { drink: "tea" } });
  });

  it("Given sending is impossible, When the page sends, Then it is refused with the reason and nothing goes out", async () => {
    const { port, send } = accepting();
    const messages = [answer(2, TEA)];
    for (const [props, reason] of [
      [{ messages }, "Sending isn't available here"],
      [
        { messages, replies: port, readOnly: true },
        "This conversation is read-only",
      ],
      [
        { messages, replies: { ...port, unavailableReason: "Mac is offline" } },
        "Mac is offline",
      ],
      [
        {
          messages: [answer(2)],
          live: new Map([[2, { liveTail: "<poll>tea or" }]]),
          replies: port,
        },
        "Wait until this part is finished",
      ],
    ] satisfies [ScreenProps, string][]) {
      const view = await open(props);
      const page = await view.page();
      expect(page.interaction()).toEqual({ canSend: false, reason });
      expect((await page.send("tea"))()).toBe("sending_unavailable");
      view.unmount();
    }
    expect(send).not.toHaveBeenCalled();
  });

  it("Given an answer still streaming, When a finished surface in it sends and the answer goes on, Then that surface stays settled", async () => {
    const { port } = accepting();
    const view = await open({
      messages: [answer(2)],
      live: new Map([[2, { liveTail: `${TEA}\n\nMore` }]]),
      replies: port,
    });
    const page = await view.page();
    expect((await page.send("tea", { drink: "tea" }))()).toBe("ok");

    await view.update({
      live: new Map([[2, { liveTail: `${TEA}\n\nMore text` }]]),
    });
    expect(page.reply()).toEqual({ values: { drink: "tea" } });
  });

  it("Given a stored reply, When the conversation is opened again or on a device whose message ids differ, Then exactly that surface is settled", async () => {
    const body = [
      `${TEA}\n\n${TEA}`,
      "```plot\n<poll>x</poll>\n```",
      "<poll>no end",
    ];
    for (const [index, expected] of [
      [0, [{ drink: "tea" }, null, null, null]],
      [1, [null, { drink: "tea" }, null, null]],
      [2, [null, null, { drink: "tea" }, null]],
      [3, [null, null, null, { drink: "tea" }]],
    ] as const) {
      const reply = await replyFrom([answer(2, ...body)], index);
      const elsewhere = await open({
        messages: [
          user(901, "hi"),
          answer(907, ...body),
          user(911, "tea", reply),
          answer(912, "Done"),
        ],
      });
      expect(await settled(elsewhere)).toEqual(expected);
      elsewhere.unmount();
    }
  });

  it("Given the same content in two answers, When the earlier one is answered after newer turns, Then only the earlier one settles", async () => {
    const before = [answer(2, TEA), user(3, "again"), answer(4, TEA)];
    const reply = await replyFrom(before, 0);

    const view = await open({
      messages: [...before, user(5, "tea", reply), answer(6, TEA)],
    });
    expect(await settled(view)).toEqual([{ drink: "tea" }, null, null]);

    const latest = await replyFrom(before, 1);
    await view.update({ messages: [...before, user(5, "tea", latest)] });
    expect(await settled(view)).toEqual([null, { drink: "tea" }]);
  });

  it("Given two devices answered the same surface, When both messages are in the transcript, Then the first one is shown", async () => {
    const reply = await replyFrom([answer(2, TEA)], 0);
    const view = await open({
      messages: [
        answer(2, TEA),
        user(3, "tea", reply),
        user(4, "coffee", { ...reply, values: { drink: "coffee" } }),
      ],
    });
    expect(await settled(view)).toEqual([{ drink: "tea" }]);
  });

  it("Given queued replies merged into one message, When it is shown, Then every surface they answer settles", async () => {
    const messages = [answer(2, `${TEA}\n\n<poll>cups</poll>`)];
    const [tea, cups] = [
      await replyFrom(messages, 0),
      await replyFrom(messages, 1),
    ];
    const view = await open({
      messages: [
        ...messages,
        user(3, "tea\n\ntwo", tea, { ...cups, values: { cups: 2 } }),
      ],
    });
    expect(await settled(view)).toEqual([{ drink: "tea" }, { cups: 2 }]);
  });

  it("Given a reply still queued, When it is withdrawn, Then the surface can be answered again; When it is taken, Then it never opens up in between", async () => {
    const reply = await replyFrom([answer(2, TEA)], 0);
    let queue: SurfaceReply[] = [reply];
    const listeners = new Set<() => void>();
    const setQueue = (next: SurfaceReply[]) => {
      queue = next;
      listeners.forEach((listener) => listener());
    };
    const { port } = accepting();
    const replies: SurfaceRepliesPort = {
      ...port,
      queued: {
        subscribe: (listener) => {
          listeners.add(listener);
          return () => listeners.delete(listener);
        },
        getSnapshot: () => queue,
      },
    };
    const messages = [answer(2, TEA)];
    const view = await open({ messages, replies });
    const page = await view.page();
    expect(page.reply()).toEqual({ values: { drink: "tea" } });

    const seen: unknown[] = [];
    act(() => setQueue([]));
    seen.push(page.reply());
    await view.update({ messages: [...messages, user(3, "tea", reply)] });
    await act(() => new Promise((resolve) => setTimeout(resolve, 5)));
    seen.push(page.reply());
    expect(seen).toEqual([
      { values: { drink: "tea" } },
      { values: { drink: "tea" } },
    ]);

    await view.update({ messages });
    expect(page.reply()).toBeNull();

    act(() => setQueue([reply]));
    expect(page.reply()).toEqual({ values: { drink: "tea" } });
    act(() => setQueue([]));
    await vi.waitFor(() => expect(page.reply()).toBeNull(), 3000);
    expect((await page.send("tea"))()).toBe("ok");
  });

  describe("从这里发出、排进了队列的", () => {
    /** 会话正忙：发出去的排进队列，应答由用例决定什么时候到。 */
    function busy() {
      let queue: readonly SurfaceReply[] = [];
      const listeners = new Set<() => void>();
      const accepts: (() => void)[] = [];
      const send = vi.fn(
        (_input: { sessionId: number; reply: SurfaceReply }) =>
          new Promise<void>((resolve) => accepts.push(resolve)),
      );
      return {
        send,
        sent: () => send.mock.lastCall![0].reply,
        accept: (nth = 0) => act(async () => accepts[nth]!()),
        show: (...next: SurfaceReply[]) =>
          act(async () => {
            queue = next;
            listeners.forEach((listener) => listener());
          }),
        replies: {
          send,
          queued: {
            subscribe: (listener) => {
              listeners.add(listener);
              return () => listeners.delete(listener);
            },
            getSnapshot: () => queue,
          },
        } satisfies SurfaceRepliesPort,
      };
    }
    const messages = [answer(2, TEA)];
    const TEA_SENT = { values: { drink: "tea" } };

    it.each(["before", "after"])(
      "Given the queue lists the reply %s the host answers, When it is withdrawn anywhere, Then the surface can be answered again",
      async (order) => {
        const { replies, sent, accept, show } = busy();
        const view = await open({ messages, replies });
        const page = await view.page();
        const outcome = await page.send("tea", { drink: "tea" });
        if (order === "before") await show(sent());
        await accept();
        if (order === "after") await show(sent());
        expect(outcome()).toBe("ok");
        expect(page.reply()).toEqual(TEA_SENT);

        await show();
        await vi.waitFor(() => expect(page.reply()).toBeNull(), 3000);
        await page.send("coffee", { drink: "coffee" });
        await accept(1);
        expect(page.reply()).toEqual({ values: { drink: "coffee" } });
      },
    );

    it("Given the reply was queued and withdrawn before the host answers, When the answer arrives, Then the surface stays open and can be answered again", async () => {
      const { replies, send, sent, accept, show } = busy();
      const view = await open({ messages, replies });
      const page = await view.page();
      await page.send("tea", { drink: "tea" });
      await show(sent());
      await show();
      await vi.waitFor(() => expect(page.reply()).toBeNull(), 3000);

      await accept();
      expect(page.reply()).toBeNull();
      await page.send("coffee", { drink: "coffee" });
      expect(send).toHaveBeenCalledTimes(2);
      await accept(1);
      expect(page.reply()).toEqual({ values: { drink: "coffee" } });
    });

    it("Given the AI read a queued reply, When its message reaches the transcript a moment after it left the queue, Then the surface never opens up in between", async () => {
      const { replies, sent, accept, show } = busy();
      const view = await open({ messages, replies });
      const page = await view.page();
      await page.send("tea", { drink: "tea" });
      await show(sent());
      await accept();
      await show();
      for (let i = 0; i < 5; i += 1) {
        await act(() => new Promise((resolve) => setTimeout(resolve, 20)));
        expect(page.reply()).toEqual(TEA_SENT);
      }
      await view.update({ messages: [...messages, user(3, "tea", sent())] });
      await act(() => new Promise((resolve) => setTimeout(resolve, 1200)));
      expect(page.reply()).toEqual(TEA_SENT);
    });

    it("Given an idle session, When the reply starts a turn without ever queueing, Then the surface stays settled until its message appears", async () => {
      const { replies, accept, show } = busy();
      const view = await open({ messages, replies });
      const page = await view.page();
      await page.send("tea", { drink: "tea" });
      await accept();
      await show({ ...answeredElsewhere });
      await show();
      await act(() => new Promise((resolve) => setTimeout(resolve, 1200)));
      expect(page.reply()).toEqual(TEA_SENT);
    });
  });

  it("Given a reply whose message is later removed, When the transcript changes, Then the surface can be answered again", async () => {
    const { port, send } = accepting();
    const messages = [answer(2, TEA)];
    const view = await open({ messages, replies: port });
    const page = await view.page();
    await page.send("tea", { drink: "tea" });
    const { reply } = send.mock.calls[0]![0];

    await view.update({ messages: [...messages, user(3, "tea", reply)] });
    await view.update({ messages });

    expect(page.reply()).toBeNull();
    expect((await page.send("coffee"))()).toBe("ok");
  });

  it("Given part of an answer is folded away at a compaction, When a surface after it was answered with everything shown, Then it is settled either way", async () => {
    const blocks: TranscriptBlock[] = [
      { type: "text", text: "<poll>old</poll>" },
      { type: "compact_boundary", compact: { at: 1 } },
      { type: "text", text: TEA },
    ];
    const whole = message(2, "assistant", blocks);
    const folded = message(2, "assistant", blocks.slice(1));
    const reply = await replyFrom([whole], 1);

    const expanded = await open({ messages: [whole, user(3, "tea", reply)] });
    expect(await settled(expanded)).toEqual([null, { drink: "tea" }]);
    expanded.unmount();
    const collapsed = await open({ messages: [folded, user(3, "tea", reply)] });
    expect(await settled(collapsed)).toEqual([{ drink: "tea" }]);
  });

  it("Given a reply, When its user message is shown, Then it reads as the text the plugin supplied", async () => {
    const reply = await replyFrom([answer(2, TEA)], 0);
    const view = await open({
      messages: [user(3, "**Tea**, two cups", reply)],
    });
    expect(view.container).toHaveTextContent("Tea, two cups");
    expect(view.frames()).toHaveLength(0);
  });
});
