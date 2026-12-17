import * as React from "react";

import { cn } from "../lib/utils";

/**
 * 项目设置弹窗的「一节」 = 一道分隔线 + 一行细标题，**不是一个描边方块**。
 *
 * 合之前「基本」没标题没描边、后两节是方块 —— 版面在说后两节是特殊的，其实它们同级。
 *
 * 节头 `sticky`：十台机器一路滚下去时，头上得写着自己还在哪一节。它靠负外边距把
 * 正文的左右内边距吃回来，否则钉住时底色盖不满、字会从背后透出来。
 *
 * `focused` 落在哪一节，哪一节亮起来：左侧一条 accent + 淡底。此前是换描边色 —— 在一个
 * 到处都是描边方块的版面里，那一格根本认不出来。
 *
 * 单独成文件是因为「Agentre 托管」那一节住在自己的模块里，两处必须画同一个壳；
 * 各画一份的话，两节的标题行迟早一高一矮。
 */
export function Section({
  id,
  title,
  count,
  right,
  actions,
  focused = false,
  focusRef,
  children,
}: {
  id: string;
  title: string;
  count?: number;
  right?: React.ReactNode;
  actions?: React.ReactNode;
  focused?: boolean;
  focusRef?: (node: HTMLDivElement | null) => void;
  children: React.ReactNode;
}) {
  return (
    <div
      ref={focusRef}
      data-testid={`project-section-${id}`}
      data-focused={focused ? "true" : undefined}
      className={cn(
        "mt-4 pt-1",
        focused &&
          "-ml-3 rounded-r-md border-l-2 border-l-ring bg-accent/40 on-accent pl-3",
      )}
    >
      <div className="sticky top-0 z-10 -mx-5 flex items-center gap-2 bg-card px-5 py-2">
        <p className="text-2xs font-semibold tracking-wide text-muted-foreground">
          {title}
        </p>
        {count !== undefined ? (
          <span
            // 前缀刻意不是 `project-section-` —— 那个前缀是「一节」的标记，
            // 计数挂上去会被当成第四节。
            data-testid={`project-${id}-count`}
            className="rounded-sm bg-secondary px-1.5 py-0.5 text-2xs text-muted-foreground"
          >
            {count}
          </span>
        ) : null}
        {right ? (
          <span className="text-2xs text-muted-foreground">{right}</span>
        ) : null}
        <span className="flex-1" />
        {actions}
      </div>
      {children}
    </div>
  );
}
