import { describe, expect, it } from "vitest";

import {
  createTranscriptProjector,
  reduceFrames,
  type TranscriptFrame,
} from "./frames";
import { buildSourceByMessageId } from "./transcript-rows";

/**
 * AI 运行时送达的消息，从帧归约成行：图片、注记、来源都在，一轮收尾才报告的不留空回复。
 */

const SID = 7;
const PNG = "iVBORw0KGgoAAAANSUhEUg";
const JPG = "/9j/4AAQSkZJRg";

const SHOT = {
  type: "image",
  image: { dataUrl: `data:image/png;base64,${PNG}`, mediaType: "image/png" },
};
const PHOTO = {
  type: "image",
  image: { dataUrl: `data:image/jpeg;base64,${JPG}`, mediaType: "image/jpeg" },
};

let seq = 0;
function f(event: Record<string, unknown>, at = ++seq): TranscriptFrame {
  return { event, seq: at };
}

const text = (t: string) => f({ kind: "text_delta", text: t });
const user = (t: string, extra = {}) =>
  f({ kind: "user_message", text: t, ...extra });
const image = (inline: string, mediaType: string, extra = {}) =>
  f({ kind: "image", mediaType, source: { inline }, ...extra });
const steer = (...steers: Record<string, unknown>[]) =>
  f({ kind: "steer_consumed", steers });

/** 宿主把一轮的终态通知翻成 error + done 两帧，共用那条通知的号。 */
function failedTurnEnd(message: string, durationMs = 900): TranscriptFrame[] {
  const at = ++seq;
  return [
    f({ kind: "error", message }, at),
    f({ kind: "done", durationMs }, at),
  ];
}

/** 实时逐帧投影与整段重放必须给出同样的行，顺手对每组帧都核一遍。 */
function reduce(frames: TranscriptFrame[]) {
  const replayed = reduceFrames(frames, SID);
  const projector = createTranscriptProjector(SID);
  let live = projector.project([]);
  for (let n = 1; n <= frames.length; n++) {
    live = projector.project(frames.slice(0, n));
  }
  expect(live).toEqual(replayed);
  return replayed;
}

describe("送达的消息带着图片", () => {
  it.each([
    ["中继的形状", { mediaType: "image/png", source: { inline: PNG } }],
    ["Wails 的形状", { mediaType: "image/png", inline: PNG }],
  ])("Given 文字加图片（%s），When 归约，Then 图片跟在文字后面", (_n, img) => {
    const msgs = reduce([
      text("前半段"),
      steer({ text: "看这里", images: [img] }),
      text("后半段"),
    ]);

    expect(msgs.map((m) => m.role)).toEqual(["assistant", "user", "assistant"]);
    expect(msgs[1].blocks).toEqual([{ type: "text", text: "看这里" }, SHOT]);
  });

  it("Given 只有图片的消息，When 归约，Then 自成一行并带着来源", () => {
    const msgs = reduce([
      text("前半段"),
      steer(
        { text: "先看这句" },
        {
          text: "",
          sourcePeer: "fp-phone",
          sourceName: "iPhone",
          images: [
            { mediaType: "image/png", source: { inline: PNG } },
            { mediaType: "image/jpeg", source: { inline: JPG } },
          ],
        },
      ),
      text("后半段"),
    ]);

    expect(msgs.map((m) => m.role)).toEqual([
      "assistant",
      "user",
      "user",
      "assistant",
    ]);
    expect(msgs[2].blocks).toEqual([SHOT, PHOTO]);
    expect(buildSourceByMessageId(msgs, "fp-me")).toEqual(
      new Map([[msgs[2].id, "iPhone"]]),
    );
  });

  // 图太大时报告里只有占位，图随这条消息自己的持久帧到。
  it("Given 报告里的图片只有占位，When 归约，Then 不画取不到的图，也不为它起一行", () => {
    const empty = { mediaType: "image/png", source: { inline: "", url: "" } };
    const msgs = reduce([
      text("前半段"),
      steer({ text: "看这里", images: [empty] }, { text: "", images: [empty] }),
    ]);

    expect(msgs.map((m) => m.blocks)).toEqual([
      [{ type: "text", text: "前半段" }],
      [{ type: "text", text: "看这里" }],
    ]);
  });

  it("Given 持久帧里紧跟着另一条消息的图片标了消息开头，When 归约，Then 不并进上一条", () => {
    const msgs = reduce([
      user("第一条"),
      image(PNG, "image/png", {
        startsMessage: true,
        sourceDevice: "fp-phone",
        sourceDeviceName: "iPhone",
        note: "unconfirmed",
      }),
      image(JPG, "image/jpeg"),
    ]);

    expect(msgs.map((m) => m.blocks)).toEqual([
      [{ type: "text", text: "第一条" }],
      [SHOT, PHOTO],
    ]);
    expect(msgs[1]).toMatchObject({
      role: "user",
      note: "unconfirmed",
      sourceDevice: "fp-phone",
      sourceDeviceName: "iPhone",
    });
  });

  it("Given 图片在 AI 开口之后才到，When 归约，Then 补进它那条消息，回复接着写", () => {
    const msgs = reduce([
      text("前半段"),
      steer({ text: "看这里" }),
      text("后半"),
      image(PNG, "image/png"),
      text("段"),
    ]);

    expect(msgs.map((m) => m.blocks)).toEqual([
      [{ type: "text", text: "前半段" }],
      [{ type: "text", text: "看这里" }, SHOT],
      [{ type: "text", text: "后半段" }],
    ]);
  });

  it("Given 图片补进已经定格的消息，When 增量投影，Then 那条消息换新身份", () => {
    const frames = [user("看这里"), text("在看")];
    const projector = createTranscriptProjector(SID);
    const before = projector.project(frames);
    const after = projector.project([...frames, image(PNG, "image/png")]);

    expect(after[0]).not.toBe(before[0]);
    expect(after[0].blocks).toHaveLength(2);
    expect(after[1]).toBe(before[1]);
  });
});

describe("注记", () => {
  it("Given 三种情况写进对话的消息，When 归约，Then 只有引擎没确认的带注记", () => {
    const msgs = reduce([
      text("回复"),
      steer({ text: "读过了" }, { text: "没回执", note: "unconfirmed" }),
      user("撤不回", { note: "sent_before_stop" }),
    ]);

    expect(msgs.slice(1).map((m) => m.note)).toEqual([
      undefined,
      "unconfirmed",
      "sent_before_stop",
    ]);
  });
});

describe("一轮收尾才报告的消息不留空回复", () => {
  it("Given 报告之后只剩用量与终态，When 归约，Then 它们记在那条回复上", () => {
    const msgs = reduce([
      user("问"),
      text("答"),
      steer({ text: "补一句", note: "unconfirmed" }),
      f({ kind: "usage", usage: { completionTokens: 5 } }),
      f({ kind: "done", model: "m-1", durationMs: 1200 }),
    ]);

    expect(msgs.map((m) => m.role)).toEqual(["user", "assistant", "user"]);
    expect(msgs[1]).toMatchObject({
      completionTokens: 5,
      model: "m-1",
      durationMs: 1200,
    });
  });

  it("Given 出错前已送出的消息排在回复之后，When 终态通知又说一遍出错，Then 错误只在那条回复上", () => {
    const msgs = reduce([
      user("问"),
      text("答"),
      f({ kind: "error", message: "gateway: 529" }),
      f({ kind: "done", durationMs: 900 }),
      user("补一句", { note: "sent_before_stop" }),
      ...failedTurnEnd("gateway: 529"),
    ]);

    expect(msgs.map((m) => [m.role, m.errorText])).toEqual([
      ["user", ""],
      ["assistant", "gateway: 529"],
      ["user", ""],
    ]);
  });

  it("Given AI 已读到插话、随即出错，When 终态通知又说一遍出错，Then 同样不多一行", () => {
    const msgs = reduce([
      user("问"),
      text("答"),
      f({ kind: "error", message: "gateway: 529" }),
      f({ kind: "done", durationMs: 900 }),
      user("补一句"),
      ...failedTurnEnd("gateway: 529"),
      user("再问"),
      text("再答"),
    ]);

    expect(msgs.map((m) => [m.role, m.errorText])).toEqual([
      ["user", ""],
      ["assistant", "gateway: 529"],
      ["user", ""],
      ["user", ""],
      ["assistant", ""],
    ]);
  });

  it("Given 上一轮出错后重发、又以同样的原因起不来，When 归约，Then 新一轮的错误照样单独显示", () => {
    const failed = [
      f({ kind: "error", message: "gateway: 529" }),
      f({ kind: "done" }),
    ];
    const roles = ["user", "assistant", "user", "assistant"];

    // 只有终态通知（起不来的一轮没有自己的帧）。
    expect(
      reduce([
        user("问"),
        text("答"),
        ...failed,
        ...failedTurnEnd("gateway: 529"),
        user("再问"),
        ...failedTurnEnd("gateway: 529"),
      ]).map((m) => m.role),
    ).toEqual(roles);
    // 只有持久帧（桌面端看另一台电脑的会话）。
    expect(
      reduce([
        user("问"),
        text("答"),
        f({ kind: "error", message: "gateway: 529" }),
        f({ kind: "done" }),
        user("再问"),
        f({ kind: "error", message: "gateway: 529" }),
        f({ kind: "done" }),
      ]).map((m) => m.role),
    ).toEqual(roles);
  });

  it("Given 上一轮没有终态就断了，When 新一轮起不来，Then 错误落在新提问之后", () => {
    const msgs = reduce([
      text("说到一半"),
      user("再问"),
      f({ kind: "error", message: "boom" }),
    ]);

    expect(msgs.map((m) => m.errorText)).toEqual(["", "", "boom"]);
  });
});
