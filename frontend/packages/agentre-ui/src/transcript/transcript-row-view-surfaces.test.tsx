import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { surfaceDigest } from "../surfaces/identity";
import { useKeepMountedRows } from "../surfaces/keep-mounted";
import type { SurfaceReply } from "../surfaces/history";
import type { OpenSurfaceCallInput, SurfacesPort } from "../surfaces/port";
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

const userMessage = (
  text: string,
  id = 3,
  surfaceReplies?: SurfaceReply[],
): TranscriptMessage => ({
  ...message(id, [{ type: "text", text }], "user"),
  ...(surfaceReplies ? { surfaceReplies } : {}),
});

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
  readOnly = false,
}: {
  messages: TranscriptMessage[];
  live?: ReadonlyMap<number, LiveRowContent>;
  cache?: WeakMap<TranscriptMessage, TranscriptRow[]>;
  hiddenRows?: readonly string[];
  readOnly?: boolean;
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
        <TranscriptRenderContext.Provider
          value={{ ...RENDER_CONTEXT, readOnly }}
        >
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
      claim: { placement: "tag", name: "poll" },
      text: "<poll>tea or coffee</poll>",
      complete: true,
    });
    expect((await connectPage(plot!).ready()).content).toEqual({
      claim: { placement: "fence", name: "plot" },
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
    expect(page.content()).toMatchObject({ text: "<poll>te", complete: false });

    await view.update({ live: live("Before\n\n<poll>tea") });
    expect(page.content()).toMatchObject({
      text: "<poll>tea",
      complete: false,
    });

    await view.update({ live: live("Before\n\n<poll>tea</poll>\n\nAfter") });
    expect(page.content()).toMatchObject({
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
    expect(page.content()).toMatchObject({
      text: "<poll>tea</poll>",
      complete: true,
    });
  });

  it("Given one plugin takes over a tag and a code block, When it shows each, Then every page is told which one it holds", async () => {
    const both = surfacePlugin("acme.both", [
      { placement: "tag", name: "poll" },
      { placement: "fence", name: "plot" },
    ]);
    const view = await open({
      messages: [answer("<poll>tea</poll>\n\n```PLOT\na --> b\n```")],
      surfaces: fakeSurfaces([both]).port,
    });
    const contents = [];
    for (const frame of view.frames()) {
      const page = connectPage(frame);
      await page.ready();
      contents.push(page.content());
    }
    expect(contents).toMatchObject([
      { claim: { placement: "tag", name: "poll" }, text: "<poll>tea</poll>" },
      { claim: { placement: "fence", name: "plot" }, text: "a --> b" },
    ]);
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
    expect(page.content()).toMatchObject({
      text: "<poll>half",
      complete: false,
    });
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

  it("Given a segment cannot be shown, When its file or its page fails, Then the host is told once which plugin failed and why", async () => {
    const reportFailure = vi.fn();
    const surfaces = fakeSurfaces([POLL, PLOT], { reportFailure });
    surfaces.loadFile.mockImplementation(async (_plugin, hash) => {
      if (hash.startsWith("acme.poll")) throw new Error("offline");
      return new TextEncoder().encode(hash).buffer as ArrayBuffer;
    });
    const view = await open({
      messages: [answer("<poll>a</poll>\n\n```plot\n1\n```")],
      surfaces: surfaces.port,
    });

    expect(reportFailure.mock.calls).toEqual([
      [
        {
          sessionId: 42,
          messageId: 2,
          pluginKey: "acme.poll",
          version: "1.0.0",
          surface: "tag:poll",
          stage: "load",
          message: "offline",
        },
      ],
    ]);

    reportFailure.mockClear();
    await connectPage(view.frames()[0]!).post("agentre/error", {
      message: "x is undefined",
      phase: "init",
    });

    expect(reportFailure.mock.calls).toEqual([
      [
        {
          sessionId: 42,
          messageId: 2,
          pluginKey: "acme.plot",
          version: "1.0.0",
          surface: "fence:plot",
          stage: "init",
          message: "x is undefined",
        },
      ],
    ]);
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
        opened: Promise.resolve(null),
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
      surface: {
        placement: "tag",
        name: "poll",
        contentId: expect.stringMatching(/^2:tag:poll:0:[0-9a-f]{14}$/),
      },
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

  it("Given a read-only transcript, When a surface tries to open a call, Then it is refused locally with session_read_only; a settled surface may still call and keeps a stable contentId across remounts", async () => {
    const openCall = vi.fn(
      (_input: OpenSurfaceCallInput): SurfaceCallHandle => ({
        opened: Promise.resolve(null),
        onMessage: () => {},
        onEnd: () => {},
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

    const roView = await open({
      messages: [answer("<poll>a</poll>", 2)],
      surfaces: surfaces.port,
      readOnly: true,
    });
    const roPage = connectPage(roView.frames()[0]!);
    await roPage.ready();
    await roPage.post("surface/call-open", {
      callId: "c-ro",
      tool: "watch",
    });
    expect(roPage.lastMessage()).toMatchObject({
      error: { data: { reason: "session_read_only" } },
    });
    expect(openCall).not.toHaveBeenCalled();
    roView.unmount();

    // Same surface mounted twice (and settled with a reply) produces identical contentId;
    // different content or position produces a different contentId.
    const settledMessages = [
      answer("<poll>a</poll>", 2),
      userMessage("chosen", 3, [
        {
          message: 0,
          surface: "tag:poll",
          index: 0,
          digest: surfaceDigest("<poll>a</poll>"),
          values: { choice: "a" },
          text: "chosen",
        },
      ]),
    ];
    const v1 = await open({
      messages: settledMessages,
      surfaces: surfaces.port,
    });
    const p1 = connectPage(v1.frames()[0]!);
    await p1.ready();
    await p1.post("surface/call-open", { callId: "c1", tool: "watch" });
    const firstId = openCall.mock.calls[0]![0].surface.contentId;
    v1.unmount();

    const v2 = await open({
      messages: settledMessages,
      surfaces: surfaces.port,
    });
    const p2 = connectPage(v2.frames()[0]!);
    await p2.ready();
    await p2.post("surface/call-open", { callId: "c2", tool: "watch" });
    const remountId = openCall.mock.calls[1]![0].surface.contentId;
    v2.unmount();

    const v3 = await open({
      messages: [answer("<poll>b</poll>", 2)],
      surfaces: surfaces.port,
    });
    const p3 = connectPage(v3.frames()[0]!);
    await p3.ready();
    await p3.post("surface/call-open", { callId: "c3", tool: "watch" });
    const diffContentId = openCall.mock.calls[2]![0].surface.contentId;
    v3.unmount();

    expect(remountId).toBe(firstId);
    expect(diffContentId).not.toBe(firstId);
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
    const text = "# Title\n\n<poll>tea</poll>\n\n```plot\n1\n```\n\nEnd";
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

  it("Given a tag no plugin claims, When rendered, Then it reads as written", async () => {
    const view = await open({
      messages: [answer("<quiz>\n\nPack light\n\n</quiz>\n\n<poll>a</poll>")],
      surfaces: fakeSurfaces([POLL]).port,
    });
    expect(view.frames()).toHaveLength(1);
    expect(view.container).toHaveTextContent("<quiz> Pack light </quiz>");
  });
});
