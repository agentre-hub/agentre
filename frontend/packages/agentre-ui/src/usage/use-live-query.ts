import * as React from "react";

import type { UsageLiveSource, UsageNotEnabled } from "./types";

/** 收到变化通知之后等多久再取数。一轮对话里每次模型调用都会通知一次，期间的合并成一次。 */
export const USAGE_REFRESH_DELAY_MS = 1000;

export interface LiveQuery<K, T> {
  /**
   * - loading：还没有任何数据；
   * - error：`key` 对应的数据没读出来；
   * - ready：`data` 可用。
   */
  status: "loading" | "error" | "ready";
  data: T | null;
  /** `data` 是哪个 key 的；刚换 key、新数据还没到时与传入的不同。 */
  dataKey: K;
  retry: () => void;
  /**
   * 现在就重新取，落地之后兑现。用在自己刚改了数据的时候：这时已有的数据肯定是旧的，取不到就
   * 算失败，不拿旧的充数。
   */
  refresh: () => Promise<void>;
}

/**
 * 取数与自动更新。换 key 时先留着原来的画面，新数据到了再换；后台更新失败也留着已有的数据，
 * 下一次有变化时再试 —— 只有当前 key 一次都没读出来过才算失败。
 *
 * `load` 要是稳定的引用。`enabled` 为假时不取数也不订阅。
 */
export function useLiveQuery<S extends UsageLiveSource, K, T>(
  source: S,
  key: K,
  load: (source: S, key: K) => Promise<T>,
  enabled = true,
): LiveQuery<K, T> {
  const [attempt, setAttempt] = React.useState(0);
  const [seen, setSeen] = React.useState({ source, key });
  const [loaded, setLoaded] = React.useState<{
    source: S;
    key: K;
    data: T;
  } | null>(null);
  const [failed, setFailed] = React.useState<{
    source: S;
    key: K;
    attempt: number;
  } | null>(null);
  const refreshRef = React.useRef<() => Promise<void>>(async () => {});

  // 每次换来源或换 key 都算一次新的尝试：换回曾经失败过的那个时，不先闪一下上次的失败。
  if (seen.source !== source || seen.key !== key) {
    setSeen({ source, key });
    setAttempt((n) => n + 1);
  }

  React.useEffect(() => {
    if (!enabled) return;
    let current = true;
    let loading = false;
    let changedWhileLoading = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let waiting: (() => void)[] = [];

    const run = async () => {
      clearTimeout(timer);
      timer = undefined;
      loading = true;
      const serving = waiting;
      waiting = [];
      try {
        const data = await load(source, key);
        if (current) setLoaded({ source, key, data });
      } catch {
        // 原因由数据来源那一侧记日志；界面只说没加载出来。
        if (current) {
          setFailed({ source, key, attempt });
          if (serving.length > 0) setLoaded(null);
        }
      }
      loading = false;
      serving.forEach((done) => done());
      if (!current) return;
      if (waiting.length > 0) {
        void run();
      } else if (changedWhileLoading) {
        changedWhileLoading = false;
        schedule();
      }
    };
    const schedule = () => {
      if (loading) {
        changedWhileLoading = true;
        return;
      }
      timer ??= setTimeout(() => void run(), USAGE_REFRESH_DELAY_MS);
    };
    refreshRef.current = () =>
      new Promise((done) => {
        waiting.push(done);
        // 正在路上的那次取的是改动之前的数据，等它落地后再取一次。
        if (!loading) void run();
      });

    void run();
    const unsubscribe = source.subscribe?.(schedule);
    return () => {
      current = false;
      clearTimeout(timer);
      unsubscribe?.();
      refreshRef.current = async () => {};
      waiting.forEach((done) => done());
    };
  }, [source, key, load, enabled, attempt]);

  const retry = React.useCallback(() => setAttempt((n) => n + 1), []);
  const refresh = React.useCallback(() => refreshRef.current(), []);

  const current = loaded?.source === source ? loaded : null;
  const failedNow =
    failed?.source === source &&
    failed.key === key &&
    failed.attempt === attempt;
  let status: LiveQuery<K, T>["status"] = "loading";
  if (current && current.key === key) status = "ready";
  else if (failedNow) status = "error";
  else if (current) status = "ready";

  return {
    status,
    data: current ? current.data : null,
    dataKey: current ? current.key : key,
    retry,
    refresh,
  };
}

/** 把「没开启活跃统计」从数据里分出来，成为一种状态。 */
export function splitNotEnabled<K, T extends object>({
  status,
  data,
}: LiveQuery<K, T | UsageNotEnabled>): {
  status: "loading" | "error" | "notEnabled" | "ready";
  data: T | null;
} {
  if (data === null || !("notEnabled" in data)) return { status, data };
  return { status: status === "ready" ? "notEnabled" : status, data: null };
}
