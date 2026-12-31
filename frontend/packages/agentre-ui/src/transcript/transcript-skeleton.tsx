import * as React from "react";

import { cn } from "../lib/utils";
import { Skeleton } from "../ui/skeleton";

/**
 * 等转录时的骨架。
 *
 * 它既是「在动」的记号，又把行的位置先占住 —— 一行灰字不占位置，内容落地时
 * 整块版面会往下一跳。
 *
 * 对读屏隐藏：连接状态由头部芯片播报（role=status），「下面还会变」由滚动带上的
 * `aria-busy` 说，这里再念一遍几条灰条只是噪音。
 *
 * 必须带 `animate-pulse` 与 `motion-reduce`：静止的灰块浅色下压在 `--background` 上
 * 几乎不显影，读起来像渲染坏了。
 */
const ROWS = [
  { self: false, w: "w-[66%]", h: "h-11" },
  { self: true, w: "w-[44%]", h: "h-8" },
  { self: false, w: "w-[78%]", h: "h-14" },
  { self: true, w: "w-[38%]", h: "h-8" },
];

export type TranscriptSkeletonProps = React.ComponentProps<"div">;

export function TranscriptSkeleton({
  className,
  ...props
}: TranscriptSkeletonProps) {
  return (
    <div
      data-testid="transcript-skeleton"
      aria-hidden="true"
      className={cn("flex flex-col gap-3", className)}
      {...props}
    >
      {ROWS.map((row, i) => (
        <Skeleton
          key={i}
          // 逐条淡下去：最下面那条最浅，读起来是「还在往下长」而不是「就这些」。
          style={{ opacity: 1 - i * 0.22 }}
          className={cn(
            "rounded-lg",
            row.w,
            row.h,
            row.self ? "self-end" : "self-start",
          )}
        />
      ))}
    </div>
  );
}
