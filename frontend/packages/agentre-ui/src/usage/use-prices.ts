import type { PriceList, PricePort } from "./types";
import { useLiveQuery } from "./use-live-query";

export interface PricesState {
  port: PricePort;
  status: "loading" | "error" | "ready";
  prices: PriceList | null;
  retry: () => void;
  /** 刚改了单价，现在就重新读。 */
  refresh: () => Promise<void>;
}

const loadPrices = (port: PricePort) => port.loadPrices();

/** 单价视图的状态。`enabled` 为假时不取数。 */
export function usePrices(port: PricePort, enabled = true): PricesState {
  const query = useLiveQuery(port, "", loadPrices, enabled);
  return {
    port,
    status: query.status,
    prices: query.data,
    retry: query.retry,
    refresh: query.refresh,
  };
}
