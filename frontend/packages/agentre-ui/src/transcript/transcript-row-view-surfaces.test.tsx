import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useKeepMountedRows } from "../surfaces/keep-mounted";
import type { SurfacesPort } from "../surfaces/port";
import type { SurfaceCallHandle } from "../surfaces/surface-frame";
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

// 全部用例走真实路径：消息 → buildTranscriptRows → TranscriptRowView → 端口。

const POLL = surfacePlugin("acme.poll", [{ placement: "tag", name: "poll" }]);
const PLOT = surfacePlugin("acme.plot", [{ placement: "fence", name: "plot" }]);
const LOAD_FAILED = "Couldn't load";

function message(
  id: number,
  blocks: TranscriptBlock[],
  role: "assistant" | "user" = "assistant",
): TranscriptMessage {
  return {
    id,
    sessionId: 1,
    role,
    blocks,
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

const answer = (text: string, id = 2) => message(id, [{ type: "text", text }]);

const RENDER_CONTEXT = {
  agentName: "Agentre",
  agentAvatar: <span />,
  sessionId: 42,
};

/** 与宿主同样的装配：行缓存、行 key，以及每个对话一份的 TranscriptUIStateProvider。 */
function Conversation({
  messages,
  live,
  cache,
  hiddenRows = [],
}: {
  messages: TranscriptMessage[];
  live?: ReadonlyMap<number, LiveRowContent>;
  cache?: WeakMap<TranscriptMessage, TranscriptRow[]>;
  hiddenRows?: readonly string[];
}) {
  const { rows } = buildTranscriptRows({
    displayMessages: messages,
    autonomousIds: new Set(),
    liveByMessageId: live,
    cache,
  });
  return (
    <TooltipProvider>
      <TranscriptUIStateProvider>
        <TranscriptRenderContext.Provider value={RENDER_CONTEXT}>
          {rows
            .filter((row) => !hiddenRows.includes(row.key))
            .map((row) => (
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
            ))}
        </TranscriptRenderContext.Provider>
      </TranscriptUIStateProvider>
      <HeldRows rows={rows} />
    </TooltipProvider>
  );
}

/** 虚拟列表的替身：一行都不在可视区里时，还有哪些行要留着。 */
function HeldRows({ rows }: { rows: TranscriptRow[] }) {
  const keep = useKeepMountedRows(rows);
  return <output data-testid="held">{keep([]).join(",")}</output>;
}

type ConversationProps = React.ComponentProps<typeof Conversation> & {
  surfaces?: SurfacesPort;
};

async function open(props: ConversationProps) {
  const ports = makeTestPorts({ surfaces: props.surfaces });
  const wrap = ({ surfaces: _surfaces, ...next }: ConversationProps) => (
    <TranscriptPortsProvider ports={ports}>
      <Conversation {...next} />
    </TranscriptPortsProvider>
  );
  const view = render(wrap(props));
  await act(async () => {});
  let current = props;
  return {
    container: view.container,
    unmount: view.unmount,
    frames: () => [...view.container.querySelectorAll("iframe")],
    async update(next: Partial<ConversationProps>) {
      current = { ...current, ...next };
      view.rerender(wrap(current));
      await act(async () => {});
    },
  };
}

const live = (text: string, id = 2) => new Map([[id, { liveTail: text }]]);

const flush = () => act(async () => {});

/** 一段正文的外壳；它换了节点就是整段重建。 */
const textBody = (text: string) =>
  screen.getByText(text).closest(".markdown-body");

const frameHeight = (frame: HTMLIFrameElement) => frame.style.height;

describe("被接管的内容在对话里由插件显示", () => {
  beforeEach(() => FakeIntersectionObserver.install());
  afterEach(() => vi.unstubAllGlobals());

  it("Given two plugins claim parts of one answer, When rendered, Then both appear between the text in written order and get only their own content", async () => {
    const surfaces = fakeSurfaces([POLL, PLOT]);
    const view = await open({
      messages: [
        answer(
          "Before\n\n<poll>tea or coffee</poll>\n\nBetween\n\n```plot\n1 2 3\n```\n\nAfter",
        ),
      ],
      surfaces: surfaces.port,
    });

    const [poll, plot] = view.frames();
    expect(view.frames()).toHaveLength(2);
    const order = [
      screen.getByText("Before"),
      poll!,
      screen.getByText("Between"),
      plot!,
      screen.getByText("After"),
    ];
    for (let i = 1; i < order.length; i += 1) {
      expect(
        order[i - 1]!.compareDocumentPosition(order[i]!) &
          Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
    }
    expect(poll!.srcdoc).toContain("acme.poll@1.0.0");
    expect(plot!.srcdoc).toContain("acme.plot@1.0.0");

    expect((await connectPage(poll!).ready()).content).toEqual({
      text: "<poll>tea or coffee</poll>",
      complete: true,
    });
    expect((await connectPage(plot!).ready()).content).toEqual({
      text: "1 2 3",
      complete: true,
    });
  });

  it("Given several segments of one plugin, When they appear together, Then its file is loaded once", async () => {
    const surfaces = fakeSurfaces([POLL]);
    const view = await open({
      messages: [answer("<poll>a</poll>\n\n<poll>b</poll>")],
      surfaces: surfaces.port,
    });

    expect(view.frames()).toHaveLength(2);
    expect(surfaces.loadFile).toHaveBeenCalledTimes(1);
  });

  it("Given a plugin with declared files and settings, When its page asks for a file, Then the host loads it by hash and settings are handed over", async () => {
    const surfaces = fakeSurfaces([
      surfacePlugin("acme.poll", [{ placement: "tag", name: "poll" }], {
        ref: { assets: { "lib.js": "hash-lib" }, config: { unit: "km" } },
      }),
    ]);
    const view = await open({
      messages: [answer("<poll>a</poll>")],
      surfaces: surfaces.port,
    });
    const page = connectPage(view.frames()[0]!);
    const state = await page.ready();

    await page.post("surface/asset", { path: "lib.js" });
    await flush();

    expect(state.config).toEqual({ unit: "km" });
    expect(page.resultOf(-1)).toMatchObject({ path: "lib.js" });
    expect(surfaces.loadFile.mock.calls.map(([, hash]) => hash)).toEqual([
      "acme.poll@1.0.0",
      "hash-lib",
    ]);
  });

  it("Given a segment far from the viewport, When it comes near and leaves again, Then the frame is created late, recycled, and comes back at its last height without another load", async () => {
    FakeIntersectionObserver.install(false);
    const surfaces = fakeSurfaces([POLL]);
    const view = await open({
      messages: [answer("Intro\n\n<poll>a</poll>")],
      surfaces: surfaces.port,
    });
    const slot = view.container.querySelector("[data-surface]")!;

    expect(view.frames()).toHaveLength(0);
    expect(surfaces.loadFile).not.toHaveBeenCalled();

    FakeIntersectionObserver.move(slot, true);
    await flush();
    const page = connectPage(view.frames()[0]!);
    await page.ready();
    await page.post("ui/notifications/size-changed", { height: 333 });

    FakeIntersectionObserver.move(slot, false);
    expect(view.frames()).toHaveLength(0);
    expect(slot).toHaveStyle({ height: "333px" });

    FakeIntersectionObserver.move(slot, true);
    await flush();
    expect(frameHeight(view.frames()[0]!)).toBe("333px");
    expect(surfaces.loadFile).toHaveBeenCalledTimes(1);
  });

  it("Given the list removes and restores the whole row, When it is back, Then the frame starts at its last height", async () => {
    const surfaces = fakeSurfaces([POLL]);
    const messages = [answer("<poll>a</poll>")];
    const view = await open({ messages, surfaces: surfaces.port });
    const page = connectPage(view.frames()[0]!);
    await page.ready();
    await page.post("ui/notifications/size-changed", { height: 280 });

    await view.update({ hiddenRows: ["message:2:text:0"] });
    expect(view.frames()).toHaveLength(0);
    await view.update({ hiddenRows: [] });

    expect(frameHeight(view.frames()[0]!)).toBe("280px");
  });

  it("Given one message writes the same content before and after a tool call, When both rows are recycled, Then each segment keeps its own height", async () => {
    const surfaces = fakeSurfaces([POLL]);
    const messages = [
      message(2, [
        { type: "text", text: "<poll>a</poll>" },
        {
          type: "tool_use",
          toolUseId: "t1",
          toolName: "Bash",
          toolInput: { command: "ls" },
        },
        { type: "tool_result", toolUseId: "t1", text: "ok" },
        { type: "text", text: "<poll>a</poll>" },
      ]),
    ];
    const view = await open({ messages, surfaces: surfaces.port });
    const page = connectPage(view.frames()[1]!);
    await page.ready();
    await page.post("ui/notifications/size-changed", { height: 300 });

    const textRows = ["message:2:text:0", "message:2:text:2"];
    await view.update({ hiddenRows: textRows });
    expect(view.frames()).toHaveLength(0);
    await view.update({ hiddenRows: [] });

    expect(view.frames().map(frameHeight)).toEqual(["120px", "300px"]);
  });

  it("Given an answer still being written, When it grows and then finishes, Then the same frame keeps receiving the content and the text before it is not rebuilt", async () => {
    const surfaces = fakeSurfaces([POLL]);
    const messages = [message(2, [])];
    const view = await open({
      messages,
      live: live("Before"),
      surfaces: surfaces.port,
    });
    const before = textBody("Before");

    await view.update({ live: live("Before\n\n<poll>te") });
    const frame = view.frames()[0]!;
    const page = connectPage(frame);
    await page.ready();
    expect(page.content()).toEqual({ text: "<poll>te", complete: false });

    await view.update({ live: live("Before\n\n<poll>tea") });
    expect(page.content()).toEqual({ text: "<poll>tea", complete: false });

    await view.update({ live: live("Before\n\n<poll>tea</poll>\n\nAfter") });
    expect(page.content()).toEqual({
      text: "<poll>tea</poll>",
      complete: true,
    });
    expect(textBody("Before")).toBe(before);
    const after = textBody("After");

    await view.update({
      live: live("Before\n\n<poll>tea</poll>\n\nAfter\n\nMore"),
    });
    expect(textBody("Before")).toBe(before);
    expect(textBody("After")).toBe(after);

    await view.update({
      messages: [answer("Before\n\n<poll>tea</poll>\n\nAfter\n\nMore")],
      live: undefined,
    });
    expect(view.frames()).toEqual([frame]);
    expect(page.content()).toEqual({
      text: "<poll>tea</poll>",
      complete: true,
    });
  });

  it("Given output stops before the closing mark, When the turn is over, Then the plugin keeps the frame and is told the content is incomplete", async () => {
    const surfaces = fakeSurfaces([POLL]);
    const view = await open({
      messages: [message(2, [])],
      live: live("<poll>half"),
      surfaces: surfaces.port,
    });
    const frame = view.frames()[0]!;
    const page = connectPage(frame);
    await page.ready();

    await view.update({ messages: [answer("<poll>half")], live: undefined });

    expect(view.frames()).toEqual([frame]);
    expect(page.content()).toEqual({ text: "<poll>half", complete: false });
  });

  it("Given a shown plugin, When it is disabled and enabled again, Then the original text shows exactly as without plugins and the frame then returns", async () => {
    const messages = [
      answer("Hi\n\n<poll>tea</poll>\n\n```plot\n1 2 3\n```\n\nBye"),
    ];
    const plain = await open({ messages });
    const plainHtml = plain.container.innerHTML;
    plain.unmount();

    const surfaces = fakeSurfaces([POLL, PLOT]);
    const view = await open({ messages, surfaces: surfaces.port });
    expect(view.frames()).toHaveLength(2);

    surfaces.setPlugins([
      { ...POLL, enabled: false },
      { ...PLOT, enabled: false },
    ]);
    expect(view.container.innerHTML).toBe(plainHtml);
    expect(view.container).toHaveTextContent("<poll>tea</poll>");

    surfaces.setPlugins([POLL, PLOT]);
    await flush();
    expect(view.frames()).toHaveLength(2);
  });

  it("Given one plugin's file cannot be loaded, When retried, Then only that segment showed the failure and it recovers", async () => {
    const surfaces = fakeSurfaces([POLL, PLOT]);
    let broken = true;
    surfaces.loadFile.mockImplementation(async (_plugin, hash) => {
      if (broken && hash.startsWith("acme.poll")) throw new Error("offline");
      return new TextEncoder().encode(hash).buffer as ArrayBuffer;
    });
    const view = await open({
      messages: [answer("Hi\n\n<poll>a</poll>\n\n```plot\n1\n```")],
      surfaces: surfaces.port,
    });

    expect(screen.getAllByText(LOAD_FAILED)).toHaveLength(1);
    expect(view.container).not.toHaveTextContent("offline");
    expect(view.frames()).toHaveLength(1);
    expect(screen.getByText("Hi")).toBeInTheDocument();

    broken = false;
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await flush();

    expect(screen.queryByText(LOAD_FAILED)).toBeNull();
    expect(view.frames()).toHaveLength(2);
  });

  it("Given a plugin page reports an error, When retried, Then the failure replaces only that page and a fresh page is created", async () => {
    const surfaces = fakeSurfaces([POLL]);
    const view = await open({
      messages: [answer("<poll>a</poll>\n\n<poll>b</poll>")],
      surfaces: surfaces.port,
    });
    const [first, second] = view.frames();
    await connectPage(first!).post("agentre/error", {
      message: "x is undefined",
      phase: "init",
    });

    expect(view.frames()).toEqual([second]);
    expect(view.container).not.toHaveTextContent("x is undefined");

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await flush();
    expect(view.frames()).toHaveLength(2);
    expect(view.frames()[0]).not.toBe(first);
    expect(view.frames()[1]).toBe(second);
  });

  it("Given a page does not recognise its content, When it says so, Then the answer shows as without plugins and stays so after the row comes back", async () => {
    const messages = [answer("Hi\n\n<poll>???</poll>\n\nBye")];
    const plain = await open({ messages });
    const plainHtml = plain.container.innerHTML;
    plain.unmount();
    const surfaces = fakeSurfaces([POLL]);
    const view = await open({ messages, surfaces: surfaces.port });

    await connectPage(view.frames()[0]!).post("surface/unrecognized");
    expect(view.container.innerHTML).toBe(plainHtml);

    await view.update({ hiddenRows: ["message:2:text:0"] });
    await view.update({ hiddenRows: [] });
    expect(view.container.innerHTML).toBe(plainHtml);
  });

  it("Given a page rejects unfinished content, When the content is finished, Then the plugin gets one more chance and later tokens in between do not create frames", async () => {
    const surfaces = fakeSurfaces([POLL]);
    const view = await open({
      messages: [message(2, [])],
      live: live("<poll>a"),
      surfaces: surfaces.port,
    });
    await connectPage(view.frames()[0]!).post("surface/unrecognized");
    expect(view.frames()).toHaveLength(0);

    await view.update({ live: live("<poll>ab") });
    expect(view.frames()).toHaveLength(0);

    await view.update({ live: live("<poll>abc</poll>") });
    expect(view.frames()).toHaveLength(1);
  });

  it("Given a plugin is updated while its content is open, When the row is recycled and restored, Then the old page stays until the conversation is opened again", async () => {
    const surfaces = fakeSurfaces([POLL]);
    const messages = [answer("<poll>a</poll>")];
    const view = await open({ messages, surfaces: surfaces.port });
    const frame = view.frames()[0]!;

    surfaces.setPlugins([
      surfacePlugin("acme.poll", [{ placement: "tag", name: "poll" }], {
        version: "2.0.0",
      }),
    ]);
    await flush();
    expect(view.frames()).toEqual([frame]);

    await view.update({ hiddenRows: ["message:2:text:0"] });
    await view.update({ hiddenRows: [] });
    expect(view.frames()[0]!.srcdoc).toContain("acme.poll@1.0.0");

    view.unmount();
    const reopened = await open({ messages, surfaces: surfaces.port });
    expect(reopened.frames()[0]!.srcdoc).toContain("acme.poll@2.0.0");
  });

  it("Given another plugin takes over the same content, When it replaces the first, Then its page is shown at once", async () => {
    const surfaces = fakeSurfaces([POLL]);
    const view = await open({
      messages: [answer("<poll>a</poll>")],
      surfaces: surfaces.port,
    });

    surfaces.setPlugins([
      surfacePlugin("other.poll", [{ placement: "tag", name: "poll" }]),
    ]);
    await flush();

    expect(view.frames()[0]!.srcdoc).toContain("other.poll@1.0.0");
  });

  it("Given a page has an unfinished call, When its segment leaves the viewport, Then neither the frame nor its row is recycled until the call ends", async () => {
    let end: Parameters<SurfaceCallHandle["onEnd"]>[0] = () => {};
    const openCall = vi.fn(
      (): SurfaceCallHandle => ({
        onMessage: () => {},
        onEnd: (listener) => {
          end = listener;
        },
        send: () => {},
        close: () => {},
      }),
    );
    const surfaces = fakeSurfaces(
      [
        surfacePlugin("acme.poll", [{ placement: "tag", name: "poll" }], {
          ref: { actions: ["call"] },
        }),
      ],
      { openCall },
    );
    const view = await open({
      messages: [answer("Plain", 1), answer("<poll>a</poll>", 2)],
      surfaces: surfaces.port,
    });
    const frame = view.frames()[0]!;
    const page = connectPage(frame);
    await page.ready();
    await page.post("surface/call-open", {
      callId: "c1",
      tool: "watch",
      arguments: { every: 1 },
    });

    expect(openCall).toHaveBeenCalledWith({
      sessionId: 42,
      plugin: surfaces.registry.get("tag", "poll"),
      tool: "watch",
      arguments: { every: 1 },
      userActivated: true,
    });
    expect(screen.getByTestId("held")).toHaveTextContent("1");

    FakeIntersectionObserver.move(frame, false);
    expect(view.frames()).toEqual([frame]);

    act(() => end({ ok: true, result: null }));
    expect(view.frames()).toHaveLength(0);
    expect(screen.getByTestId("held")).toBeEmptyDOMElement();
  });

  it("Given a page asks to open a link, When confirmed, Then the host opens it for this conversation", async () => {
    const surfaces = fakeSurfaces([
      surfacePlugin("acme.poll", [{ placement: "tag", name: "poll" }], {
        ref: { actions: ["open-link"] },
      }),
    ]);
    const openExternalURL = vi.fn();
    render(
      <TranscriptPortsProvider
        ports={makeTestPorts({ surfaces: surfaces.port, openExternalURL })}
      >
        <Conversation messages={[answer("<poll>a</poll>")]} />
      </TranscriptPortsProvider>,
    );
    await flush();
    const page = connectPage(document.querySelector("iframe")!);
    await page.ready();
    await page.post("ui/open-link", { url: "https://example.com/a" });
    fireEvent.click(screen.getByRole("button", { name: "Open link" }));

    expect(openExternalURL).toHaveBeenCalledWith("https://example.com/a", {
      sessionId: 42,
    });
  });

  it("Given user messages and tool output contain a claimed tag, When rendered, Then no plugin is used", async () => {
    const surfaces = fakeSurfaces([POLL]);
    const view = await open({
      messages: [
        message(1, [{ type: "text", text: "<poll>mine</poll>" }], "user"),
        message(2, [
          {
            type: "tool_use",
            toolUseId: "t1",
            toolName: "Bash",
            toolInput: { command: "cat a" },
          },
          { type: "tool_result", toolUseId: "t1", text: "<poll>x</poll>" },
        ]),
      ],
      surfaces: surfaces.port,
    });

    expect(view.frames()).toHaveLength(0);
    expect(view.container).toHaveTextContent("<poll>mine</poll>");
  });

  it("Given an empty registry, When answers and streaming output are shown, Then the output equals a host without the port", async () => {
    const text =
      '# Title\n\n<poll>tea</poll>\n\n```plot\n1\n```\n\n<card title="T">\n\ntext\n\n</card>\n\nEnd';
    for (const props of [
      { messages: [answer(text)] },
      { messages: [message(2, [])], live: live(text) },
    ]) {
      const without = await open(props);
      const expected = without.container.innerHTML;
      without.unmount();
      const empty = await open({ ...props, surfaces: fakeSurfaces([]).port });
      expect(empty.container.innerHTML).toBe(expected);
      empty.unmount();
    }
  });

  it("Given a long conversation, When one answer streams token by token, Then settled answers are not recognised again", async () => {
    const surfaces = fakeSurfaces([POLL]);
    let recognitions = 0;
    const tagNames = surfaces.registry.tagNames;
    Object.defineProperty(surfaces.registry, "tagNames", {
      get: () => {
        recognitions += 1;
        return tagNames;
      },
    });
    const settled = Array.from({ length: 20 }, (_, i) =>
      answer("Hello\n\n<poll>a</poll>", i + 10),
    );
    const messages = [...settled, message(99, [])];
    const cache = new WeakMap<TranscriptMessage, TranscriptRow[]>();
    const props = { messages, cache, surfaces: surfaces.port };
    const view = await open({ ...props, live: live("a", 99) });

    recognitions = 0;
    await view.update({ live: live("ab", 99) });
    const perToken = recognitions;
    const single = await open({
      messages: [message(99, [])],
      live: live("a", 99),
      surfaces: surfaces.port,
    });
    recognitions = 0;
    await single.update({ live: live("ab", 99) });

    expect(perToken).toBeGreaterThan(0);
    expect(perToken).toBe(recognitions);
  });

  it("Given built-in cards beside a plugin that does not claim them, When rendered, Then both show; once a plugin claims that tag it takes over", async () => {
    const messages = [
      answer(
        '<card title="Trip">\n\nPack light\n\n</card>\n\n<poll>a</poll>\n\nEnd',
      ),
    ];
    const surfaces = fakeSurfaces([POLL]);
    const view = await open({ messages, surfaces: surfaces.port });

    expect(view.frames()).toHaveLength(1);
    expect(screen.getByText("Pack light")).toBeInTheDocument();
    expect(view.container).not.toHaveTextContent("</card>");

    surfaces.setPlugins([
      POLL,
      surfacePlugin("acme.cards", [{ placement: "tag", name: "card" }]),
    ]);
    await flush();
    expect(view.frames()).toHaveLength(2);
    expect(screen.queryByText("Pack light")).toBeNull();
  });
});
