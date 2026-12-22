// 从 ReviewPorts 取一份数据，端口通知变化时自动重取（桌面端经 Wails 事件，网页端经 SSE / 轮询）。
import * as React from "react";

import type { LiveSessionsMap, ReviewPorts } from "./types";

const EMPTY_LIVE: LiveSessionsMap = {};

export function usePortsData<T>(
  ports: ReviewPorts,
  load: () => Promise<T>,
  deps: React.DependencyList,
  enabled = true,
) {
  const [data, setData] = React.useState<T | null>(null);
  const [error, setError] = React.useState<string | null>(null);
  /** 拒绝时的原始值：给界面翻译成事实句用。 */
  const [cause, setCause] = React.useState<unknown>(undefined);
  const [loading, setLoading] = React.useState<boolean>(enabled);
  const loadRef = React.useRef(load);
  const enabledRef = React.useRef(enabled);
  const gen = React.useRef(0);

  React.useEffect(() => {
    loadRef.current = load;
    enabledRef.current = enabled;
  });

  const reload = React.useCallback(() => {
    if (!enabledRef.current) return;
    const g = ++gen.current;
    setLoading(true);
    loadRef.current().then(
      (v) => {
        if (g === gen.current) {
          setData(v);
          setError(null);
          setLoading(false);
        }
      },
      (e: unknown) => {
        if (g === gen.current) {
          setError(e instanceof Error ? e.message : String(e));
          setCause(e);
          setLoading(false);
        }
      },
    );
  }, []);

  React.useEffect(() => {
    if (!enabled) return;
    loadRef.current = load;
    enabledRef.current = enabled;
    setData(null);
    setError(null);
    reload();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [enabled, ...deps]);

  React.useEffect(() => ports.subscribe(reload), [ports, reload]);

  return { data, error, cause, loading, reload };
}

/**
 * 订阅并加载一组会话的实时状态：既响应审阅数据变化（ports.subscribe），
 * 也在宿主提供 ports.subscribeLive 时仅刷新实时会话状态而不触发列表 / 详情 / diff 重拉。
 */
export function useLiveSessions(
  ports: ReviewPorts,
  conversations: readonly string[],
): LiveSessionsMap {
  const conversationsKey = conversations.join("\0");
  const stableConvs = React.useMemo(
    () => (conversationsKey ? conversationsKey.split("\0") : []),
    [conversationsKey],
  );

  const liveRes = usePortsData<LiveSessionsMap>(
    ports,
    () =>
      ports.liveSessions && stableConvs.length > 0
        ? Promise.resolve(ports.liveSessions(stableConvs))
        : Promise.resolve(EMPTY_LIVE),
    [conversationsKey],
  );

  React.useEffect(() => {
    if (!ports.subscribeLive || stableConvs.length === 0) return;
    return ports.subscribeLive(stableConvs, liveRes.reload);
  }, [ports, stableConvs, liveRes.reload]);

  return liveRes.data ?? EMPTY_LIVE;
}
