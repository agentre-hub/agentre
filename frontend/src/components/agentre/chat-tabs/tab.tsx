// frontend/src/components/agentre/chat-tabs/tab.tsx
import * as React from "react";
import { MonitorUp, Pin, TerminalSquare, X } from "lucide-react";
import { useTranslation } from "react-i18next";

import {
  AgentAvatar,
  StatusDot,
  cn,
  statusConfig,
} from "@agentre-hub/agentre-ui";

import { reasonToDisplayStatus } from "@/lib/attention-display";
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
  const bgRunning = !running && reason === "bg_running";
  const badge = attentionBadgeOf(reason);
  // 需要你的 tab 标题提一档：不读胶囊、不看角标也能一眼扫出来。活动 tab 本来就是最亮的。
  const emphasize = !active && badge !== null;
  // 尾部一格专职关闭键：活动 tab 常驻 ×，非活动 tab 悬停才出；运行态移到头像右下角，
  // 不再与关闭键抢位或悬停时消失。
  const closeVisibility = active
    ? "inline-flex"
    : "hidden group-hover/tab:inline-flex";
  const pillClassName =
    statusConfig[reasonToDisplayStatus(reason, status)].pillClassName;
  const cornerCutout = active
    ? "shadow-[0_0_0_1.5px_var(--sheet-header)]"
    : "shadow-[0_0_0_1.5px_var(--chrome)] group-hover/tab:shadow-[0_0_0_1.5px_var(--tab-hover)]";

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
        // 外壳有下限（tab-strip），Tab 只剩一档随宽度变：窄于 140px 理由胶囊让位给方块角标。
        "group/tab pointer-events-auto relative isolate flex h-[38px] w-full select-none items-center gap-1.5 px-2.5 text-xs",
        active
          ? "-z-[9] rounded-t-xl bg-sheet-header tab-flare"
          : "-z-10 tab-hover-sheet",
        isPreview && "italic",
        className,
      )}
      onClick={onActivate}
      onDoubleClick={onDoublePromote}
      onMouseDown={(e) => {
        rest.onMouseDown?.(e);
        if (e.button === 1) e.preventDefault();
      }}
      onAuxClick={(e) => {
        rest.onAuxClick?.(e);
        if (e.button === 1) {
          e.preventDefault();
          e.stopPropagation();
          onClose();
        }
      }}
    >
      {/* 颜色与可及名都来自共享 statusConfig（规格 2026-08-23 决策 9 的同源要求）。
          闲置维持今天的「没有记号」—— tab 条上一排灰点只是噪音。
          running 在头像右下角画脉冲绿点（与对话页顶带 SessionHeaderAgentMark 同语法），
          不再在行首叠一颗点。窄于 140px 胶囊收起时 waiting/error 的行首点收成右上角角标。 */}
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
            className="size-4 text-muted-foreground"
            aria-hidden="true"
          />
        ) : kind === "peer" ? (
          <MonitorUp
            className="size-4 text-muted-foreground"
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
            style={{ backgroundColor: avatar.color }}
          />
        )}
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
        {running ? (
          // 运行态画在头像右下角（与对话页顶带 SessionHeaderAgentMark 同源），带轻脉冲，
          // 宽档、窄档与悬停期间都保持可见。
          <span
            data-testid="tab-running-dot"
            role="img"
            aria-label={t("chatTabs.status.running")}
            className={cn(
              "absolute -right-[3px] -bottom-[3px] inline-flex size-[7px] items-center justify-center rounded-full bg-status-running",
              cornerCutout,
            )}
          >
            <span
              aria-hidden="true"
              className="absolute inset-0 rounded-full bg-status-running opacity-75 motion-safe:animate-ping"
            />
          </span>
        ) : bgRunning ? (
          <span
            data-testid="tab-bg-running-dot"
            aria-hidden="true"
            className={cn(
              "absolute -right-[3px] -bottom-[3px] inline-flex size-[6px] rounded-full bg-status-running opacity-75",
              cornerCutout,
            )}
          />
        ) : null}
      </span>
      {isPinned ? (
        <Pin
          data-testid="tab-pin-icon"
          className="size-2.5 shrink-0 rotate-[30deg] text-primary"
          aria-hidden="true"
        />
      ) : null}
      <span
        className={cn(
          "min-w-0 flex-1 truncate",
          active || emphasize
            ? "font-medium text-foreground"
            : running
              ? "text-foreground"
              : "text-muted-foreground",
        )}
      >
        {title}
      </span>
      {pillText ? (
        // 窄于 140px 胶囊让位给方块角标：留着它标题只剩一两个字。
        <span
          className={cn(
            "inline-flex shrink-0 items-center rounded-sm px-1.5 text-[9px] font-semibold @max-[140px]:hidden",
            pillClassName,
          )}
        >
          {pillText}
        </span>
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
