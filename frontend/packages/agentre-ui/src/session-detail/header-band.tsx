import * as React from "react";

import { cn } from "../lib/utils";

/**
 * 一条对话的顶带 —— **四态同一副外壳**。
 *
 * 「已经开着的会话 / 还没发第一句 / 正在加载 / 加载失败」在两端都是同一条 56px 的
 * 带：一行标题、一行 mono meta，右端一组控件。高度写死、内容整块垂直居中，所以标题
 * 长短、第一句发没发出去，都不再顶动它下面的转录（桌面端规格 2026-08-23 决策 2/3）。
 *
 * 顶带自己一层底色（`bg-sheet-header`），并且**没有** 32px 的身份方块：此前它和转录里
 * 每条消息是同一副骨架（彩色方块 + 粗体一行 + 灰字一行），又和转录同一个底色，读起来
 * 就是「第一条消息」（2026-10-20）。身份由宿主缩成 meta 行里的一枚小头像。
 *
 * 抽进包里是因为两端各写了一份而**只有一端**做到了这条：控制台把「还没发第一句」
 * 做成了另一副头（`py-3` + 24px 头像），发出第一句那一瞬整条带换成详情那副 68px
 * 的，头像 24→32、转录整体上跳。
 *
 * 只承载**形状**：meta 各段说什么、右端摆什么，由宿主自己算好递进来 —— 状态点、
 * 停止、更多操作、连接指示各自的来路都在宿主那边，包里不认得它们。
 */

/** 各段之间的分隔符。是排版符号不是文案，因此不进 i18n。 */
const META_SEPARATOR = "·";

export type SessionHeaderMetaPart = {
  /** 这一段是哪一维。也是推 `data-testid` 用的后缀。 */
  key: string;
  node: React.ReactNode;
  /**
   * 窄档先收哪一段：一个容器查询类名（如 `@max-[560px]/header:hidden`）。
   * 收起的那一段必须在别处还说得出 —— 这一行不是它唯一的出处。
   */
  hideAt?: string;
  /**
   * 空间不够时允许这一段自己变窄 —— 只有内容里真有一处 `truncate`（省略号）、
   * 能交代被截掉什么的那一段才声明。
   *
   * 不声明就 `shrink-0`：flex 子项默认会被压到内容宽以下，盒变窄了，里面不跟着
   * 缩的东西（图标、名字、时间）照旧按原样画出去，于是压在相邻段上 —— 实机上
   * 「分叉自」的分叉图标压在会话编号尾巴上、相对时间压在 Agent 名上，就是各段
   * 都被压低、只有这一段的标题真的想缩。盒宽不被压低，才轮得到 hideAt 按宽度
   * 逐段收起。
   */
  shrink?: boolean;
  /**
   * 允许变窄的那一段最窄到哪里（宽度类名，如 `min-w-6`）：里面有一格怎么都不能截的
   * （图标）就给出它的宽度，否则盒子缩没了、图标照旧画出去压在邻居上。
   */
  minWidth?: string;
  /** 显式的 testId。不给就按 `${metaTestId}-${key}` 推。 */
  testId?: string;
};

export type SessionHeaderBandProps = {
  /** 标题之前的那一格（窄屏的返回）。不给就不占位。 */
  leading?: React.ReactNode;
  /**
   * 标题。宿主自己把「未命名 / 还没发第一句 / 加载中 / 打不开」折成一句话。
   * 不给就整行不画：控制台的路由页形态里，标题由壳的顶栏呈现。
   */
  title?: string;
  /** 双击标题的快捷动作（如打开重命名）。不传则标题不可双击交互。 */
  onTitleDoubleClick?: () => void;
  /** 紧贴标题右侧的轻指示器（如重新生成标题时的旋转图标），不改变行高。 */
  titleTrailing?: React.ReactNode;
  /** mono meta 行的各段。一段都没有时这一行不画。 */
  meta?: SessionHeaderMetaPart[];
  /** 右端那一组控件（宿主自带语义，例如桌面端的 `role="toolbar"`）。 */
  actions?: React.ReactNode;
  className?: string;
  testId?: string;
  metaTestId?: string;
};

export function SessionHeaderBand({
  leading,
  title,
  onTitleDoubleClick,
  titleTrailing,
  meta,
  actions,
  className,
  testId,
  metaTestId,
}: SessionHeaderBandProps) {
  const parts = meta ?? [];

  return (
    <div
      data-testid={testId}
      // @container/header：窄档按**这一带的实际宽度**逐段收起，而不是靠
      // flex-wrap 折行把头部撑高。
      className={cn(
        "@container/header flex h-14 shrink-0 items-center gap-3 bg-sheet-header",
        className,
      )}
    >
      {leading}
      <div className="min-w-0 flex-1">
        {title ? (
          <div className="flex min-w-0 items-center gap-1.5">
            <h2
              className={cn(
                "line-clamp-1 min-w-0 break-all text-sm font-semibold leading-snug",
                onTitleDoubleClick && "cursor-text",
              )}
              title={title}
              onDoubleClick={onTitleDoubleClick}
            >
              {title}
            </h2>
            {titleTrailing ? (
              <span className="inline-flex shrink-0 items-center">
                {titleTrailing}
              </span>
            ) : null}
          </div>
        ) : null}
        {parts.length > 0 ? (
          <div
            data-testid={metaTestId}
            className="mt-0.5 flex min-w-0 items-center gap-x-1.5 overflow-hidden font-mono text-2xs whitespace-nowrap text-muted-foreground"
          >
            {/* 分隔符夹在**真的存在的**相邻两段之间：还没跑过第一轮的会话没有状态、
                也没有活动时间，逐段各自带一个前置「·」会在行首留下一个孤零零的
                分隔符。 */}
            {parts.map((part, index) => (
              <span
                key={part.key}
                data-part={part.key}
                data-testid={
                  part.testId ??
                  (metaTestId ? `${metaTestId}-${part.key}` : undefined)
                }
                className={cn(
                  "inline-flex items-center gap-1.5",
                  // 能缩的那一段自己带着可截断的内容；其余各段盒宽即内容宽，
                  // 不被压低就不会盖住邻居（见 `shrink` 的注释）。
                  part.shrink ? (part.minWidth ?? "min-w-0") : "shrink-0",
                  part.hideAt,
                )}
              >
                {index > 0 ? (
                  <span aria-hidden="true" className="text-border-strong">
                    {META_SEPARATOR}
                  </span>
                ) : null}
                {part.node}
              </span>
            ))}
          </div>
        ) : null}
      </div>
      {actions}
    </div>
  );
}
