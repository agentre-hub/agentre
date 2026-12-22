import type { AutomationTranslate } from "./format";

/** 钟点最多逐个列这么多，再多就不如原表达式好读。 */
const MAX_LISTED = 4;

const DOW_NAMES = ["sun", "mon", "tue", "wed", "thu", "fri", "sat"] as const;

const WEEKDAY_LABEL_KEYS = [
  "automation.cron.weekdayNames.sun",
  "automation.cron.weekdayNames.mon",
  "automation.cron.weekdayNames.tue",
  "automation.cron.weekdayNames.wed",
  "automation.cron.weekdayNames.thu",
  "automation.cron.weekdayNames.fri",
  "automation.cron.weekdayNames.sat",
] as const;

export interface AutomationCronDescription {
  text: string;
  /** 换个时区读会不会变：带钟点、分钟或日子的都会，纯粹的「每 15 分钟」不会。 */
  zoned: boolean;
}

interface CronField {
  /** 升序、去重后的全部取值。 */
  values: number[];
  /** 覆盖了整个取值范围。 */
  full: boolean;
  /** 写成 `*`：日与周之间是「且」还是「或」由它决定，写全的 `0-6` 不算。 */
  star: boolean;
}

/**
 * 解析一个字段。取值范围与步进规则照执行端的调度器（robfig/cron v3）：
 * `N/step` 是「从 N 到最大值」；周只到 6，写 7 会被拒绝，所以这里也认不出。
 */
function parseField(
  field: string,
  min: number,
  max: number,
  names?: readonly string[],
): CronField | null {
  const single = (token: string): number | null => {
    const named = names?.indexOf(token.toLowerCase()) ?? -1;
    if (named >= 0) return named;
    if (!/^\d+$/.test(token)) return null;
    const value = Number(token);
    return value >= min && value <= max ? value : null;
  };

  const values = new Set<number>();
  let star = false;
  for (const part of field.split(",")) {
    const [range, stepText, ...rest] = part.split("/");
    if (rest.length > 0) return null;
    if (stepText !== undefined && !/^\d+$/.test(stepText)) return null;
    const step = stepText === undefined ? 1 : Number(stepText);
    if (step === 0) return null;

    let start: number | null;
    let end: number | null;
    if (range === "*" || range === "?") {
      start = min;
      end = max;
      if (step === 1) star = true;
    } else {
      const bounds = range.split("-");
      if (bounds.length > 2) return null;
      start = single(bounds[0]);
      if (bounds.length === 2) end = single(bounds[1]);
      else end = stepText === undefined ? start : max;
    }
    if (start === null || end === null || start > end) return null;
    for (let value = start; value <= end; value += step) values.add(value);
  }
  return {
    values: [...values].sort((a, b) => a - b),
    full: values.size === max - min + 1,
    star,
  };
}

/** 从 0 起均匀铺满整个周期时返回间隔；`*\/7` 这种跨周期后会变短的不算。 */
function evenInterval(values: number[], period: number): number | null {
  if (values[0] !== 0 || period % values.length !== 0) return null;
  const gap = period / values.length;
  return values.every((value, index) => value === index * gap) ? gap : null;
}

/** 哪些天：空串 = 每天，null = 说不清。 */
function describeDays(
  dom: CronField,
  dow: CronField,
  t: AutomationTranslate,
): string | null {
  const separator = t("automation.cron.separator");
  // 周一排在最前，周日收尾。
  const weekdays = [...dow.values]
    .sort((a, b) => ((a + 6) % 7) - ((b + 6) % 7))
    .map((day) => t(WEEKDAY_LABEL_KEYS[day]))
    .join(separator);
  const days = dom.values.join(separator);

  // 日与周都限定时，任意一个满足就触发。
  if (!dom.star && !dow.star) {
    if (dom.full || dow.full) return "";
    if (dom.values.length > MAX_LISTED) return null;
    return t("automation.cron.daysOrWeekdays", { days, weekdays });
  }
  if (!dom.full) {
    if (dom.values.length > MAX_LISTED) return null;
    return t("automation.cron.days", { days });
  }
  if (dow.full) return "";
  const picked = dow.values.join();
  if (picked === "1,2,3,4,5") return t("automation.cron.workdays");
  if (picked === "0,6") return t("automation.cron.weekend");
  return t("automation.cron.weekdays", { weekdays });
}

function clock(hour: number, minute: number): string {
  return `${hour}:${String(minute).padStart(2, "0")}`;
}

function capitalize(text: string): string {
  return text.charAt(0).toUpperCase() + text.slice(1);
}

/**
 * 把 5 段 cron 读成一句人话（「工作日 9:00」）。
 *
 * 认不出、或者短句说不准（限定月份、`*\/7` 这种不均匀的间隔、每隔一天……）时返回
 * null，由调用方照原样显示表达式：说错触发时间比不说更糟。
 */
export function describeAutomationCron(
  cron: string,
  t: AutomationTranslate,
): AutomationCronDescription | null {
  const fields = cron.trim().split(/\s+/);
  if (fields.length !== 5) return null;
  const minute = parseField(fields[0], 0, 59);
  const hour = parseField(fields[1], 0, 23);
  const dom = parseField(fields[2], 1, 31);
  const dow = parseField(fields[4], 0, 6, DOW_NAMES);
  if (!minute || !hour || !dom || !dow || fields[3] !== "*") return null;

  const days = describeDays(dom, dow, t);
  if (days === null) return null;
  const everyDay = days === "";
  const separator = t("automation.cron.separator");

  if (hour.values.length * minute.values.length <= MAX_LISTED) {
    const times = hour.values
      .flatMap((h) => minute.values.map((m) => clock(h, m)))
      .join(separator);
    return {
      text: t("automation.cron.at", {
        days: days || t("automation.cron.everyDay"),
        times,
      }),
      zoned: true,
    };
  }

  const recurring = (pattern: string, zoned: boolean) => ({
    text: everyDay
      ? capitalize(pattern)
      : t("automation.cron.recurring", { days, pattern }),
    zoned: zoned || !everyDay,
  });

  const minuteGap = evenInterval(minute.values, 60);
  let withinHour: string;
  let zoned = true;
  if (minuteGap === 1) {
    withinHour = t("automation.cron.everyMinute");
    zoned = false;
  } else if (minuteGap !== null && minuteGap < 60) {
    withinHour = t("automation.cron.everyMinutes", { step: minuteGap });
    zoned = false;
  } else if (minute.values.length <= MAX_LISTED) {
    withinHour = t("automation.cron.everyHour", {
      minutes: minute.values.join(separator),
    });
  } else {
    return null;
  }
  if (hour.full) return recurring(withinHour, zoned);

  const hours = hour.values;
  const firstHour = hours[0];
  const lastHour = hours[hours.length - 1];
  if (lastHour - firstHour === hours.length - 1) {
    const minutes = minute.values;
    return {
      text: t("automation.cron.window", {
        days: days || t("automation.cron.everyDay"),
        from: clock(firstHour, minutes[0]),
        to: clock(lastHour, minutes[minutes.length - 1]),
        pattern: withinHour,
      }),
      zoned: true,
    };
  }

  const hourGap = evenInterval(hours, 24);
  if (hourGap !== null && minute.values.length === 1) {
    return recurring(
      t("automation.cron.everyHours", {
        step: hourGap,
        minute: minute.values[0],
      }),
      true,
    );
  }
  return null;
}

// 构造 Intl.DateTimeFormat 以毫秒计，而列表每一行每次渲染都要比一次时区，所以缓存。
const canonicalTimezones = new Map<string, string>();
let viewerZone: { offset: number; name: string } | null = null;

/** 看的人所在的时区；系统时区变了（偏移不同）就重取。 */
function currentTimezone(): string {
  const offset = new Date().getTimezoneOffset();
  if (viewerZone?.offset !== offset) {
    viewerZone = {
      offset,
      name: Intl.DateTimeFormat().resolvedOptions().timeZone,
    };
  }
  return viewerZone.name;
}

/** 归一时区别名（Etc/UTC → UTC）；认不出的名字原样返回。 */
function canonicalTimezone(timezone: string): string {
  let canonical = canonicalTimezones.get(timezone);
  if (canonical === undefined) {
    try {
      canonical = new Intl.DateTimeFormat("en", {
        timeZone: timezone,
      }).resolvedOptions().timeZone;
    } catch {
      canonical = timezone;
    }
    canonicalTimezones.set(timezone, canonical);
  }
  return canonical;
}

/**
 * 列表与头部用的定时说明；认不出时返回原表达式。
 *
 * 表达式按它自己的时区触发，而旁边的「下次」按看的人的时区写：两者不同时补上时区名，
 * 否则「工作日 9:00 · 下次 22:00」看起来自相矛盾。
 */
export function formatAutomationSchedule(
  cron: string,
  timezone: string,
  t: AutomationTranslate,
  viewerTimezone: string = currentTimezone(),
): string {
  const description = describeAutomationCron(cron, t);
  if (!description) return cron.trim();
  const zone = timezone.trim();
  if (
    !description.zoned ||
    !zone ||
    canonicalTimezone(zone) === canonicalTimezone(viewerTimezone)
  ) {
    return description.text;
  }
  return t("automation.cron.inTimezone", {
    text: description.text,
    timezone: zone,
  });
}
