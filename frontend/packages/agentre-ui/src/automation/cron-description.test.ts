import { createInstance } from "i18next";
import { describe, expect, it } from "vitest";

import { AGENTRE_UI_NAMESPACE, agentreUiResources } from "../i18n";
import {
  describeAutomationCron,
  formatAutomationSchedule,
} from "./cron-description";

function translator(lng: "zh-CN" | "en") {
  const i18n = createInstance();
  void i18n.init({
    lng,
    fallbackLng: "en",
    initAsync: false,
    defaultNS: AGENTRE_UI_NAMESPACE,
    resources: {
      en: { [AGENTRE_UI_NAMESPACE]: agentreUiResources.en },
      "zh-CN": { [AGENTRE_UI_NAMESPACE]: agentreUiResources["zh-CN"] },
    },
    interpolation: { escapeValue: false },
  });
  return (key: string, options?: Record<string, unknown>) =>
    i18n.t(key, options ?? {});
}

const zh = translator("zh-CN");
const en = translator("en");

describe("describeAutomationCron", () => {
  it.each([
    // 固定钟点
    ["0 9 * * *", "每天 9:00", "Daily at 9:00"],
    ["5 0 * * *", "每天 0:05", "Daily at 0:05"],
    ["0 9 * * 1-5", "工作日 9:00", "Weekdays at 9:00"],
    ["0 10 * * 0,6", "周末 10:00", "Weekends at 10:00"],
    ["0 16 * * 5", "每周五 16:00", "Every Fri at 16:00"],
    ["0 9 * * 5,1,3", "每周一、三、五 9:00", "Every Mon, Wed, Fri at 9:00"],
    ["0 9 1 * *", "每月 1 日 9:00", "On day 1 of each month at 9:00"],
    [
      "0 9 15,1 * *",
      "每月 1、15 日 9:00",
      "On day 1, 15 of each month at 9:00",
    ],
    ["0 9,18 * * *", "每天 9:00、18:00", "Daily at 9:00, 18:00"],
    ["0,30 9 * * *", "每天 9:00、9:30", "Daily at 9:00, 9:30"],
    [
      "0 */6 * * *",
      "每天 0:00、6:00、12:00、18:00",
      "Daily at 0:00, 6:00, 12:00, 18:00",
    ],
    // 按小时 / 分钟重复
    ["* * * * *", "每分钟", "Every minute"],
    ["*/1 * * * *", "每分钟", "Every minute"],
    ["*/15 * * * *", "每 15 分钟", "Every 15 minutes"],
    ["0,30 * * * *", "每 30 分钟", "Every 30 minutes"],
    ["0 * * * *", "每小时第 0 分", "At minute 0 of every hour"],
    ["*/60 * * * *", "每小时第 0 分", "At minute 0 of every hour"],
    ["10,40 * * * *", "每小时第 10、40 分", "At minute 10, 40 of every hour"],
    ["10/30 * * * *", "每小时第 10、40 分", "At minute 10, 40 of every hour"],
    ["15 */2 * * *", "每 2 小时一次，第 15 分", "Every 2 hours, at minute 15"],
    ["*/10 * * * 1-5", "工作日 每 10 分钟", "Weekdays, every 10 minutes"],
    // 一段连续的钟点：起止取真实的首次与末次触发
    [
      "0 9-18 * * 1-5",
      "工作日 9:00–18:00 每小时第 0 分",
      "Weekdays, 9:00–18:00, at minute 0 of every hour",
    ],
    [
      "*/10 9-18 * * *",
      "每天 9:00–18:50 每 10 分钟",
      "Daily, 9:00–18:50, every 10 minutes",
    ],
  ])(
    "Given %s, Then it reads as plain words in both languages",
    (cron, z, e) => {
      expect(describeAutomationCron(cron, zh)?.text).toBe(z);
      expect(describeAutomationCron(cron, en)?.text).toBe(e);
    },
  );

  it("Given names, ranges with steps, ? and extra spaces, Then they read the same as their numeric form", () => {
    expect(describeAutomationCron("0 9 * * MON-FRI", zh)?.text).toBe(
      "工作日 9:00",
    );
    expect(describeAutomationCron("0 9 * * 1-5/2", zh)?.text).toBe(
      "每周一、三、五 9:00",
    );
    expect(describeAutomationCron("  00  09 ? * sun ", zh)?.text).toBe(
      "每周日 9:00",
    );
    expect(describeAutomationCron("0 9 * * 0-6", zh)?.text).toBe("每天 9:00");
  });

  it("Given Sunday, Then 0 is Sunday while 7 stays unrecognized because the scheduler rejects it", () => {
    expect(describeAutomationCron("0 9 * * 0", zh)?.text).toBe("每周日 9:00");
    expect(describeAutomationCron("0 9 * * 7", zh)).toBeNull();
    expect(describeAutomationCron("0 9 * * 1-7", zh)).toBeNull();
  });

  it("Given both day of month and weekday are limited, Then either one fires it", () => {
    expect(describeAutomationCron("0 9 1 * 1", zh)?.text).toBe(
      "每月 1 日或每周一 9:00",
    );
    expect(describeAutomationCron("0 9 1,15 * 1-5", en)?.text).toBe(
      "On day 1, 15 of each month or every Mon, Tue, Wed, Thu, Fri at 9:00",
    );
    // 其中一个写全了：任一满足 = 每天。
    expect(describeAutomationCron("0 9 1 * 0-6", zh)?.text).toBe("每天 9:00");
    expect(describeAutomationCron("0 9 1-31 * 1", zh)?.text).toBe("每天 9:00");
  });

  it.each([
    "",
    "not a cron",
    "@daily",
    "0 9 * *",
    "0 0 9 * * *",
    "TZ=UTC 0 9 * * *",
    "60 9 * * *",
    "0 24 * * *",
    "0 9 0 * *",
    "0 9 32 * *",
    "0 9 * 13 *",
    "0 9 * * 5-1",
    "0 9 * * 1-2-3",
    "0 9 * * mon.",
    "*/0 * * * *",
    "0//2 * * * *",
    "0 9 * * L",
    "0 9 1#2 * *",
  ])(
    "Given the malformed or unsupported expression %j, Then nothing is claimed",
    (cron) => {
      expect(describeAutomationCron(cron, zh)).toBeNull();
    },
  );

  it.each([
    // 跨小时后间隔不均匀：「每 7 分钟」是错的。
    "*/7 * * * *",
    "0 */5 * * *",
    // 逢 31 日后连着两天：「每隔一天」是错的。
    "0 9 */2 * *",
    // 限定月份
    "0 9 1 1 *",
    "0 9 1 */3 *",
    // 说不短的钟点组合
    "0 9,10,12,15,19 * * *",
    "*/10 9,14 * * *",
  ])(
    "Given %s cannot be said briefly without being wrong, Then nothing is claimed",
    (cron) => {
      expect(describeAutomationCron(cron, zh)).toBeNull();
    },
  );
});

describe("formatAutomationSchedule", () => {
  it("Given the schedule runs in the viewer's timezone or has none, Then the timezone is left out", () => {
    const viewer = "Asia/Shanghai";
    expect(
      formatAutomationSchedule("0 9 * * *", "Asia/Shanghai", zh, viewer),
    ).toBe("每天 9:00");
    expect(formatAutomationSchedule("0 9 * * *", "", zh, viewer)).toBe(
      "每天 9:00",
    );
    // 同一时区的别名不算另一个时区。
    expect(formatAutomationSchedule("0 9 * * *", "Etc/UTC", zh, "UTC")).toBe(
      "每天 9:00",
    );
  });

  it("Given another timezone, Then the clock time names it while a pure interval does not", () => {
    const viewer = "Asia/Shanghai";
    expect(
      formatAutomationSchedule("0 9 * * 1-5", "America/New_York", zh, viewer),
    ).toBe("工作日 9:00（America/New_York）");
    expect(
      formatAutomationSchedule("0 9 * * 1-5", "America/New_York", en, viewer),
    ).toBe("Weekdays at 9:00 (America/New_York)");
    expect(
      formatAutomationSchedule("*/15 * * * *", "America/New_York", zh, viewer),
    ).toBe("每 15 分钟");
    // 只在工作日重复：哪一天取决于时区。
    expect(formatAutomationSchedule("*/15 * * * 1-5", "UTC", zh, viewer)).toBe(
      "工作日 每 15 分钟（UTC）",
    );
    expect(formatAutomationSchedule("0 9 * * *", "Mars/Base", zh, viewer)).toBe(
      "每天 9:00（Mars/Base）",
    );
  });

  it("Given an expression that cannot be described, Then the original is shown as is", () => {
    expect(formatAutomationSchedule(" 0 9 1 1 * ", "UTC", zh, "UTC")).toBe(
      "0 9 1 1 *",
    );
  });
});
