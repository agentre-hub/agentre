import * as React from "react";

import {
  collectWorkConversations,
  deriveWork,
  needsMe,
  type LiveSessionsMap,
  type ReviewSummary,
} from "@agentre-hub/agentre-ui";

import { getDesktopReviewPorts } from "./review-ports-desktop";

const EMPTY_LIVE: LiveSessionsMap = {};

/**
 * 订阅桌面端待我处理的审阅，供空白页的待处理卡片与左侧导航栏的数量使用。
 *
 * 与列表页「等你处理 · N」采用完全相同的口径：`needsMe(review, deriveWork(review, live))`，
 * 同时响应审阅数据变更（ports.subscribe）与关联会话实时状态变更（ports.subscribeLive）。
 */
export function useReviewsNeedingMe(): ReviewSummary[] {
  const ports = React.useMemo(() => getDesktopReviewPorts(), []);
  const [rows, setRows] = React.useState<ReviewSummary[]>([]);
  const [live, setLive] = React.useState<LiveSessionsMap>(EMPTY_LIVE);

  React.useEffect(() => {
    let disposed = false;

    const refreshList = () => {
      void ports
        .list()
        .then((next) => {
          if (!disposed) setRows(next);
        })
        .catch(() => undefined);
    };

    refreshList();
    const unsub = ports.subscribe(refreshList);
    return () => {
      disposed = true;
      unsub();
    };
  }, [ports]);

  const conversations = React.useMemo(() => {
    const seen = new Set<string>();
    for (const r of rows) {
      for (const c of collectWorkConversations(r)) seen.add(c);
    }
    return [...seen];
  }, [rows]);
  const convKey = conversations.join("\0");

  React.useEffect(() => {
    if (!ports.liveSessions || conversations.length === 0) {
      setLive(EMPTY_LIVE);
      return;
    }
    let disposed = false;
    const convs = [...conversations];

    const refreshLive = () => {
      void Promise.resolve(ports.liveSessions!(convs))
        .then((next) => {
          if (!disposed) setLive(next);
        })
        .catch(() => undefined);
    };

    refreshLive();
    const unsub = ports.subscribeLive?.(convs, refreshLive);
    return () => {
      disposed = true;
      unsub?.();
    };
    // convKey 是 conversations 的值等价签名。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ports, convKey]);

  return React.useMemo(
    () => rows.filter((r) => needsMe(r, deriveWork(r, live))),
    [rows, live],
  );
}

/** 待我处理的审阅数量，供左侧导航栏圆点与提示文案使用。 */
export function useReviewNeedsMe(): number {
  return useReviewsNeedingMe().length;
}
