import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

const copyMocks = vi.hoisted(() => ({
  copyImageWithToast: vi.fn().mockResolvedValue(true),
}));
vi.mock("../lib/clipboard-image", () => copyMocks);

import { agentreUiResources } from "../i18n";
import { TooltipProvider } from "../ui/tooltip";
import { reduceFrames } from "./frames";
import {
  TranscriptRenderContext,
  TranscriptRowView,
} from "./transcript-row-view";
import { buildSourceByMessageId, buildTranscriptRows } from "./transcript-rows";

/** 帧 → 行 → 屏幕：运行中送达的消息最终画成什么样。 */
function renderSteers(...steers: Record<string, unknown>[]) {
  const displayMessages = reduceFrames(
    [{ event: { kind: "steer_consumed", steers } }],
    3,
  );
  const { rows } = buildTranscriptRows({
    displayMessages,
    autonomousIds: new Set(),
    sourceByMessageId: buildSourceByMessageId(displayMessages, "fp-me"),
  });
  render(
    <TooltipProvider>
      <TranscriptRenderContext.Provider
        value={{ agentName: "A", agentAvatar: <span />, sessionId: 3 }}
      >
        {rows.map((row) => (
          <div key={row.key} data-testid="row">
            <TranscriptRowView
              row={row}
              liveTail=""
              liveBlocks={undefined}
              liveRetry={null}
              showIndicator={false}
              compacting={false}
              reconnecting={false}
            />
          </div>
        ))}
      </TranscriptRenderContext.Provider>
    </TooltipProvider>,
  );
  return screen.getAllByTestId("row");
}

const png = (inline: string) => ({
  mediaType: "image/png",
  source: { inline },
});

describe("运行中送达的消息", () => {
  it("Given 两张图，When 点开第二张，Then 查看器认得这条消息的整组图，复制也照旧", () => {
    renderSteers({ text: "看这里", images: [png("AAAA"), png("BBBB")] });

    fireEvent.click(screen.getAllByRole("button", { name: "Copy image" })[1]);
    expect(copyMocks.copyImageWithToast).toHaveBeenCalledWith(
      expect.objectContaining({ dataUrl: "data:image/png;base64,BBBB" }),
    );

    fireEvent.click(screen.getAllByRole("button", { name: "View image" })[1]);
    expect(screen.getByText("2 / 2")).toBeInTheDocument();
  });

  it("Given 另一台设备发来只有图片的消息，When 渲染，Then 来源标在图片那一行", () => {
    const rows = renderSteers({
      text: "",
      sourcePeer: "fp-phone",
      sourceName: "iPhone",
      images: [png("AAAA")],
    });

    expect(rows).toHaveLength(1);
    expect(rows[0]).toHaveTextContent("From iPhone");
    expect(rows[0].querySelector("img")).not.toBeNull();
  });

  it.each([
    [
      "unconfirmed",
      "No read confirmation received",
      "没有收到读取确认",
      "unconfirmed",
    ],
    [
      "sent_before_stop",
      "Sent before the stop; the AI may see it later",
      "停止前已送出，AI 之后可能会看到",
      "sentBeforeStop",
    ],
  ] as const)(
    "Given 注记 %s，When 渲染，Then 只在消息末尾写一次",
    (note, en, zh, key) => {
      const rows = renderSteers({
        text: "看这里",
        note,
        images: [png("AAAA")],
      });

      expect(rows).toHaveLength(2);
      expect(rows[0]).not.toHaveTextContent(en);
      expect(rows[1]).toHaveTextContent(en);
      expect(agentreUiResources["zh-CN"].chat.message.note[key]).toBe(zh);
    },
  );

  it.each([undefined, "future_note"])(
    "Given 注记是 %s，When 渲染，Then 消息下面什么都不多",
    (note) => {
      const [row] = renderSteers({ text: "看这里", note });

      expect(row.textContent).toBe("Me看这里");
    },
  );
});
