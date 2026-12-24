import * as React from "react";
import { Copy, type LucideIcon } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { copyTextWithToast } from "../lib/clipboard-toast";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "../ui/tooltip";

// MESSAGE_AVATAR_CLASS：头像列的**尺寸契约**(以单聊为准)。MessageRow 自己不画头像,
// 但整行的排版(以及后续分片行的幽灵 gutter)按这个尺寸对齐,所以调用方渲染头像时
// 套上它 —— 杜绝两处各写 size-6 / size-7 的漂移。
export const MESSAGE_AVATAR_CLASS = "size-7 rounded-[7px] text-xs";

type MessageRowProps = Omit<React.ComponentProps<"article">, "children"> & {
  /**
   * 头像节点，**必填**。
   *
   * 头像画什么是**身份**问题而不是布局问题：桌面端有 16 色 agent 调色板 +
   * 图标注册表 + 自定义头像图片，agentre-server 侧另有一套。把任何一种塞进这里
   * 都会顺带把宿主的 icon-registry / i18n 拖进本包，还会把那一种身份模型强加给
   * 另一个消费方。MessageRow 只负责把调用方给的节点排进头像列
   * （建议套 MESSAGE_AVATAR_CLASS 保尺寸一致）。
   */
  avatar: React.ReactNode;
  /** 名字行；传 null 时不显名(单聊 user 行)。 */
  name?: React.ReactNode;
  /** 名字行右侧附加内容：时间 / 附加灰字说明。 */
  headerExtra?: React.ReactNode;
  /** 正文下面的一行注记，随整行的对齐走。 */
  note?: React.ReactNode;
  /** 动作行 / token 行的挂载点(复制按钮)。 */
  footer?: React.ReactNode;
  /**
   * footer 不占行高，悬在内容列下沿之外（落进消息之间的间距里）。只有一排悬停才显的
   * 图标、没有常显文字的 footer（用户消息的「编辑」）用它，免得正文下面空出一整行。
   */
  floatingFooter?: boolean;
  /**
   * 对齐：`"end"` 把整行镜像到尾侧(头像在右、内容列贴右，宿主拿来右对齐用户消息)。
   * 不传即 `"start"`，与原排版一致。
   */
  align?: "start" | "end";
  children: React.ReactNode;
};

// footer 两种摆法：常规在正文下面另起一行；floating 悬在内容列下沿之外、不计行高
// （mt-0.5 + 24px 图标 < 消息末行的 28px 间距，不会压到下一条消息）。分片行复用这两个
// 类名，和 MessageRow 的 footer 槽保持同构。
export const IN_FLOW_FOOTER_CLASS =
  "mt-1 flex flex-wrap items-center gap-2 text-meta text-muted-foreground";
export const FLOATING_FOOTER_CLASS =
  "absolute inset-x-0 top-full mt-0.5 flex items-center gap-2 text-meta text-muted-foreground";

// MessageRow：单条消息的布局骨架(头像列 + 内容列)。纯展示，不取数据、不决定业务。
// 单条聊天消息在不同 transcript 视图间共用，保证头像尺寸/布局一致，并提供 footer 槽。
function MessageRow({
  avatar,
  name,
  headerExtra,
  note,
  footer,
  floatingFooter = false,
  align = "start",
  children,
  className,
  ...props
}: MessageRowProps) {
  const showHeader = name != null || headerExtra != null;
  const end = align === "end";
  return (
    <article
      data-align={end ? "end" : undefined}
      className={cn("flex gap-3 text-sm", end && "flex-row-reverse", className)}
      {...props}
    >
      {avatar}
      <div
        className={cn(
          "flex min-w-0 max-w-measure flex-1 flex-col gap-1",
          end && "items-end",
          footer && floatingFooter && "relative",
        )}
      >
        {showHeader ? (
          <div className="flex items-center gap-2">
            {name != null ? (
              <span className="font-semibold">{name}</span>
            ) : null}
            {headerExtra}
          </div>
        ) : null}
        <div data-selectable-text="true" className="flex flex-col gap-2">
          {children}
        </div>
        {note}
        {footer ? (
          <div
            className={
              floatingFooter ? FLOATING_FOOTER_CLASS : IN_FLOW_FOOTER_CLASS
            }
          >
            {footer}
          </div>
        ) : null}
      </div>
    </article>
  );
}

type MessageCopyButtonProps = {
  text: string;
  /** 点击时再解析最终要复制的正文（例如合并界面插件的纯文本版本）；未传时直接复制 `text`。 */
  resolveText?: () => string;
  /** 可见文案，默认 common.copy。 */
  label?: string;
  /** aria-label，默认同可见文案。 */
  ariaLabel?: string;
  /** 复制成功 toast 标题，默认 common.copied。 */
  successTitle?: string;
  /** 复制失败 toast 标题，默认走 copyTextWithToast 内置的 common.copyFailed。 */
  errorTitle?: string;
  /** 纯图标（消息操作栏里用）：名字只进 aria-label + tooltip，可见文案不渲染。
   *  只能放在 `MessageActionIcons` 里 —— tooltip 需要它自带的 Provider。 */
  iconOnly?: boolean;
  /** iconOnly 时用 44px 命中区（触屏 / 紧凑档），负外边距不撑高所在行。 */
  large?: boolean;
};

// MessageCopyButton：通用「复制消息正文」按钮。text 为空时不渲染。
function MessageCopyButton({
  text,
  resolveText,
  label,
  ariaLabel,
  successTitle,
  errorTitle,
  iconOnly = false,
  large = false,
}: MessageCopyButtonProps) {
  const { t } = useUiTranslation();
  if (text.length === 0) return null;
  const visible = label ?? t("common.copy");
  async function handleCopy() {
    const content = resolveText ? resolveText() : text;
    await copyTextWithToast(content, {
      successTitle: successTitle ?? t("common.copied"),
      errorTitle,
    });
  }
  if (iconOnly) {
    return (
      <MessageActionIcon
        label={visible}
        ariaLabel={ariaLabel}
        icon={Copy}
        large={large}
        onClick={() => void handleCopy()}
      />
    );
  }
  return (
    <Button
      type="button"
      variant="ghost"
      size="xs"
      className="h-6 gap-1 px-1.5 text-meta text-muted-foreground"
      aria-label={ariaLabel ?? visible}
      onClick={() => void handleCopy()}
    >
      <Copy data-icon="inline-start" aria-hidden="true" />
      {visible}
    </Button>
  );
}

// 消息操作栏的图标按钮：24px ghost 图标按钮，名字只走 aria-label + 悬停 tooltip。
// 主指针不能悬停的设备（宿主没声明触屏的横屏平板等）兜底：与触屏档一样 44px 命中区、
// 负外边距不撑高所在行 —— 图标组在那里常显，点击区也要跟着放大。
const ACTION_ICON_CLASS =
  "text-muted-foreground hover:text-foreground [@media(hover:none)]:-my-3 [@media(hover:none)]:size-11";
// 触屏 / 紧凑档：44px 命中区，负外边距抵消，不把所在那一行撑高。
const ACTION_ICON_LARGE_CLASS = "-my-3 size-11";

type MessageActionIconProps = {
  /** 按钮名：tooltip 写它；不给 ariaLabel 时 aria-label 也是它。 */
  label: string;
  /** 比 tooltip 更具体的无障碍名（如「复制 AI 输出原文」，与代码块的「复制」区分）。 */
  ariaLabel?: string;
  icon: LucideIcon;
  onClick: () => void;
  /** 触屏 / 紧凑档：44px 命中区（负外边距，不撑高所在行）。 */
  large?: boolean;
};

function MessageActionIcon({
  label,
  ariaLabel,
  icon: Icon,
  onClick,
  large = false,
}: MessageActionIconProps) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          className={cn(ACTION_ICON_CLASS, large && ACTION_ICON_LARGE_CLASS)}
          aria-label={ariaLabel ?? label}
          onClick={onClick}
        >
          <Icon className="size-3.5" aria-hidden="true" />
        </Button>
      </TooltipTrigger>
      <TooltipContent side="bottom">{label}</TooltipContent>
    </Tooltip>
  );
}

// MessageActionIcons：一条消息的操作图标组。桌面档平时不可见但仍占位，鼠标移到
// 消息上（或键盘聚焦进组里）渐显；触屏 / 紧凑档常显。组和 token 行 / 时间戳共用
// 一行，-my-1 让 24px 的图标不把那一行撑得比文字高。
//
// 自带 TooltipProvider：宿主（SaaS 前端等）不保证树上有 Provider，radix-ui 1.4 的
// Tooltip Root 没有祖先 Provider 会在 render 阶段直接抛错。
function MessageActionIcons({
  alwaysVisible = false,
  children,
}: {
  /** 触屏 / 紧凑档：不靠悬停，图标组常显。 */
  alwaysVisible?: boolean;
  children: React.ReactNode;
}) {
  return (
    <TooltipProvider delayDuration={200}>
      <div
        data-testid="message-action-icons"
        className={cn(
          "-my-1 ml-auto flex items-center gap-0.5",
          !alwaysVisible &&
            "opacity-0 transition-opacity group-hover/msg:opacity-100 focus-within:opacity-100 [@media(hover:none)]:opacity-100",
        )}
      >
        {children}
      </div>
    </TooltipProvider>
  );
}

export { MessageRow, MessageCopyButton, MessageActionIcon, MessageActionIcons };
