import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { SurfaceReply } from "../surfaces/history";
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
import { buildTranscriptRows } from "./transcript-rows";
import { TranscriptUIStateProvider } from "./transcript-ui-state";

const copySpy = vi.hoisted(() => vi.fn());
vi.mock("../lib/clipboard-toast", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../lib/clipboard-toast")>()),
  copyTextWithToast: (text: string) => {
    copySpy(text);
    return Promise.resolve(true);
  },
}));

const PLUGINS = [
  surfacePlugin("acme.panel", [{ placement: "tag", name: "panel" }], {
    ref: { actions: ["message"] },
  }),
  surfacePlugin("acme.graph", [{ placement: "fence", name: "graph" }], {
    ref: { actions: ["expand"] },
  }),
];

const TABLE_PANEL = [
  "Summary first.",
  "",
  '<panel title="Usage">',
  "",
  "| Day | Total |",
  "|---|---:|",
  "| 12-23 | 20.86 |",
  "",
  "</panel>",
  "",
  "- **Scope:** deduplicated.",
].join("\n");

const CHOICE_PANEL =
  '<panel title="Pick">\n<slider name="tb" min="1" max="20" default="8" />\n</panel>';

const GRAPH = "Before\n\n```graph\na --> b\n```\n\nAfter";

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
    durationMs: 0,
    errorText: "",
    seq: id,
    createtime: 0,
  } as unknown as TranscriptMessage;
}

const text = (value: string): TranscriptBlock => ({
  type: "text",
  text: value,
});

/** 画出整段对话，其中每个插件页面都已运行。 */
async function open(messages: TranscriptMessage[], liveTail = "") {
  const send = vi.fn(async (_: { reply: SurfaceReply }) => {});
  const live = liveTail ? new Map([[2, { liveTail }]]) : undefined;
  const cache = new WeakMap();
  const conversation = (shown: TranscriptMessage[]) => (
    <TranscriptPortsProvider
      ports={makeTestPorts({
        surfaces: surfaces.port,
        surfaceReplies: { send },
      })}
    >
      <TooltipProvider>
        <TranscriptUIStateProvider>
          <TranscriptRenderContext.Provider
            value={{
              agentName: "Agentre",
              agentAvatar: <span />,
              sessionId: 42,
            }}
          >
            {buildTranscriptRows({
              displayMessages: shown,
              autonomousIds: new Set(),
              liveByMessageId: live,
              cache,
            }).rows.map((row) => (
              <TranscriptRowView
                key={row.key}
                row={row}
                liveTail={row.isLastOfMessage ? liveTail : ""}
                liveBlocks={undefined}
                liveRetry={null}
                showIndicator={false}
                compacting={false}
                reconnecting={false}
              />
            ))}
          </TranscriptRenderContext.Provider>
        </TranscriptUIStateProvider>
      </TooltipProvider>
    </TranscriptPortsProvider>
  );
  const surfaces = fakeSurfaces(PLUGINS);
  const view = render(conversation(messages));
  await act(async () => {});
  const pages = [];
  for (const iframe of view.container.querySelectorAll("iframe")) {
    const page = connectPage(iframe);
    await page.ready();
    pages.push(page);
  }
  return {
    pages,
    send,
    async show(next: TranscriptMessage[]) {
      view.rerender(conversation(next));
      await act(async () => {});
    },
  };
}

function copied(): string {
  fireEvent.click(screen.getAllByRole("button", { name: "Copy AI output" })[0]);
  return copySpy.mock.lastCall![0] as string;
}

describe("copying an assistant reply", () => {
  beforeEach(() => {
    FakeIntersectionObserver.install();
    copySpy.mockClear();
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it.each([
    ["a tag holding a Markdown table", TABLE_PANEL],
    ["a fenced block", GRAPH],
  ])(
    "Given a plugin is showing %s, When copied, Then the clipboard gets the source verbatim",
    async (_, source) => {
      const { pages } = await open([message(2, "assistant", [text(source)])]);
      expect(pages).toHaveLength(1);
      expect(copied()).toBe(source);
    },
  );

  it("Given content the user has already answered, When copied, Then the clipboard still gets the source without the submitted values", async () => {
    const answer = message(2, "assistant", [text(CHOICE_PANEL)]);
    const view = await open([answer]);
    expect((await view.pages[0].send("12 TB", { tb: 12 }))()).toBe("ok");
    const { reply } = view.send.mock.calls[0][0];
    await view.show([answer, message(3, "user", [text("12 TB")], [reply])]);
    expect(view.pages[0].reply()).toMatchObject({ values: { tb: 12 } });

    expect(copied()).toBe(CHOICE_PANEL);
  });

  it("Given content still being written, When copied, Then the clipboard gets the source received so far", async () => {
    const tail = '\n\n<panel title="Unfinished">\n<stat label="Output"';
    const { pages } = await open(
      [message(2, "assistant", [text("Look:")])],
      tail,
    );
    expect(pages).toHaveLength(1);
    expect(copied()).toBe(`Look:${tail}`);
  });

  it("Given text on both sides of a tool call, When copied, Then only the source after the tool call is taken", async () => {
    await open([
      message(2, "assistant", [
        text(CHOICE_PANEL),
        { type: "tool_use", toolUseId: "t1", toolName: "Read" },
        text(TABLE_PANEL),
      ]),
    ]);
    expect(copied()).toBe(TABLE_PANEL);
  });
});
