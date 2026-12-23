/**
 * 「用量」页的数据契约。数据从哪来由宿主接：桌面端是本机账本（Wails 绑定），控制台是账号汇总
 * （HTTP）。日子一律是数据来源按它自己的时区切好的 `YYYY-MM-DD`，这一层不换算时区。
 */

export type UsageRange = "7d" | "30d" | "all";

export const USAGE_RANGES: UsageRange[] = ["7d", "30d", "all"];

/** 界面上的四格；总量是四格之和，由这一层算。 */
export interface UsageTokens {
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite: number;
}

/** 看哪个口径：总量或其中一格。 */
export type UsageMetric = "total" | keyof UsageTokens;

export const USAGE_METRICS: UsageMetric[] = [
  "total",
  "input",
  "output",
  "cacheRead",
  "cacheWrite",
];

export interface UsageDay {
  day: string;
  main: UsageTokens;
  subagent: UsageTokens;
}

/** 排行里一行的身份。 */
export interface UsageRankIdentity {
  /** 在同一个排行里与 `kind` 一起唯一。 */
  key: string;
  /** 空 = 具名对象；none = 没有项目 / 没有模型名；deleted = 已删除的，合为一行。 */
  kind: "" | "none" | "deleted";
  name: string;
  /** 头像三项只有 Agent 排行用。 */
  avatarColor?: string;
  avatarIcon?: string;
  avatarDataUrl?: string;
  /** 只有设备排行用。 */
  device?: UsageDevice;
}

/** 一台设备向账号上报的进度。 */
export interface UsageDevice {
  /** 桌面端还是 agentred；只在同名时用来区分。 */
  kind?: string;
  online: boolean;
  /** 上报到哪一天。 */
  reportedThrough: string;
}

/** token 排行里的一行。 */
export interface UsageRankRow extends UsageRankIdentity {
  tokens: UsageTokens;
}

/** 一个范围的 token 用量。各个排行各自的合计，以及 `days` 的合计，都等于同一个数。 */
export interface UsageOverview {
  /** 从来没有记过用量。 */
  empty: boolean;
  today: string;
  /** 所选范围的第一天；全部 = 最早有用量的那天。 */
  from: string;
  /** 固定最近一年，不随范围变。没有用量的日子可以不列，下同。 */
  heatmap: UsageDay[];
  days: UsageDay[];
  agents: UsageRankRow[];
  projects: UsageRankRow[];
  models: UsageRankRow[];
  /** 只有整个账号的才有。 */
  devices?: UsageRankRow[] | null;
}

/** 账号没有开启活跃统计：没有数字可看，与「用量是零」不同。 */
export interface UsageNotEnabled {
  notEnabled: true;
}

/** 会变的数据来源。引用要稳定：换了一个就当作换了来源，重新加载。 */
export interface UsageLiveSource {
  /** 数据可能变了时调用 `onChange`，交回取消订阅。可以很频繁，合并由这一层做。 */
  subscribe?(onChange: () => void): () => void;
}

export interface UsageDataPort extends UsageLiveSource {
  loadOverview(range: UsageRange): Promise<UsageOverview | UsageNotEnabled>;
}

/**
 * 一个金额，由数据来源按计价规则算好。界面只显示 `cents` 与 `underOneCent`，`usd` 用来画图和
 * 比大小 —— 不在界面里乘单价，也不自己舍入。
 */
export interface UsageMoney {
  /** 不丢精度的美元小数。 */
  usd: string;
  /** 四舍五入到分。 */
  cents: number;
  /** 大于 0 但不足 1 分。 */
  underOneCent: boolean;
}

/** 账单与单价里的一组。none = 没绑定供应商的，自成一组，`key` 为空；deleted = 已删除的供应商。 */
export interface UsageProvider {
  key: string;
  kind: "" | "none" | "deleted";
  name: string;
}

/** 单价来自哪里。 */
export type PriceSource = "custom" | "official" | "unpriced";

/** 一个自然月的账单。 */
export interface UsageBill {
  /** `YYYY-MM`，下同。 */
  month: string;
  thisMonth: string;
  /** 最早有用量的那个月；还没有用量时就是本月。 */
  firstMonth: string;
  /** 图上的第一天与最后一天。 */
  from: string;
  to: string;
  total: UsageMoney;
  providers: UsageMoney;
  unbound: UsageMoney;
  /** 没有用量的日子可以不列。 */
  days: BillDay[];
  /** 空 = 这个月没有用量。 */
  groups: BillGroup[];
  agents: CostRankRow[];
  projects: CostRankRow[];
  /** 同 `UsageOverview.devices`。 */
  devices?: CostRankRow[] | null;
}

export interface BillDay {
  day: string;
  providers: UsageMoney;
  unbound: UsageMoney;
}

export interface BillGroup {
  provider: UsageProvider;
  cost: UsageMoney;
  rows: BillRow[];
}

export interface BillRow {
  /** 空 = 没有模型名。 */
  model: string;
  tokens: UsageTokens;
  cost: UsageMoney;
  source: PriceSource;
  /** 按系列计价时那条系列的写法。 */
  series: string;
}

/** 费用排行里的一行，从高到低排好。 */
export interface CostRankRow extends UsageRankIdentity {
  cost: UsageMoney;
}

export interface BillPort extends UsageLiveSource {
  /** `null` = 本月，由数据来源按它自己的时区定。 */
  loadBill(month: string | null): Promise<UsageBill | UsageNotEnabled>;
}

/** 单价的五格。 */
export type PriceCell =
  | "input"
  | "output"
  | "cacheRead"
  | "cacheWrite5m"
  | "cacheWrite1h";

export const PRICE_CELLS: PriceCell[] = [
  "input",
  "output",
  "cacheRead",
  "cacheWrite5m",
  "cacheWrite1h",
];

/** 美元 / 百万 token。缓存三格没填时按输入价计。 */
export interface ModelPrice {
  input: number;
  output: number;
  cacheRead?: number | null;
  cacheWrite5m?: number | null;
  cacheWrite1h?: number | null;
}

export interface PriceList {
  groups: PriceGroup[];
}

export interface PriceGroup {
  provider: UsageProvider;
  /** 自定义的系列在前，其后是模型。 */
  rows: PriceRow[];
}

/** 一个模型，或一条自定义的系列价。 */
export interface PriceRow {
  name: string;
  series: boolean;
  /** 系列行：本组按它计价的模型数。 */
  covers: number;
  source: PriceSource;
  /** 模型按系列计价时那条系列的写法。 */
  pricedBy: string;
  price: ModelPrice | null;
  /** 这一行自己就是一条自定义单价，可以清除。 */
  clearable: boolean;
  /** 清除之后落到哪种来源；只有可清除的模型行填。 */
  afterClear: PriceSource | "";
}

/** 单价里的某一行。 */
export interface PriceTarget {
  providerKey: string;
  name: string;
}

/** 打开单价时要展开的那一行。 */
export interface PriceFocus extends PriceTarget {
  /** 它的供应商。看整个账号时，那家供应商可能不在这里的单价列表里。 */
  provider?: UsageProvider;
}

/** 不合法的原因，取值与 `usagekit` 的原因码相同；认不出的按「不能用」说。 */
export type PriceReason =
  | "required"
  | "not_finite"
  | "out_of_range"
  | "too_many_decimals"
  | "no_wildcard"
  | "too_broad"
  | "never_matches"
  | "duplicate";

export interface PriceProblem {
  /** `name` 是模型名或系列写法。 */
  field: PriceCell | "name";
  reason: string;
}

export interface PriceSaveRequest extends PriceTarget {
  price: Record<PriceCell, number | null>;
  /** 新写的系列：已有相同的一条时要拒绝，而不是改掉它。 */
  add: boolean;
}

/** 写入没成功时，`problem` 指出是哪个字段；`message` 是能直接给用户看的原因，说不出就不给。 */
export type PriceSaveResult =
  | { ok: true }
  | { ok: false; problem?: PriceProblem; message?: string };

/** 一个系列写法会管到谁。三个名单都只含这家供应商的模型。 */
export interface SeriesPreview {
  /** 不能保存的原因，空 = 可以。 */
  problem: string;
  applies: string[];
  /** 符合写法，但单独定过价。 */
  ownPriced: string[];
  /** 符合写法，但按更具体的系列计价。 */
  otherSeries: string[];
}

export interface PricePort extends UsageLiveSource {
  loadPrices(): Promise<PriceList>;
  /** `model` 是正在编辑的那个模型，列表里没有它也要算进这家供应商。 */
  previewSeries(
    providerKey: string,
    pattern: string,
    model: string,
  ): Promise<SeriesPreview>;
  savePrice(request: PriceSaveRequest): Promise<PriceSaveResult>;
  clearPrice(providerKey: string, name: string): Promise<PriceSaveResult>;
}
