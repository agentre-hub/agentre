// 审阅里一次失败怎么说：正文是「什么没成」的本地化事实，机器原文收进默认折叠的详情。
// 宿主认得出原因时（断网、登录失效、业务拒绝）经 ReviewPorts.describeFailure 换成更具体的一句。
import * as React from "react";
import { toast } from "sonner";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { FailureDetail, failureDetailText } from "../transcript/failure-detail";

import type { ReviewFailure, ReviewPorts } from "./types";

const WHAT = {
  list: "review.failure.list",
  detail: "review.failure.detail",
  files: "review.failure.files",
  file: "review.failure.file",
  projects: "review.failure.projects",
  branches: "review.failure.branches",
  create: "review.failure.create",
  comment: "review.failure.comment",
  reply: "review.failure.reply",
  submit: "review.failure.submit",
  saveComment: "review.failure.saveComment",
  deleteDraft: "review.failure.deleteDraft",
  mark: "review.failure.mark",
  resolve: "review.failure.resolve",
  unresolve: "review.failure.unresolve",
  withdraw: "review.failure.withdraw",
  stop: "review.failure.stop",
  resume: "review.failure.resume",
  addReviewer: "review.failure.addReviewer",
  removeReviewer: "review.failure.removeReviewer",
  ready: "review.failure.ready",
  merge: "review.failure.merge",
  upstream: "review.failure.upstream",
  close: "review.failure.close",
  reopen: "review.failure.reopen",
} as const;

export type ReviewFailureAction = keyof typeof WHAT;

type FailurePorts = Pick<ReviewPorts, "describeFailure">;

/** 讨论卡片、编辑框这类拿不到 ports 的组件从这里取宿主的翻译。 */
export const ReviewFailureContext = React.createContext<FailurePorts>({});

export function useDescribeFailure(
  ports?: FailurePorts,
): (err: unknown, action: ReviewFailureAction) => ReviewFailure {
  const { t } = useUiTranslation();
  const context = React.useContext(ReviewFailureContext);
  const source = ports ?? context;
  return React.useCallback(
    (err, action) => {
      const what = t(WHAT[action]);
      return (
        source.describeFailure?.(err, what) ?? {
          message: what,
          detail: failureDetailText(err) || undefined,
        }
      );
    },
    [source, t],
  );
}

/** 没有落脚处的操作（清单标记、删草稿）失败时用 toast 说，不留未处理的拒绝。 */
export function useNotifyFailure(
  ports?: FailurePorts,
): (req: Promise<unknown> | void, action: ReviewFailureAction) => void {
  const describe = useDescribeFailure(ports);
  return React.useCallback(
    (req, action) => {
      if (!req) return;
      void Promise.resolve(req).catch((err: unknown) => {
        const { message, detail } = describe(err, action);
        toast.error(
          message,
          detail
            ? { description: <FailureDetail detail={detail} /> }
            : undefined,
        );
      });
    },
    [describe],
  );
}

export function FailureText({
  failure,
  className,
}: {
  failure: ReviewFailure;
  className?: string;
}) {
  return (
    <div className={cn("min-w-0", className)}>
      <p data-selectable-text="true" className="break-words">
        {failure.message}
      </p>
      <FailureDetail
        detail={failure.detail}
        className="mt-0.5 text-2xs text-muted-foreground"
      />
    </div>
  );
}
