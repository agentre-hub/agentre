import { describe, expect, it } from "vitest";

import * as pkg from "../index";

describe("cards 对外契约", () => {
  it("从 barrel 导出卡片适配层公共 API", () => {
    const missing = [
      "CardMessage",
      "OpenLinkConfirmDialog",
      "buildCardAnswerIndex",
      "buildCardDraftKey",
      "cardAnswerKey",
      "cardStateFromAnswer",
      "formatCardAnswerText",
      "parseCardAnswerValues",
      "renderCardIcon",
      "useCardMessages",
    ].filter((name) => !(name in pkg));

    expect(missing).toEqual([]);
  });
});
