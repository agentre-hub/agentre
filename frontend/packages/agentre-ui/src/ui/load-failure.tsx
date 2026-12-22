import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { FailureDetail } from "../transcript/failure-detail";
import { Button } from "./button";

/**
 * 整块内容读不出来时的那一屏，各页共用：说清没读到什么、知道原因就说原因、机器原文
 * 收进详情、给重试。
 */
export function LoadFailure({
  title,
  reason,
  detail,
  onRetry,
  className,
}: {
  title: React.ReactNode;
  reason?: React.ReactNode;
  detail?: string;
  onRetry?: () => void;
  className?: string;
}) {
  const { t } = useUiTranslation();
  return (
    <div
      role="alert"
      className={cn(
        "flex flex-1 flex-col items-center justify-center gap-2 px-6 py-16 text-center text-sm text-muted-foreground",
        className,
      )}
    >
      <p>{title}</p>
      {reason ? (
        <p className="max-w-md text-xs text-destructive-text">{reason}</p>
      ) : null}
      <FailureDetail detail={detail} className="max-w-md text-left text-xs" />
      {onRetry ? (
        <Button type="button" variant="outline" size="sm" onClick={onRetry}>
          {t("common.retry")}
        </Button>
      ) : null}
    </div>
  );
}
