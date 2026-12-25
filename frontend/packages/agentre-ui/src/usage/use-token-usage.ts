import { type HostState, useHostState } from "../lib/host-state";
import type { UsageDataPort, UsageOverview, UsageRange } from "./types";
import { splitNotEnabled, useLiveQuery } from "./use-live-query";

export type TokenUsageState = {
  range: UsageRange;
  setRange: (range: UsageRange) => void;
  /**
   * - loading：还没有任何数据；
   * - error：所选范围没读出来；
   * - notEnabled：账号没有开启活跃统计；
   * - ready：`overview` 可用。
   */
  status: "loading" | "error" | "notEnabled" | "ready";
  overview: UsageOverview | null;
  /** `overview` 是哪个范围的；刚切换范围、新数据还没到时与 `range` 不同。 */
  overviewRange: UsageRange;
  retry: () => void;
};

const loadOverview = (port: UsageDataPort, range: UsageRange) =>
  port.loadOverview(range);

/**
 * Token 视图的状态：所选范围，以及它的用量。取数与自动更新的规则见 `useLiveQuery`。
 * `rangeState`：宿主要在切页之后留住所选范围时给。
 */
export function useTokenUsage(
  port: UsageDataPort,
  rangeState?: HostState<UsageRange>,
): TokenUsageState {
  const [range, setRange] = useHostState<UsageRange>(rangeState, "30d");
  const query = useLiveQuery(port, range, loadOverview);
  const answer = splitNotEnabled(query);
  return {
    range,
    setRange,
    status: answer.status,
    overview: answer.data,
    overviewRange: query.dataKey,
    retry: query.retry,
  };
}
