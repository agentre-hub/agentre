// 从 ReviewPorts 取一份数据，端口通知变化时自动重取（桌面端经 Wails 事件，网页端经 SSE / 轮询）。
import * as React from "react";

import type { ReviewPorts } from "./types";

export function usePortsData<T>(
  ports: ReviewPorts,
  load: () => Promise<T>,
  deps: React.DependencyList,
  enabled = true,
) {
  const [data, setData] = React.useState<T | null>(null);
  const [error, setError] = React.useState<string | null>(null);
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

  return { data, error, loading, reload };
}
