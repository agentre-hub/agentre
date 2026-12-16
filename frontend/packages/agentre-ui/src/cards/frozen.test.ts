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
  it("formats card title, slider label+unit, and button text into a single readable line without static content or stats", () => {
    const parsed = parseReply(STORAGE_CARD);
    const cardSeg = parsed.segments.find((s) => s.type === "card");
    expect(cardSeg?.type).toBe("card");
    if (cardSeg?.type !== "card") return;

    const text = formatCardAnswerText(cardSeg.card, {
      action: { name: "apply" },
      form_value: { tb: 8 },
      button_text: "确认",
    });

    expect(text).toBe("存储换算：每月读取 8 TB · 确认");
    expect(text).not.toContain("预估月费");
    expect(text).not.toContain("160");
    expect(text).not.toContain("[已提交]");
    expect(text).not.toContain("{");
    expect(text).not.toContain('"tb"');
  });

  it("formats quick-choice selection cleanly without repeating the button text", () => {
    const quick = `<card title="选择导出格式"><choice name="fmt" label="格式" options="摘要|CSV" /></card>`;
    const cardSeg = parseReply(quick).segments.find((s) => s.type === "card");
    expect(cardSeg?.type).toBe("card");
    if (cardSeg?.type !== "card") return;

    const text = formatCardAnswerText(cardSeg.card, {
      action: { name: "fmt" },
      form_value: { fmt: "CSV" },
      button_text: "CSV",
    });

    expect(text).toBe("选择导出格式：CSV");
  });

  it("formats complex cards with tabs, stats, subtitle, and badge as a concise single line (skill example 2)", () => {
    const cacheCard = `<card title="缓存评估" subtitle="示例" badge="待选" tone="info">
<tabs label="视角">
<tab label="指标"><stats layout="grid"><stat label="延迟" value="1.2" unit="ms" icon="clock" badge="低" badge-tone="success" /><stat label="月费" value="320" unit="元" /></stats><bars mode="range" unit="ms"><part label="进程内" min="0.1" max="0.5" /><part label="Redis" min="0.8" max="2.4" /></bars></tab>
<tab label="明细"><item title="运维" value="中" value-sub="需监控" value-tone="neutral" /></tab>
</tabs>
<choice name="plan" label="方案" options="进程内|Redis" default="Redis" required />
<rating name="prio" label="优先级" default="4" required />
<button primary submit action="pick">继续</button>
</card>`;
    const cardSeg = parseReply(cacheCard).segments.find(
      (s) => s.type === "card",
    );
    expect(cardSeg?.type).toBe("card");
    if (cardSeg?.type !== "card") return;

    const text = formatCardAnswerText(cardSeg.card, {
      action: { name: "pick" },
      form_value: { plan: "进程内", prio: 4 },
      button_text: "继续",
    });

    expect(text).toBe("缓存评估：方案 进程内 · 优先级 4/5 · 继续");
  });

  it("formats rating, checklist, multi-select, multiline, custom option, date/time, nested containers, paged cards, password, formula labels, and empty fallback", () => {
    const richCard = `<card title="发布评审">
<rating name="score" label="评分" />
<columns>
  <col><choice name="envs" label="环境" options="灰度|生产|演练" multiple /></col>
  <col><date name="day" label="日期" /></col>
</columns>
<details title="更多选项">
  <choice name="reason" label="原因" options="常规|紧急" allow-custom />
  <time name="at" label="时间" />
</details>
<checklist title="核对清单">
  <toggle name="c1" label="已完成回归" checked />
  <toggle name="c2" label="已通知值班" />
</checklist>
<form name="review">
  <input name="note" label="备注" type="multiline" />
  <button primary submit action="ship">确认发布</button>
</form>
</card>`;
    const parsedRich = parseReply(richCard);
    expect(parsedRich.issues).toEqual([]);
    const cardSeg = parsedRich.segments.find((s) => s.type === "card");
    expect(cardSeg?.type).toBe("card");
    if (cardSeg?.type !== "card") return;

    const text = formatCardAnswerText(cardSeg.card, {
      action: { name: "ship" },
      form_value: {
        score: 4,
        envs: ["灰度", "生产"],
        reason: "__custom__",
        reason__custom: "临时热修",
        day: "2026-12-14",
        at: "20:30",
        c1: true,
        c2: false,
        note: "第一行说明\n第二行补充\r\n第三行",
      },
      button_text: "确认发布",
    });

    expect(text).toBe(
      "发布评审：评分 4/5 · 环境 灰度、生产 · 日期 2026-12-14 · 原因 临时热修 · 时间 20:30 · 已完成回归 · 备注 第一行说明 第二行补充 第三行 · 确认发布",
    );
    expect(text).not.toContain("已通知值班");

    // 标签含 {formula} 时求值展开，不把原始花括号漏进回话气泡。
    const formulaLabelCard = {
      schema: "2.0" as const,
      header: { title: "额度确认" },
      body: {
        elements: [
          { tag: "calc" as const, name: "double", value: "n * 2" },
          {
            tag: "slider" as const,
            name: "n",
            label: "份数（折合 {double} 份）",
            min: 1,
            max: 10,
            step: 1,
            unit: "份",
          },
        ],
      },
    };
    const formulaText = formatCardAnswerText(formulaLabelCard, {
      action: { name: "ok" },
      form_value: { n: 4 },
      button_text: "确认",
    });
    expect(formulaText).toBe("额度确认：份数（折合 8 份） 4 份 · 确认");
    expect(formulaText).not.toContain("{");

    // 分页卡片同样按字段顺序输出单行摘要。
    const pagedCard = `<card title="问卷" paged>
<choice name="q1" label="阶段" options="试用|正式" />
<rating name="q2" label="满意度" />
<button primary submit action="done">提交</button>
</card>`;
    const pagedSeg = parseReply(pagedCard).segments.find(
      (s) => s.type === "card",
    );
    expect(pagedSeg?.type).toBe("card");
    if (pagedSeg?.type === "card") {
      expect(
        formatCardAnswerText(pagedSeg.card, {
          action: { name: "done" },
          form_value: { q1: "正式", q2: 5 },
          button_text: "提交",
        }),
      ).toBe("问卷：阶段 正式 · 满意度 5/5 · 提交");
    }

    // 密码字段值绝不外露。
    const pwdCard = `<card title="登录"><input name="pwd" label="口令" type="password" /><button primary submit action="go">提交</button></card>`;
    const pwdSeg = parseReply(pwdCard).segments.find((s) => s.type === "card");
    expect(pwdSeg?.type).toBe("card");
    if (pwdSeg?.type === "card") {
      const pwdText = formatCardAnswerText(pwdSeg.card, {
        action: { name: "go" },
        form_value: { pwd: "super-secret-value" },
        button_text: "提交",
      });
      expect(pwdText).not.toContain("super-secret-value");
      expect(pwdText).toContain("登录");
      expect(pwdText).toContain("提交");
    }

    // 无标题、无字段时回退到按钮文字。
    const bareCard = `<card><button primary action="ok">我知道了</button></card>`;
    const bareSeg = parseReply(bareCard).segments.find(
      (s) => s.type === "card",
    );
    expect(bareSeg?.type).toBe("card");
    if (bareSeg?.type === "card") {
      expect(
        formatCardAnswerText(bareSeg.card, {
          action: { name: "ok" },
          button_text: "我知道了",
        }),
      ).toBe("我知道了");
    }
  });

  it("never emits any newline characters even when multiline inputs or titles contain line breaks", () => {
    const multilineCard = `<card title="多行输入">
说明段落一

说明段落二
<input name="body" label="内容" type="multiline" />
<button primary submit action="send">发送</button>
</card>`;
    const cardSeg = parseReply(multilineCard).segments.find(
      (s) => s.type === "card",
    );
    expect(cardSeg?.type).toBe("card");
    if (cardSeg?.type !== "card") return;

    const text = formatCardAnswerText(cardSeg.card, {
      action: { name: "send" },
      form_value: { body: "行一\n\n行二\r\n行三" },
      button_text: "发送",
    });

    expect(text).not.toMatch(/[\r\n]/);
    expect(text).toBe("多行输入：内容 行一 行二 行三 · 发送");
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
