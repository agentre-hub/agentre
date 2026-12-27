import * as React from "react";
import type { LucideIcon } from "lucide-react";

import { cn } from "../lib/utils";
import { Spinner } from "../ui/spinner";

/** 启动、连接超过这么久才给出重试。 */
const SLOW_MS = 15_000;

/** active 持续了 SLOW_MS 就为 true；attempt 变了重新算。 */
export function useSlow(active: boolean, attempt = ""): boolean {
  const [slow, setSlow] = React.useState(false);
  React.useEffect(() => {
    if (!active) return;
    const timer = setTimeout(() => setSlow(true), SLOW_MS);
    return () => {
      clearTimeout(timer);
      setSlow(false);
    };
  }, [active, attempt]);
  return active && slow;
}

/** 面板里没有页面可看时：一句说明，和此刻能做的那一个操作。 */
export function PanelNotice({
  icon: Icon,
  message,
  alert = false,
  children,
}: {
  icon?: LucideIcon;
  message: React.ReactNode;
  /** 刚出的错要念出来。 */
  alert?: boolean;
  children?: React.ReactNode;
}) {
  return (
    <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-3 px-6 py-10 text-center text-xs">
      {Icon ? (
        <Icon className="size-6 text-muted-foreground" aria-hidden="true" />
      ) : null}
      <p
        role={alert ? "alert" : undefined}
        className={cn(
          "max-w-md leading-relaxed",
          alert ? "text-destructive-text" : "text-foreground",
        )}
      >
        {message}
      </p>
      {children ? (
        <div className="flex flex-wrap justify-center gap-2">{children}</div>
      ) : null}
    </div>
  );
}

/** 正在启动或连接。overlay = 压在已经挂上的页面上，页面照常可操作。 */
export function PanelProgress({
  message,
  overlay = false,
  children,
}: {
  message: string;
  overlay?: boolean;
  children?: React.ReactNode;
}) {
  return (
    <div
      className={
        overlay
          ? "pointer-events-none absolute inset-x-0 top-0 flex flex-col items-center gap-3 px-4 py-6 *:[button]:pointer-events-auto"
          : "flex min-h-0 flex-1 flex-col items-center justify-center gap-3 px-6 py-10"
      }
    >
      <p
        role="status"
        className={cn(
          "flex items-center gap-2 text-xs text-muted-foreground",
          overlay && "rounded-md bg-popover px-2 py-1 shadow-md",
        )}
      >
        <Spinner
          role="presentation"
          aria-label={undefined}
          aria-hidden="true"
          className="size-3"
        />
        {message}
      </p>
      {children}
    </div>
  );
}
