// frontend/src/components/agentre/chat-tabs/tab.tsx
import * as React from "react";
import { Loader2, MonitorUp, Pin, TerminalSquare, X } from "lucide-react";
import { useTranslation } from "react-i18next";

import { AgentAvatar, StatusDot } from "@agentre-hub/agentre-ui";

import { cn } from "@agentre-hub/agentre-ui";

import type { AttentionReason } from "@/stores/attention-store";

import type { SessionAvatar } from "../session-avatar";
import { attentionBadgeOf } from "./attention-badge";

export type TabStatus = "idle" | "running" | "waiting" | "error";

export type TabProps = {
  title: string;
  kind?: "session" | "new" | "terminal" | "run" | "peer";
  avatar: SessionAvatar;
  active: boolean;
  isPreview: boolean;
  isPinned: boolean;
  status: TabStatus;
  projectColor: string | null;
  pillText: string | null;
  /** 这个 tab 为什么需要你；窄到放不下 pill 时据此在身份方块角上画记号。 */
  reason?: AttentionReason | null;
  onActivate: () => void;
  onClose: () => void;
  onDoublePromote: () => void;
};

// forwardRef + 透传剩余 props,让 Radix Tooltip 的 `asChild`(及未来其它 Slot 风格
// 包装器)能把 onPointerEnter / onPointerLeave / data-state / ref 等挂到 Tab 的根
// div 上。原先 plain function component 会把这些事件吞掉,导致 hover 浮窗不出现。
export const Tab = React.forwardRef<
  HTMLDivElement,
  TabProps &
    Omit<React.HTMLAttributes<HTMLDivElement>, "onClick" | "onDoubleClick">
>(function Tab(
  {
    title,
    kind,
    avatar,
    active,
    isPreview,
    isPinned,
    status,
    projectColor,
    pillText,
    reason = null,
    onActivate,
    onClose,
    onDoublePromote,
    className,
    ...rest
  },
  ref,
) {
  const { t } = useTranslation();

  const running = status === "running";
  const badge = attentionBadgeOf(reason);
  // 需要你的 tab 标题提一档：不读胶囊、不看角标也能一眼扫出来。活动 tab 本来就是最亮的。
  const emphasize = !active && badge !== null;
  // 尾部一格：running 时静止是 spinner、悬停换成 ×；否则活动 tab 常驻 ×、非活动 tab 悬停才出。
  // 外壳窄于 88px（Tab 条的外壳是 @container）时这一格整个收起、悬停也不出 ×——
  // 太窄容易误关，关闭走 ⌘W 或右键菜单；活动 tab 例外，× 常驻。
  // group-hover 的选择器比单个容器查询类多一层伪类，悬停时一定压得过它，与类的先后无关。
  const closeVisibility = active
    ? running
      ? "hidden group-hover/tab:inline-flex @max-[88px]:inline-flex"
      : "inline-flex"
    : "hidden @min-[88px]:group-hover/tab:inline-flex";

  return (
    <div
      ref={ref}
      {...rest}
      role="tab"
      data-active={active}
      data-preview={isPreview}
      data-project-color={projectColor ?? undefined}
      className={cn(
        // 活动 tab 与下方的对话页顶带同色、上角同为 12px、底部反向圆角，连成一体；其余落在
        // 外框上，悬停出和活动 tab 同轮廓、淡一档的底。两者都见 tokens.css。Tab 之间不画
        // 线（无边框改版）。isolate：悬停底画在 z-index -1 的 ::before 上，要沉在本 tab 的
        // 内容之下、而不是掉到 Tab 条的底色后面。
        // 负 z：所有 tab 沉在 Tab 条这一层叠上下文的负层（键盘焦点环画在它们之上）；活动
        // tab 比相邻 tab 高一层，相邻 tab 铺满整格的悬停底才不会盖住它的反向圆角。
        // pointer-events-auto：外壳不接指针（见 tab-strip），指针命中落在这一层。
        // w-full：宽度只由外壳分配（tab-strip），这里再设 min-width 会撑出外壳、叠到下一格上。
        // 下面的 @max-[…] 按外壳宽度分档，像 Chrome 一样一路压缩到只剩方块。
        "group/tab pointer-events-auto relative isolate flex h-[38px] w-full items-center gap-1.5 px-2.5 text-xs",
        active
          ? "-z-[9] rounded-t-xl bg-sheet-header tab-flare @max-[96px]:justify-between"
          : "-z-10 tab-hover-sheet @max-[56px]:justify-center @max-[56px]:gap-0 @max-[56px]:px-0",
        isPreview && "italic",
        className,
      )}
      onClick={onActivate}
      onDoubleClick={onDoublePromote}
    >
      {/* 颜色与可及名都来自共享 statusConfig（规格 2026-08-23 决策 9 的同源要求）。
          闲置维持今天的「没有记号」—— tab 条上一排灰点只是噪音。
          running 只留 spinner：它本身有形状，不只靠颜色，不再叠一个点。
          窄于 140px 胶囊收起时这颗点也收起，改由方块角上的记号说（见下）。 */}
      {status === "idle" || running ? null : (
        <StatusDot
          data-testid="tab-status-dot"
          status={status}
          size="xs"
          className="@max-[140px]:hidden"
        />
      )}
      <span className="relative inline-flex shrink-0">
        {kind === "terminal" ? (
          <TerminalSquare
            className={cn(
              "size-4 text-muted-foreground",
              running && "@max-[88px]:invisible",
            )}
            aria-hidden="true"
          />
        ) : kind === "peer" ? (
          <MonitorUp
            className={cn(
              "size-4 text-muted-foreground",
              running && "@max-[88px]:invisible",
            )}
            aria-hidden="true"
          />
        ) : (
          // 身份方块是共享原语的最小档。底色由 use-tabs-view 那边已经解出来了
          // （avatarFromMeta → tokenToCssColor），这里直接覆盖上去；方块本身仍是
          // 装饰，可及名由旁边的标题给。
          <AgentAvatar
            testId="tab-avatar"
            aria-hidden="true"
            name=""
            initials={avatar.letter}
            avatarDataUrl={avatar.avatarDataUrl}
            iconKey={avatar.avatarIcon}
            size="xs"
            className={cn(running && "@max-[88px]:invisible")}
            style={{ backgroundColor: avatar.color }}
          />
        )}
        {running ? (
          // 窄于 88px 尾部那一格收起，spinner 挪来顶替方块（像 Chrome 加载时 spinner 顶替
          // favicon），方块 invisible 留着占位，宽度不跳。
          <Loader2
            data-testid="tab-avatar-spinner"
            className="absolute inset-0 m-auto hidden size-3 animate-spin text-status-running @max-[88px]:inline-flex"
            aria-hidden="true"
          />
        ) : null}
        {badge ? (
          // 窄于 140px 胶囊收起后，需要你的理由画在方块右上角：审批是带「!」的徽记，
          // 未读是实心点（与审批同色，靠形状区分），出错是红点。描边取所在底色，把它从
          // 方块上抠出来。够宽时 display:none，可及名不会和胶囊读两遍。
          <span
            data-testid="tab-attention-badge"
            data-badge={badge}
            role="img"
            aria-label={pillText ?? undefined}
            className={cn(
              "absolute hidden items-center justify-center rounded-full @max-[140px]:inline-flex",
              active
                ? "shadow-[0_0_0_2px_var(--sheet-header)]"
                : "shadow-[0_0_0_2px_var(--chrome)] group-hover/tab:shadow-[0_0_0_2px_var(--tab-hover)]",
              badge === "approval"
                ? "-top-1.5 -right-1.5 size-3 bg-status-waiting text-[9px] leading-none font-bold text-status-waiting-foreground"
                : "-top-1 -right-1 size-2",
              badge === "unread" && "bg-status-waiting",
              badge === "error" && "bg-status-error",
            )}
          >
            {badge === "approval" ? "!" : null}
          </span>
        ) : null}
      </span>
      {isPinned ? (
        <Pin
          data-testid="tab-pin-icon"
          className="size-2.5 shrink-0 rotate-[30deg] text-primary @max-[56px]:hidden"
          aria-hidden="true"
        />
      ) : null}
      <span
        className={cn(
          "min-w-0 flex-1 truncate",
          active
            ? "font-medium text-foreground @max-[96px]:hidden"
            : emphasize
              ? "font-medium text-foreground @max-[56px]:hidden"
              : "text-muted-foreground @max-[56px]:hidden",
        )}
      >
        {title}
      </span>
      {pillText ? (
        // 窄于 140px 胶囊让位给方块角标：留着它标题只剩一两个字。
        <span className="inline-flex shrink-0 items-center rounded-sm bg-status-waiting-bg px-1.5 text-[9px] font-semibold text-status-waiting-text @max-[140px]:hidden">
          {pillText}
        </span>
      ) : null}
      {running ? (
        <Loader2
          data-testid="tab-spinner"
          className="hidden size-3 shrink-0 animate-spin text-status-running @min-[88px]:inline-flex group-hover/tab:hidden"
          aria-hidden="true"
        />
      ) : null}
      <button
        type="button"
        aria-label={t("chatTabs.actions.closeTab")}
        className={cn(
          "size-4 shrink-0 items-center justify-center rounded-sm text-muted-foreground hover:bg-accent hover:text-foreground",
          closeVisibility,
        )}
        onClick={(e) => {
          e.stopPropagation();
          onClose();
        }}
      >
        <X className="size-2.5" aria-hidden="true" />
      </button>
    </div>
  );
});
