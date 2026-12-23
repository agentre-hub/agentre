import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { SurfaceReply } from "../surfaces/history";
import type { SurfaceIdentity } from "../surfaces/identity";
import { useKeepMountedRows } from "../surfaces/keep-mounted";
import type { SurfaceDraftsPort, SurfaceRepliesPort } from "../surfaces/port";
import {
  SURFACE_PROTOCOL_VERSION,
  type SurfaceValues,
} from "../surfaces/protocol";
import { TooltipProvider } from "../ui/tooltip";

import { makeTestPorts } from "./__testing__/ports";
import {
  connectPage,
  FakeIntersectionObserver,
  fakeSurfaces,
  surfacePlugin,
} from "./__testing__/surfaces";
import {
  summarizeTranscriptBlock,
  summarizeTranscriptBlocks,
} from "./block-summary";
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

const copySpy = vi.fn();
vi.mock("../lib/clipboard-toast", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../lib/clipboard-toast")>()),
  copyTextWithToast: (text: string, opts: unknown) => {
    copySpy(text, opts);
    return Promise.resolve(true);
  },
}));

const POLL = surfacePlugin("acme.poll", [{ placement: "tag", name: "poll" }], {
  version: "1.0.0",
  entryHash: "acme.poll@1.0.0",
  ref: { actions: ["message", "draft", "text"] },
});

const POLL_NO_ACTIONS = surfacePlugin(
  "acme.strict",
  [{ placement: "tag", name: "strict" }],
  {
    version: "1.0.0",
    entryHash: "acme.strict@1.0.0",
    ref: { actions: [] },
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
    sessionId: 42,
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

const user = (id: number, text: string, ...replies: SurfaceReply[]) =>
  message(id, "user", [{ type: "text", text }], replies);

function makeMemoryDraftsPort() {
  const store = new Map<string, SurfaceValues>();
  const key = (sessionId: number, id: SurfaceIdentity) =>
    `${sessionId}:${id.message}:${id.surface}:${id.index}:${id.digest}`;
  const load = vi.fn((sessionId: number, id: SurfaceIdentity) => {
    const found = store.get(key(sessionId, id));
    return found ? { ...found } : undefined;
  });
  const save = vi.fn(
    (sessionId: number, id: SurfaceIdentity, values: SurfaceValues | null) => {
      if (values === null) store.delete(key(sessionId, id));
      else store.set(key(sessionId, id), { ...values });
    },
  );
  return {
    port: { load, save } satisfies SurfaceDraftsPort,
    load,
    save,
    store,
  };
}

interface ScreenProps {
  messages: TranscriptMessage[];
  live?: ReadonlyMap<number, LiveRowContent>;
  hiddenRows?: readonly string[];
  sessionId?: number;
  replies?: SurfaceRepliesPort;
  drafts?: SurfaceDraftsPort;
}

function Conversation({
  messages,
  live,
  hiddenRows = [],
  sessionId = 42,
  cache,
}: Omit<ScreenProps, "replies" | "drafts"> & {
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
            sessionId,
          }}
        >
          {rows.map((row, i) =>
            mounted.has(i) ? (
              <TranscriptRowView
                key={row.key}
                row={row}
                liveTail={
                  row.isLastOfMessage
                    ? (live?.get(row.messageId)?.liveTail ?? "")
                    : ""
                }
                liveBlocks={
                  row.isLastOfMessage
                    ? live?.get(row.messageId)?.liveBlocks
                    : undefined
                }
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

async function open(props: ScreenProps, plugins = [POLL, POLL_NO_ACTIONS]) {
  const cache = new WeakMap<TranscriptMessage, TranscriptRow[]>();
  const fake = fakeSurfaces(plugins);
  const wrap = ({ replies, drafts, ...rest }: ScreenProps) => (
    <TranscriptPortsProvider
      ports={makeTestPorts({
        surfaces: fake.port,
        surfaceReplies: replies,
        surfaceDrafts: drafts,
      })}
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
    setPlugins: fake.setPlugins,
    async page(index = 0) {
      const iframe = frames()[index]!;
      const page = connectPage(iframe);
      await page.post("surface/ready", {
        protocolVersion: SURFACE_PROTOCOL_VERSION,
      });
      // connectPage stores all received messages; resultOf(0) is the ready response
      // (after any host-context-changed notification).
      let readyResult: Record<string, unknown> | undefined;
      for (let i = 0; i < 10; i += 1) {
        const res = page.resultOf(i);
        if (res && "protocolVersion" in res) {
          readyResult = res;
          break;
        }
      }
      return {
        ...page,
        initialDraft: readyResult?.draft as SurfaceValues | null | undefined,
        async saveDraft(values: SurfaceValues | null) {
          await page.post("surface/draft", { values });
        },
        async supplyText(text: string) {
          await page.post("surface/text", { text });
        },
      };
    },
    async update(next: Partial<ScreenProps>) {
      current = { ...current, ...next };
      view.rerender(wrap(current));
      await act(async () => {});
    },
  };
}

describe("Surface drafts & copy text version", () => {
  beforeEach(() => {
    FakeIntersectionObserver.install();
    copySpy.mockClear();
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("Given unsent draft values, When the surface is recycled and reopened in a new session mount, Then the draft survives", async () => {
    const drafts = makeMemoryDraftsPort();
    const messages = [answer(2, TEA)];
    const view = await open({ messages, drafts: drafts.port });
    const page = await view.page();
    expect(page.initialDraft).toBeNull();

    await page.saveDraft({ drink: "tea", sugar: 1 });
    // Recycle (scroll away) flushes pending debounced draft
    await view.update({ hiddenRows: ["message:2:text:0"] });
    expect(view.frames()).toHaveLength(0);
    expect(drafts.save).toHaveBeenCalledTimes(1);

    // Scroll back
    await view.update({ hiddenRows: [] });
    const restored = await view.page();
    expect(restored.initialDraft).toEqual({ drink: "tea", sugar: 1 });

    // Simulate switching session / restarting app (fresh mount with same drafts port)
    view.unmount();
    const restarted = await open({ messages, drafts: drafts.port });
    const afterRestart = await restarted.page();
    expect(afterRestart.initialDraft).toEqual({ drink: "tea", sugar: 1 });
    restarted.unmount();
  });

  it("Given a draft saved for one digest, When different content appears in the same slot, Then it does not receive the old draft", async () => {
    const drafts = makeMemoryDraftsPort();
    const first = await open({
      messages: [answer(2, "<poll>tea or coffee</poll>")],
      drafts: drafts.port,
    });
    const page = await first.page();
    await page.saveDraft({ drink: "tea" });
    first.unmount();

    const second = await open({
      messages: [answer(2, "<poll>water or juice</poll>")],
      drafts: drafts.port,
    });
    const nextPage = await second.page();
    expect(nextPage.initialDraft).toBeNull();
    second.unmount();
  });

  it("Given incomplete streaming content, When the page sends draft updates, Then nothing is written until content is complete", async () => {
    const drafts = makeMemoryDraftsPort();
    const view = await open({
      messages: [answer(2)],
      live: new Map([[2, { liveTail: "<poll>tea or" }]]),
      drafts: drafts.port,
    });
    const page = await view.page();
    await page.saveDraft({ drink: "tea" });
    view.unmount();
    expect(drafts.save).not.toHaveBeenCalled();
  });

  it("Given a draft, When sending fails the draft is kept; When answered on this device or another device the draft is dropped and settled surfaces never receive a draft", async () => {
    const drafts = makeMemoryDraftsPort();
    const send = vi
      .fn<SurfaceRepliesPort["send"]>()
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce(undefined);
    const messages = [answer(2, TEA)];
    const view = await open({
      messages,
      replies: { send },
      drafts: drafts.port,
    });
    const page = await view.page();
    await page.saveDraft({ drink: "tea" });
    // Recycle & remount to confirm draft persisted
    await view.update({ hiddenRows: ["message:2:text:0"] });
    await view.update({ hiddenRows: [] });
    const page2 = await view.page();
    expect(page2.initialDraft).toEqual({ drink: "tea" });

    // Send fails -> draft is kept
    expect((await page2.send("tea", { drink: "tea" }))()).toBe("send_failed");
    expect(drafts.store.size).toBe(1);

    // Send succeeds -> draft is dropped
    expect((await page2.send("tea", { drink: "tea" }))()).toBe("ok");
    const reply = send.mock.calls[1]![0].reply;
    expect(drafts.store.size).toBe(0);
    view.unmount();

    // Seed a stale draft on this device, then open a conversation where another device answered it
    drafts.port.save(
      42,
      {
        message: 2,
        surface: reply.surface,
        index: reply.index,
        digest: reply.digest,
      },
      { drink: "stale" },
    );
    expect(drafts.store.size).toBe(1);

    const answeredElsewhere = await open({
      messages: [answer(2, TEA), user(3, "coffee", reply)],
      drafts: drafts.port,
    });
    const settledPage = await answeredElsewhere.page();
    expect(settledPage.initialDraft).toBeNull();
    expect(drafts.store.size).toBe(0);
    answeredElsewhere.unmount();
  });

  it("Given a plugin supplies a text version, When copying the assistant output, Then the text version is copied and survives frame recycling; fallback on update, disable, or never-ran", async () => {
    const messages = [answer(2, `Intro\n\n${TEA}\n\nOutro`)];
    const view = await open({ messages });
    const copyButton = () =>
      screen.getByRole("button", { name: "Copy AI output" });

    // Before plugin runs / supplies text -> original text
    fireEvent.click(copyButton());
    expect(copySpy).toHaveBeenLastCalledWith(
      `Intro\n\n${TEA}\n\nOutro`,
      expect.any(Object),
    );

    // Plugin supplies plain text version
    const page = await view.page();
    await page.supplyText("Poll: Tea or Coffee");
    fireEvent.click(copyButton());
    expect(copySpy).toHaveBeenLastCalledWith(
      "Intro\n\nPoll: Tea or Coffee\n\nOutro",
      expect.any(Object),
    );

    // Survives frame being recycled (scrolled away)
    FakeIntersectionObserver.move(view.frames()[0]!, false);
    expect(view.frames()).toHaveLength(0);
    fireEvent.click(copyButton());
    expect(copySpy).toHaveBeenLastCalledWith(
      "Intro\n\nPoll: Tea or Coffee\n\nOutro",
      expect.any(Object),
    );

    // Plugin updated -> falls back to original text
    view.setPlugins([
      surfacePlugin("acme.poll", [{ placement: "tag", name: "poll" }], {
        version: "2.0.0",
        entryHash: "acme.poll@2.0.0",
        ref: { actions: ["message", "draft", "text"] },
      }),
    ]);
    await act(async () => {});
    fireEvent.click(copyButton());
    expect(copySpy).toHaveBeenLastCalledWith(
      `Intro\n\n${TEA}\n\nOutro`,
      expect.any(Object),
    );

    // Plugin disabled -> falls back to original text
    view.setPlugins([]);
    await act(async () => {});
    fireEvent.click(copyButton());
    expect(copySpy).toHaveBeenLastCalledWith(
      `Intro\n\n${TEA}\n\nOutro`,
      expect.any(Object),
    );

    // block-summary never runs plugins and keeps original text
    expect(summarizeTranscriptBlock({ type: "text", text: TEA })).toBe(TEA);
    expect(summarizeTranscriptBlocks([{ type: "text", text: TEA }])).toBe(TEA);
    view.unmount();
  });

  it("Given a surface that is not mounted (never ran), When copying, Then original text is used and no iframe is started", async () => {
    FakeIntersectionObserver.install(false);
    const view = await open({ messages: [answer(2, TEA)] });
    expect(view.frames()).toHaveLength(0);

    fireEvent.click(screen.getByRole("button", { name: "Copy AI output" }));
    expect(copySpy).toHaveBeenLastCalledWith(TEA, expect.any(Object));
    expect(view.frames()).toHaveLength(0);
    view.unmount();
  });

  it("Given a multi-section answer and a streaming answer, When copying on click, Then each trailing surface uses its true index and supplied text version", async () => {
    // Two identical polls separated by a thinking block: second one has index 1.
    const view = await open({
      messages: [answer(2, TEA, `Second\n\n${TEA}`)],
    });
    const first = await view.page(0);
    const second = await view.page(1);
    await first.supplyText("First poll summary");
    await second.supplyText("Second poll summary");

    fireEvent.click(screen.getByRole("button", { name: "Copy AI output" }));
    expect(copySpy).toHaveBeenLastCalledWith(
      "Second\n\nSecond poll summary",
      expect.any(Object),
    );
    view.unmount();

    // Streaming answer where a finished surface supplied text while more text streams after it.
    const liveView = await open({
      messages: [answer(3)],
      live: new Map([[3, { liveTail: `${TEA}\n\nStill typing` }]]),
    });
    const livePage = await liveView.page(0);
    await livePage.supplyText("Live poll summary");

    fireEvent.click(screen.getByRole("button", { name: "Copy AI output" }));
    expect(copySpy).toHaveBeenLastCalledWith(
      "Live poll summary\n\nStill typing",
      expect.any(Object),
    );
    liveView.unmount();
  });
});
