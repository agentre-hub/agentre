import type * as React from "react";
import type { LucideIcon } from "lucide-react";

export interface AutomationSectionCardProps {
  icon: LucideIcon;
  title: string;
  subtitle?: string;
  action?: React.ReactNode;
  children?: React.ReactNode;
}

/** 自动化设置页的区块卡片外壳：标题行（图标 + 标题/副标题 + 右侧控件）+ 可选正文区。 */
export function AutomationSectionCard({
  icon: Icon,
  title,
  subtitle,
  action,
  children,
}: AutomationSectionCardProps) {
  return (
    <div className="overflow-hidden rounded-lg bg-field-fill">
      <div className="flex items-center gap-2.5 px-4 py-3">
        <span className="flex h-[30px] w-[30px] shrink-0 items-center justify-center rounded-md bg-secondary text-primary">
          <Icon className="h-4 w-4" aria-hidden />
        </span>
        <span className="flex min-w-0 flex-1 flex-col gap-0.5">
          <span className="text-aux font-semibold text-foreground">
            {title}
          </span>
          {subtitle ? (
            <span className="truncate font-mono text-3xs text-muted-foreground">
              {subtitle}
            </span>
          ) : null}
        </span>
        {action}
      </div>
      {children ? (
        <div className="flex flex-col gap-3 p-3.5">{children}</div>
      ) : null}
    </div>
  );
}
