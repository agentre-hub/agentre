import { inlineCardDigest, parseReply } from "simple-intelligent-ui";
import { describe, expect, it } from "vitest";

import type { TranscriptMessage } from "../transcript/dto";
import { reduceFrames } from "../transcript/frames";
import {
  buildCardAnswerIndex,
  buildCardDraftKey,
  cardAnswerKey,
  formatCardAnswerText,
  parseCardAnswerValues,
} from "./frozen";

const STORAGE_CARD = `<card title="存储换算">
<calc name="cost" value="{tb * 20}" />
<slider name="tb" label="每月读取" min="1" max="20" step="1" default="4" unit="TB" />
<stat label="预估月费" value="{cost}" unit="元" />
<button primary submit action="apply">确认</button>
</card>`;

const STORAGE_DIGEST = inlineCardDigest(STORAGE_CARD);

function makeMessage(
  partial: Partial<TranscriptMessage> & {
    id: number;
    role: "user" | "assistant";
    cardAnswer?: unknown;
  },
): TranscriptMessage {
  return {
    sessionId: 42,
    blocks: [],
    model: "",
    promptTokens: 0,
    completionTokens: 0,
    cachedTokens: 0,
    cacheCreationTokens: 0,
    reasoningTokens: 0,
    totalInputTokens: 0,
    durationMs: 0,
    errorText: "",
    seq: partial.id,
    createtime: partial.id * 1000,
    ...partial,
  };
}

describe("buildCardAnswerIndex", () => {
  it("Given a user message block carrying cardAnswer, When indexed, Then the preceding assistant card is frozen with parsed values", () => {
    const messages: TranscriptMessage[] = [
      makeMessage({
        id: 10,
        role: "assistant",
        blocks: [{ type: "text", text: `请调整参数：\n\n${STORAGE_CARD}` }],
      }),
      makeMessage({
        id: 11,
        role: "user",
        blocks: [
          {
            type: "text",
            text: "存储换算：每月读取 8 TB · 确认",
            cardAnswer: {
              digest: STORAGE_DIGEST,
              index: 0,
              action: "apply",
              buttonText: "确认",
              valuesJson: '{"tb":8}',
            },
          },
        ],
      }),
    ];

    const index = buildCardAnswerIndex(messages);
    const frozen = index.get(10)?.get(cardAnswerKey(STORAGE_DIGEST, 0));

    expect(frozen).toEqual({
      digest: STORAGE_DIGEST,
      index: 0,
      action: "apply",
      buttonText: "确认",
      values: { tb: 8 },
    });
  });

  it("Given two identical cards in different assistant messages, When one later user answer arrives, Then only the nearest preceding message is frozen", () => {
    const messages: TranscriptMessage[] = [
      makeMessage({
        id: 10,
        role: "assistant",
        blocks: [{ type: "text", text: STORAGE_CARD }],
      }),
      makeMessage({
        id: 20,
        role: "assistant",
        blocks: [{ type: "text", text: STORAGE_CARD }],
      }),
      makeMessage({
        id: 21,
        role: "user",
        blocks: [
          {
            type: "text",
            text: "存储换算：每月读取 12 TB",
            cardAnswer: {
              digest: STORAGE_DIGEST,
              index: 0,
              action: "apply",
              buttonText: "确认",
              valuesJson: { tb: 12 },
            },
          },
        ],
      }),
    ];

    const index = buildCardAnswerIndex(messages);
    expect(index.get(10)).toBeUndefined();
    expect(
      index.get(20)?.get(cardAnswerKey(STORAGE_DIGEST, 0))?.values,
    ).toEqual({
      tb: 12,
    });
  });

  it("Given an answered card followed by a later identical card, When indexed, Then only the earlier card is frozen", () => {
    const messages: TranscriptMessage[] = [
      makeMessage({
        id: 10,
        role: "assistant",
        blocks: [{ type: "text", text: STORAGE_CARD }],
      }),
      makeMessage({
        id: 11,
        role: "user",
        blocks: [{ type: "text", text: "存储换算：每月读取 6 TB" }],
        cardAnswer: {
          digest: STORAGE_DIGEST,
          index: 0,
          action: "apply",
          buttonText: "确认",
          valuesJson: new TextEncoder().encode('{"tb":6}'),
        },
      }),
      makeMessage({
        id: 20,
        role: "assistant",
        blocks: [{ type: "text", text: STORAGE_CARD }],
      }),
    ];

    const index = buildCardAnswerIndex(messages);
    expect(
      index.get(10)?.get(cardAnswerKey(STORAGE_DIGEST, 0))?.values,
    ).toEqual({
      tb: 6,
    });
    expect(index.get(20)).toBeUndefined();
  });

  it("Given a card inside a fenced code block, When indexed, Then it does not match a card answer", () => {
    const messages: TranscriptMessage[] = [
      makeMessage({
        id: 10,
        role: "assistant",
        blocks: [{ type: "text", text: "```xml\n" + STORAGE_CARD + "\n```" }],
      }),
      makeMessage({
        id: 11,
        role: "user",
        blocks: [
          {
            type: "text",
            text: "reply",
            cardAnswer: {
              digest: STORAGE_DIGEST,
              index: 0,
              action: "apply",
              valuesJson: { tb: 8 },
            },
          },
        ],
      }),
    ];

    const index = buildCardAnswerIndex(messages);
    expect(index.size).toBe(0);
  });

  it("Given two cards across text blocks separated by a tool_use, When the second card is answered, Then index 1 is matched", () => {
    const secondCard = `<card title="第二张"><choice name="pick" options="A|B" /></card>`;
    const secondDigest = inlineCardDigest(secondCard);
    const messages: TranscriptMessage[] = [
      makeMessage({
        id: 10,
        role: "assistant",
        blocks: [
          { type: "text", text: STORAGE_CARD },
          { type: "tool_use", toolUseId: "t1", toolName: "Read" },
          { type: "text", text: secondCard },
        ],
      }),
      makeMessage({
        id: 11,
        role: "user",
        blocks: [
          {
            type: "text",
            text: "第二张：B",
            cardAnswer: {
              digest: secondDigest,
              index: 1,
              action: "pick",
              valuesJson: { pick: "B" },
            },
          },
        ],
      }),
    ];

    const index = buildCardAnswerIndex(messages);
    expect(
      index.get(10)?.get(cardAnswerKey(STORAGE_DIGEST, 0)),
    ).toBeUndefined();
    expect(index.get(10)?.get(cardAnswerKey(secondDigest, 1))?.values).toEqual({
      pick: "B",
    });
  });
});

describe("buildCardDraftKey and parseCardAnswerValues", () => {
  it("builds a stable draft key incorporating conversationId, messageId, digest, and index", () => {
    const key = buildCardDraftKey({
      conversationId: 7,
      messageId: 10,
      digest: "abc123",
      index: 1,
    });
    expect(key).toBe("card-draft:7:10:abc123:1");
  });

  it("parses JSON strings, objects, and Uint8Array payloads safely", () => {
    expect(parseCardAnswerValues('{"tb":8}')).toEqual({ tb: 8 });
    expect(parseCardAnswerValues({ tb: 9 })).toEqual({ tb: 9 });
    expect(
      parseCardAnswerValues(new TextEncoder().encode('{"tb":10}')),
    ).toEqual({ tb: 10 });
    expect(parseCardAnswerValues("not-json")).toEqual({});
    expect(parseCardAnswerValues(undefined)).toEqual({});
  });
});

describe("formatCardAnswerText", () => {
  it("formats card title, slider label+unit, and button text into readable prose without JSON", () => {
    const parsed = parseReply(STORAGE_CARD);
    const cardSeg = parsed.segments.find((s) => s.type === "card");
    expect(cardSeg?.type).toBe("card");
    if (cardSeg?.type !== "card") return;

    const text = formatCardAnswerText(cardSeg.card, {
      action: { name: "apply" },
      form_value: { tb: 8 },
      button_text: "确认",
    });

    expect(text).toContain("存储换算");
    expect(text).toContain("每月读取");
    expect(text).toContain("8 TB");
    expect(text).not.toContain("{");
    expect(text).not.toContain('"tb"');
  });

  it("formats quick-choice selection cleanly", () => {
    const quick = `<card title="选择导出格式"><choice name="fmt" options="摘要|CSV" /></card>`;
    const cardSeg = parseReply(quick).segments.find((s) => s.type === "card");
    expect(cardSeg?.type).toBe("card");
    if (cardSeg?.type !== "card") return;

    const text = formatCardAnswerText(cardSeg.card, {
      action: { name: "fmt" },
      form_value: { fmt: "CSV" },
    });

    expect(text).toBe("选择导出格式：CSV");
  });
});

describe("reduceFrames card_answer propagation", () => {
  it("preserves cardAnswer on user_message and steer_consumed frames", () => {
    const messages = reduceFrames(
      [
        {
          seq: 1,
          event: {
            kind: "user_message",
            text: "存储换算：每月读取 8 TB",
            cardAnswer: {
              digest: STORAGE_DIGEST,
              index: 0,
              action: "apply",
              buttonText: "确认",
              valuesJson: '{"tb":8}',
            },
          },
        },
        {
          seq: 2,
          event: {
            kind: "steer_consumed",
            steers: [
              {
                text: "选择导出格式：CSV",
                cardAnswer: {
                  digest: "d2",
                  index: 1,
                  action: "fmt",
                  valuesJson: { fmt: "CSV" },
                },
              },
            ],
          },
        },
      ],
      1,
    );

    expect(messages[0]?.blocks[0]?.cardAnswer).toEqual({
      digest: STORAGE_DIGEST,
      index: 0,
      action: "apply",
      buttonText: "确认",
      valuesJson: '{"tb":8}',
    });
    expect(messages[1]?.blocks[0]?.cardAnswer).toEqual({
      digest: "d2",
      index: 1,
      action: "fmt",
      valuesJson: { fmt: "CSV" },
    });
  });
});
