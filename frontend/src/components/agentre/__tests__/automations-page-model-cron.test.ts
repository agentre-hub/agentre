import { describe, expect, it } from "vitest";

import { isValidCronExpression } from "../automations-page-model";

// 与执行端 robfig/cron v3 的 5 段解析一致：这里说有效的，保存时不能再被拒绝。
describe("isValidCronExpression", () => {
  it.each(["0 9 * * 0", "0 9 * * 6", "0 9 * * sun", "0 9 * * 1-5"])(
    "accepts %s",
    (expr) => {
      expect(isValidCronExpression(expr)).toBe(true);
    },
  );

  it.each(["0 9 * * 7", "0 9 * * 1-7", "0 9 * * 5-1", "0 9 30 2 *"])(
    "rejects %s",
    (expr) => {
      expect(isValidCronExpression(expr)).toBe(false);
    },
  );
});
