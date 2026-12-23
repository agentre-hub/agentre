import * as React from "react";

import { useUiTranslation } from "../i18n";
import { Button } from "../ui/button";
import { Skeleton } from "../ui/skeleton";
import { useTouch } from "../ui/touch";
import { cn } from "../lib/utils";

/** 用量页的几个视图共用的卡片与状态。 */

export function UsageCard({
  title,
  extra,
  children,
}: {
  title: string;
  extra?: React.ReactNode;
  children: React.ReactNode;
}) {
  const titleId = React.useId();
  return (
    <section
      aria-labelledby={titleId}
      className="min-w-0 rounded-lg bg-field-fill p-4"
    >
      <div className="mb-3 flex items-baseline justify-between gap-3">
        <h2 id={titleId} className="text-sm font-semibold">
          {title}
        </h2>
        {extra}
      </div>
      {children}
    </section>
  );
}

/** 卡片里没有东西可画时的一句话。 */
export function NothingToShow({
  height = 96,
  children,
}: {
  height?: number;
  children: React.ReactNode;
}) {
  return (
    <p
      className="flex items-center justify-center text-xs text-muted-foreground"
      style={{ minHeight: height }}
    >
      {children}
    </p>
  );
}

/** 加载时的几行占位条。 */
export function LoadingRows({ count }: { count: number }) {
  return (
    <div className="flex flex-col gap-3">
      {Array.from({ length: count }, (_, i) => (
        <Skeleton key={i} className="h-6 bg-button-fill" />
      ))}
    </div>
  );
}

/** 账号没有开启活跃统计：一句话，和去开启的按钮。文案由放置它的页面给。 */
export function UsageNotEnabledNotice({
  message,
  action,
  onAction,
}: {
  message: string;
  action: string;
  onAction: () => void;
}) {
  const touch = useTouch();
  return (
    <div className="flex min-h-[420px] flex-col items-center justify-center gap-3 text-center">
      <p className="text-sm">{message}</p>
      <Button
        type="button"
        variant="outline"
        size="sm"
        className={cn(touch && "h-11")}
        onClick={onAction}
      >
        {action}
      </Button>
    </div>
  );
}

/** 整个视图没读出来。 */
export function LoadFailed({ onRetry }: { onRetry: () => void }) {
  const { t } = useUiTranslation();
  const touch = useTouch();
  return (
    <div
      role="alert"
      className="flex min-h-[420px] flex-col items-center justify-center gap-3"
    >
      <span className="text-sm text-destructive-text">
        {t("usage.error.title")}
      </span>
      <Button
        type="button"
        variant="outline"
        size="sm"
        className={cn(touch && "h-11")}
        onClick={onRetry}
      >
        {t("usage.error.retry")}
      </Button>
    </div>
  );
}
