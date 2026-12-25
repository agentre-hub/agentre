import { type HostState, useHostState } from "../lib/host-state";
import type { BillPort, UsageBill } from "./types";
import { splitNotEnabled, useLiveQuery } from "./use-live-query";

export interface BillState {
  /** notEnabled：账号没有开启活跃统计。 */
  status: "loading" | "error" | "notEnabled" | "ready";
  /** 可能还是上一次看的那个月，见 `switching`。 */
  bill: UsageBill | null;
  /** 换了月份、新数据还没到。 */
  switching: boolean;
  /** 所选的月份，`YYYY-MM`；一次都没读出来过时为 `null`。 */
  month: string | null;
  /** 翻到上个月 / 下个月；不能翻时为 `null`。 */
  previous: (() => void) | null;
  next: (() => void) | null;
  retry: () => void;
  /** 单价改了，现在就重算。 */
  refresh: () => Promise<void>;
}

const loadBill = (port: BillPort, month: string | null) => port.loadBill(month);

/** `YYYY-MM` 前后移动几个月。 */
function shiftMonth(month: string, by: number): string {
  const [year, index] = month.split("-").map(Number);
  return new Date(Date.UTC(year, index - 1 + by, 1)).toISOString().slice(0, 7);
}

/**
 * 账单视图的状态：所选的月份，以及它的账单。`enabled` 为假时不取数。
 * `monthState`：宿主要在切页之后留住所选月份时给；null = 本月。
 */
export function useBill(
  port: BillPort,
  enabled = true,
  monthState?: HostState<string | null>,
): BillState {
  // null = 本月。不记成具体的月份：页面开着跨过月底时要跟着走。
  const [chosen, setChosen] = useHostState<string | null>(monthState, null);
  const query = useLiveQuery(port, chosen, loadBill, enabled);
  const { status, data: bill } = splitNotEnabled(query);
  const month = chosen ?? bill?.thisMonth ?? null;

  const step = (by: number) => {
    if (!bill || !month) return null;
    if (by < 0 ? month <= bill.firstMonth : month >= bill.thisMonth)
      return null;
    return () => {
      const target = shiftMonth(month, by);
      setChosen(target >= bill.thisMonth ? null : target);
    };
  };
  return {
    status,
    bill,
    switching: bill !== null && query.dataKey !== chosen,
    month,
    previous: step(-1),
    next: step(1),
    retry: query.retry,
    refresh: query.refresh,
  };
}
