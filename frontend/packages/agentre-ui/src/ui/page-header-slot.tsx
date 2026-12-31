import * as React from "react";

import { cn } from "../lib/utils";
import { Button } from "./button";

/**
 * 页头由谁画。
 *
 * 共享页面（应用、市场、插件、审阅……）只声明页头里有什么；桌面与宽屏网页不提供插槽，
 * 页面照旧在正文里自己画标题与返回。手机宿主提供插槽，用自己的页头画，正文里的标题、
 * 返回就不再出现——每个手机页各写一条开关的话，漏一页就是标题重复或两个返回。
 */
export interface PageHeaderSlotProps {
  title: React.ReactNode;
  /** 给了就是下一级页面（返回键）；不给是顶层页（菜单键）。 */
  onBack?: () => void;
  /** 页头右侧的操作。 */
  actions?: React.ReactNode;
}

export type PageHeaderSlotRender = (
  props: PageHeaderSlotProps,
) => React.ReactNode;

const PageHeaderSlotContext = React.createContext<PageHeaderSlotRender | null>(
  null,
);

export function PageHeaderSlotProvider({
  render,
  children,
}: {
  render: PageHeaderSlotRender | null;
  children?: React.ReactNode;
}) {
  return (
    <PageHeaderSlotContext value={render}>{children}</PageHeaderSlotContext>
  );
}

/** 宿主提供的页头画法；`null` = 页面自己在正文里画。结果要放在滚动区外面。 */
export function usePageHeaderSlot(): PageHeaderSlotRender | null {
  return React.useContext(PageHeaderSlotContext);
}

/** 整页是一块滚动区的页面用它：有插槽时把页头钉在滚动区上面，没有就原样返回。 */
export function PageHeaderFrame({
  children,
  ...header
}: PageHeaderSlotProps & { children: React.ReactNode }) {
  const slot = usePageHeaderSlot();
  if (!slot) return children;
  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col">
      {slot(header)}
      {children}
    </div>
  );
}

/**
 * 手机页头右侧的一颗图标操作：44px 命中区、20px 图标。最右一颗贴到页头边，图标的笔画
 * 就落在正文 16px 的右沿上；各页自己写尺寸，＋ 和 ⋯ 就会一大一小、与内容对不齐。
 */
export function PageHeaderAction({
  className,
  ...props
}: React.ComponentProps<typeof Button>) {
  return (
    <Button
      type="button"
      variant="ghost"
      size="icon"
      className={cn(
        "size-11 shrink-0 text-foreground last:-mr-4 [&_svg:not([class*='size-'])]:size-5",
        className,
      )}
      {...props}
    />
  );
}
