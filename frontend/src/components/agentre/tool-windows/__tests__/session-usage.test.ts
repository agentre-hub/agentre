import { describe, expect, it } from "vitest";

import type { chat_svc } from "../../../../../wailsjs/go/models";
import { sessionUsage } from "../session-usage";

const detail = (
  over: Partial<chat_svc.ChatSessionDetail>,
): chat_svc.ChatSessionDetail =>
  ({
    id: 1,
    usageInput: 0,
    usageOutput: 0,
    usageCacheRead: 0,
    ...over,
  }) as unknown as chat_svc.ChatSessionDetail;

describe("sessionUsage", () => {
  // Given 会话详情带着账本合计, Then 原样给出三个数。
  it("reads the ledger totals from the session detail", () => {
    expect(
      sessionUsage(
        detail({ usageInput: 400, usageOutput: 60, usageCacheRead: 20 }),
      ),
    ).toEqual({ input: 400, output: 60, cacheHits: 20 });
  });

  // Given 只有其中一格有数(整轮都命中缓存), Then 仍算有记录。
  it("counts a session whose only usage is cache hits", () => {
    expect(sessionUsage(detail({ usageCacheRead: 5 }))).toEqual({
      input: 0,
      output: 0,
      cacheHits: 5,
    });
  });

  // Given 没有任何记录、或还没有会话详情, Then 返回 null(该行不显示,不编 0)。
  it("returns null when nothing was recorded", () => {
    expect(sessionUsage(detail({}))).toBeNull();
    expect(sessionUsage(null)).toBeNull();
    expect(sessionUsage(undefined)).toBeNull();
  });
});
