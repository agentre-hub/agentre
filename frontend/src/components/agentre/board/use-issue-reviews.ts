import * as React from "react";

import type { ReviewSummary } from "@agentre-hub/agentre-ui";

import { ReviewsOfIssues } from "../../../../wailsjs/go/app/App";
import { EventsOn } from "../../../../wailsjs/runtime/runtime";

import {
  isReviewEventRelevant,
  mapIssueChipsToReviewSummaries,
} from "../reviews/review-ports-desktop";

/**
 * 一次性批量拉取看板上可见任务的审阅胶囊数据，并订阅审阅/任务同步事件刷新。
 */
export function useIssueReviews(
  issueIds: readonly number[],
): Map<number, ReviewSummary[]> {
  const [byIssue, setByIssue] = React.useState<Map<number, ReviewSummary[]>>(
    () => new Map(),
  );
  const key = issueIds.join(",");

  React.useEffect(() => {
    if (issueIds.length === 0) {
      setByIssue(new Map());
      return;
    }
    let disposed = false;
    const ids = [...issueIds];

    const load = () => {
      void ReviewsOfIssues(ids)
        .then((groups) => {
          if (disposed) return;
          const next = new Map<number, ReviewSummary[]>();
          for (const g of groups ?? []) {
            if (
              !g ||
              !g.issueId ||
              !Array.isArray(g.reviews) ||
              g.reviews.length === 0
            ) {
              continue;
            }
            next.set(g.issueId, mapIssueChipsToReviewSummaries(g.reviews));
          }
          setByIssue(next);
        })
        .catch(() => undefined);
    };

    load();

    const onEvent = (payload: unknown) => {
      if (isReviewEventRelevant(payload)) {
        load();
      }
    };
    const offConfig = EventsOn("config:changed", onEvent);
    const offSync = EventsOn("sync:applied", onEvent);
    return () => {
      disposed = true;
      offConfig();
      offSync();
    };
    // key 是 issueIds 的值等价签名。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key]);

  return byIssue;
}
