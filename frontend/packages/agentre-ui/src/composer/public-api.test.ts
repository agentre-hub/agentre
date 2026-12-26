import { describe, expect, it } from "vitest";

import * as pkg from "../index";

/**
 * `src/index.ts` 是这个包唯一的门：没从 barrel 放出去的东西，消费方
 * （agentre-server 经 git 依赖、桌面端经 workspace）根本看不见。
 */
describe("输入框的对外契约", () => {
  it("排队条的状态迁移从 barrel 出得去", () => {
    const missing = ["QueuedMessagesBar", "expectedSteerMode"].filter(
      (name) => !(name in pkg),
    );

    expect(missing).toEqual([]);
  });

  it("以执行端为准的排队状态与动作从 barrel 出得去", () => {
    const missing = [
      "addSending",
      "applyQueueSnapshot",
      "createMessageQueue",
      "messageQueueActions",
      "noteDelivered",
      "noteInterrupted",
      "ownMessageIds",
      "queueView",
      "queuedReplies",
      "settleMissing",
      "settleSending",
      "useUnansweredClaims",
    ].filter((name) => !(name in pkg));

    expect(missing).toEqual([]);
  });

  it("从 barrel 出得去", () => {
    const missing = [
      "ChatComposer",
      "NewSessionDeviceLine",
      "newSessionDeviceFix",
      "resolveTextOnlyModelName",
    ].filter((name) => !(name in pkg));

    expect(missing).toEqual([]);
  });
});
