import {
  type ModelPrice,
  PRICE_CELLS,
  type PriceCell,
  type PriceReason,
} from "./types";

/**
 * 输入框里的文字 → 单价。只做用户边填边需要知道的检查；能不能保存由数据来源那一侧的规则最后
 * 说了算。
 */

export type PriceTexts = Record<PriceCell, string>;

const REQUIRED: PriceCell[] = ["input", "output"];
const HIGHEST = 10_000;
const DECIMALS = 6;
/** 十进制小数，不收 1e3、千分位这类写法。 */
const PLAIN_NUMBER = /^[+-]?(\d+\.?\d*|\.\d+)$/;

export function priceTexts(price: ModelPrice | null): PriceTexts {
  const text = (cell: PriceCell) => String(price?.[cell] ?? "");
  return {
    input: text("input"),
    output: text("output"),
    cacheRead: text("cacheRead"),
    cacheWrite5m: text("cacheWrite5m"),
    cacheWrite1h: text("cacheWrite1h"),
  };
}

export interface CheckedPrice {
  values: Record<PriceCell, number | null>;
  problems: Partial<Record<PriceCell, PriceReason>>;
}

function checkCell(cell: PriceCell, raw: string) {
  const text = raw.trim();
  if (text === "") {
    return {
      value: null,
      problem: REQUIRED.includes(cell) ? ("required" as const) : undefined,
    };
  }
  const value = Number(text);
  let problem: PriceReason | undefined;
  if (!PLAIN_NUMBER.test(text)) problem = "not_finite";
  else if (value < 0 || value > HIGHEST) problem = "out_of_range";
  else if ((text.split(".")[1] ?? "").replace(/0+$/, "").length > DECIMALS)
    problem = "too_many_decimals";
  return { value: problem ? null : value, problem };
}

export function checkPrice(texts: PriceTexts): CheckedPrice {
  const checked: CheckedPrice = {
    values: {
      input: null,
      output: null,
      cacheRead: null,
      cacheWrite5m: null,
      cacheWrite1h: null,
    },
    problems: {},
  };
  for (const cell of PRICE_CELLS) {
    const { value, problem } = checkCell(cell, texts[cell]);
    checked.values[cell] = value;
    if (problem) checked.problems[cell] = problem;
  }
  return checked;
}

/** 选「一个系列」时先填好的写法：最后一段换成 `*`，用户多半只需要核对预览。 */
export function suggestSeries(model: string): string {
  const cut = model.lastIndexOf("-");
  return cut > 0 ? `${model.slice(0, cut)}-*` : `${model}*`;
}
